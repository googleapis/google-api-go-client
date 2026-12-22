// Copyright 2017 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package gensupport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/googleapis/gax-go/v2/callctx"
)

func TestSendRequest(t *testing.T) {
	// Setting Accept-Encoding should give an error immediately.
	req, _ := http.NewRequest("GET", "url", nil)
	req.Header.Set("Accept-Encoding", "")
	_, err := SendRequest(context.Background(), nil, req)
	if err == nil {
		t.Error("got nil, want error")
	}
}

func TestSendRequestWithRetry(t *testing.T) {
	// Setting Accept-Encoding should give an error immediately.
	req, _ := http.NewRequest("GET", "url", nil)
	req.Header.Set("Accept-Encoding", "")
	_, err := SendRequestWithRetry(context.Background(), nil, req, nil)
	if err == nil {
		t.Error("got nil, want error")
	}
}

type headerRoundTripper struct {
	wantHeader         http.Header
	wantXgoogAPIRegex  string // test x-goog-api-client separately
	wantXgoogReqParams string
}

func (rt *headerRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	// Test x-goog-api-client with a regex, since invocation ids are randomly generated
	match, err := regexp.MatchString(rt.wantXgoogAPIRegex, r.Header.Get("X-Goog-Api-Client"))
	if err != nil {
		return nil, fmt.Errorf("compiling regexp: %v", err)
	}
	if !match {
		return nil, fmt.Errorf("X-Goog-Api-Client header has wrong format\ngot %v\nwant regex matching %v", r.Header.Get("X-Goog-Api-Client"), rt.wantXgoogAPIRegex)
	}

	if rt.wantXgoogReqParams != "" {
		if got := r.Header.Get("X-Goog-Request-Params"); got != rt.wantXgoogReqParams {
			return nil, fmt.Errorf("X-Goog-Request-Params header has wrong format\ngot %v\nwant %v", got, rt.wantXgoogReqParams)
		}
	}

	// Ignore x-goog headers sent by SendRequestWithRetry
	r.Header.Del("X-Goog-Gcs-Idempotency-Token")
	r.Header.Del("X-Goog-Api-Client")     // this was tested above already
	r.Header.Del("X-Goog-Request-Params") // this was tested above already

	if diff := cmp.Diff(r.Header, rt.wantHeader); diff != "" {
		return nil, fmt.Errorf("headers don't match: %v", diff)
	}
	return &http.Response{StatusCode: 200}, nil
}

// Ensure that headers set via the context are passed through to the request as expected.
func TestSendRequestHeader(t *testing.T) {
	ctx := context.Background()
	ctx = callctx.SetHeaders(ctx, "foo", "100", "bar", "200")
	transport := &headerRoundTripper{
		wantHeader: map[string][]string{"Foo": {"100"}, "Bar": {"200"}},
	}
	client := http.Client{Transport: transport}

	req, _ := http.NewRequest("GET", "url", nil)
	if _, err := SendRequest(ctx, &client, req); err != nil {
		t.Errorf("SendRequest: %v", err)
	}

	// SendRequestWithRetry adds retry and idempotency headers
	transport.wantXgoogAPIRegex = "^gccl-invocation-id/.{36} gccl-attempt-count/[0-9]+ $"
	req2, _ := http.NewRequest("GET", "url", nil)
	if _, err := SendRequestWithRetry(ctx, &client, req2, nil); err != nil {
		t.Errorf("SendRequestWithRetry: %v", err)
	}
}

// Ensure that x-goog-api-client and x-goog-request-params headers set via the context are merged properly
// and passed through to the request as expected.
func TestSendRequestXgoogHeaders(t *testing.T) {
	ctx := context.Background()
	ctx = callctx.SetHeaders(ctx, "x-goog-api-client", "val/1", "bar", "200", "x-goog-api-client", "val/2", "x-goog-request-params", "param1=a")
	ctx = callctx.SetHeaders(ctx, "x-goog-api-client", "val/11 val/22", "x-goog-request-params", "param2=b")

	transport := &headerRoundTripper{
		wantHeader:         map[string][]string{"Bar": {"200"}},
		wantXgoogAPIRegex:  "^val/1 val/2 val/11 val/22$",
		wantXgoogReqParams: "param1=a&param2=b",
	}
	client := http.Client{Transport: transport}

	req, _ := http.NewRequest("GET", "url", nil)
	if _, err := SendRequest(ctx, &client, req); err != nil {
		t.Errorf("SendRequest: %v", err)
	}

	// SendRequestWithRetry adds retry and idempotency headers
	transport.wantXgoogAPIRegex = fmt.Sprintf("^gccl-invocation-id/.{36} gccl-attempt-count/[0-9]+ %s$", transport.wantXgoogAPIRegex[1:len(transport.wantXgoogAPIRegex)-1])
	req2, _ := http.NewRequest("GET", "url", nil)
	if _, err := SendRequestWithRetry(ctx, &client, req2, nil); err != nil {
		t.Errorf("SendRequestWithRetry: %v", err)
	}
}

type brokenRoundTripper struct{}

func (t *brokenRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return nil, errors.New("this should not happen")
}

func TestCanceledContextDoesNotPerformRequest(t *testing.T) {
	client := http.Client{
		Transport: &brokenRoundTripper{},
	}
	for range 1000 {
		req, _ := http.NewRequest("GET", "url", nil)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := SendRequestWithRetry(ctx, &client, req, nil)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want %v", err, context.Canceled)
		}
	}
}

func TestSendRequest_NilClientDisablesRedirects(t *testing.T) {
	var originHits, targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originHits.Add(1)
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer origin.Close()

	t.Run("SendRequest", func(t *testing.T) {
		originHits.Store(0)
		targetHits.Store(0)
		req, err := http.NewRequest(http.MethodGet, origin.URL, nil)
		if err != nil {
			t.Fatalf("http.NewRequest: %v", err)
		}
		resp, err := SendRequest(context.Background(), nil, req)
		if err != nil {
			t.Fatalf("SendRequest() = %v, want nil", err)
		}
		resp.Body.Close()

		if resp.StatusCode != http.StatusFound {
			t.Errorf("got status %d, want %d", resp.StatusCode, http.StatusFound)
		}
		if got, want := resp.Header.Get("Location"), target.URL; got != want {
			t.Errorf("got Location %q, want %q", got, want)
		}
		if got := originHits.Load(); got != 1 {
			t.Errorf("origin received %d requests, want 1", got)
		}
		if got := targetHits.Load(); got != 0 {
			t.Errorf("target received %d requests, want 0", got)
		}
	})

	t.Run("SendRequestWithRetry", func(t *testing.T) {
		originHits.Store(0)
		targetHits.Store(0)
		req, err := http.NewRequest(http.MethodGet, origin.URL, nil)
		if err != nil {
			t.Fatalf("http.NewRequest: %v", err)
		}
		resp, err := SendRequestWithRetry(context.Background(), nil, req, nil)
		if err != nil {
			t.Fatalf("SendRequestWithRetry() = %v, want nil", err)
		}
		resp.Body.Close()

		if resp.StatusCode != http.StatusFound {
			t.Errorf("got status %d, want %d", resp.StatusCode, http.StatusFound)
		}
		if got, want := resp.Header.Get("Location"), target.URL; got != want {
			t.Errorf("got Location %q, want %q", got, want)
		}
		if got := originHits.Load(); got != 1 {
			t.Errorf("origin received %d requests, want 1", got)
		}
		if got := targetHits.Load(); got != 0 {
			t.Errorf("target received %d requests, want 0", got)
		}
	})
}

func TestSendRequestWithRetry_ResponseBodyReset_TCP(t *testing.T) {
	withBackoff(t, func() Backoff { return new(NoPauseBackoff) })

	const wantReqBody = "multipart-upload-payload"
	url, client, getReqs := newResetServer(t, 1)

	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(wantReqBody))
	if err != nil {
		t.Fatalf("http.NewRequest: %v", err)
	}
	resp, err := SendRequestWithRetry(t.Context(), client, req, nil)
	if err != nil {
		t.Fatalf("SendRequestWithRetry() error = %v, want nil", err)
	}
	defer resp.Body.Close()
	assertDecodedName(t, resp, "obj")

	reqs := getReqs()
	if len(reqs) != 2 {
		t.Fatalf("attempts = %d, want 2", len(reqs))
	}
	t0, t1 := reqs[0].header.Get("X-Goog-Gcs-Idempotency-Token"), reqs[1].header.Get("X-Goog-Gcs-Idempotency-Token")
	if t0 == "" || t0 != t1 {
		t.Errorf("idempotency tokens = %q / %q, want identical non-empty", t0, t1)
	}
	h0, h1 := reqs[0].header.Get("X-Goog-Api-Client"), reqs[1].header.Get("X-Goog-Api-Client")
	if !slices.Contains(strings.Fields(h0), "gccl-attempt-count/1") || !slices.Contains(strings.Fields(h1), "gccl-attempt-count/2") {
		t.Errorf("X-Goog-Api-Client = %q / %q, want attempt counts 1 and 2", h0, h1)
	}
	if reqs[0].body != wantReqBody || reqs[1].body != wantReqBody {
		t.Errorf("request bodies = %q / %q, want %q", reqs[0].body, reqs[1].body, wantReqBody)
	}
}

func TestSendRequestWithRetry_BodyReadHandling(t *testing.T) {
	withBackoff(t, func() Backoff { return new(NoPauseBackoff) })
	errPermanent := errors.New("permanent decode read error")

	tests := []struct {
		name              string
		unbuffered        bool
		retryCfg          *RetryConfig
		ctxTimeout        time.Duration
		resps             []mockResp
		wantAttempts      int
		wantErr           error
		wantBody          string
		wantClosed        []bool
		wantCallerReadErr error
	}{
		{
			name: "retryable_unexpected_eof_recovers",
			resps: []mockResp{
				{bodyErr: io.ErrUnexpectedEOF},
				{body: `{"name":"ok"}`},
			},
			wantAttempts: 2, wantBody: `{"name":"ok"}`, wantClosed: []bool{true, true},
		},
		{
			name:         "non_retryable_body_error_no_retry",
			resps:        []mockResp{{bodyErr: errPermanent}},
			wantAttempts: 1, wantErr: errPermanent, wantClosed: []bool{true},
		},
		{
			name:         "custom_retry_false_no_retry",
			retryCfg:     &RetryConfig{ShouldRetry: func(error) bool { return false }},
			resps:        []mockResp{{bodyErr: io.ErrUnexpectedEOF}},
			wantAttempts: 1, wantErr: io.ErrUnexpectedEOF, wantClosed: []bool{true},
		},
		{
			name:         "unbuffered_request_skips_buffering",
			unbuffered:   true,
			resps:        []mockResp{{bodyErr: io.ErrUnexpectedEOF}},
			wantAttempts: 1, wantClosed: []bool{false}, wantCallerReadErr: io.ErrUnexpectedEOF,
		},
		{
			name:         "status_no_content_skips_buffering",
			resps:        []mockResp{{status: http.StatusNoContent, bodyErr: errPermanent}},
			wantAttempts: 1, wantClosed: []bool{false}, wantCallerReadErr: errPermanent,
		},
		{
			name:         "non_2xx_status_skips_buffering",
			resps:        []mockResp{{status: http.StatusNotFound, bodyErr: io.ErrUnexpectedEOF}},
			wantAttempts: 1, wantClosed: []bool{false}, wantCallerReadErr: io.ErrUnexpectedEOF,
		},
		{
			name:         "context_canceled_during_body_read",
			resps:        []mockResp{{cancelOnRead: true}},
			wantAttempts: 1, wantErr: context.Canceled, wantClosed: []bool{true},
		},
		{
			name:         "context_deadline_exceeded_during_body_read",
			ctxTimeout:   time.Second,
			resps:        []mockResp{{blockBody: true}},
			wantAttempts: 1, wantErr: context.DeadlineExceeded, wantClosed: []bool{true},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := testContext(t, tc.ctxTimeout)
				st := &scriptedTransport{resps: tc.resps, cancel: cancel}

				var reqBody io.Reader = strings.NewReader("payload")
				if tc.unbuffered {
					reqBody = io.NopCloser(strings.NewReader("payload"))
				}
				req, err := http.NewRequest(http.MethodPost, "http://example.test/upload", reqBody)
				if err != nil {
					t.Fatalf("http.NewRequest: %v", err)
				}
				var getBodyCalls int
				if origGetBody := req.GetBody; origGetBody != nil {
					req.GetBody = func() (io.ReadCloser, error) {
						getBodyCalls++
						return origGetBody()
					}
				}

				resp, err := SendRequestWithRetry(ctx, &http.Client{Transport: st}, req, tc.retryCfg)

				if diff := cmp.Diff(tc.wantClosed, st.closedStates()); diff != "" {
					t.Errorf("transport body closed mismatch (-want +got):\n%s", diff)
				}
				if want := tc.wantAttempts - 1; getBodyCalls != want {
					t.Errorf("req.GetBody calls = %d, want %d", getBodyCalls, want)
				}
				if st.attempts != tc.wantAttempts {
					t.Errorf("attempts = %d, want %d", st.attempts, tc.wantAttempts)
				}
				if tc.wantErr != nil && err != tc.wantErr {
					t.Errorf("error = %T(%v), want unwrapped %v", err, err, tc.wantErr)
				}
				assertBodyResult(t, resp, err, tc.wantErr, tc.wantCallerReadErr, tc.wantBody)
			})
		})
	}
}
