// Copyright 2026 Google LLC.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package impersonate

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestTokenSource_UniverseDomain(t *testing.T) {
	tests := []struct {
		name           string
		universeDomain string
		wantHost       string
	}{
		{
			name:     "default GDU",
			wantHost: "iamcredentials.googleapis.com",
		},
		{
			name:           "custom universe domain",
			universeDomain: "example.com",
			wantHost:       "iamcredentials.example.com",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotHost string
			client := &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					gotHost = req.URL.Host
					b, err := json.Marshal(generateAccessTokenResp{
						AccessToken: "impersonated-tok",
						ExpireTime:  time.Now().Add(time.Hour).Format(time.RFC3339),
					})
					if err != nil {
						t.Fatalf("json.Marshal: %v", err)
					}
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(bytes.NewReader(b)),
						Header:     http.Header{},
					}, nil
				}),
			}
			ctx := context.WithValue(context.Background(), oauth2.HTTPClient, client)
			baseTS := oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "base-tok"})
			ts, err := TokenSource(ctx, baseTS, &Config{
				Target:         "target@proj.iam.gserviceaccount.com",
				Scopes:         []string{"https://www.googleapis.com/auth/cloud-platform"},
				UniverseDomain: tt.universeDomain,
			})
			if err != nil {
				t.Fatalf("TokenSource() error: %v", err)
			}
			tok, err := ts.Token()
			if err != nil {
				t.Fatalf("Token() error: %v", err)
			}
			if tok.AccessToken != "impersonated-tok" {
				t.Fatalf("got token %q, want %q", tok.AccessToken, "impersonated-tok")
			}
			if gotHost != tt.wantHost {
				t.Fatalf("request host = %q, want %q", gotHost, tt.wantHost)
			}
		})
	}
}

func TestImpersonatedTokenSource_HTTPClient_DisablesRedirects(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer origin.Close()

	t.Run("default client disables redirects without mutating http.DefaultClient", func(t *testing.T) {
		its := impersonatedTokenSource{
			ctx: context.Background(),
			ts:  oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "base-tok"}),
		}
		hc := its.httpClient()
		if hc == http.DefaultClient {
			t.Fatal("httpClient() returned http.DefaultClient")
		}
		if http.DefaultClient.CheckRedirect != nil {
			t.Fatal("http.DefaultClient.CheckRedirect was unexpectedly modified")
		}

		resp, err := hc.Get(origin.URL)
		if err != nil {
			t.Fatalf("hc.Get() = %v, want nil", err)
		}
		resp.Body.Close()

		if resp.StatusCode != http.StatusTemporaryRedirect {
			t.Errorf("got status %d, want %d", resp.StatusCode, http.StatusTemporaryRedirect)
		}
		if got, want := resp.Header.Get("Location"), target.URL; got != want {
			t.Errorf("got Location %q, want %q", got, want)
		}
		if got := targetHits.Load(); got != 0 {
			t.Errorf("target received %d requests, want 0", got)
		}
	})

	t.Run("nil token source does not return http.DefaultClient", func(t *testing.T) {
		its := impersonatedTokenSource{
			ctx: context.Background(),
		}
		hc := its.httpClient()
		if hc == http.DefaultClient {
			t.Fatal("httpClient() returned http.DefaultClient")
		}
		if hc.CheckRedirect == nil || hc.CheckRedirect(nil, nil) != http.ErrUseLastResponse {
			t.Error("httpClient().CheckRedirect did not return http.ErrUseLastResponse")
		}
	})

	t.Run("preserves custom client from context", func(t *testing.T) {
		custom := &http.Client{}
		its := impersonatedTokenSource{
			ctx: context.WithValue(context.Background(), oauth2.HTTPClient, custom),
			ts:  oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "base-tok"}),
		}
		hc := its.httpClient()
		if hc.CheckRedirect != nil {
			t.Error("httpClient() unexpectedly set CheckRedirect when custom client was provided")
		}
		if custom.CheckRedirect != nil {
			t.Error("httpClient() unexpectedly modified custom client")
		}
	})
}
