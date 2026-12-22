// Copyright 2016 Google LLC
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package gensupport

import (
	"context"
	"io"
	"net"
	"net/http"
	"sync"
	"testing"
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

type funcRoundTripper func(*http.Request) (*http.Response, error)

func (f funcRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type cancelOnRead struct {
	cancel context.CancelFunc
	err    error
}

func (c cancelOnRead) Read([]byte) (int, error) {
	c.cancel()
	return 0, c.err
}

type blockingBodyReader struct {
	ctx context.Context
}

func (b blockingBodyReader) Read([]byte) (int, error) {
	<-b.ctx.Done()
	return 0, b.ctx.Err()
}

// headerSignalTransport closes headersReceived once the first final HTTP 200
// response headers arrive, so TCP RST tests inject the reset deterministically
// during body reading rather than racing with header parsing.
type headerSignalTransport struct {
	base            http.RoundTripper
	headersReceived chan struct{}
	once            sync.Once
}

func (h *headerSignalTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := h.base.RoundTrip(req)
	if err == nil && resp != nil && resp.StatusCode == http.StatusOK && !statusResumeIncomplete(resp) {
		h.once.Do(func() { close(h.headersReceived) })
	}
	return resp, err
}

// hijackReset200 writes HTTP 200 headers and a partial JSON body, waits until
// the client has parsed the headers (or ctx is done), then closes the TCP
// connection with SO_LINGER=0 to send a real kernel TCP RST.
func hijackReset200(t *testing.T, ctx context.Context, w http.ResponseWriter, headersReceived <-chan struct{}) {
	t.Helper()
	hj, ok := w.(http.Hijacker)
	if !ok {
		t.Errorf("ResponseWriter does not implement http.Hijacker")
		return
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		t.Errorf("Hijack: %v", err)
		return
	}
	_, _ = rw.WriteString("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 40\r\n\r\n{\"name\":\"part")
	_ = rw.Flush()
	select {
	case <-headersReceived:
	case <-ctx.Done():
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetLinger(0)
	}
	_ = conn.Close()
}
