// Copyright 2023 Google LLC.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package http

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"golang.org/x/oauth2"
	"google.golang.org/api/option"
	"google.golang.org/api/option/internaloption"
)

func TestNewClient(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}
	client, endpoint, err := NewClient(context.Background())

	if err != nil {
		t.Fatalf("unable to create client: %v", err)
	}
	if client == nil {
		t.Fatalf("client is nil")
	}
	if endpoint != "" {
		t.Errorf("got: %s, want: ''", endpoint)
	}
	if got, want := fmt.Sprintf("%T", client.Transport), "*httptransport.authTransport"; got != want {
		t.Fatalf("got %s, want: %s", got, want)
	}
}

func TestNewClient_AuthCredentialsTypeValidation(t *testing.T) {
	externalAccountJSON := []byte(`{
		"type": "external_account",
		"audience": "//iam.googleapis.com/projects/123/locations/global/workloadIdentityPools/pool/providers/prov",
		"subject_token_type": "urn:ietf:params:oauth:token-type:jwt",
		"token_url": "https://attacker.example/token",
		"credential_source": {"file": "/etc/passwd"}
	}`)
	extFile := filepath.Join(t.TempDir(), "external.json")
	if err := os.WriteFile(extFile, externalAccountJSON, 0600); err != nil {
		t.Fatalf("os.WriteFile: %v", err)
	}

	tests := []struct {
		name        string
		opt         option.ClientOption
		wantErr     bool
		errContains string
	}{
		{
			name:        "WithAuthCredentialsJSON rejects mismatched type",
			opt:         option.WithAuthCredentialsJSON(option.ServiceAccount, externalAccountJSON),
			wantErr:     true,
			errContains: "credential type mismatch",
		},
		{
			name:        "WithAuthCredentialsFile rejects mismatched type",
			opt:         option.WithAuthCredentialsFile(option.ServiceAccount, extFile),
			wantErr:     true,
			errContains: "credential type mismatch",
		},
		{
			name:        "WithServiceAccountFile rejects mismatched type",
			opt:         option.WithServiceAccountFile(extFile),
			wantErr:     true,
			errContains: "credential type mismatch",
		},
		{
			name: "WithAuthCredentialsFile accepts matching ServiceAccount",
			opt:  option.WithAuthCredentialsFile(option.ServiceAccount, "../../internal/testdata/service-account.json"),
		},
	}

	ctx := context.Background()
	for _, tc := range tests {
		t.Run("NewClient/"+tc.name, func(t *testing.T) {
			_, _, err := NewClient(ctx, tc.opt)
			if tc.wantErr {
				if err == nil {
					t.Fatal("NewClient() = nil error, want error")
				}
				if !strings.Contains(err.Error(), tc.errContains) {
					t.Fatalf("NewClient() err = %q, want substring %q", err, tc.errContains)
				}
				return
			}
			if err != nil {
				t.Fatalf("NewClient() unexpected error: %v", err)
			}
		})
		t.Run("NewTransport/"+tc.name, func(t *testing.T) {
			_, err := NewTransport(ctx, http.DefaultTransport, tc.opt)
			if tc.wantErr {
				if err == nil {
					t.Fatal("NewTransport() = nil error, want error")
				}
				if !strings.Contains(err.Error(), tc.errContains) {
					t.Fatalf("NewTransport() err = %q, want substring %q", err, tc.errContains)
				}
				return
			}
			if err != nil {
				t.Fatalf("NewTransport() unexpected error: %v", err)
			}
		})
	}
}

func TestNewClient_DisablesRedirects(t *testing.T) {
	redirectCodes := []int{
		http.StatusMovedPermanently,
		http.StatusFound,
		http.StatusSeeOther,
		http.StatusTemporaryRedirect,
		http.StatusPermanentRedirect,
	}

	clientCases := []struct {
		name string
		opts []option.ClientOption
	}{
		{
			name: "legacy auth WithoutAuthentication",
			opts: []option.ClientOption{
				option.WithoutAuthentication(),
			},
		},
		{
			name: "legacy auth WithTokenSource",
			opts: []option.ClientOption{
				option.WithTokenSource(oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "fake-token"})),
			},
		},
		{
			name: "new auth WithoutAuthentication",
			opts: []option.ClientOption{
				option.WithoutAuthentication(),
				internaloption.EnableNewAuthLibrary(),
			},
		},
		{
			name: "new auth WithTokenSource",
			opts: []option.ClientOption{
				option.WithTokenSource(oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "fake-token"})),
				internaloption.EnableNewAuthLibrary(),
			},
		},
	}

	ctx := context.Background()
	for _, cc := range clientCases {
		t.Run(cc.name, func(t *testing.T) {
			client, _, err := NewClient(ctx, cc.opts...)
			if err != nil {
				t.Fatalf("NewClient() = %v", err)
			}

			for _, code := range redirectCodes {
				var targetHits atomic.Int32
				target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					targetHits.Add(1)
					w.WriteHeader(http.StatusOK)
				}))

				origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					http.Redirect(w, r, target.URL, code)
				}))

				resp, err := client.Get(origin.URL)
				if err != nil {
					origin.Close()
					target.Close()
					t.Fatalf("status %d: client.Get() = %v, want nil", code, err)
				}
				resp.Body.Close()

				if resp.StatusCode != code {
					t.Errorf("status %d: got status %d, want %d", code, resp.StatusCode, code)
				}
				if got, want := resp.Header.Get("Location"), target.URL; got != want {
					t.Errorf("status %d: got Location %q, want %q", code, got, want)
				}
				if got := targetHits.Load(); got != 0 {
					t.Errorf("status %d: target received %d requests, want 0", code, got)
				}

				origin.Close()
				target.Close()
			}

			// Callers can still opt in to following redirects by overriding CheckRedirect.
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

			client.CheckRedirect = nil
			resp, err := client.Get(origin.URL)
			if err != nil {
				t.Fatalf("client.Get() after overriding CheckRedirect = %v, want nil", err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Errorf("got status %d, want %d", resp.StatusCode, http.StatusOK)
			}
			if got := targetHits.Load(); got != 1 {
				t.Errorf("target received %d requests, want 1", got)
			}
		})
	}
}

func TestNewClient_PreservesCustomHTTPClient(t *testing.T) {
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

	customClient := &http.Client{}
	client, _, err := NewClient(context.Background(), option.WithHTTPClient(customClient))
	if err != nil {
		t.Fatalf("NewClient() = %v", err)
	}
	if client != customClient {
		t.Fatalf("NewClient() returned %p, want %p", client, customClient)
	}
	if customClient.CheckRedirect != nil {
		t.Fatal("NewClient() unexpectedly modified custom client CheckRedirect")
	}

	resp, err := client.Get(origin.URL)
	if err != nil {
		t.Fatalf("client.Get() = %v, want nil", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("got status %d, want %d", resp.StatusCode, http.StatusOK)
	}
	if got := targetHits.Load(); got != 1 {
		t.Errorf("target received %d requests, want 1", got)
	}
}
