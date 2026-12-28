// Copyright 2016 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package gensupport

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type unexpectedReader struct{}

func (unexpectedReader) Read([]byte) (int, error) {
	return 0, fmt.Errorf("unexpected read in test")
}

type contextBoundReader struct {
	ctx context.Context
	r   io.Reader
}

func (cr *contextBoundReader) Read(p []byte) (int, error) {
	if err := cr.ctx.Err(); err != nil {
		return 0, err
	}
	return cr.r.Read(p)
}

// event is an expected request/response pair
type event struct {
	// the byte range header that should be present in a request.
	byteRange string
	// the http status code to send in response.
	responseStatus int
	// delay to simulate network latency for this specific event.
	delay time.Duration
}

// interruptibleTransport is configured with a canned set of requests/responses.
// It records the incoming data, unless the corresponding event is configured to return
// http.StatusServiceUnavailable.
type interruptibleTransport struct {
	events      []event
	buf         []byte
	bodies      bodyTracker
	finalHeader http.Header
}

// bodyTracker keeps track of response bodies that have not been closed.
type bodyTracker map[io.ReadCloser]struct{}

func (bt bodyTracker) Add(body io.ReadCloser) {
	bt[body] = struct{}{}
}

func (bt bodyTracker) Close(body io.ReadCloser) {
	delete(bt, body)
}

type trackingCloser struct {
	io.Reader
	tracker bodyTracker
}

func (tc *trackingCloser) Close() error {
	tc.tracker.Close(tc)
	return nil
}

func (tc *trackingCloser) Open() {
	tc.tracker.Add(tc)
}

func (t *interruptibleTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if len(t.events) == 0 {
		panic("ran out of events, but got a request")
	}
	ev := t.events[0]
	t.events = t.events[1:]
	stallTimer := time.NewTimer(ev.delay)
	select {
	case <-stallTimer.C:
	case <-req.Context().Done():
		return nil, req.Context().Err()
	}
	if got, want := req.Header.Get("Content-Range"), ev.byteRange; got != want {
		return nil, fmt.Errorf("byte range: got %s; want %s", got, want)
	}
	t.finalHeader = req.Header

	if ev.responseStatus != http.StatusServiceUnavailable {
		buf, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, fmt.Errorf("error reading from request data: %v", err)
		}
		t.buf = append(t.buf, buf...)
	}

	var bodyReader io.Reader = unexpectedReader{}
	if ev.responseStatus == http.StatusOK {
		bodyReader = &contextBoundReader{ctx: req.Context(), r: strings.NewReader(`{"name":"obj"}`)}
	}
	tc := &trackingCloser{bodyReader, t.bodies}
	tc.Open()
	h := http.Header{}
	status := ev.responseStatus

	// Support "X-GUploader-No-308" like Google:
	if status == 308 && req.Header.Get("X-GUploader-No-308") == "yes" {
		status = 200
		h.Set("X-Http-Status-Code-Override", "308")
	}

	res := &http.Response{
		StatusCode: status,
		Header:     h,
		Body:       tc,
	}
	return res, nil
}

// progressRecorder records updates, and calls f for every invocation of ProgressUpdate.
type progressRecorder struct {
	updates []int64
	f       func()
}

func (pr *progressRecorder) ProgressUpdate(current int64) {
	pr.updates = append(pr.updates, current)
	if pr.f != nil {
		pr.f()
	}
}

func TestInterruptedTransferChunks(t *testing.T) {
	type testCase struct {
		name         string
		data         string
		chunkSize    int
		events       []event
		wantProgress []int64
	}

	for _, tc := range []testCase{
		{
			name:      "large",
			data:      strings.Repeat("a", 300),
			chunkSize: 90,
			events: []event{
				{byteRange: "bytes 0-89/*", responseStatus: http.StatusServiceUnavailable},
				{byteRange: "bytes 0-89/*", responseStatus: 308},
				{byteRange: "bytes 90-179/*", responseStatus: 308},
				{byteRange: "bytes 180-269/*", responseStatus: http.StatusServiceUnavailable},
				{byteRange: "bytes 180-269/*", responseStatus: 308},
				{byteRange: "bytes 270-299/300", responseStatus: 200},
			},
			wantProgress: []int64{90, 180, 270, 300},
		},
		{
			name:      "small",
			data:      strings.Repeat("a", 20),
			chunkSize: 10,
			events: []event{
				{byteRange: "bytes 0-9/*", responseStatus: http.StatusServiceUnavailable},
				{byteRange: "bytes 0-9/*", responseStatus: 308},
				{byteRange: "bytes 10-19/*", responseStatus: http.StatusServiceUnavailable},
				{byteRange: "bytes 10-19/*", responseStatus: 308},
				// 0 byte final request demands a byte range with leading asterix.
				{byteRange: "bytes */20", responseStatus: http.StatusServiceUnavailable},
				{byteRange: "bytes */20", responseStatus: 200},
			},
			wantProgress: []int64{10, 20},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			media := strings.NewReader(tc.data)

			tr := &interruptibleTransport{
				buf:    make([]byte, 0, len(tc.data)),
				events: tc.events,
				bodies: bodyTracker{},
			}

			pr := progressRecorder{}
			rx := &ResumableUpload{
				Client:    &http.Client{Transport: tr},
				Media:     NewMediaBuffer(media, tc.chunkSize),
				MediaType: "text/plain",
				Callback:  pr.ProgressUpdate,
			}

			oldBackoff := backoff
			backoff = func() Backoff { return new(NoPauseBackoff) }
			defer func() { backoff = oldBackoff }()

			res, err := rx.Upload(context.Background())
			if err == nil {
				res.Body.Close()
			}
			if err != nil || res == nil || res.StatusCode != http.StatusOK {
				if res == nil {
					t.Fatalf("Upload not successful, res=nil: %v", err)
				} else {
					t.Fatalf("Upload not successful, statusCode=%v, err=%v", res.StatusCode, err)
				}
			}
			if !reflect.DeepEqual(tr.buf, []byte(tc.data)) {
				t.Fatalf("transferred contents:\ngot %s\nwant %s", tr.buf, tc.data)
			}

			if !reflect.DeepEqual(pr.updates, tc.wantProgress) {
				t.Fatalf("progress updates: got %v, want %v", pr.updates, tc.wantProgress)
			}

			if len(tr.events) > 0 {
				t.Fatalf("did not observe all expected events.  leftover events: %v", tr.events)
			}
			if len(tr.bodies) > 0 {
				t.Errorf("unclosed request bodies: %v", tr.bodies)
			}
		})
	}
}

func TestCancelUploadFast(t *testing.T) {
	const (
		chunkSize = 90
		mediaSize = 300
	)
	media := strings.NewReader(strings.Repeat("a", mediaSize))

	tr := &interruptibleTransport{
		buf: make([]byte, 0, mediaSize),
	}

	pr := progressRecorder{}
	rx := &ResumableUpload{
		Client:    &http.Client{Transport: tr},
		Media:     NewMediaBuffer(media, chunkSize),
		MediaType: "text/plain",
		Callback:  pr.ProgressUpdate,
	}

	oldBackoff := backoff
	backoff = func() Backoff { return new(NoPauseBackoff) }
	defer func() { backoff = oldBackoff }()

	ctx, cancelFunc := context.WithCancel(context.Background())
	cancelFunc() // stop the upload that hasn't started yet
	res, err := rx.Upload(ctx)
	if err != context.Canceled {
		t.Fatalf("Upload err: got: %v; want: context cancelled", err)
	}
	if res != nil {
		t.Fatalf("Upload result: got: %v; want: nil", res)
	}
	if pr.updates != nil {
		t.Errorf("progress updates: got %v; want: nil", pr.updates)
	}
}

func TestCancelUploadBasic(t *testing.T) {
	const (
		chunkSize = 90
		mediaSize = 300
	)
	media := strings.NewReader(strings.Repeat("a", mediaSize))

	tr := &interruptibleTransport{
		buf: make([]byte, 0, mediaSize),
		events: []event{
			{byteRange: "bytes 0-89/*", responseStatus: http.StatusServiceUnavailable},
			{byteRange: "bytes 0-89/*", responseStatus: 308},
			{byteRange: "bytes 90-179/*", responseStatus: 308},
			{byteRange: "bytes 180-269/*", responseStatus: 308}, // Upload should be cancelled before this event.
		},
		bodies: bodyTracker{},
	}

	ctx, cancelFunc := context.WithCancel(context.Background())
	numUpdates := 0

	pr := progressRecorder{f: func() {
		numUpdates++
		if numUpdates >= 2 {
			cancelFunc()
		}
	}}

	rx := &ResumableUpload{
		Client:    &http.Client{Transport: tr},
		Media:     NewMediaBuffer(media, chunkSize),
		MediaType: "text/plain",
		Callback:  pr.ProgressUpdate,
	}

	oldBackoff := backoff
	backoff = func() Backoff { return new(PauseOneSecond) }
	defer func() { backoff = oldBackoff }()

	res, err := rx.Upload(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Upload err: got: %v; want: context cancelled", err)
	}
	if res != nil {
		t.Fatalf("Upload result: got: %v; want: nil", res)
	}
	if got, want := tr.buf, []byte(strings.Repeat("a", chunkSize*2)); !reflect.DeepEqual(got, want) {
		t.Fatalf("transferred contents:\ngot %s\nwant %s", got, want)
	}
	if got, want := pr.updates, []int64{chunkSize, chunkSize * 2}; !reflect.DeepEqual(got, want) {
		t.Fatalf("progress updates: got %v; want: %v", got, want)
	}
	if len(tr.bodies) > 0 {
		t.Errorf("unclosed request bodies: %v", tr.bodies)
	}
}

func TestRetry_EachChunkHasItsOwnRetryDeadline(t *testing.T) {
	const (
		chunkSize = 90
		mediaSize = 300
	)
	media := strings.NewReader(strings.Repeat("a", mediaSize))

	// This transport returns multiple errors on both the first chunk and third
	// chunk of the upload. If the timeout were not reset between chunks, the
	// errors on the third chunk would not retry and cause a failure.
	tr := &interruptibleTransport{
		buf: make([]byte, 0, mediaSize),
		events: []event{
			{byteRange: "bytes 0-89/*", responseStatus: http.StatusServiceUnavailable},
			// cum: 1s sleep
			{byteRange: "bytes 0-89/*", responseStatus: http.StatusServiceUnavailable},
			// cum: 2s sleep
			{byteRange: "bytes 0-89/*", responseStatus: http.StatusServiceUnavailable},
			// cum: 3s sleep
			{byteRange: "bytes 0-89/*", responseStatus: http.StatusServiceUnavailable},
			// cum: 4s sleep
			{byteRange: "bytes 0-89/*", responseStatus: 308},
			// cum: 1s sleep <-- resets because it's a new chunk
			{byteRange: "bytes 90-179/*", responseStatus: 308},
			// cum: 1s sleep <-- resets because it's a new chunk
			{byteRange: "bytes 180-269/*", responseStatus: http.StatusServiceUnavailable},
			// cum: 1s sleep on later chunk
			{byteRange: "bytes 180-269/*", responseStatus: http.StatusServiceUnavailable},
			// cum: 2s sleep on later chunk
			{byteRange: "bytes 180-269/*", responseStatus: 308},
			// cum: 3s sleep <-- resets because it's a new chunk
			{byteRange: "bytes 270-299/300", responseStatus: 200},
		},
		bodies: bodyTracker{},
	}

	rx := &ResumableUpload{
		Client:             &http.Client{Transport: tr},
		Media:              NewMediaBuffer(media, chunkSize),
		MediaType:          "text/plain",
		Callback:           func(int64) {},
		ChunkRetryDeadline: 5 * time.Second,
	}

	oldBackoff := backoff
	backoff = func() Backoff { return new(PauseOneSecond) }
	defer func() { backoff = oldBackoff }()

	resCode := make(chan int, 1)
	go func() {
		resp, err := rx.Upload(context.Background())
		if err != nil {
			t.Error(err)
			return
		}
		resCode <- resp.StatusCode
	}()

	select {
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for Upload to complete")
	case got := <-resCode:
		if want := http.StatusOK; got != want {
			t.Fatalf("want %d, got %d", want, got)
		}
	}
}

// slowMediaReader wraps an io.Reader, introducing a delay on each Read call.
type slowMediaReader struct {
	r     io.Reader
	delay time.Duration
}

func (s *slowMediaReader) Read(p []byte) (n int, err error) {
	time.Sleep(s.delay)
	return s.r.Read(p)
}

func TestChunkTransferTimeout(t *testing.T) {
	const (
		data = "some media data" // length is 15
	)
	tests := []struct {
		name                 string
		mediaReadDelay       time.Duration
		chunkTransferTimeout time.Duration
		events               []event
		shouldFail           bool
		wantError            error
	}{
		{
			name:                 "media-read-delay-chunk-upload-succeeds",
			mediaReadDelay:       120 * time.Millisecond,
			chunkTransferTimeout: 30 * time.Millisecond,
			events: []event{
				// When media size is a multiple of chunk size, a non-final
				// chunk is sent, followed by a final, zero-byte chunk.
				{byteRange: "bytes 0-14/*", responseStatus: 308},
				{byteRange: "bytes */15", responseStatus: http.StatusOK},
			},
			shouldFail: false,
			wantError:  nil,
		},
		{
			name:                 "network-delay-chunk-upload-fails",
			mediaReadDelay:       0,
			chunkTransferTimeout: 30 * time.Millisecond,
			events: []event{
				// The first attempt will be a non-final chunk. It should be answered
				// with a 308 to keep the upload retry process going, which allows the ChunkRetryDeadline timeout to fire.
				{byteRange: "bytes 0-14/*", responseStatus: 308, delay: 50 * time.Millisecond},
				{byteRange: "bytes 0-14/*", responseStatus: 308, delay: 50 * time.Millisecond},
				{byteRange: "bytes 0-14/*", responseStatus: 308, delay: 50 * time.Millisecond},
				{byteRange: "bytes 0-14/*", responseStatus: 308, delay: 50 * time.Millisecond},
			},
			shouldFail: true,
			wantError:  context.DeadlineExceeded,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// A media source that is slow to provide its data.
			media := &slowMediaReader{
				r:     strings.NewReader(data),
				delay: tc.mediaReadDelay,
			}

			// A transport that is slow to respond.
			transport := &interruptibleTransport{
				events: tc.events,
				bodies: bodyTracker{},
			}

			rx := &ResumableUpload{
				Client:               &http.Client{Transport: transport},
				Media:                NewMediaBuffer(media, len(data)), // Chunk size is the whole payload.
				MediaType:            "text/plain",
				ChunkTransferTimeout: tc.chunkTransferTimeout,
				ChunkRetryDeadline:   100 * time.Millisecond,
			}

			// Use a backoff with no pause to speed up retries.
			oldBackoff := backoff
			backoff = func() Backoff { return new(NoPauseBackoff) }
			defer func() { backoff = oldBackoff }()

			res, err := rx.Upload(context.Background())
			if res != nil {
				defer res.Body.Close()
			}

			if tc.shouldFail {
				if err == nil {
					t.Fatalf("expected upload to fail, but it succeeded")
				}
				if !errors.Is(err, tc.wantError) {
					t.Fatalf("got error: %v, want error of type: %v", err, tc.wantError)
				}
			} else {
				if err != nil {
					t.Fatalf("expected upload to succeed, but it failed with: %v", err)
				}
				if res.StatusCode != http.StatusOK {
					t.Fatalf("got status code: %d, want: %d", res.StatusCode, http.StatusOK)
				}
				if _, err := io.ReadAll(res.Body); err != nil {
					t.Fatalf("reading response body: %v", err)
				}
			}
		})
	}
}

// failingReader returns an I/O error after a configurable number of bytes.
type failingReader struct {
	r         io.Reader
	failAfter int64
	read      int64
	err       error
}

func (r *failingReader) Read(p []byte) (n int, err error) {
	if r.read >= r.failAfter {
		return 0, r.err
	}
	n, err = r.r.Read(p)
	r.read += int64(n)
	if err != nil {
		return n, err
	}
	return n, nil
}

// TestMediaError verifies that an I/O error from the media source during an
// upload correctly terminates the process and propagates the error.
func TestMediaError(t *testing.T) {
	const (
		chunkSize = 100
		mediaSize = 300
		failAfter = int64(100)
	)
	baseReader := strings.NewReader(strings.Repeat("b", mediaSize))
	failErr := errors.New("simulated media I/O error")
	media := &failingReader{
		r:         baseReader,
		failAfter: failAfter,
		err:       failErr,
	}

	tr := &interruptibleTransport{
		events: []event{
			{byteRange: "bytes 0-99/*", responseStatus: 308},
		},
		bodies: bodyTracker{},
	}

	rx := &ResumableUpload{
		Client:    &http.Client{Transport: tr},
		Media:     NewMediaBuffer(media, chunkSize),
		MediaType: "text/plain",
	}

	// Use a backoff with no pause to speed up retries.
	oldBackoff := backoff
	backoff = func() Backoff { return new(NoPauseBackoff) }
	defer func() { backoff = oldBackoff }()

	_, err := rx.Upload(context.Background())
	if !errors.Is(err, failErr) {
		t.Fatalf("Upload err: got %v; want %v", err, failErr)
	}

	// Verify that only the first chunk was transferred.
	if got, want := len(tr.buf), 100; got != want {
		t.Errorf("transferred bytes: got %d, want %d", got, want)
	}
}

// TestNonRetryableError verifies that the upload fails immediately without
// retrying when a non-retryable HTTP status code is received.
func TestNonRetryableError(t *testing.T) {
	const (
		chunkSize = 100
		mediaSize = 300
	)
	media := strings.NewReader(strings.Repeat("c", mediaSize))

	tr := &interruptibleTransport{
		events: []event{
			// The first request receives a 404, which is not retryable.
			{byteRange: "bytes 0-99/*", responseStatus: http.StatusNotFound},
		},
		bodies: bodyTracker{},
	}

	rx := &ResumableUpload{
		Client:    &http.Client{Transport: tr},
		Media:     NewMediaBuffer(media, chunkSize),
		MediaType: "text/plain",
	}

	// Use a backoff with no pause to speed up retries.
	oldBackoff := backoff
	backoff = func() Backoff { return new(NoPauseBackoff) }
	defer func() { backoff = oldBackoff }()

	res, err := rx.Upload(context.Background())
	if res != nil {
		res.Body.Close()
	}

	if err == nil && res.StatusCode == http.StatusOK {
		t.Fatalf("expected upload to fail, but it succeeded")
	}
	// Check that no retries were attempted.
	if rx.attempts > 1 {
		t.Errorf("expected 1 attempt, but got %d", rx.attempts)
	}
	// Check that the transport has no leftover events, proving we stopped immediately.
	if len(tr.events) > 0 {
		t.Errorf("did not expect leftover events, but found %d", len(tr.events))
	}
	if len(tr.bodies) > 0 {
		t.Errorf("unclosed request bodies: %v", tr.bodies)
	}
}

func TestOverallUploadTimeout(t *testing.T) {
	const (
		chunkSize = 90
		mediaSize = 300
	)
	media := strings.NewReader(strings.Repeat("a", mediaSize))

	tr := &interruptibleTransport{
		buf: make([]byte, 0, mediaSize),
		events: []event{
			{byteRange: "bytes 0-89/*", responseStatus: 308},
			{byteRange: "bytes 90-179/*", responseStatus: 308, delay: 100 * time.Millisecond}, // This will cause a timeout
		},
		bodies: bodyTracker{},
	}

	rx := &ResumableUpload{
		Client:    &http.Client{Transport: tr},
		Media:     NewMediaBuffer(media, chunkSize),
		MediaType: "text/plain",
	}

	oldBackoff := backoff
	backoff = func() Backoff { return new(NoPauseBackoff) }
	defer func() { backoff = oldBackoff }()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	// The second event has a 100ms delay, so the upload is guaranteed to be
	// timed out by before it completes.
	_, err := rx.Upload(ctx)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Upload err: got: %v; want: context.DeadlineExceeded", err)
	}
}

func TestUploadChecksum(t *testing.T) {
	data := string(bytes.Repeat([]byte("a"), 300))
	chunkSize := 90
	checksum := crc32.Checksum([]byte(data), crc32cTable)
	tests := []struct {
		name               string
		chunkSize          int
		sendChecksum       bool
		wantChecksumHeader string
	}{
		{
			name:         "checksum disabled",
			sendChecksum: false,
		},
		{
			name:               "checksum enabled",
			sendChecksum:       true,
			wantChecksumHeader: fmt.Sprintf("%v=%v", crc32cPrefix, encodeUint32(checksum)),
		},
	}
	for _, tc := range tests {
		media := strings.NewReader(data)

		// Simulate multi-chunk resumable requests.
		tr := &interruptibleTransport{
			events: []event{
				{byteRange: "bytes 0-89/*", responseStatus: 308},
				{byteRange: "bytes 90-179/*", responseStatus: 308},
				{byteRange: "bytes 180-269/*", responseStatus: 308},
				{byteRange: "bytes 270-299/300", responseStatus: 200},
			},
			bodies: bodyTracker{},
		}
		rx := &ResumableUpload{
			Client:    &http.Client{Transport: tr},
			Media:     NewMediaBuffer(media, chunkSize),
			MediaType: "text/plain",
		}
		rx.Media.enableAutoChecksum = tc.sendChecksum
		res, err := rx.Upload(context.Background())
		if err != nil {
			t.Fatalf("Upload failed: %v", err)
		}
		res.Body.Close()
		if gotChecksumHeader := tr.finalHeader.Get(hashHeaderKey); gotChecksumHeader != tc.wantChecksumHeader {
			t.Errorf("Hash header: got %q, want %q", gotChecksumHeader, tc.wantChecksumHeader)
		}
	}
}

func TestResumableUpload_FinalResponseBodyReset_TCP(t *testing.T) {
	withBackoff(t, func() Backoff { return new(NoPauseBackoff) })

	const (
		chunkSize = 10
		data      = "0123456789abcde" // 15 bytes (non-multiple of chunkSize so chunk 2 finalizes)
	)
	url, client, getReqs := newResetServer(t, 2)

	pr := progressRecorder{}
	rx := &ResumableUpload{
		Client:    client,
		URI:       url,
		Media:     NewMediaBuffer(strings.NewReader(data), chunkSize),
		MediaType: "application/octet-stream",
		Callback:  pr.ProgressUpdate,
	}
	rx.Media.enableAutoChecksum = true

	res, err := rx.Upload(t.Context())
	if err != nil {
		t.Fatalf("Upload() error = %v, want nil", err)
	}
	defer res.Body.Close()
	assertDecodedName(t, res, "obj")

	if want := []int64{10, 15}; !reflect.DeepEqual(pr.updates, want) {
		t.Errorf("progress updates = %v, want %v", pr.updates, want)
	}
	reqs := getReqs()
	if len(reqs) != 3 {
		t.Fatalf("request count = %d, want 3", len(reqs))
	}
	if got := reqs[0].body + reqs[1].body + reqs[2].body; got != data || reqs[2].body != "" {
		t.Errorf("uploaded bodies = %q + %q + %q, want %q and empty query", reqs[0].body, reqs[1].body, reqs[2].body, data)
	}
	gotRanges := []string{reqs[0].header.Get("Content-Range"), reqs[1].header.Get("Content-Range"), reqs[2].header.Get("Content-Range")}
	if want := []string{"bytes 0-9/*", "bytes 10-14/15", "bytes */*"}; !reflect.DeepEqual(gotRanges, want) {
		t.Errorf("content ranges = %v, want %v", gotRanges, want)
	}
	if reqs[1].header.Get(hashHeaderKey) == "" || reqs[2].header.Get(hashHeaderKey) != "" {
		t.Errorf("hashes = %q / %q, want non-empty then empty", reqs[1].header.Get(hashHeaderKey), reqs[2].header.Get(hashHeaderKey))
	}
	assertRetryHeaders(t, reqs[1].header, reqs[2].header)
}

func TestResumableUpload_FinalBodyReadRetries(t *testing.T) {
	errPermanent := errors.New("permanent body read error")
	errParentCause := errors.New("parent cancel cause")
	const payload = "0123456789"

	tests := []struct {
		name                                               string
		transferTimeout, deadline, ctxTimeout, cancelAfter time.Duration
		cancelCause                                        error
		backoffFn                                          func() Backoff
		retryCfg                                           *RetryConfig
		resps                                              []mockResp
		wantRanges                                         []string
		wantCauses                                         []error
		wantUploaded, wantAttempts                         int
		wantErr                                            error
		wantBody                                           string
	}{
		{
			name: "query_recovers_after_body_reset_and_503",
			resps: []mockResp{
				{bodyErr: io.ErrUnexpectedEOF},
				{status: http.StatusServiceUnavailable},
				{body: `{"name":"recovered"}`},
			},
			wantRanges:   []string{"bytes 0-9/10", "bytes */*", "bytes */*"},
			wantUploaded: len(payload), wantAttempts: 3, wantBody: `{"name":"recovered"}`,
		},
		{
			name:         "non_retryable_body_error_no_retry",
			resps:        []mockResp{{bodyErr: errPermanent}},
			wantRanges:   []string{"bytes 0-9/10"},
			wantUploaded: len(payload), wantAttempts: 1, wantErr: errPermanent,
		},
		{
			name:         "retry_never_no_retry",
			retryCfg:     &RetryConfig{ShouldRetry: func(error) bool { return false }},
			resps:        []mockResp{{bodyErr: io.ErrUnexpectedEOF}},
			wantRanges:   []string{"bytes 0-9/10"},
			wantUploaded: len(payload), wantAttempts: 1, wantErr: io.ErrUnexpectedEOF,
		},
		{
			name:      "deadline_exhausted_on_body_resets",
			deadline:  2500 * time.Millisecond,
			backoffFn: func() Backoff { return new(PauseOneSecond) },
			resps: []mockResp{
				{bodyErr: io.ErrUnexpectedEOF},
				{bodyErr: io.ErrUnexpectedEOF},
				{bodyErr: io.ErrUnexpectedEOF},
			},
			wantRanges:   []string{"bytes 0-9/10", "bytes */*", "bytes */*"},
			wantUploaded: len(payload), wantAttempts: 4, wantErr: io.ErrUnexpectedEOF,
		},
		{
			name:            "chunk_transfer_timeout_during_final_body_queries_status",
			transferTimeout: time.Second, deadline: 10 * time.Second,
			resps: []mockResp{
				{blockBody: true},
				{body: `{"name":"after-timeout"}`},
			},
			wantRanges:   []string{"bytes 0-9/10", "bytes */*"},
			wantCauses:   []error{context.DeadlineExceeded},
			wantUploaded: len(payload), wantAttempts: 2, wantBody: `{"name":"after-timeout"}`,
		},
		{
			name:            "chunk_transfer_timeout_preserves_buffered_final_2xx",
			transferTimeout: time.Second, deadline: 10 * time.Second,
			resps: []mockResp{
				{blockHeader: true, body: `{"name":"completed-at-timeout"}`},
			},
			wantRanges:   []string{"bytes 0-9/10"},
			wantCauses:   []error{context.DeadlineExceeded},
			wantUploaded: len(payload), wantAttempts: 1, wantBody: `{"name":"completed-at-timeout"}`,
		},
		{
			name:            "chunk_transfer_timeout_pre_header_then_mid_body_error",
			transferTimeout: time.Second, deadline: 10 * time.Second,
			resps: []mockResp{
				{blockHeader: true},
				{bodyErr: io.ErrUnexpectedEOF},
				{body: `{"name":"recovered-both"}`},
			},
			wantRanges:   []string{"bytes 0-9/10", "bytes 0-9/10", "bytes */*"},
			wantCauses:   []error{context.DeadlineExceeded},
			wantUploaded: 2 * len(payload), wantAttempts: 3, wantBody: `{"name":"recovered-both"}`,
		},
		{
			name:         "context_canceled_during_final_body_read",
			resps:        []mockResp{{cancelOnRead: true}},
			wantRanges:   []string{"bytes 0-9/10"},
			wantUploaded: len(payload), wantAttempts: 1, wantErr: context.Canceled,
		},
		{
			name:            "context_canceled_pre_header_with_chunk_transfer_timeout",
			transferTimeout: 5 * time.Second, cancelAfter: time.Second,
			resps:        []mockResp{{blockHeader: true}},
			wantRanges:   []string{"bytes 0-9/10"},
			wantCauses:   []error{context.Canceled},
			wantUploaded: len(payload), wantAttempts: 1, wantErr: context.Canceled,
		},
		{
			name:            "context_canceled_with_custom_cause_pre_header",
			transferTimeout: 5 * time.Second, cancelAfter: time.Second,
			cancelCause:  errParentCause,
			resps:        []mockResp{{blockHeader: true}},
			wantRanges:   []string{"bytes 0-9/10"},
			wantCauses:   []error{errParentCause},
			wantUploaded: len(payload), wantAttempts: 1, wantErr: context.Canceled,
		},
		{
			name:            "context_deadline_exceeded_during_final_body_read",
			transferTimeout: 5 * time.Second, ctxTimeout: time.Second,
			resps:        []mockResp{{blockBody: true}},
			wantRanges:   []string{"bytes 0-9/10"},
			wantCauses:   []error{context.DeadlineExceeded},
			wantUploaded: len(payload), wantAttempts: 1, wantErr: context.DeadlineExceeded,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			bo := tc.backoffFn
			if bo == nil {
				bo = func() Backoff { return new(NoPauseBackoff) }
			}
			withBackoff(t, bo)

			synctest.Test(t, func(t *testing.T) {
				var (
					ctx    context.Context
					cancel context.CancelFunc
				)
				if tc.cancelCause != nil {
					var cancelCause context.CancelCauseFunc
					ctx, cancelCause = context.WithCancelCause(t.Context())
					defer cancelCause(nil)
					cancel = func() { cancelCause(tc.cancelCause) }
				} else {
					ctx, cancel = testContext(t, tc.ctxTimeout)
				}
				if tc.cancelAfter > 0 {
					timer := time.AfterFunc(tc.cancelAfter, cancel)
					defer timer.Stop()
				}
				st := &scriptedTransport{resps: tc.resps, cancel: cancel}
				rx := &ResumableUpload{
					Client:               &http.Client{Transport: st},
					URI:                  "http://example.test/upload?upload_id=1",
					Media:                NewMediaBuffer(strings.NewReader(payload), len(payload)+1),
					MediaType:            "text/plain",
					Retry:                tc.retryCfg,
					ChunkTransferTimeout: tc.transferTimeout,
					ChunkRetryDeadline:   tc.deadline,
				}

				res, err := rx.Upload(ctx)

				for i, closed := range st.closedStates() {
					if !closed {
						t.Errorf("transport body %d was not closed by Upload()", i)
					}
				}
				if !reflect.DeepEqual(st.ranges, tc.wantRanges) {
					t.Errorf("Content-Range sequence = %v, want %v", st.ranges, tc.wantRanges)
				}
				if !reflect.DeepEqual(st.causes, tc.wantCauses) {
					t.Errorf("context causes = %v, want %v", st.causes, tc.wantCauses)
				}
				if st.uploadedBytes != tc.wantUploaded {
					t.Errorf("uploaded bytes = %d, want %d", st.uploadedBytes, tc.wantUploaded)
				}
				if rx.attempts != tc.wantAttempts {
					t.Errorf("rx.attempts = %d, want %d", rx.attempts, tc.wantAttempts)
				}
				assertBodyResult(t, res, err, tc.wantErr, nil, tc.wantBody)
			})
		})
	}
}

func TestResumableUpload_ContextCloserLifetime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var reqCtx context.Context
		tr := funcRoundTripper(func(r *http.Request) (*http.Response, error) {
			reqCtx = r.Context()
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Header:     http.Header{},
				Body:       io.NopCloser(&contextBoundReader{ctx: reqCtx, r: strings.NewReader("not found")}),
			}, nil
		})
		rx := &ResumableUpload{
			Client:               &http.Client{Transport: tr},
			URI:                  "http://example.test/upload?upload_id=1",
			Media:                NewMediaBuffer(strings.NewReader("payload"), 16),
			MediaType:            "text/plain",
			ChunkTransferTimeout: time.Second,
		}
		res, err := rx.Upload(t.Context())
		if err != nil {
			t.Fatalf("Upload() error = %v, want nil", err)
		}
		// Advance past ChunkTransferTimeout before reading; non-buffered body stays alive until Close.
		time.Sleep(2 * time.Second)
		if reqCtx.Err() != nil {
			t.Fatalf("reqCtx.Err() before Close = %v, want nil", reqCtx.Err())
		}
		got, err := io.ReadAll(res.Body)
		if err != nil || string(got) != "not found" {
			t.Fatalf("ReadAll() = (%q, %v), want (%q, nil)", got, err, "not found")
		}
		res.Body.Close()
		if gotCause := context.Cause(reqCtx); !errors.Is(gotCause, context.Canceled) {
			t.Errorf("context.Cause(reqCtx) after Close = %v, want context.Canceled", gotCause)
		}
	})
}
