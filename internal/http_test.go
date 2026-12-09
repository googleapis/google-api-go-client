// Copyright 2026 Google LLC.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package internal

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"golang.org/x/oauth2"
)

type fakeClonableTransport struct {
	clone *http.Transport
}

func (f *fakeClonableTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, nil
}

func (f *fakeClonableTransport) Clone() *http.Transport {
	return f.clone
}

type fakeTransport struct{}

func (f *fakeTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, nil
}

func TestDefaultClient(t *testing.T) {
	oldDefaultTransport := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = oldDefaultTransport
	})

	got := DefaultClient()
	if got.Transport == http.DefaultTransport {
		t.Errorf("DefaultClient() = %v, expected a clone of http.DefaultTransport", got)
	}
	if got.CheckRedirect == nil || got.CheckRedirect(nil, nil) != http.ErrUseLastResponse {
		t.Errorf("DefaultClient().CheckRedirect did not return http.ErrUseLastResponse")
	}

	cloneTransport := &http.Transport{}
	http.DefaultTransport = &fakeClonableTransport{clone: cloneTransport}
	got = DefaultClient()
	if got.Transport != cloneTransport {
		t.Errorf("DefaultClient() = %v, want %v", got, cloneTransport)
	}
	if got.CheckRedirect == nil || got.CheckRedirect(nil, nil) != http.ErrUseLastResponse {
		t.Errorf("DefaultClient().CheckRedirect did not return http.ErrUseLastResponse")
	}

	ft := &fakeTransport{}
	http.DefaultTransport = ft
	got = DefaultClient()
	if got.Transport != ft {
		t.Errorf("DefaultClient() = %v, want %v", got, ft)
	}
	if got.CheckRedirect == nil || got.CheckRedirect(nil, nil) != http.ErrUseLastResponse {
		t.Errorf("DefaultClient().CheckRedirect did not return http.ErrUseLastResponse")
	}
}

func TestDefaultClient_DisablesRedirects(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer origin.Close()

	client := DefaultClient()
	resp, err := client.Get(origin.URL)
	if err != nil {
		t.Fatalf("client.Get() = %v, want nil", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusFound {
		t.Errorf("got status %d, want %d", resp.StatusCode, http.StatusFound)
	}
	if got, want := resp.Header.Get("Location"), target.URL; got != want {
		t.Errorf("got Location %q, want %q", got, want)
	}
	if got := targetHits.Load(); got != 0 {
		t.Errorf("target server received %d requests, want 0", got)
	}
}

func TestContextClient(t *testing.T) {
	t.Run("nil context returns default client with redirects disabled", func(t *testing.T) {
		got := ContextClient(nil)
		if got == http.DefaultClient {
			t.Fatal("ContextClient(nil) returned http.DefaultClient")
		}
		if got.CheckRedirect == nil || got.CheckRedirect(nil, nil) != http.ErrUseLastResponse {
			t.Errorf("ContextClient(nil).CheckRedirect did not return http.ErrUseLastResponse")
		}
	})

	t.Run("background context returns default client with redirects disabled", func(t *testing.T) {
		got := ContextClient(context.Background())
		if got == http.DefaultClient {
			t.Fatal("ContextClient(Background) returned http.DefaultClient")
		}
		if got.CheckRedirect == nil || got.CheckRedirect(nil, nil) != http.ErrUseLastResponse {
			t.Errorf("ContextClient(Background).CheckRedirect did not return http.ErrUseLastResponse")
		}
	})

	t.Run("typed nil client in context falls back to default client", func(t *testing.T) {
		var nilClient *http.Client
		ctx := context.WithValue(context.Background(), oauth2.HTTPClient, nilClient)
		got := ContextClient(ctx)
		if got == nil || got == http.DefaultClient {
			t.Fatalf("ContextClient() = %v, want non-nil default client", got)
		}
		if got.CheckRedirect == nil || got.CheckRedirect(nil, nil) != http.ErrUseLastResponse {
			t.Errorf("ContextClient().CheckRedirect did not return http.ErrUseLastResponse")
		}
	})

	t.Run("preserves custom client from context", func(t *testing.T) {
		custom := &http.Client{}
		ctx := context.WithValue(context.Background(), oauth2.HTTPClient, custom)
		got := ContextClient(ctx)
		if got != custom {
			t.Errorf("ContextClient() = %p, want %p", got, custom)
		}
		if custom.CheckRedirect != nil {
			t.Errorf("ContextClient() unexpectedly modified custom client CheckRedirect")
		}
	})
}
