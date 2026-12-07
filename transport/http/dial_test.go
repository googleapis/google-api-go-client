// Copyright 2023 Google LLC.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package http

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/api/option"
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
