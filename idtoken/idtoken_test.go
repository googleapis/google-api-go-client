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
	"os"
	"path/filepath"
	"strings"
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
	var saMap map[string]interface{}
	if err := json.Unmarshal(saKeyData, &saMap); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	saMap["universe_domain"] = "example.com"
	tpcSAJSON, err := json.Marshal(saMap)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}

	impersonatedOuterUDJSON, err := json.Marshal(map[string]interface{}{
		"type":                              "impersonated_service_account",
		"universe_domain":                   "example.com",
		"service_account_impersonation_url": "https://iamcredentials.example.com/v1/projects/-/serviceAccounts/target@proj.iam.gserviceaccount.com:generateAccessToken",
		"source_credentials":                json.RawMessage(saKeyData),
	})
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}

	impersonatedNestedUDJSON, err := json.Marshal(map[string]interface{}{
		"type":                              "impersonated_service_account",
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
	claimsBytes, _ := json.Marshal(map[string]interface{}{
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
		newAuth     bool
		wantHost    string
		wantErr     bool
		errContains string
	}{
		{
			name: "legacy SA non-GDU option routes to universe iamcredentials",
			opts: []ClientOption{
				option.WithCredentialsJSON(tpcSAJSON),
				option.WithUniverseDomain("example.com"),
			},
			wantHost: "iamcredentials.example.com",
		},
		{
			name: "legacy SA non-GDU env routes to universe iamcredentials",
			opts: []ClientOption{
				option.WithCredentialsJSON(tpcSAJSON),
			},
			envUD:    "example.com",
			wantHost: "iamcredentials.example.com",
		},
		{
			name: "legacy SA custom endpoint override",
			opts: []ClientOption{
				option.WithCredentialsJSON(tpcSAJSON),
				option.WithUniverseDomain("example.com"),
				option.WithEndpoint("https://custom.iamcredentials.local/"),
			},
			wantHost: "custom.iamcredentials.local",
		},
		{
			name: "legacy SA GDU creds with TPC universe option rejected",
			opts: []ClientOption{
				option.WithCredentialsJSON(saKeyData),
				option.WithUniverseDomain("example.com"),
			},
			wantErr:     true,
			errContains: "universe domain",
		},
		{
			name: "legacy SA TPC creds with default GDU rejected",
			opts: []ClientOption{
				option.WithCredentialsJSON(tpcSAJSON),
			},
			wantErr:     true,
			errContains: "universe domain",
		},
		{
			name: "legacy impersonated SA outer universe_domain forwarded",
			opts: []ClientOption{
				option.WithCredentialsJSON(impersonatedOuterUDJSON),
				option.WithUniverseDomain("example.com"),
			},
			wantHost: "iamcredentials.example.com",
		},
		{
			name: "legacy impersonated SA nested source_credentials universe_domain forwarded",
			opts: []ClientOption{
				option.WithCredentialsJSON(impersonatedNestedUDJSON),
				option.WithUniverseDomain("example.com"),
			},
			wantHost: "iamcredentials.example.com",
		},
		{
			name: "legacy impersonated SA nested source_credentials mismatch rejected",
			opts: []ClientOption{
				option.WithCredentialsJSON(impersonatedNestedUDJSON),
			},
			wantErr:     true,
			errContains: "universe domain",
		},
		{
			name: "legacy external account forwards universe_domain and endpoint",
			opts: []ClientOption{
				option.WithCredentialsJSON(externalAccountTPCJSON),
				option.WithUniverseDomain("example.com"),
				option.WithEndpoint("https://custom.iamcredentials.local"),
			},
			wantHost: "custom.iamcredentials.local",
		},
		{
			name: "new auth SA non-GDU option routes to universe iamcredentials",
			opts: []ClientOption{
				option.WithAuthCredentialsJSON(ServiceAccount, tpcSAJSON),
				option.WithUniverseDomain("example.com"),
			},
			newAuth:  true,
			wantHost: "iamcredentials.example.com",
		},
		{
			name: "new auth SA GDU creds with TPC universe option rejected",
			opts: []ClientOption{
				option.WithAuthCredentialsJSON(ServiceAccount, saKeyData),
				option.WithUniverseDomain("example.com"),
			},
			newAuth:     true,
			wantErr:     true,
			errContains: "universe domain",
		},
		{
			name: "new auth SA TPC creds with default GDU rejected",
			opts: []ClientOption{
				option.WithAuthCredentialsJSON(ServiceAccount, tpcSAJSON),
			},
			newAuth:     true,
			wantErr:     true,
			errContains: "universe domain",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.newAuth {
				t.Setenv("GOOGLE_API_GO_EXPERIMENTAL_ENABLE_NEW_AUTH_LIB", "true")
				t.Setenv("GOOGLE_API_GO_EXPERIMENTAL_DISABLE_NEW_AUTH_LIB", "false")
			} else {
				t.Setenv("GOOGLE_API_GO_EXPERIMENTAL_ENABLE_NEW_AUTH_LIB", "false")
				t.Setenv("GOOGLE_API_GO_EXPERIMENTAL_DISABLE_NEW_AUTH_LIB", "true")
			}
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
