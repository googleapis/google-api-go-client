// Copyright 2023 Google LLC.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package http

import (
	"encoding/json"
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
	client, endpoint, err := NewClient(t.Context())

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

	for _, tc := range tests {
		t.Run("NewClient/"+tc.name, func(t *testing.T) {
			_, _, err := NewClient(t.Context(), tc.opt)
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
			_, err := NewTransport(t.Context(), http.DefaultTransport, tc.opt)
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

	for _, cc := range clientCases {
		t.Run(cc.name, func(t *testing.T) {
			client, _, err := NewClient(t.Context(), cc.opts...)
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
	client, _, err := NewClient(t.Context(), option.WithHTTPClient(customClient))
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

func makeTransportTestSAJSON(t *testing.T, universeDomain string, includeTokenURI bool) []byte {
	t.Helper()
	b, err := os.ReadFile("../../internal/testdata/service-account.json")
	if err != nil {
		t.Fatalf("os.ReadFile: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if universeDomain != "" {
		m["universe_domain"] = universeDomain
	} else {
		delete(m, "universe_domain")
	}
	if !includeTokenURI {
		delete(m, "token_uri")
	}
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return out
}

func TestNewClient_NonGDUSelfSignedJWT(t *testing.T) {
	tpcSA := makeTransportTestSAJSON(t, "example.com", false)
	gduSA := makeTransportTestSAJSON(t, "", false)

	cases := []struct {
		name string
		opts []option.ClientOption
	}{
		{
			name: "TPC client with GDU SA JSON rejects without token exchange",
			opts: []option.ClientOption{
				option.WithCredentialsJSON(gduSA),
				option.WithScopes("https://www.googleapis.com/auth/cloud-platform"),
				option.WithUniverseDomain("example.com"),
				internaloption.WithDefaultEndpointTemplate("foo.UNIVERSE_DOMAIN"),
				internaloption.EnableNewAuthLibrary(),
			},
		},
		{
			name: "GDU client with TPC SA JSON rejects without token exchange",
			opts: []option.ClientOption{
				option.WithCredentialsJSON(tpcSA),
				option.WithScopes("https://www.googleapis.com/auth/cloud-platform"),
				internaloption.EnableNewAuthLibrary(),
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var apiHits atomic.Int32
			apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				apiHits.Add(1)
				w.WriteHeader(http.StatusOK)
			}))
			defer apiSrv.Close()

			client, _, err := NewClient(t.Context(), tc.opts...)
			if err != nil {
				t.Fatalf("NewClient() error = %v", err)
			}
			_, err = client.Get(apiSrv.URL)
			if err == nil || !strings.Contains(err.Error(), "universe domain") {
				t.Fatalf("client.Get() err = %v, want universe domain mismatch error", err)
			}
			if got := apiHits.Load(); got != 0 {
				t.Errorf("API server received %d requests, want 0", got)
			}
		})
	}
}

func TestNewClient_UniverseDomainWithoutEndpoint(t *testing.T) {
	client, endpoint, err := NewClient(t.Context(),
		option.WithUniverseDomain("example.com"),
		option.WithoutAuthentication(),
	)
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	if client == nil {
		t.Fatal("NewClient() returned nil client")
	}
	if endpoint != "" {
		t.Errorf("NewClient() endpoint = %q, want empty", endpoint)
	}
}
