// Copyright 2016 Google LLC
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package gensupport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"
)

// errReader reads out of a buffer until it is empty, then returns the specified error.
type errReader struct {
	buf []byte
	err error
}

func (er *errReader) Read(p []byte) (int, error) {
	if len(er.buf) == 0 {
		if er.err == nil {
			return 0, io.EOF
		}
		return 0, er.err
	}
	n := copy(p, er.buf)
	er.buf = er.buf[n:]
	return n, nil
}

// NoPauseBackoff implements backoff with infinite 0-length pauses.
type NoPauseBackoff struct{}

func (bo *NoPauseBackoff) Pause() time.Duration { return 0 }

// PauseOneSecond implements backoff with infinite 1s pauses.
type PauseOneSecond struct{}

func (bo *PauseOneSecond) Pause() time.Duration { return time.Second }

func withBackoff(t *testing.T, fn func() Backoff) {
	t.Helper()
	old := backoff
	backoff = fn
	t.Cleanup(func() { backoff = old })
}

func testContext(t *testing.T, timeout time.Duration) (context.Context, context.CancelFunc) {
	t.Helper()
	if timeout > 0 {
		ctx, cancel := context.WithTimeout(t.Context(), timeout)
		t.Cleanup(cancel)
		return ctx, cancel
	}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	return ctx, cancel
}

type funcRoundTripper func(*http.Request) (*http.Response, error)

func (f funcRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

type funcReader func([]byte) (int, error)

func (f funcReader) Read(p []byte) (int, error) { return f(p) }

type closeTrackingReader struct {
	io.Reader
	closed atomic.Bool
}

func (r *closeTrackingReader) Close() error {
	r.closed.Store(true)
	return nil
}

type mockResp struct {
	status         int
	body           string
	bodyErr        error
	cancelOnHeader bool
	cancelOnRead   bool
	blockBody      bool
	blockHeader    bool
}

type scriptedTransport struct {
	resps         []mockResp
	cancel        context.CancelFunc
	mu            sync.Mutex
	attempts      int
	ranges        []string
	uploadedBytes int
	causes        []error
	trackers      []*closeTrackingReader
}

func (st *scriptedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	var bodyLen int
	if r.Body != nil {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		bodyLen = len(b)
	}
	st.mu.Lock()
	st.attempts++
	attempt := st.attempts
	st.ranges = append(st.ranges, r.Header.Get("Content-Range"))
	st.uploadedBytes += bodyLen
	st.mu.Unlock()

	if attempt > len(st.resps) {
		return nil, fmt.Errorf("unexpected attempt %d (only %d configured)", attempt, len(st.resps))
	}
	spec := st.resps[attempt-1]
	if spec.cancelOnHeader {
		st.cancel()
		<-r.Context().Done()
		st.recordCause(context.Cause(r.Context()))
		return nil, r.Context().Err()
	}
	if spec.blockHeader {
		<-r.Context().Done()
		st.recordCause(context.Cause(r.Context()))
		if spec.body == "" {
			return nil, r.Context().Err()
		}
	}
	var reader io.Reader = strings.NewReader(spec.body)
	switch {
	case spec.bodyErr != nil:
		reader = iotest.ErrReader(spec.bodyErr)
	case spec.cancelOnRead:
		reader = funcReader(func([]byte) (int, error) {
			st.cancel()
			return 0, io.ErrUnexpectedEOF
		})
	case spec.blockBody:
		ctx := r.Context()
		reader = funcReader(func([]byte) (int, error) {
			<-ctx.Done()
			st.recordCause(context.Cause(ctx))
			return 0, ctx.Err()
		})
	}
	tr := &closeTrackingReader{Reader: reader}
	st.mu.Lock()
	st.trackers = append(st.trackers, tr)
	st.mu.Unlock()
	status := spec.status
	if status == 0 {
		status = http.StatusOK
	}
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: tr}, nil
}

func (st *scriptedTransport) recordCause(err error) {
	st.mu.Lock()
	st.causes = append(st.causes, err)
	st.mu.Unlock()
}

func (st *scriptedTransport) recordedCauses() []error {
	st.mu.Lock()
	defer st.mu.Unlock()
	return slices.Clone(st.causes)
}

func (st *scriptedTransport) closedStates() []bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	out := make([]bool, len(st.trackers))
	for i, tr := range st.trackers {
		out[i] = tr.closed.Load()
	}
	return out
}

func assertBodyResult(t *testing.T, resp *http.Response, err, wantErr, wantCallerReadErr error, wantBody string) {
	t.Helper()
	if wantErr != nil {
		if !errors.Is(err, wantErr) {
			t.Fatalf("error = %v, want %v", err, wantErr)
		}
		if resp != nil {
			t.Errorf("resp = %v, want nil", resp)
		}
		return
	}
	if err != nil {
		t.Fatalf("error = %v, want nil", err)
	}
	if resp == nil {
		t.Fatalf("resp = nil, want non-nil")
	}
	gotBody, readErr := io.ReadAll(resp.Body)
	resp.Body.Close()
	if wantCallerReadErr != nil {
		if !errors.Is(readErr, wantCallerReadErr) {
			t.Errorf("caller ReadAll error = %v, want %v", readErr, wantCallerReadErr)
		}
		return
	}
	if readErr != nil {
		t.Fatalf("ReadAll(resp.Body) error = %v, want nil", readErr)
	}
	if string(gotBody) != wantBody {
		t.Errorf("body = %q, want %q", string(gotBody), wantBody)
	}
}

func assertDecodedName(t *testing.T, resp *http.Response, want string) {
	t.Helper()
	var decoded struct {
		Name string `json:"name"`
	}
	if _, err := DecodeResponseBytes(&decoded, resp); err != nil {
		t.Fatalf("DecodeResponseBytes() error = %v, want nil", err)
	}
	if decoded.Name != want {
		t.Errorf("decoded name = %q, want %q", decoded.Name, want)
	}
}

func assertRetryHeaders(t *testing.T, first, second http.Header) {
	t.Helper()
	t1, t2 := first.Get("X-Goog-Gcs-Idempotency-Token"), second.Get("X-Goog-Gcs-Idempotency-Token")
	if t1 == "" || t1 != t2 {
		t.Errorf("idempotency tokens = %q / %q, want identical non-empty", t1, t2)
	}
	h1, h2 := first.Get("X-Goog-Api-Client"), second.Get("X-Goog-Api-Client")
	if !slices.Contains(strings.Fields(h1), "gccl-attempt-count/1") || !slices.Contains(strings.Fields(h2), "gccl-attempt-count/2") {
		t.Errorf("X-Goog-Api-Client = %q / %q, want attempt counts 1 and 2", h1, h2)
	}
}

type recordedReq struct {
	header http.Header
	body   string
}

// newResetServer starts an HTTP server that records each request and injects a
// deterministic kernel TCP RST (SO_LINGER=0) mid-body on resetAttempt (1-indexed)
// after the client parses the HTTP 200 headers. Earlier attempts return a
// resumable 308 override; later attempts return HTTP 200 with {"name":"obj"}.
func newResetServer(t *testing.T, resetAttempt int) (string, *http.Client, func() []recordedReq) {
	t.Helper()
	var (
		mu   sync.Mutex
		reqs []recordedReq
		once sync.Once
		wg   sync.WaitGroup
	)
	headersReceived := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("reading request body: %v", err)
			return
		}
		mu.Lock()
		reqs = append(reqs, recordedReq{header: r.Header.Clone(), body: string(body)})
		attempt := len(reqs)
		mu.Unlock()

		switch {
		case attempt < resetAttempt:
			w.Header().Set("X-Http-Status-Code-Override", "308")
			w.WriteHeader(http.StatusOK)
		case attempt == resetAttempt:
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Errorf("ResponseWriter does not implement http.Hijacker")
				return
			}
			// httptest.Server stops tracking hijacked connections, so wait for
			// this handler explicitly in t.Cleanup before the test returns.
			wg.Add(1)
			defer wg.Done()
			conn, rw, err := hj.Hijack()
			if err != nil {
				t.Errorf("Hijack: %v", err)
				return
			}
			if _, err := rw.WriteString("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 40\r\n\r\n{\"name\":\"part"); err != nil {
				t.Errorf("WriteString: %v", err)
				_ = conn.Close()
				return
			}
			if err := rw.Flush(); err != nil {
				t.Errorf("Flush: %v", err)
				_ = conn.Close()
				return
			}
			select {
			case <-headersReceived:
			case <-t.Context().Done():
			}
			tc, ok := conn.(*net.TCPConn)
			if !ok {
				t.Errorf("hijacked conn type = %T, want *net.TCPConn", conn)
			} else if err := tc.SetLinger(0); err != nil {
				t.Errorf("SetLinger(0): %v", err)
			}
			_ = conn.Close()
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"name":"obj"}`)
		}
	}))
	t.Cleanup(func() {
		srv.Close()
		wg.Wait()
	})

	base := srv.Client().Transport
	client := &http.Client{
		Transport: funcRoundTripper(func(req *http.Request) (*http.Response, error) {
			resp, err := base.RoundTrip(req)
			if err == nil && resp != nil && resp.StatusCode == http.StatusOK && !statusResumeIncomplete(resp) {
				once.Do(func() { close(headersReceived) })
			}
			return resp, err
		}),
	}
	getReqs := func() []recordedReq {
		mu.Lock()
		defer mu.Unlock()
		return append([]recordedReq(nil), reqs...)
	}
	return srv.URL, client, getReqs
}
