// Copyright 2025 Google LLC.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package idtoken

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/api/internal/credentialstype"
	"google.golang.org/api/option"
)

const (
	serviceAccountJSON = `{
		"type": "service_account",
		"project_id": "my-project"
	}`
)

func TestNewTokenSource_Validation(t *testing.T) {
	tempDir := t.TempDir()
	saFile := filepath.Join(tempDir, "sa.json")
	if err := os.WriteFile(saFile, []byte(serviceAccountJSON), 0644); err != nil {
		t.Fatalf("os.WriteFile: %v", err)
	}

	ctx := context.Background()
	aud := "test-audience"

	userCreds := []byte(`{"type": "authorized_user"}`)
	externalCreds := []byte(`{"type": "external_account"}`)

	testCases := []struct {
		name           string
		opts           option.ClientOption
		wantErr        bool
		errContains    string
		errNotContains string
	}{
		{
			name:        "FileMismatch",
			opts:        option.WithAuthCredentialsFile(ExternalAccount, saFile),
			wantErr:     true,
			errContains: "credential type mismatch",
		},
		{
			name:        "JSONMismatch",
			opts:        option.WithAuthCredentialsJSON(ExternalAccount, []byte(serviceAccountJSON)),
			wantErr:     true,
			errContains: "credential type mismatch",
		},
		{
			name:           "FileCorrect",
			opts:           option.WithAuthCredentialsFile(ServiceAccount, saFile),
			wantErr:        true, // Fails later, but not with a validation error
			errNotContains: "credential type mismatch",
		},
		{
			name:        "NotAllowed",
			opts:        option.WithAuthCredentialsJSON(credentialstype.AuthorizedUser, userCreds),
			wantErr:     true,
			errContains: "credential type not allowed",
		},
		{
			name:           "Allowed",
			opts:           option.WithAuthCredentialsJSON(credentialstype.ExternalAccount, externalCreds),
			wantErr:        true, // Fails later, but not with a validation error
			errNotContains: "credential type not allowed",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewTokenSource(ctx, aud, tc.opts)

			if tc.wantErr {
				if err == nil {
					t.Fatal("got nil, want error")
				}
				if tc.errContains != "" && !strings.Contains(err.Error(), tc.errContains) {
					t.Errorf("got %q, want error containing %q", err, tc.errContains)
				}
				if tc.errNotContains != "" && strings.Contains(err.Error(), tc.errNotContains) {
					t.Errorf("got %q, want error NOT containing %q", err, tc.errNotContains)
				}
			} else if err != nil {
				t.Fatalf("got %v, want nil error", err)
			}
		})
	}
}

func TestNewTokenSource_UniverseDomain(t *testing.T) {
	saKeyData, err := os.ReadFile("../internal/testdata/service-account.json")
	if err != nil {
		t.Fatalf("os.ReadFile: %v", err)
	}
	var saMap map[string]any
	if err := json.Unmarshal(saKeyData, &saMap); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	saMap["universe_domain"] = "example.com"
	tpcSAJSON, err := json.Marshal(saMap)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}

	impersonatedTPCJSON, err := json.Marshal(map[string]any{
		"type":                              "impersonated_service_account",
		"universe_domain":                   "example.com",
		"service_account_impersonation_url": "https://iamcredentials.example.com/v1/projects/-/serviceAccounts/target@proj.iam.gserviceaccount.com:generateAccessToken",
		"source_credentials":                json.RawMessage(tpcSAJSON),
	})
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}

	externalAccountTPCJSON := []byte(`{
		"type": "external_account",
		"universe_domain": "example.com",
		"audience": "//iam.example.com/projects/123/locations/global/workloadIdentityPools/pool/providers/prov",
		"subject_token_type": "urn:ietf:params:oauth:token-type:jwt",
		"token_url": "https://sts.example.com/v1/token",
		"service_account_impersonation_url": "https://iamcredentials.example.com/v1/projects/-/serviceAccounts/target@proj.iam.gserviceaccount.com:generateAccessToken",
		"credential_source": {"file": "/tmp/unused"}
	}`)

	headerBytes, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT"})
	claimsBytes, _ := json.Marshal(map[string]any{
		"aud": "https://aud.example.com",
		"exp": time.Now().Add(time.Hour).Unix(),
		"iat": time.Now().Unix(),
	})
	fakeIDToken := base64.RawURLEncoding.EncodeToString(headerBytes) + "." +
		base64.RawURLEncoding.EncodeToString(claimsBytes) + "." +
		base64.RawURLEncoding.EncodeToString([]byte("sig"))

	tests := []struct {
		name        string
		opts        []ClientOption
		envUD       string
		wantHost    string
		wantErr     bool
		errContains string
	}{
		{
			name: "SA non-GDU option routes to universe iamcredentials",
			opts: []ClientOption{
				option.WithCredentialsJSON(tpcSAJSON),
				option.WithUniverseDomain("example.com"),
			},
			wantHost: "iamcredentials.example.com",
		},
		{
			name: "SA non-GDU env routes to universe iamcredentials",
			opts: []ClientOption{
				option.WithCredentialsJSON(tpcSAJSON),
			},
			envUD:    "example.com",
			wantHost: "iamcredentials.example.com",
		},
		{
			name: "SA WithAuthCredentialsJSON non-GDU routes to universe iamcredentials",
			opts: []ClientOption{
				option.WithAuthCredentialsJSON(ServiceAccount, tpcSAJSON),
				option.WithUniverseDomain("example.com"),
			},
			wantHost: "iamcredentials.example.com",
		},
		{
			name: "SA GDU creds with TPC universe option rejected",
			opts: []ClientOption{
				option.WithCredentialsJSON(saKeyData),
				option.WithUniverseDomain("example.com"),
			},
			wantErr:     true,
			errContains: "universe domain",
		},
		{
			name: "SA TPC creds with default GDU rejected",
			opts: []ClientOption{
				option.WithCredentialsJSON(tpcSAJSON),
			},
			wantErr:     true,
			errContains: "universe domain",
		},
		{
			name: "impersonated SA non-GDU routes to universe iamcredentials",
			opts: []ClientOption{
				option.WithCredentialsJSON(impersonatedTPCJSON),
				option.WithUniverseDomain("example.com"),
			},
			wantHost: "iamcredentials.example.com",
		},
		{
			name: "impersonated SA TPC creds with default GDU rejected",
			opts: []ClientOption{
				option.WithCredentialsJSON(impersonatedTPCJSON),
			},
			wantErr:     true,
			errContains: "universe domain",
		},
		{
			name: "external account non-GDU routes to universe iamcredentials",
			opts: []ClientOption{
				option.WithCredentialsJSON(externalAccountTPCJSON),
				option.WithUniverseDomain("example.com"),
			},
			wantHost: "iamcredentials.example.com",
		},
		{
			name: "external account TPC creds with default GDU rejected",
			opts: []ClientOption{
				option.WithCredentialsJSON(externalAccountTPCJSON),
			},
			wantErr:     true,
			errContains: "universe domain",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Verify new auth is enabled by default without env opt-in.
			t.Setenv("GOOGLE_API_GO_EXPERIMENTAL_ENABLE_NEW_AUTH_LIB", "false")
			t.Setenv("GOOGLE_API_GO_EXPERIMENTAL_DISABLE_NEW_AUTH_LIB", "false")
			if tt.envUD != "" {
				t.Setenv("GOOGLE_CLOUD_UNIVERSE_DOMAIN", tt.envUD)
			}
			var gotHost string
			client := &http.Client{
				Transport: RoundTripFn(func(req *http.Request) *http.Response {
					gotHost = req.URL.Host
					b, err := json.Marshal(map[string]string{"token": fakeIDToken})
					if err != nil {
						t.Fatalf("json.Marshal: %v", err)
					}
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(bytes.NewReader(b)),
						Header:     http.Header{},
					}
				}),
			}
			opts := append([]ClientOption{option.WithHTTPClient(client)}, tt.opts...)
			ts, err := NewTokenSource(context.Background(), "https://aud.example.com", opts...)
			if tt.wantErr {
				if err == nil {
					t.Fatal("NewTokenSource() = nil error, want error")
				}
				if tt.errContains != "" && !strings.Contains(err.Error(), tt.errContains) {
					t.Fatalf("NewTokenSource() err = %q, want substring %q", err, tt.errContains)
				}
				if gotHost != "" {
					t.Fatalf("unexpected outbound request to %q on error case", gotHost)
				}
				return
			}
			if err != nil {
				t.Fatalf("NewTokenSource() unexpected error: %v", err)
			}
			tok, err := ts.Token()
			if err != nil {
				t.Fatalf("Token() unexpected error: %v", err)
			}
			if tok.AccessToken != fakeIDToken {
				t.Fatalf("tok.AccessToken = %q, want %q", tok.AccessToken, fakeIDToken)
			}
			if gotHost != tt.wantHost {
				t.Fatalf("request host = %q, want %q", gotHost, tt.wantHost)
			}
		})
	}
}

func makeTestServiceAccountJSON(t *testing.T, tokenURI string) []byte {
	t.Helper()
	saKeyData, err := os.ReadFile("../internal/testdata/service-account.json")
	if err != nil {
		t.Fatalf("os.ReadFile: %v", err)
	}
	var saMap map[string]any
	if err := json.Unmarshal(saKeyData, &saMap); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	saMap["token_uri"] = tokenURI
	b, err := json.Marshal(saMap)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return b
}

func TestNewClient_DisablesRedirects(t *testing.T) {
	headerBytes, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT"})
	claimsBytes, _ := json.Marshal(map[string]any{
		"aud": "test-audience",
		"exp": time.Now().Add(time.Hour).Unix(),
		"iat": time.Now().Unix(),
	})
	fakeIDToken := base64.RawURLEncoding.EncodeToString(headerBytes) + "." +
		base64.RawURLEncoding.EncodeToString(claimsBytes) + "." +
		base64.RawURLEncoding.EncodeToString([]byte("sig"))

	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"id_token": fakeIDToken})
	}))
	defer tokenServer.Close()

	saJSON := makeTestServiceAccountJSON(t, tokenServer.URL)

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

	client, err := NewClient(context.Background(), "test-audience", WithAuthCredentialsJSON(ServiceAccount, saJSON))
	if err != nil {
		t.Fatalf("NewClient() = %v", err)
	}

	resp, err := client.Get(origin.URL)
	if err != nil {
		t.Fatalf("client.Get() = %v, want nil", err)
	}
	resp.Body.Close()

	if resp.StatusCode != http.StatusFound {
		t.Errorf("got status %d, want %d", resp.StatusCode, http.StatusFound)
	}
	if got, want := resp.Header.Get("Location"), target.URL; got != want {
		t.Errorf("got Location %q, want %q", got, want)
	}
	if got := targetHits.Load(); got != 0 {
		t.Errorf("target received %d requests, want 0", got)
	}

	// Callers can still opt in to following redirects by overriding CheckRedirect.
	client.CheckRedirect = nil
	resp, err = client.Get(origin.URL)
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
}

func TestNewTokenSource_LegacyDisablesRedirects(t *testing.T) {
	t.Setenv("GOOGLE_API_GO_EXPERIMENTAL_DISABLE_NEW_AUTH_LIB", "true")

	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id_token":"leaked-id-token"}`))
	}))
	defer target.Close()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer origin.Close()

	saJSON := makeTestServiceAccountJSON(t, origin.URL)
	ts, err := NewTokenSource(context.Background(), "test-audience", WithCredentialsJSON(saJSON))
	if err == nil {
		_, err = ts.Token()
	}
	if err == nil {
		t.Fatal("expected error on redirect from token endpoint, got nil")
	}
	if got := targetHits.Load(); got != 0 {
		t.Errorf("target received %d requests, want 0", got)
	}
}

func TestNewTokenSource_LegacyUniverseDomain(t *testing.T) {
	t.Setenv("GOOGLE_API_GO_EXPERIMENTAL_DISABLE_NEW_AUTH_LIB", "true")

	saKeyData, err := os.ReadFile("../internal/testdata/service-account.json")
	if err != nil {
		t.Fatalf("os.ReadFile: %v", err)
	}
	var saMap map[string]any
	if err := json.Unmarshal(saKeyData, &saMap); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	saMap["universe_domain"] = "example.com"
	delete(saMap, "token_uri")
	tpcSAJSON, err := json.Marshal(saMap)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}

	headerBytes, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT"})
	claimsBytes, _ := json.Marshal(map[string]any{
		"aud": "https://aud.example.com",
		"exp": time.Now().Add(time.Hour).Unix(),
		"iat": time.Now().Unix(),
	})
	fakeIDToken := base64.RawURLEncoding.EncodeToString(headerBytes) + "." +
		base64.RawURLEncoding.EncodeToString(claimsBytes) + "." +
		base64.RawURLEncoding.EncodeToString([]byte("sig"))

	tests := []struct {
		name        string
		opts        []ClientOption
		wantHost    string
		wantErr     bool
		errContains string
	}{
		{
			name: "TPC SA with GDU client rejected",
			opts: []ClientOption{
				option.WithCredentialsJSON(tpcSAJSON),
			},
			wantErr:     true,
			errContains: "universe domain",
		},
		{
			name: "GDU SA with TPC client rejected",
			opts: []ClientOption{
				option.WithCredentialsJSON(saKeyData),
				option.WithUniverseDomain("example.com"),
			},
			wantErr:     true,
			errContains: "universe domain",
		},
		{
			name: "TPC SA with TPC client routes via universe iamcredentials",
			opts: []ClientOption{
				option.WithCredentialsJSON(tpcSAJSON),
				option.WithUniverseDomain("example.com"),
			},
			wantHost: "iamcredentials.example.com",
		},
		{
			name: "TPC SA with custom claims rejected",
			opts: []ClientOption{
				option.WithCredentialsJSON(tpcSAJSON),
				option.WithUniverseDomain("example.com"),
				WithCustomClaims(map[string]any{"foo": "bar"}),
			},
			wantErr:     true,
			errContains: "custom claims",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotHost string
			client := &http.Client{
				Transport: RoundTripFn(func(req *http.Request) *http.Response {
					gotHost = req.URL.Host
					b, _ := json.Marshal(map[string]string{"token": fakeIDToken})
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(bytes.NewReader(b)),
						Header:     http.Header{},
					}
				}),
			}
			opts := append([]ClientOption{option.WithHTTPClient(client)}, tt.opts...)
			ts, err := NewTokenSource(context.Background(), "https://aud.example.com", opts...)
			if tt.wantErr {
				if err == nil {
					t.Fatal("NewTokenSource() = nil error, want error")
				}
				if !strings.Contains(err.Error(), tt.errContains) {
					t.Fatalf("NewTokenSource() err = %q, want substring %q", err, tt.errContains)
				}
				if gotHost != "" {
					t.Fatalf("unexpected outbound request to %q on error case", gotHost)
				}
				return
			}
			if err != nil {
				t.Fatalf("NewTokenSource() error = %v", err)
			}
			tok, err := ts.Token()
			if err != nil {
				t.Fatalf("Token() error = %v", err)
			}
			if tok.AccessToken != fakeIDToken {
				t.Errorf("tok.AccessToken = %q, want %q", tok.AccessToken, fakeIDToken)
			}
			if gotHost != tt.wantHost {
				t.Errorf("request host = %q, want %q", gotHost, tt.wantHost)
			}
		})
	}
}
