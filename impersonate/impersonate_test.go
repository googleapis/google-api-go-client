// Copyright 2021 The Go Authors. All rights reserved.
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
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
	"google.golang.org/api/option"
)

func TestTokenSource_serviceAccount(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name     string
		config   CredentialsConfig
		opts     []option.ClientOption
		envUD    string
		wantErr  error
		wantHost string
		wantPath string
	}{
		{
			name:    "missing targetPrincipal",
			wantErr: errMissingTargetPrincipal,
		},
		{
			name: "missing scopes",
			config: CredentialsConfig{
				TargetPrincipal: "foo@project-id.iam.gserviceaccount.com",
			},
			wantErr: errMissingScopes,
		},
		{
			name: "lifetime over max",
			config: CredentialsConfig{
				TargetPrincipal: "foo@project-id.iam.gserviceaccount.com",
				Scopes:          []string{"scope"},
				Lifetime:        13 * time.Hour,
			},
			wantErr: errLifetimeOverMax,
		},
		{
			name: "works",
			config: CredentialsConfig{
				TargetPrincipal: "foo@project-id.iam.gserviceaccount.com",
				Scopes:          []string{"scope"},
			},
			wantErr:  nil,
			wantHost: "iamcredentials.googleapis.com",
			wantPath: "/v1/projects/-/serviceAccounts/foo@project-id.iam.gserviceaccount.com:generateAccessToken",
		},
		{
			name: "custom universe domain option",
			config: CredentialsConfig{
				TargetPrincipal: "foo@project-id.iam.gserviceaccount.com",
				Scopes:          []string{"scope"},
			},
			opts:     []option.ClientOption{option.WithUniverseDomain("example.com")},
			wantErr:  nil,
			wantHost: "iamcredentials.example.com",
			wantPath: "/v1/projects/-/serviceAccounts/foo@project-id.iam.gserviceaccount.com:generateAccessToken",
		},
		{
			name: "custom universe domain env",
			config: CredentialsConfig{
				TargetPrincipal: "foo@project-id.iam.gserviceaccount.com",
				Scopes:          []string{"scope"},
			},
			envUD:    "env.example.com",
			wantErr:  nil,
			wantHost: "iamcredentials.env.example.com",
			wantPath: "/v1/projects/-/serviceAccounts/foo@project-id.iam.gserviceaccount.com:generateAccessToken",
		},
		{
			name: "custom endpoint with trailing slash",
			config: CredentialsConfig{
				TargetPrincipal: "foo@project-id.iam.gserviceaccount.com",
				Scopes:          []string{"scope"},
			},
			opts:     []option.ClientOption{option.WithEndpoint("https://custom.iamcredentials.local/")},
			wantErr:  nil,
			wantHost: "custom.iamcredentials.local",
			wantPath: "/v1/projects/-/serviceAccounts/foo@project-id.iam.gserviceaccount.com:generateAccessToken",
		},
		{
			name: "universe domain",
			config: CredentialsConfig{
				TargetPrincipal: "foo@project-id.iam.gserviceaccount.com",
				Scopes:          []string{"scope"},
				Subject:         "admin@example.com",
			},
			opts:    []option.ClientOption{option.WithUniverseDomain("example.com")},
			wantErr: errUniverseNotSupportedDomainWideDelegation,
		},
	}

	for _, tt := range tests {
		name := tt.name
		t.Run(name, func(t *testing.T) {
			if tt.envUD != "" {
				t.Setenv("GOOGLE_CLOUD_UNIVERSE_DOMAIN", tt.envUD)
			}
			saTok := "sa-token"
			var gotHost, gotPath string
			client := &http.Client{
				Transport: RoundTripFn(func(req *http.Request) *http.Response {
					if strings.Contains(req.URL.Path, "generateAccessToken") {
						gotHost = req.URL.Host
						gotPath = req.URL.Path
						resp := generateAccessTokenResp{
							AccessToken: saTok,
							ExpireTime:  time.Now().Format(time.RFC3339),
						}
						b, err := json.Marshal(&resp)
						if err != nil {
							t.Fatalf("unable to marshal response: %v", err)
						}
						return &http.Response{
							StatusCode: 200,
							Body:       io.NopCloser(bytes.NewReader(b)),
							Header:     http.Header{},
						}
					}
					return nil
				}),
			}
			opts := []option.ClientOption{
				option.WithHTTPClient(client),
			}
			opts = append(opts, tt.opts...)
			ts, err := CredentialsTokenSource(ctx, tt.config, opts...)

			if err != nil {
				if err != tt.wantErr {
					t.Fatalf("%s: err: %v", tt.name, err)
				}
			} else {
				tok, err := ts.Token()
				if err != nil {
					t.Fatal(err)
				}
				if tok.AccessToken != saTok {
					t.Fatalf("got %q, want %q", tok.AccessToken, saTok)
				}
				if tt.wantHost != "" && gotHost != tt.wantHost {
					t.Fatalf("request host: got %q, want %q", gotHost, tt.wantHost)
				}
				if tt.wantPath != "" && gotPath != tt.wantPath {
					t.Fatalf("request path: got %q, want %q", gotPath, tt.wantPath)
				}
			}
		})
	}
}

func TestCredentialsTokenSource_UniverseDomainMismatch(t *testing.T) {
	tpcSAJSON := []byte(`{
		"type": "service_account",
		"project_id": "tpc-proj",
		"private_key_id": "key-id",
		"private_key": "-----BEGIN PRIVATE KEY-----\nMIIEvgIBADANBgkqhkiG9w0BAQEFAASCBKgwggSkAgEAAoIBAQDczcmZh9zhcDjd\nc+a1bcNu06QA+PGwjAZygTy9ays8qTLi4J8zWSjxgb18ZgYnv1gwVenmSBRuj+kg\nG03NPOxGmPrC/fTnZVBZpQRwBccBrPnRMvEM94egVrHKvPgqbifkyn2VR+ouWZvv\nwigR2PbjcvrSNkPE0QpLnRV0stilgCIYXR17lFrOPoiMra3N//1J0IPIFl3qZHxB\nsiejdi7zUiqLkqjYrNRHKulAGcJjqdCsNjAdjxgbRHgTjXSyuJh8bdKBgAMhetKj\nvU2OM431a9MQq77q/kvuJuCDRe6WqHs7JEFICUymTSSauANXowTUz63jfoSMMwmL\nBNcoePAZAgMBAAECggEAFxpkJe+YjbERjiBOqzybJok3/48MsOGR2iDKI3KncT8t\n7x28IqIJXe2qjy3YpoeHmXUf1mPD2YauyJh6xUcC3OcsU8NBQQXxiJOy2WrNVhBM\nilZXcPkkZIM1sqYfnEbu3ypNxhUifGuNXKKW0Tk/qfBRrLWXVSxfNKawxEdjUjua\ncknCwOBuZYkp8tTO5py5+RcoxHjAoNGaajep3yvNTIZ0WOLSjpAxLh0XCL5PRqKe\nfOrxL7ZY5Xl+yhc7/9PnVcdVOyUrry6I3byx8Yu46USLamNivZPk4xCiCe0k5OO1\nnXiU7qSLky4iiSzEd8o+0j/G8gMPZ9CF944kF60QIQKBgQDygfFrPjdYT5tpuPy+\nfpAZVnYWqLkvQHty0jmAqHucYRYVd1zpzY8zXW1JPXWSwGMSqB/Nz82v6oUw/Ovm\nRJ4+hvvUqZtUM1KJ10RUUWZDDLKoUgHp96IHarytdVy6kXZ0F2QNzW/VFTuzdKaK\n53c7Zc7iFK+4B/6XfyAumU0PSQKBgQDpFrdeQSoT4jXw/een7Hj3686cb9fkLEIf\na/pOOlqfGlJf7+NfqZpGBj5XxLGIJX80FFRtWTTAdgWrBmP0Nyvh48yd0KLALvyh\nmmqX/tBkkP41ASRMD+fWYh0AMhH6LmgrZtSUPKy0NvLIosH0qSbKGLIJEcXx3Pm4\nS1+eH0xKUQKBgA1hXhCsviEBQ3Hx4wAfu5OqUZmudYlF5YnQT5vpr+hQ8wb8LwQ3\nc09COGVyHqqaMt00qYyRiqfKKM8rJVjvMEwC5qI1OXzL2CIC3qJIW3wXl0PyQmjG\nYQpHuWFYuGUS4ZZGNB8O1rzLDyA3r3i6jLmaRG/09D0TM9joCr6HdtkBAoGBAIi6\n1p3nw/MeA1520uligiOMpAqIYTBr9e3QvWgeOwKRwjic09hN+T2SdAewTiP7Ov8l\n3dC3P4aWtQR6HzAnHQrJQkJhHNd3uKJjnpvC0iPsGfKl1ND5k5niu/hdZsZHarvq\n+lBqtzSP9yNStkv63dI3YliHoIIcijBdpp1u5qXBAoGBAOLrmvUKnx4NLEcauQ0e\naHndQ/6y4ie6knn1iJsJdYNJnYh9RKqDPTgpi8DbE2eb5JNkBQl0nSBMl74+MhVl\nMKBPVprkv7p3BdxoanpsncY14TUnzWIngkH21Rk0gqE3t/iJ7xnCTSv8qv3yYDj3\nL54zu6Y9GbjLgn6BtfhLHG4v\n-----END PRIVATE KEY-----\n",
		"client_email": "sa@tpc-proj.iam.gserviceaccount.com",
		"universe_domain": "tpc.example.com"
	}`)

	tests := []struct {
		name    string
		subject string
	}{
		{name: "service account impersonation"},
		{name: "domain wide delegation", subject: "admin@example.com"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ts, err := CredentialsTokenSource(context.Background(), CredentialsConfig{
				TargetPrincipal: "target@tpc-proj.iam.gserviceaccount.com",
				Scopes:          []string{"https://www.googleapis.com/auth/cloud-platform"},
				Subject:         tt.subject,
			}, option.WithCredentialsJSON(tpcSAJSON))
			if err != nil {
				// Failing immediately at creation time is also acceptable.
				if !strings.Contains(err.Error(), "universe domain") {
					t.Fatalf("got unexpected creation err: %v", err)
				}
				return
			}
			_, err = ts.Token()
			if err == nil {
				t.Fatal("Token() = nil error, want universe domain mismatch error")
			}
			if !strings.Contains(err.Error(), "universe domain") {
				t.Fatalf("Token() err = %q, want universe domain mismatch", err)
			}
		})
	}
}

func TestCredentialsTokenSource_MTLS(t *testing.T) {
	t.Run("GDU mTLS uses iamcredentials.mtls.googleapis.com", func(t *testing.T) {
		t.Setenv("GOOGLE_API_USE_MTLS_ENDPOINT", "always")
		var gotHost string
		client := &http.Client{
			Transport: RoundTripFn(func(req *http.Request) *http.Response {
				gotHost = req.URL.Host
				resp := generateAccessTokenResp{
					AccessToken: "mtls-token",
					ExpireTime:  time.Now().Add(time.Hour).Format(time.RFC3339),
				}
				b, err := json.Marshal(&resp)
				if err != nil {
					t.Fatalf("unable to marshal response: %v", err)
				}
				return &http.Response{
					StatusCode: 200,
					Body:       io.NopCloser(bytes.NewReader(b)),
					Header:     http.Header{},
				}
			}),
		}
		ts, err := CredentialsTokenSource(context.Background(), CredentialsConfig{
			TargetPrincipal: "foo@project-id.iam.gserviceaccount.com",
			Scopes:          []string{"https://www.googleapis.com/auth/cloud-platform"},
		}, option.WithHTTPClient(client))
		if err != nil {
			t.Fatalf("CredentialsTokenSource() error = %v", err)
		}
		if _, err := ts.Token(); err != nil {
			t.Fatalf("Token() error = %v", err)
		}
		if gotHost != "iamcredentials.mtls.googleapis.com" {
			t.Fatalf("request host = %q, want %q", gotHost, "iamcredentials.mtls.googleapis.com")
		}
	})

	t.Run("non-GDU mTLS fails closed", func(t *testing.T) {
		t.Setenv("GOOGLE_API_USE_MTLS_ENDPOINT", "always")
		client := &http.Client{
			Transport: RoundTripFn(func(req *http.Request) *http.Response {
				t.Fatalf("unexpected HTTP request to %s", req.URL)
				return nil
			}),
		}
		_, err := CredentialsTokenSource(context.Background(), CredentialsConfig{
			TargetPrincipal: "foo@project-id.iam.gserviceaccount.com",
			Scopes:          []string{"https://www.googleapis.com/auth/cloud-platform"},
		}, option.WithHTTPClient(client), option.WithUniverseDomain("example.com"))
		if err == nil {
			t.Fatal("CredentialsTokenSource() = nil error, want mTLS universe error")
		}
		if !strings.Contains(err.Error(), "mTLS") {
			t.Fatalf("CredentialsTokenSource() err = %q, want mTLS error", err)
		}
	})
}

type RoundTripFn func(req *http.Request) *http.Response

func (f RoundTripFn) RoundTrip(req *http.Request) (*http.Response, error) { return f(req), nil }

func TestCredentialsTokenSource_DisablesRedirects(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		b, _ := json.Marshal(generateAccessTokenResp{
			AccessToken: "leaked-token",
			ExpireTime:  time.Now().Add(time.Hour).Format(time.RFC3339),
		})
		w.WriteHeader(http.StatusOK)
		w.Write(b)
	}))
	defer target.Close()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer origin.Close()

	ts, err := CredentialsTokenSource(
		context.Background(),
		CredentialsConfig{
			TargetPrincipal: "foo@project-id.iam.gserviceaccount.com",
			Scopes:          []string{"scope"},
		},
		option.WithEndpoint(origin.URL),
		option.WithTokenSource(oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "base-token"})),
	)
	if err != nil {
		t.Fatalf("CredentialsTokenSource() = %v", err)
	}
	_, err = ts.Token()
	if err == nil {
		t.Fatal("Token() = nil error, want redirect error")
	}
	if !strings.Contains(err.Error(), "307") {
		t.Errorf("Token() err = %q, want status 307", err)
	}
	if got := targetHits.Load(); got != 0 {
		t.Errorf("target received %d requests, want 0", got)
	}
}
