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
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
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
	oldBackoff := backoff
	backoff = func() Backoff { return new(NoPauseBackoff) }
	defer func() { backoff = oldBackoff }()

	const (
		data      = "0123456789abcde" // 15 bytes (non-multiple of chunkSize so chunk 2 finalizes)
		chunkSize = 10
		wantResp  = `{"name":"obj"}`
	)

	type recordedReq struct {
		contentRange string
		bodyLen      int
		hashHeader   string
		token        string
		apiClient    string
	}
	headersReceived := make(chan struct{})
	var (
		mu       sync.Mutex
		reqs     []recordedReq
		uploaded bytes.Buffer
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("reading request body: %v", err)
			return
		}
		mu.Lock()
		reqs = append(reqs, recordedReq{
			contentRange: r.Header.Get("Content-Range"),
			bodyLen:      len(body),
			hashHeader:   r.Header.Get(hashHeaderKey),
			token:        r.Header.Get("X-Goog-Gcs-Idempotency-Token"),
			apiClient:    r.Header.Get("X-Goog-Api-Client"),
		})
		reqNum := len(reqs)
		uploaded.Write(body)
		mu.Unlock()

		switch reqNum {
		case 1:
			w.Header().Set("X-Http-Status-Code-Override", "308")
			w.WriteHeader(http.StatusOK)
		case 2:
			hijackReset200(t, t.Context(), w, headersReceived)
		default:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, wantResp)
		}
	}))
	defer srv.Close()

	client := &http.Client{
		Transport: &headerSignalTransport{
			base:            srv.Client().Transport,
			headersReceived: headersReceived,
		},
	}

	pr := progressRecorder{}
	rx := &ResumableUpload{
		Client:    client,
		URI:       srv.URL,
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

	var decoded struct {
		Name string `json:"name"`
	}
	if _, err := DecodeResponseBytes(&decoded, res); err != nil {
		t.Fatalf("DecodeResponseBytes() error = %v, want nil", err)
	}
	if decoded.Name != "obj" {
		t.Errorf("decoded name = %q, want %q", decoded.Name, "obj")
	}
	if wantProgress := []int64{10, 15}; !reflect.DeepEqual(pr.updates, wantProgress) {
		t.Errorf("progress updates = %v, want %v", pr.updates, wantProgress)
	}

	mu.Lock()
	defer mu.Unlock()
	if uploaded.String() != data {
		t.Errorf("uploaded data = %q, want %q", uploaded.String(), data)
	}
	if len(reqs) != 3 {
		t.Fatalf("request count = %d, want 3; reqs=%+v", len(reqs), reqs)
	}
	if reqs[0].contentRange != "bytes 0-9/*" || reqs[1].contentRange != "bytes 10-14/15" || reqs[2].contentRange != "bytes */*" {
		t.Errorf("content ranges = [%q %q %q], want [bytes 0-9/* bytes 10-14/15 bytes */*]",
			reqs[0].contentRange, reqs[1].contentRange, reqs[2].contentRange)
	}
	if reqs[2].bodyLen != 0 {
		t.Errorf("query body length = %d, want 0", reqs[2].bodyLen)
	}
	if reqs[1].hashHeader == "" {
		t.Errorf("final chunk missing %s header", hashHeaderKey)
	}
	if reqs[2].hashHeader != "" {
		t.Errorf("status query %s header = %q, want empty", hashHeaderKey, reqs[2].hashHeader)
	}
	if reqs[1].token == "" || reqs[1].token != reqs[2].token {
		t.Errorf("final chunk / query idempotency tokens = %q / %q, want identical non-empty", reqs[1].token, reqs[2].token)
	}
	if !strings.Contains(reqs[1].apiClient, "gccl-attempt-count/1") || !strings.Contains(reqs[2].apiClient, "gccl-attempt-count/2") {
		t.Errorf("X-Goog-Api-Client = %q / %q, want attempt counts 1 and 2", reqs[1].apiClient, reqs[2].apiClient)
	}
}

func TestResumableUpload_FinalBodyReadRetries(t *testing.T) {
	errPermanent := errors.New("permanent body read error")
	const payload = "0123456789"

	tests := []struct {
		name                 string
		chunkTransferTimeout time.Duration
		chunkRetryDeadline   time.Duration
		ctxTimeout           time.Duration
		backoffFn            func() Backoff
		retryCfg             *RetryConfig
		handler              func(attempt int, r *http.Request, cancel context.CancelFunc) (int, io.Reader, error)
		wantRanges           []string
		wantUploadedBytes    int
		wantAttempts         int
		wantErr              error
		wantBody             string
	}{
		{
			name: "query_recovers_after_body_reset_and_503",
			handler: func(attempt int, _ *http.Request, _ context.CancelFunc) (int, io.Reader, error) {
				switch attempt {
				case 1:
					return http.StatusOK, iotest.ErrReader(io.ErrUnexpectedEOF), nil
				case 2:
					return http.StatusServiceUnavailable, unexpectedReader{}, nil
				default:
					return http.StatusOK, strings.NewReader(`{"name":"recovered"}`), nil
				}
			},
			wantRanges:        []string{"bytes 0-9/10", "bytes */*", "bytes */*"},
			wantUploadedBytes: len(payload),
			wantAttempts:      3,
			wantBody:          `{"name":"recovered"}`,
		},
		{
			name: "non_retryable_body_error_no_retry",
			handler: func(_ int, _ *http.Request, _ context.CancelFunc) (int, io.Reader, error) {
				return http.StatusOK, iotest.ErrReader(errPermanent), nil
			},
			wantRanges:        []string{"bytes 0-9/10"},
			wantUploadedBytes: len(payload),
			wantAttempts:      1,
			wantErr:           errPermanent,
		},
		{
			name:     "retry_never_no_retry",
			retryCfg: &RetryConfig{ShouldRetry: func(error) bool { return false }},
			handler: func(_ int, _ *http.Request, _ context.CancelFunc) (int, io.Reader, error) {
				return http.StatusOK, iotest.ErrReader(io.ErrUnexpectedEOF), nil
			},
			wantRanges:        []string{"bytes 0-9/10"},
			wantUploadedBytes: len(payload),
			wantAttempts:      1,
			wantErr:           io.ErrUnexpectedEOF,
		},
		{
			name:               "deadline_exhausted_on_body_resets",
			chunkRetryDeadline: 2500 * time.Millisecond,
			backoffFn:          func() Backoff { return new(PauseOneSecond) },
			handler: func(_ int, _ *http.Request, _ context.CancelFunc) (int, io.Reader, error) {
				return http.StatusOK, iotest.ErrReader(io.ErrUnexpectedEOF), nil
			},
			wantRanges:        []string{"bytes 0-9/10", "bytes */*", "bytes */*"},
			wantUploadedBytes: len(payload),
			wantAttempts:      4,
			wantErr:           io.ErrUnexpectedEOF,
		},
		{
			name:                 "chunk_transfer_timeout_during_final_body_queries_status",
			chunkTransferTimeout: time.Second,
			chunkRetryDeadline:   10 * time.Second,
			handler: func(attempt int, r *http.Request, _ context.CancelFunc) (int, io.Reader, error) {
				if attempt == 1 {
					return http.StatusOK, blockingBodyReader{ctx: r.Context()}, nil
				}
				return http.StatusOK, strings.NewReader(`{"name":"after-timeout"}`), nil
			},
			wantRanges:        []string{"bytes 0-9/10", "bytes */*"},
			wantUploadedBytes: len(payload),
			wantAttempts:      2,
			wantBody:          `{"name":"after-timeout"}`,
		},
		{
			name:                 "chunk_transfer_timeout_pre_header_then_mid_body_error",
			chunkTransferTimeout: time.Second,
			chunkRetryDeadline:   10 * time.Second,
			handler: func(attempt int, r *http.Request, _ context.CancelFunc) (int, io.Reader, error) {
				switch attempt {
				case 1:
					<-r.Context().Done()
					return 0, nil, r.Context().Err()
				case 2:
					return http.StatusOK, iotest.ErrReader(io.ErrUnexpectedEOF), nil
				default:
					return http.StatusOK, strings.NewReader(`{"name":"recovered-both"}`), nil
				}
			},
			wantRanges:        []string{"bytes 0-9/10", "bytes 0-9/10", "bytes */*"},
			wantUploadedBytes: 2 * len(payload),
			wantAttempts:      3,
			wantBody:          `{"name":"recovered-both"}`,
		},
		{
			name: "context_canceled_during_final_body_read",
			handler: func(_ int, _ *http.Request, cancel context.CancelFunc) (int, io.Reader, error) {
				return http.StatusOK, cancelOnRead{cancel: cancel, err: io.ErrUnexpectedEOF}, nil
			},
			wantRanges:        []string{"bytes 0-9/10"},
			wantUploadedBytes: len(payload),
			wantAttempts:      1,
			wantErr:           context.Canceled,
		},
		{
			name:                 "context_deadline_exceeded_during_final_body_read",
			chunkTransferTimeout: 5 * time.Second,
			ctxTimeout:           time.Second,
			handler: func(_ int, r *http.Request, _ context.CancelFunc) (int, io.Reader, error) {
				return http.StatusOK, blockingBodyReader{ctx: r.Context()}, nil
			},
			wantRanges:        []string{"bytes 0-9/10"},
			wantUploadedBytes: len(payload),
			wantAttempts:      1,
			wantErr:           context.DeadlineExceeded,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			oldBackoff := backoff
			if tc.backoffFn != nil {
				backoff = tc.backoffFn
			} else {
				backoff = func() Backoff { return new(NoPauseBackoff) }
			}
			defer func() { backoff = oldBackoff }()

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
					mu            sync.Mutex
					attempts      int
					gotRanges     []string
					uploadedBytes int
					bodies        = bodyTracker{}
				)
				client := &http.Client{
					Transport: funcRoundTripper(func(r *http.Request) (*http.Response, error) {
						b, err := io.ReadAll(r.Body)
						if err != nil {
							return nil, err
						}
						mu.Lock()
						attempts++
						attempt := attempts
						gotRanges = append(gotRanges, r.Header.Get("Content-Range"))
						uploadedBytes += len(b)
						mu.Unlock()

						status, reader, rtErr := tc.handler(attempt, r, cancel)
						if rtErr != nil {
							return nil, rtErr
						}
						mu.Lock()
						tracker := &trackingCloser{Reader: reader, tracker: bodies}
						tracker.Open()
						mu.Unlock()
						return &http.Response{
							StatusCode: status,
							Header:     http.Header{},
							Body:       &lockedCloser{mu: &mu, ReadCloser: tracker},
						}, nil
					}),
				}

				rx := &ResumableUpload{
					Client:               client,
					URI:                  "http://example.test/upload?upload_id=1",
					Media:                NewMediaBuffer(strings.NewReader(payload), len(payload)+1),
					MediaType:            "text/plain",
					Retry:                tc.retryCfg,
					ChunkTransferTimeout: tc.chunkTransferTimeout,
					ChunkRetryDeadline:   tc.chunkRetryDeadline,
				}

				res, err := rx.Upload(ctx)

				// Verify Upload already closed all underlying transport bodies before the caller closes res.Body.
				mu.Lock()
				unclosed := len(bodies)
				mu.Unlock()
				if unclosed != 0 {
					t.Errorf("unclosed transport response bodies after Upload(): %d, want 0", unclosed)
				}

				if tc.wantErr != nil {
					if !errors.Is(err, tc.wantErr) {
						t.Fatalf("Upload() error = %v, want %v", err, tc.wantErr)
					}
					if res != nil {
						t.Errorf("res = %v, want nil", res)
					}
				} else {
					if err != nil {
						t.Fatalf("Upload() error = %v, want nil", err)
					}
					if res == nil {
						t.Fatalf("res = nil, want non-nil")
					}
					gotBody, readErr := io.ReadAll(res.Body)
					res.Body.Close()
					if readErr != nil {
						t.Fatalf("ReadAll(res.Body) error = %v, want nil", readErr)
					}
					if string(gotBody) != tc.wantBody {
						t.Errorf("body = %q, want %q", string(gotBody), tc.wantBody)
					}
				}

				if rx.attempts != tc.wantAttempts {
					t.Errorf("rx.attempts = %d, want %d", rx.attempts, tc.wantAttempts)
				}
				mu.Lock()
				defer mu.Unlock()
				if !reflect.DeepEqual(gotRanges, tc.wantRanges) {
					t.Errorf("Content-Range sequence = %v, want %v", gotRanges, tc.wantRanges)
				}
				if uploadedBytes != tc.wantUploadedBytes {
					t.Errorf("uploaded bytes = %d, want %d", uploadedBytes, tc.wantUploadedBytes)
				}
			})
		})
	}
}

type lockedCloser struct {
	mu *sync.Mutex
	io.ReadCloser
}

func (l *lockedCloser) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ReadCloser.Close()
}
