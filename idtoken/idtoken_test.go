// Copyright 2025 Google LLC.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package idtoken

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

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

func makeTestServiceAccountJSON(t *testing.T, tokenURI string) []byte {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("x509.MarshalPKCS8PrivateKey: %v", err)
	}
	pemKey := pem.EncodeToMemory(&pem.Block{
		Type:  "PRIVATE KEY",
		Bytes: pkcs8,
	})
	b, err := json.Marshal(map[string]string{
		"type":         "service_account",
		"project_id":   "test-project",
		"private_key":  string(pemKey),
		"client_email": "test@test-project.iam.gserviceaccount.com",
		"token_uri":    tokenURI,
	})
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return b
}

func TestNewClient_DisablesRedirects(t *testing.T) {
	fakeJWT, _ := createRS256JWT(t)
	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"id_token": fakeJWT})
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

func TestNewTokenSource_DisablesRedirects(t *testing.T) {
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
	extJSON, err := json.Marshal(map[string]any{
		"type":                              "external_account",
		"audience":                          "//iam.googleapis.com/projects/123/locations/global/workloadIdentityPools/pool/providers/prov",
		"subject_token_type":                "urn:ietf:params:oauth:token-type:jwt",
		"token_url":                         "https://sts.googleapis.com/v1/token",
		"service_account_impersonation_url": "https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/target@test-project.iam.gserviceaccount.com:generateAccessToken",
		"credential_source": map[string]any{
			"url": origin.URL,
		},
	})
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}

	tests := []struct {
		name string
		opt  ClientOption
	}{
		{
			name: "legacy auth",
			opt:  WithCredentialsJSON(saJSON),
		},
		{
			name: "new auth",
			opt:  WithAuthCredentialsJSON(ExternalAccount, extJSON),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			targetHits.Store(0)
			ts, err := NewTokenSource(context.Background(), "test-audience", tc.opt)
			if err == nil {
				_, err = ts.Token()
			}
			if err == nil {
				t.Fatal("expected error on redirect from token endpoint, got nil")
			}
			if got := targetHits.Load(); got != 0 {
				t.Errorf("target received %d requests, want 0", got)
			}
		})
	}
}
