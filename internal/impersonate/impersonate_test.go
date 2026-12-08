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
