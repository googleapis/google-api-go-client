// Copyright 2017 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package gensupport

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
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

type closeTrackingReader struct {
	io.Reader
	closed atomic.Bool
}

func (r *closeTrackingReader) Close() error {
	r.closed.Store(true)
	return nil
}

func TestSendRequestWithRetry_ResponseBodyReset_TCP(t *testing.T) {
	oldBackoff := backoff
	backoff = func() Backoff { return new(NoPauseBackoff) }
	defer func() { backoff = oldBackoff }()

	const (
		wantReqBody = "multipart-upload-payload"
		wantResp    = `{"name":"obj"}`
	)

	headersReceived := make(chan struct{})
	var (
		mu       sync.Mutex
		attempts int
		tokens   []string
		headers  []string
		bodies   []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("reading request body: %v", err)
			return
		}
		mu.Lock()
		attempts++
		attempt := attempts
		tokens = append(tokens, r.Header.Get("X-Goog-Gcs-Idempotency-Token"))
		headers = append(headers, r.Header.Get("X-Goog-Api-Client"))
		bodies = append(bodies, string(body))
		mu.Unlock()

		if attempt == 1 {
			hijackReset200(t, t.Context(), w, headersReceived)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, wantResp)
	}))
	defer srv.Close()

	client := &http.Client{
		Transport: &headerSignalTransport{
			base:            srv.Client().Transport,
			headersReceived: headersReceived,
		},
	}

	req, err := http.NewRequest(http.MethodPost, srv.URL, strings.NewReader(wantReqBody))
	if err != nil {
		t.Fatalf("http.NewRequest: %v", err)
	}
	resp, err := SendRequestWithRetry(t.Context(), client, req, nil)
	if err != nil {
		t.Fatalf("SendRequestWithRetry() error = %v, want nil", err)
	}
	defer resp.Body.Close()

	var decoded struct {
		Name string `json:"name"`
	}
	if _, err := DecodeResponseBytes(&decoded, resp); err != nil {
		t.Fatalf("DecodeResponseBytes() error = %v, want nil", err)
	}
	if decoded.Name != "obj" {
		t.Errorf("decoded name = %q, want %q", decoded.Name, "obj")
	}

	mu.Lock()
	defer mu.Unlock()
	if attempts != 2 {
		t.Fatalf("attempts = %d, want 2", attempts)
	}
	if tokens[0] == "" || tokens[0] != tokens[1] {
		t.Errorf("idempotency tokens = %v, want non-empty identical token across retries", tokens)
	}
	if !strings.Contains(headers[0], "gccl-attempt-count/1") || !strings.Contains(headers[1], "gccl-attempt-count/2") {
		t.Errorf("X-Goog-Api-Client headers = %v, want attempt counts 1 and 2", headers)
	}
	if bodies[0] != wantReqBody || bodies[1] != wantReqBody {
		t.Errorf("request bodies = %q, want %q on both attempts", bodies, wantReqBody)
	}
}

func TestSendRequestWithRetry_BodyReadHandling(t *testing.T) {
	oldBackoff := backoff
	backoff = func() Backoff { return new(NoPauseBackoff) }
	defer func() { backoff = oldBackoff }()

	errPermanent := errors.New("permanent decode read error")

	tests := []struct {
		name              string
		bufferedReq       bool
		retryCfg          *RetryConfig
		ctxTimeout        time.Duration
		responses         func(attempt int, r *http.Request, cancel context.CancelFunc) (*http.Response, *closeTrackingReader)
		wantAttempts      int
		wantGetBodyCalls  int
		wantErr           error
		wantNotErr        error
		wantRespNil       bool
		wantBody          string
		wantClosed        []bool
		wantCallerReadErr error
	}{
		{
			name:        "retryable_unexpected_eof_recovers",
			bufferedReq: true,
			responses: func(attempt int, _ *http.Request, _ context.CancelFunc) (*http.Response, *closeTrackingReader) {
				if attempt == 1 {
					r := &closeTrackingReader{Reader: iotest.ErrReader(io.ErrUnexpectedEOF)}
					return &http.Response{StatusCode: http.StatusOK, Body: r}, r
				}
				r := &closeTrackingReader{Reader: strings.NewReader(`{"name":"ok"}`)}
				return &http.Response{StatusCode: http.StatusOK, Body: r}, r
			},
			wantAttempts:     2,
			wantGetBodyCalls: 1,
			wantBody:         `{"name":"ok"}`,
			wantClosed:       []bool{true, true},
		},
		{
			name:        "non_retryable_body_error_no_retry",
			bufferedReq: true,
			responses: func(_ int, _ *http.Request, _ context.CancelFunc) (*http.Response, *closeTrackingReader) {
				r := &closeTrackingReader{Reader: iotest.ErrReader(errPermanent)}
				return &http.Response{StatusCode: http.StatusOK, Body: r}, r
			},
			wantAttempts: 1,
			wantErr:      errPermanent,
			wantRespNil:  true,
			wantClosed:   []bool{true},
		},
		{
			name:        "custom_retry_false_no_retry",
			bufferedReq: true,
			retryCfg:    &RetryConfig{ShouldRetry: func(error) bool { return false }},
			responses: func(_ int, _ *http.Request, _ context.CancelFunc) (*http.Response, *closeTrackingReader) {
				r := &closeTrackingReader{Reader: iotest.ErrReader(io.ErrUnexpectedEOF)}
				return &http.Response{StatusCode: http.StatusOK, Body: r}, r
			},
			wantAttempts: 1,
			wantErr:      io.ErrUnexpectedEOF,
			wantRespNil:  true,
			wantClosed:   []bool{true},
		},
		{
			name:        "unbuffered_request_skips_buffering",
			bufferedReq: false,
			responses: func(_ int, _ *http.Request, _ context.CancelFunc) (*http.Response, *closeTrackingReader) {
				r := &closeTrackingReader{Reader: iotest.ErrReader(io.ErrUnexpectedEOF)}
				return &http.Response{StatusCode: http.StatusOK, Body: r}, r
			},
			wantAttempts:      1,
			wantClosed:        []bool{false},
			wantCallerReadErr: io.ErrUnexpectedEOF,
		},
		{
			name:        "status_no_content_skips_buffering",
			bufferedReq: true,
			responses: func(_ int, _ *http.Request, _ context.CancelFunc) (*http.Response, *closeTrackingReader) {
				r := &closeTrackingReader{Reader: iotest.ErrReader(errPermanent)}
				return &http.Response{StatusCode: http.StatusNoContent, Body: r}, r
			},
			wantAttempts:      1,
			wantClosed:        []bool{false},
			wantCallerReadErr: errPermanent,
		},
		{
			name:        "non_2xx_status_skips_buffering",
			bufferedReq: true,
			responses: func(_ int, _ *http.Request, _ context.CancelFunc) (*http.Response, *closeTrackingReader) {
				r := &closeTrackingReader{Reader: iotest.ErrReader(io.ErrUnexpectedEOF)}
				return &http.Response{StatusCode: http.StatusNotFound, Body: r}, r
			},
			wantAttempts:      1,
			wantClosed:        []bool{false},
			wantCallerReadErr: io.ErrUnexpectedEOF,
		},
		{
			name:        "context_canceled_during_body_read",
			bufferedReq: true,
			responses: func(_ int, _ *http.Request, cancel context.CancelFunc) (*http.Response, *closeTrackingReader) {
				r := &closeTrackingReader{Reader: cancelOnRead{cancel: cancel, err: io.ErrUnexpectedEOF}}
				return &http.Response{StatusCode: http.StatusOK, Body: r}, r
			},
			wantAttempts: 1,
			wantErr:      context.Canceled,
			wantNotErr:   io.ErrUnexpectedEOF,
			wantRespNil:  true,
			wantClosed:   []bool{true},
		},
		{
			name:        "context_deadline_exceeded_during_body_read",
			bufferedReq: true,
			ctxTimeout:  time.Second,
			responses: func(_ int, r *http.Request, _ context.CancelFunc) (*http.Response, *closeTrackingReader) {
				rBody := &closeTrackingReader{Reader: blockingBodyReader{ctx: r.Context()}}
				return &http.Response{StatusCode: http.StatusOK, Body: rBody}, rBody
			},
			wantAttempts: 1,
			wantErr:      context.DeadlineExceeded,
			wantRespNil:  true,
			wantClosed:   []bool{true},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var (
					ctx    context.Context
					cancel context.CancelFunc
				)
				if tc.ctxTimeout > 0 {
					ctx, cancel = context.WithTimeout(t.Context(), tc.ctxTimeout)
				} else {
					ctx, cancel = context.WithCancel(t.Context())
				}
				defer cancel()

				var (
					attempts     int
					getBodyCalls int
					trackers     []*closeTrackingReader
				)
				client := &http.Client{
					Transport: funcRoundTripper(func(r *http.Request) (*http.Response, error) {
						attempts++
						resp, tracker := tc.responses(attempts, r, cancel)
						trackers = append(trackers, tracker)
						return resp, nil
					}),
				}

				var reqBody io.Reader
				if tc.bufferedReq {
					reqBody = bytes.NewReader([]byte("payload"))
				} else {
					reqBody = io.NopCloser(strings.NewReader("payload"))
				}
				req, err := http.NewRequest(http.MethodPost, "http://example.test/upload", reqBody)
				if err != nil {
					t.Fatalf("http.NewRequest: %v", err)
				}
				if origGetBody := req.GetBody; origGetBody != nil {
					req.GetBody = func() (io.ReadCloser, error) {
						getBodyCalls++
						return origGetBody()
					}
				}

				resp, err := SendRequestWithRetry(ctx, client, req, tc.retryCfg)

				// Check underlying transport body closure before the caller reads or closes resp.Body.
				gotClosed := make([]bool, len(trackers))
				for i, tr := range trackers {
					gotClosed[i] = tr.closed.Load()
				}
				if diff := cmp.Diff(tc.wantClosed, gotClosed); diff != "" {
					t.Errorf("transport body closed mismatch (-want +got):\n%s", diff)
				}
				if getBodyCalls != tc.wantGetBodyCalls {
					t.Errorf("req.GetBody calls = %d, want %d", getBodyCalls, tc.wantGetBodyCalls)
				}

				if tc.wantErr != nil {
					if !errors.Is(err, tc.wantErr) {
						t.Fatalf("SendRequestWithRetry() error = %v, want %v", err, tc.wantErr)
					}
					if tc.wantNotErr != nil && errors.Is(err, tc.wantNotErr) {
						t.Errorf("SendRequestWithRetry() error = %v, must not wrap %v", err, tc.wantNotErr)
					}
				} else if err != nil {
					t.Fatalf("SendRequestWithRetry() error = %v, want nil", err)
				}
				if tc.wantRespNil {
					if resp != nil {
						t.Errorf("resp = %v, want nil", resp)
					}
				} else {
					if resp == nil {
						t.Fatalf("resp = nil, want non-nil")
					}
					if tc.wantCallerReadErr != nil {
						_, readErr := io.ReadAll(resp.Body)
						if !errors.Is(readErr, tc.wantCallerReadErr) {
							t.Errorf("caller ReadAll error = %v, want %v", readErr, tc.wantCallerReadErr)
						}
						resp.Body.Close()
					} else {
						gotBody, readErr := io.ReadAll(resp.Body)
						resp.Body.Close()
						if readErr != nil {
							t.Fatalf("ReadAll(resp.Body) error = %v, want nil", readErr)
						}
						if string(gotBody) != tc.wantBody {
							t.Errorf("body = %q, want %q", string(gotBody), tc.wantBody)
						}
					}
				}
				if attempts != tc.wantAttempts {
					t.Errorf("attempts = %d, want %d", attempts, tc.wantAttempts)
				}
			})
		})
	}
}
