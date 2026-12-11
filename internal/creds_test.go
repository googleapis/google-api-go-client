// Copyright 2017 Google LLC.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package internal

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"cloud.google.com/go/auth"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/internal/credentialstype"
	"google.golang.org/api/internal/impersonate"
)

func TestCreds_DefaultServiceAccount(t *testing.T) {
	ctx := context.Background()

	// Load a valid JSON file. No way to really test the contents; we just
	// verify that there is no error.
	ds := &DialSettings{
		CredentialsFile: "testdata/service-account.json",
		DefaultScopes:   []string{"foo"},
	}
	if _, err := Creds(ctx, ds); err != nil {
		t.Errorf("got %v, wanted no error", err)
	}

	// Load valid JSON. No way to really test the contents; we just
	// verify that there is no error.
	ds = &DialSettings{
		CredentialsJSON: []byte(validServiceAccountJSON),
		DefaultScopes:   []string{"foo"},
	}
	if _, err := Creds(ctx, ds); err != nil {
		t.Errorf("got %v, wanted no error", err)
	}
}

func TestAuthCreds_DefaultServiceAccount(t *testing.T) {
	ctx := context.Background()

	// Load a valid JSON file. No way to really test the contents; we just
	// verify that there is no error.
	ds := &DialSettings{
		CredentialsFile: "testdata/service-account.json",
		DefaultScopes:   []string{"foo"},
	}
	if _, err := AuthCreds(ctx, ds); err != nil {
		t.Errorf("got %v, wanted no error", err)
	}

	// Load valid JSON. No way to really test the contents; we just
	// verify that there is no error.
	ds = &DialSettings{
		CredentialsJSON: []byte(validServiceAccountJSON),
		DefaultScopes:   []string{"foo"},
	}
	if _, err := AuthCreds(ctx, ds); err != nil {
		t.Errorf("got %v, wanted no error", err)
	}
}

func TestCreds_JWTWithAudience(t *testing.T) {
	ctx := context.Background()

	// Load a valid JSON file. No way to really test the contents; we just
	// verify that there is no error.
	ds := &DialSettings{CredentialsFile: "testdata/service-account.json", Audiences: []string{"foo"}}
	if _, err := Creds(ctx, ds); err != nil {
		t.Errorf("got %v, wanted no error", err)
	}

	// Load valid JSON. No way to really test the contents; we just
	// verify that there is no error.
	ds = &DialSettings{CredentialsJSON: []byte(validServiceAccountJSON), Audiences: []string{"foo"}}
	if _, err := Creds(ctx, ds); err != nil {
		t.Errorf("got %v, wanted no error", err)
	}
}

func TestAuthCreds_JWTWithAudience(t *testing.T) {
	ctx := context.Background()

	// Load a valid JSON file. No way to really test the contents; we just
	// verify that there is no error.
	ds := &DialSettings{CredentialsFile: "testdata/service-account.json", Audiences: []string{"foo"}}
	if _, err := AuthCreds(ctx, ds); err != nil {
		t.Errorf("got %v, wanted no error", err)
	}

	// Load valid JSON. No way to really test the contents; we just
	// verify that there is no error.
	ds = &DialSettings{CredentialsJSON: []byte(validServiceAccountJSON), Audiences: []string{"foo"}}
	if _, err := AuthCreds(ctx, ds); err != nil {
		t.Errorf("got %v, wanted no error", err)
	}
}

func TestCreds_JWTWithScope(t *testing.T) {
	ctx := context.Background()

	// Load a valid JSON file. No way to really test the contents; we just
	// verify that there is no error.
	ds := &DialSettings{
		CredentialsFile:    "testdata/service-account.json",
		Scopes:             []string{"foo"},
		EnableJwtWithScope: true,
	}
	if _, err := Creds(ctx, ds); err != nil {
		t.Errorf("got %v, wanted no error", err)
	}

	// Load valid JSON. No way to really test the contents; we just
	// verify that there is no error.
	ds = &DialSettings{
		CredentialsJSON:    []byte(validServiceAccountJSON),
		Scopes:             []string{"foo"},
		EnableJwtWithScope: true,
	}
	if _, err := Creds(ctx, ds); err != nil {
		t.Errorf("got %v, wanted no error", err)
	}
}

func TestAuthCreds_JWTWithScope(t *testing.T) {
	ctx := context.Background()

	// Load a valid JSON file. No way to really test the contents; we just
	// verify that there is no error.
	ds := &DialSettings{
		CredentialsFile:    "testdata/service-account.json",
		Scopes:             []string{"foo"},
		EnableJwtWithScope: true,
	}
	if _, err := AuthCreds(ctx, ds); err != nil {
		t.Errorf("got %v, wanted no error", err)
	}

	// Load valid JSON. No way to really test the contents; we just
	// verify that there is no error.
	ds = &DialSettings{
		CredentialsJSON:    []byte(validServiceAccountJSON),
		Scopes:             []string{"foo"},
		EnableJwtWithScope: true,
	}
	if _, err := AuthCreds(ctx, ds); err != nil {
		t.Errorf("got %v, wanted no error", err)
	}
}

func TestCreds_JWTWithScopeAndUniverseDomain(t *testing.T) {
	ctx := context.Background()

	// Load a valid JSON file. No way to really test the contents; we just
	// verify that there is no error.
	ds := &DialSettings{
		CredentialsFile:    "testdata/service-account.json",
		Scopes:             []string{"foo"},
		EnableJwtWithScope: true,
		UniverseDomain:     "example.com",
	}
	if _, err := Creds(ctx, ds); err != nil {
		t.Errorf("got %v, wanted no error", err)
	}

	// Load valid JSON. No way to really test the contents; we just
	// verify that there is no error.
	ds = &DialSettings{
		CredentialsJSON:    []byte(validServiceAccountJSON),
		Scopes:             []string{"foo"},
		EnableJwtWithScope: true,
		UniverseDomain:     "example.com",
	}
	if _, err := Creds(ctx, ds); err != nil {
		t.Errorf("got %v, wanted no error", err)
	}
}

func TestAuthCreds_JWTWithScopeAndUniverseDomain(t *testing.T) {
	ctx := context.Background()

	// Load a valid JSON file. No way to really test the contents; we just
	// verify that there is no error.
	ds := &DialSettings{
		CredentialsFile:    "testdata/service-account.json",
		Scopes:             []string{"foo"},
		EnableJwtWithScope: true,
		UniverseDomain:     "example.com",
	}
	if _, err := AuthCreds(ctx, ds); err != nil {
		t.Errorf("got %v, wanted no error", err)
	}

	// Load valid JSON. No way to really test the contents; we just
	// verify that there is no error.
	ds = &DialSettings{
		CredentialsJSON:    []byte(validServiceAccountJSON),
		Scopes:             []string{"foo"},
		EnableJwtWithScope: true,
		UniverseDomain:     "example.com",
	}
	if _, err := AuthCreds(ctx, ds); err != nil {
		t.Errorf("got %v, wanted no error", err)
	}
}

func TestCreds_JWTWithDefaultScopes(t *testing.T) {
	ctx := context.Background()

	// Load a valid JSON file. No way to really test the contents; we just
	// verify that there is no error.
	ds := &DialSettings{
		CredentialsFile:    "testdata/service-account.json",
		DefaultScopes:      []string{"foo"},
		EnableJwtWithScope: true,
	}
	if _, err := Creds(ctx, ds); err != nil {
		t.Errorf("got %v, wanted no error", err)
	}

	// Load valid JSON. No way to really test the contents; we just
	// verify that there is no error.
	ds = &DialSettings{
		CredentialsJSON:    []byte(validServiceAccountJSON),
		DefaultScopes:      []string{"foo"},
		EnableJwtWithScope: true,
	}
	if _, err := Creds(ctx, ds); err != nil {
		t.Errorf("got %v, wanted no error", err)
	}
}

func TestAuthCreds_JWTWithDefaultScopes(t *testing.T) {
	ctx := context.Background()

	// Load a valid JSON file. No way to really test the contents; we just
	// verify that there is no error.
	ds := &DialSettings{
		CredentialsFile:    "testdata/service-account.json",
		DefaultScopes:      []string{"foo"},
		EnableJwtWithScope: true,
	}
	if _, err := AuthCreds(ctx, ds); err != nil {
		t.Errorf("got %v, wanted no error", err)
	}

	// Load valid JSON. No way to really test the contents; we just
	// verify that there is no error.
	ds = &DialSettings{
		CredentialsJSON:    []byte(validServiceAccountJSON),
		DefaultScopes:      []string{"foo"},
		EnableJwtWithScope: true,
	}
	if _, err := AuthCreds(ctx, ds); err != nil {
		t.Errorf("got %v, wanted no error", err)
	}
}

func TestCreds_JWTWithDefaultAudience(t *testing.T) {
	ctx := context.Background()

	// Load a valid JSON file. No way to really test the contents; we just
	// verify that there is no error.
	ds := &DialSettings{
		CredentialsFile: "testdata/service-account.json",
		DefaultAudience: "foo",
	}
	if _, err := Creds(ctx, ds); err != nil {
		t.Errorf("got %v, wanted no error", err)
	}

	// Load valid JSON. No way to really test the contents; we just
	// verify that there is no error.
	ds = &DialSettings{
		CredentialsJSON: []byte(validServiceAccountJSON),
		DefaultAudience: "foo",
	}
	if _, err := Creds(ctx, ds); err != nil {
		t.Errorf("got %v, wanted no error", err)
	}
}

func TestAuthCreds_JWTWithDefaultAudience(t *testing.T) {
	ctx := context.Background()

	// Load a valid JSON file. No way to really test the contents; we just
	// verify that there is no error.
	ds := &DialSettings{
		CredentialsFile: "testdata/service-account.json",
		DefaultAudience: "foo",
	}
	if _, err := AuthCreds(ctx, ds); err != nil {
		t.Errorf("got %v, wanted no error", err)
	}

	// Load valid JSON. No way to really test the contents; we just
	// verify that there is no error.
	ds = &DialSettings{
		CredentialsJSON: []byte(validServiceAccountJSON),
		DefaultAudience: "foo",
	}
	if _, err := AuthCreds(ctx, ds); err != nil {
		t.Errorf("got %v, wanted no error", err)
	}
}

func TestCreds_CredentialsFile_CredentialsJSON(t *testing.T) {
	ctx := context.Background()

	// Load a valid JSON file. No way to really test the contents; we just
	// verify that there is no error.
	ds := &DialSettings{CredentialsFile: "testdata/service-account.json", Scopes: []string{"foo"}}
	if _, err := Creds(ctx, ds); err != nil {
		t.Errorf("got %v, wanted no error", err)
	}

	// Load valid JSON. No way to really test the contents; we just
	// verify that there is no error.
	ds = &DialSettings{CredentialsJSON: []byte(validServiceAccountJSON), Scopes: []string{"foo"}}
	if _, err := Creds(ctx, ds); err != nil {
		t.Errorf("got %v, wanted no error", err)
	}
}

func TestAuthCreds_CredentialsFile_CredentialsJSON(t *testing.T) {
	ctx := context.Background()

	// Load a valid JSON file. No way to really test the contents; we just
	// verify that there is no error.
	ds := &DialSettings{CredentialsFile: "testdata/service-account.json", Scopes: []string{"foo"}}
	if _, err := AuthCreds(ctx, ds); err != nil {
		t.Errorf("got %v, wanted no error", err)
	}

	// Load valid JSON. No way to really test the contents; we just
	// verify that there is no error.
	ds = &DialSettings{CredentialsJSON: []byte(validServiceAccountJSON), Scopes: []string{"foo"}}
	if _, err := AuthCreds(ctx, ds); err != nil {
		t.Errorf("got %v, wanted no error", err)
	}
}

const validServiceAccountJSON = `{
  "type": "service_account",
  "project_id": "dumba-504",
  "private_key_id": "adsfsdd",
  "private_key": "-----BEGIN PRIVATE KEY-----\nMIIEvgIBADANBgkqhkiG9w0BAQEFAASCBKgwggSkAgEAAoIBAQDczcmZh9zhcDjd\nc+a1bcNu06QA+PGwjAZygTy9ays8qTLi4J8zWSjxgb18ZgYnv1gwVenmSBRuj+kg\nG03NPOxGmPrC/fTnZVBZpQRwBccBrPnRMvEM94egVrHKvPgqbifkyn2VR+ouWZvv\nwigR2PbjcvrSNkPE0QpLnRV0stilgCIYXR17lFrOPoiMra3N//1J0IPIFl3qZHxB\nsiejdi7zUiqLkqjYrNRHKulAGcJjqdCsNjAdjxgbRHgTjXSyuJh8bdKBgAMhetKj\nvU2OM431a9MQq77q/kvuJuCDRe6WqHs7JEFICUymTSSauANXowTUz63jfoSMMwmL\nBNcoePAZAgMBAAECggEAFxpkJe+YjbERjiBOqzybJok3/48MsOGR2iDKI3KncT8t\n7x28IqIJXe2qjy3YpoeHmXUf1mPD2YauyJh6xUcC3OcsU8NBQQXxiJOy2WrNVhBM\nilZXcPkkZIM1sqYfnEbu3ypNxhUifGuNXKKW0Tk/qfBRrLWXVSxfNKawxEdjUjua\ncknCwOBuZYkp8tTO5py5+RcoxHjAoNGaajep3yvNTIZ0WOLSjpAxLh0XCL5PRqKe\nfOrxL7ZY5Xl+yhc7/9PnVcdVOyUrry6I3byx8Yu46USLamNivZPk4xCiCe0k5OO1\nnXiU7qSLky4iiSzEd8o+0j/G8gMPZ9CF944kF60QIQKBgQDygfFrPjdYT5tpuPy+\nfpAZVnYWqLkvQHty0jmAqHucYRYVd1zpzY8zXW1JPXWSwGMSqB/Nz82v6oUw/Ovm\nRJ4+hvvUqZtUM1KJ10RUUWZDDLKoUgHp96IHarytdVy6kXZ0F2QNzW/VFTuzdKaK\n53c7Zc7iFK+4B/6XfyAumU0PSQKBgQDpFrdeQSoT4jXw/een7Hj3686cb9fkLEIf\na/pOOlqfGlJf7+NfqZpGBj5XxLGIJX80FFRtWTTAdgWrBmP0Nyvh48yd0KLALvyh\nmmqX/tBkkP41ASRMD+fWYh0AMhH6LmgrZtSUPKy0NvLIosH0qSbKGLIJEcXx3Pm4\nS1+eH0xKUQKBgA1hXhCsviEBQ3Hx4wAfu5OqUZmudYlF5YnQT5vpr+hQ8wb8LwQ3\nc09COGVyHqqaMt00qYyRiqfKKM8rJVjvMEwC5qI1OXzL2CIC3qJIW3wXl0PyQmjG\nYQpHuWFYuGUS4ZZGNB8O1rzLDyA3r3i6jLmaRG/09D0TM9joCr6HdtkBAoGBAIi6\n1p3nw/MeA1520uligiOMpAqIYTBr9e3QvWgeOwKRwjic09hN+T2SdAewTiP7Ov8l\n3dC3P4aWtQR6HzAnHQrJQkJhHNd3uKJjnpvC0iPsGfKl1ND5k5niu/hdZsZHarvq\n+lBqtzSP9yNStkv63dI3YliHoIIcijBdpp1u5qXBAoGBAOLrmvUKnx4NLEcauQ0e\naHndQ/6y4ie6knn1iJsJdYNJnYh9RKqDPTgpi8DbE2eb5JNkBQl0nSBMl74+MhVl\nMKBPVprkv7p3BdxoanpsncY14TUnzWIngkH21Rk0gqE3t/iJ7xnCTSv8qv3yYDj3\nL54zu6Y9GbjLgn6BtfhLHG4v\n-----END PRIVATE KEY-----\n",
  "client_email": "dumba-504@appspot.gserviceaccount.com",
  "client_id": "111",
  "auth_uri": "https://accounts.google.com/o/oauth2/auth",
  "token_uri": "https://accounts.google.com/o/oauth2/token",
  "auth_provider_x509_cert_url": "https://www.googleapis.com/oauth2/v1/certs",
  "client_x509_cert_url": "https://www.googleapis.com/robot/v1/metadata/x509/dumba-504%40appspot.gserviceaccount.com"
}`

func TestGetQuotaProject(t *testing.T) {
	ctx := context.Background()
	emptyCred, err := credentialsFromJSON(
		ctx,
		[]byte(validServiceAccountJSON),
		&DialSettings{
			Endpoint:      "foo.googleapis.com",
			DefaultScopes: []string{"foo"},
		},
		credentialstype.ServiceAccount)
	if err != nil {
		t.Fatalf("got %v, wanted no error", err)
	}
	quotaProjectJSON := []byte(`
{
	"type": "authorized_user",
	"quota_project_id": "foobar"
}`)

	quotaCred, err := credentialsFromJSON(
		ctx,
		[]byte(quotaProjectJSON),
		&DialSettings{
			Endpoint:      "foo.googleapis.com",
			DefaultScopes: []string{"foo"},
		},
		credentialstype.AuthorizedUser)
	if err != nil {
		t.Fatalf("got %v, wanted no error", err)
	}

	tests := []struct {
		name      string
		cred      *google.Credentials
		clientOpt string
		env       string
		want      string
	}{
		{
			name: "empty all",
			cred: nil,
			want: "",
		},
		{
			name: "empty cred",
			cred: emptyCred,
			want: "",
		},
		{
			name: "from cred",
			cred: quotaCred,
			want: "foobar",
		},
		{
			name:      "from opt",
			cred:      quotaCred,
			clientOpt: "clientopt",
			want:      "clientopt",
		},
		{
			name: "from env",
			cred: quotaCred,
			env:  "envProject",
			want: "envProject",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			oldEnv := os.Getenv(quotaProjectEnvVar)
			if tt.env != "" {
				os.Setenv(quotaProjectEnvVar, tt.env)
			}
			if want, got := tt.want, GetQuotaProject(tt.cred, tt.clientOpt); want != got {
				t.Errorf("GetQuotaProject(%v, %q): want %q, got %q", tt.cred, tt.clientOpt, want, got)
			}
			os.Setenv(quotaProjectEnvVar, oldEnv)
		})
	}
}

func TestCreds(t *testing.T) {
	tests := []struct {
		name string
		ds   *DialSettings
		want string
	}{
		{
			name: "only normal opt",
			ds: &DialSettings{
				Credentials: &google.Credentials{
					TokenSource: oauth2.StaticTokenSource(&oauth2.Token{
						AccessToken: "normal",
					}),
				},
			},
			want: "normal",
		},
		{
			name: "normal and internal creds opt",
			ds: &DialSettings{
				Credentials: &google.Credentials{
					TokenSource: oauth2.StaticTokenSource(&oauth2.Token{
						AccessToken: "normal",
					}),
				},
				InternalCredentials: &google.Credentials{
					TokenSource: oauth2.StaticTokenSource(&oauth2.Token{
						AccessToken: "internal",
					}),
				},
			},
			want: "internal",
		},
		{
			name: "only internal creds opt",
			ds: &DialSettings{
				InternalCredentials: &google.Credentials{
					TokenSource: oauth2.StaticTokenSource(&oauth2.Token{
						AccessToken: "internal",
					}),
				},
			},
			want: "internal",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			creds, err := Creds(context.Background(), tc.ds)
			if err != nil {
				t.Fatalf("got %v, want nil error", err)
			}
			if tok, _ := creds.TokenSource.Token(); tok.AccessToken != tc.want {
				t.Fatalf("tok.AccessToken = %q, want %q", tok.AccessToken, tc.want)
			}
		})
	}
}

type staticTokenProvider string

func (s staticTokenProvider) Token(context.Context) (*auth.Token, error) {
	return &auth.Token{Value: string(s)}, nil
}

func TestAuthCreds(t *testing.T) {
	tests := []struct {
		name string
		ds   *DialSettings
		want string
	}{
		{
			name: "only token source opt",
			ds: &DialSettings{
				TokenSource: oauth2.StaticTokenSource(&oauth2.Token{
					AccessToken: "token",
				}),
			},
			want: "token",
		},
		{
			name: "credentials and token source creds opt",
			ds: &DialSettings{
				TokenSource: oauth2.StaticTokenSource(&oauth2.Token{
					AccessToken: "token",
				}),
				Credentials: &google.Credentials{
					TokenSource: oauth2.StaticTokenSource(&oauth2.Token{
						AccessToken: "credentials",
					}),
				},
			},
			want: "credentials",
		},
		{
			name: "internal, credentials and token source creds opt",
			ds: &DialSettings{
				TokenSource: oauth2.StaticTokenSource(&oauth2.Token{
					AccessToken: "token",
				}),
				Credentials: &google.Credentials{
					TokenSource: oauth2.StaticTokenSource(&oauth2.Token{
						AccessToken: "credentials",
					}),
				},
				InternalCredentials: &google.Credentials{
					TokenSource: oauth2.StaticTokenSource(&oauth2.Token{
						AccessToken: "internal",
					}),
				},
			},
			want: "internal",
		},
		{
			name: "auth credentials, internal, credentials, token source creds opt",
			ds: &DialSettings{
				TokenSource: oauth2.StaticTokenSource(&oauth2.Token{
					AccessToken: "token",
				}),
				Credentials: &google.Credentials{
					TokenSource: oauth2.StaticTokenSource(&oauth2.Token{
						AccessToken: "credentials",
					}),
				},
				InternalCredentials: &google.Credentials{
					TokenSource: oauth2.StaticTokenSource(&oauth2.Token{
						AccessToken: "internal",
					}),
				},
				AuthCredentials: &auth.Credentials{
					TokenProvider: staticTokenProvider("auth credentials"),
				},
			},
			want: "auth credentials",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			creds, err := AuthCreds(ctx, tc.ds)
			if err != nil {
				t.Fatalf("got %v, want nil error", err)
			}
			if tok, _ := creds.TokenProvider.Token(ctx); tok.Value != tc.want {
				t.Fatalf("tok.AccessToken = %q, want %q", tok.Value, tc.want)
			}
		})
	}
}

func TestIsSelfSignedJWTFlow(t *testing.T) {
	tests := []struct {
		name string
		ds   *DialSettings
		want bool
	}{
		{
			name: "EnableJwtWithScope true",
			ds: &DialSettings{
				AuthCredentialsFile: "testdata/service-account.json",
				Scopes:              []string{"foo"},
				EnableJwtWithScope:  true,
			},
			want: true,
		},
		{
			name: "EnableJwtWithScope false",
			ds: &DialSettings{
				AuthCredentialsFile: "testdata/service-account.json",
				Scopes:              []string{"foo"},
				EnableJwtWithScope:  false,
			},
			want: false,
		},
		{
			name: "UniverseDomain",
			ds: &DialSettings{
				AuthCredentialsFile: "testdata/service-account.json",
				Scopes:              []string{"foo"},
				EnableJwtWithScope:  false,
				UniverseDomain:      "example.com",
			},
			want: true,
		},
		{
			name: "UniverseDomainUserAccount",
			ds: &DialSettings{
				AuthCredentialsFile: "testdata/user-account.json",
				Scopes:              []string{"foo"},
				EnableJwtWithScope:  false,
				UniverseDomain:      "example.com",
			},
			want: false,
		},
	}

	for _, tc := range tests {

		bytes, err := os.ReadFile(tc.ds.AuthCredentialsFile)
		if err != nil {
			t.Fatal(err)
		}
		isSSJ, err := isSelfSignedJWTFlow(bytes, tc.ds)
		if err != nil {
			t.Errorf("[%s]: got %v, wanted no error", tc.name, err)
		}
		if isSSJ != tc.want {
			t.Errorf("[%s]: got %t, wanted %t", tc.name, isSSJ, tc.want)
		}
	}
}

func TestNewAuth_NoAuth(t *testing.T) {
	ctx := context.Background()
	ds := &DialSettings{
		NoAuth: true,
	}
	creds, err := AuthCreds(ctx, ds)
	if err != nil {
		t.Fatalf("got %v, want nil error", err)
	}
	if creds != nil {
		t.Fatalf("got %v, want nil creds", creds)
	}
}

type roundTripFn func(*http.Request) (*http.Response, error)

func (f roundTripFn) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestCreds_ImpersonateCredentials_UniverseDomain(t *testing.T) {
	tpcSAJSON := strings.Replace(validServiceAccountJSON, `"project_id": "dumba-504",`, `"project_id": "dumba-504", "universe_domain": "example.com",`, 1)

	t.Run("routes to custom universe and preserves UniverseDomain", func(t *testing.T) {
		var gotHost string
		client := &http.Client{
			Transport: roundTripFn(func(req *http.Request) (*http.Response, error) {
				gotHost = req.URL.Host
				b, err := json.Marshal(map[string]string{
					"accessToken": "impersonated-tpc-token",
					"expireTime":  time.Now().Add(time.Hour).Format(time.RFC3339),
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
		ds := &DialSettings{
			CredentialsJSON: []byte(tpcSAJSON),
			Scopes:          []string{"https://www.googleapis.com/auth/cloud-platform"},
			UniverseDomain:  "example.com",
			ImpersonationConfig: &impersonate.Config{
				Target: "target@dumba-504.iam.gserviceaccount.com",
			},
		}
		creds, err := Creds(ctx, ds)
		if err != nil {
			t.Fatalf("Creds() error: %v", err)
		}
		ud, err := creds.GetUniverseDomain()
		if err != nil {
			t.Fatalf("creds.GetUniverseDomain() error: %v", err)
		}
		if ud != "example.com" {
			t.Fatalf("creds.GetUniverseDomain() = %q, want %q", ud, "example.com")
		}
		tok, err := creds.TokenSource.Token()
		if err != nil {
			t.Fatalf("Token() error: %v", err)
		}
		if tok.AccessToken != "impersonated-tpc-token" {
			t.Fatalf("tok.AccessToken = %q, want %q", tok.AccessToken, "impersonated-tpc-token")
		}
		if gotHost != "iamcredentials.example.com" {
			t.Fatalf("request host = %q, want %q", gotHost, "iamcredentials.example.com")
		}
	})

	t.Run("rejects universe domain mismatch", func(t *testing.T) {
		ds := &DialSettings{
			CredentialsJSON: []byte(tpcSAJSON),
			Scopes:          []string{"https://www.googleapis.com/auth/cloud-platform"},
			ImpersonationConfig: &impersonate.Config{
				Target: "target@dumba-504.iam.gserviceaccount.com",
			},
		}
		_, err := Creds(context.Background(), ds)
		if err == nil {
			t.Fatal("Creds() = nil error, want universe domain mismatch error")
		}
		if !strings.Contains(err.Error(), "universe domain") {
			t.Fatalf("Creds() err = %q, want universe domain mismatch", err)
		}
	})
}

func TestAuthCreds_CredentialTypeValidation(t *testing.T) {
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
		ds          *DialSettings
		wantErr     bool
		errContains string
	}{
		{
			name: "AuthCredentialsJSON matching ServiceAccount",
			ds: &DialSettings{
				AuthCredentialsJSON: []byte(validServiceAccountJSON),
				AuthCredentialsType: credentialstype.ServiceAccount,
				DefaultScopes:       []string{"foo"},
			},
		},
		{
			name: "AuthCredentialsFile matching ServiceAccount",
			ds: &DialSettings{
				AuthCredentialsFile: "testdata/service-account.json",
				AuthCredentialsType: credentialstype.ServiceAccount,
				DefaultScopes:       []string{"foo"},
			},
		},
		{
			name: "AuthCredentialsJSON mismatched ExternalAccount as ServiceAccount",
			ds: &DialSettings{
				AuthCredentialsJSON: externalAccountJSON,
				AuthCredentialsType: credentialstype.ServiceAccount,
				DefaultScopes:       []string{"foo"},
			},
			wantErr:     true,
			errContains: "credential type mismatch",
		},
		{
			name: "AuthCredentialsFile mismatched ExternalAccount as ServiceAccount",
			ds: &DialSettings{
				AuthCredentialsFile: extFile,
				AuthCredentialsType: credentialstype.ServiceAccount,
				DefaultScopes:       []string{"foo"},
			},
			wantErr:     true,
			errContains: "credential type mismatch",
		},
		{
			name: "AuthCredentialsFile mismatched AuthorizedUser as ServiceAccount",
			ds: &DialSettings{
				AuthCredentialsFile: "testdata/user-account.json",
				AuthCredentialsType: credentialstype.ServiceAccount,
				DefaultScopes:       []string{"foo"},
			},
			wantErr:     true,
			errContains: "credential type mismatch",
		},
		{
			name: "AuthCredentialsJSON with empty type fails closed",
			ds: &DialSettings{
				AuthCredentialsJSON: externalAccountJSON,
				AuthCredentialsType: credentialstype.Unknown,
				DefaultScopes:       []string{"foo"},
			},
			wantErr:     true,
			errContains: "credential type mismatch",
		},
		{
			name: "AuthCredentialsFile missing file",
			ds: &DialSettings{
				AuthCredentialsFile: filepath.Join(t.TempDir(), "does-not-exist.json"),
				AuthCredentialsType: credentialstype.ServiceAccount,
				DefaultScopes:       []string{"foo"},
			},
			wantErr:     true,
			errContains: "cannot read credentials file",
		},
	}

	ctx := context.Background()
	for _, tc := range tests {
		t.Run("AuthCreds/"+tc.name, func(t *testing.T) {
			_, err := AuthCreds(ctx, tc.ds)
			if tc.wantErr {
				if err == nil {
					t.Fatal("AuthCreds() = nil error, want error")
				}
				if !strings.Contains(err.Error(), tc.errContains) {
					t.Fatalf("AuthCreds() err = %q, want substring %q", err, tc.errContains)
				}
				return
			}
			if err != nil {
				t.Fatalf("AuthCreds() unexpected error: %v", err)
			}
		})
		t.Run("Creds/"+tc.name, func(t *testing.T) {
			_, err := Creds(ctx, tc.ds)
			if tc.wantErr {
				if err == nil {
					t.Fatal("Creds() = nil error, want error")
				}
				if !strings.Contains(err.Error(), tc.errContains) {
					t.Fatalf("Creds() err = %q, want substring %q", err, tc.errContains)
				}
				return
			}
			if err != nil {
				t.Fatalf("Creds() unexpected error: %v", err)
			}
		})
	}
}

func TestCustomHTTPClient_DisablesRedirects(t *testing.T) {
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

	client := customHTTPClient(&tls.Config{})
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
		t.Errorf("target received %d requests, want 0", got)
	}
}

func TestGetOAuth2Configuration_DisablesRedirects(t *testing.T) {
	t.Setenv("GOOGLE_API_USE_CLIENT_CERTIFICATE", "false")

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

	t.Run("default client disables redirects", func(t *testing.T) {
		_, client, err := GetOAuth2Configuration(context.Background(), &DialSettings{})
		if err != nil {
			t.Fatalf("GetOAuth2Configuration() = %v", err)
		}
		if client == http.DefaultClient {
			t.Fatal("GetOAuth2Configuration() returned http.DefaultClient")
		}
		resp, err := client.Get(origin.URL)
		if err != nil {
			t.Fatalf("client.Get() = %v, want nil", err)
		}
		resp.Body.Close()

		if resp.StatusCode != http.StatusFound {
			t.Errorf("got status %d, want %d", resp.StatusCode, http.StatusFound)
		}
		if got := targetHits.Load(); got != 0 {
			t.Errorf("target received %d requests, want 0", got)
		}
	})

	t.Run("custom client from context is preserved", func(t *testing.T) {
		custom := &http.Client{}
		ctx := context.WithValue(context.Background(), oauth2.HTTPClient, custom)
		_, client, err := GetOAuth2Configuration(ctx, &DialSettings{})
		if err != nil {
			t.Fatalf("GetOAuth2Configuration() = %v", err)
		}
		if client != custom {
			t.Fatalf("GetOAuth2Configuration() returned %p, want %p", client, custom)
		}
		if custom.CheckRedirect != nil {
			t.Fatal("GetOAuth2Configuration() unexpectedly modified custom client CheckRedirect")
		}
	})

	t.Run("mtls client disables redirects", func(t *testing.T) {
		t.Setenv("GOOGLE_API_USE_CLIENT_CERTIFICATE", "true")
		_, client, err := GetOAuth2Configuration(context.Background(), &DialSettings{
			ClientCertSource: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
				return &tls.Certificate{}, nil
			},
		})
		if err != nil {
			t.Fatalf("GetOAuth2Configuration() = %v", err)
		}
		resp, err := client.Get(origin.URL)
		if err != nil {
			t.Fatalf("client.Get() = %v, want nil", err)
		}
		resp.Body.Close()

		if resp.StatusCode != http.StatusFound {
			t.Errorf("got status %d, want %d", resp.StatusCode, http.StatusFound)
		}
		if got := targetHits.Load(); got != 0 {
			t.Errorf("target received %d requests, want 0", got)
		}
	})
}

func makeServiceAccountJSON(t *testing.T, universeDomain string, tokenURI *string) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(validServiceAccountJSON), &m); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if universeDomain != "" {
		m["universe_domain"] = universeDomain
	} else {
		delete(m, "universe_domain")
	}
	if tokenURI == nil {
		delete(m, "token_uri")
	} else {
		m["token_uri"] = *tokenURI
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return b
}

func failOnRequestClient(t *testing.T) *http.Client {
	t.Helper()
	return &http.Client{
		Transport: roundTripFn(func(req *http.Request) (*http.Response, error) {
			t.Errorf("unexpected outbound HTTP request to %s", req.URL.String())
			return nil, fmt.Errorf("unexpected outbound HTTP request to %s", req.URL.String())
		}),
	}
}

func TestIsSelfSignedJWTFlow_CredentialUniverseDomain(t *testing.T) {
	gduTokenURI := "https://oauth2.googleapis.com/token"
	tpcSANoTokenURI := makeServiceAccountJSON(t, "example.com", nil)
	tpcSAGDUTokenURI := makeServiceAccountJSON(t, "example.com", &gduTokenURI)
	gduSAExplicit := makeServiceAccountJSON(t, "googleapis.com", &gduTokenURI)
	gduSAImplicit := makeServiceAccountJSON(t, "", &gduTokenURI)
	tpcAuthUser := []byte(`{"type":"authorized_user","client_id":"cid","client_secret":"csec","refresh_token":"rt","universe_domain":"example.com"}`)

	tests := []struct {
		name string
		data []byte
		ds   *DialSettings
		want bool
	}{
		{
			name: "TPC SA without token_uri on GDU client",
			data: tpcSANoTokenURI,
			ds: &DialSettings{
				Scopes:             []string{"https://www.googleapis.com/auth/cloud-platform"},
				EnableJwtWithScope: false,
			},
			want: true,
		},
		{
			name: "TPC SA with GDU token_uri on GDU client",
			data: tpcSAGDUTokenURI,
			ds: &DialSettings{
				Scopes:             []string{"https://www.googleapis.com/auth/cloud-platform"},
				EnableJwtWithScope: false,
			},
			want: true,
		},
		{
			name: "TPC SA on GDU client with impersonation config",
			data: tpcSANoTokenURI,
			ds: &DialSettings{
				Scopes:              []string{"https://www.googleapis.com/auth/cloud-platform"},
				ImpersonationConfig: &impersonate.Config{Target: "target@proj.iam.gserviceaccount.com"},
			},
			want: true,
		},
		{
			name: "TPC SA on TPC client",
			data: tpcSANoTokenURI,
			ds: &DialSettings{
				Scopes:         []string{"https://www.googleapis.com/auth/cloud-platform"},
				UniverseDomain: "example.com",
			},
			want: true,
		},
		{
			name: "GDU explicit SA on GDU client",
			data: gduSAExplicit,
			ds: &DialSettings{
				Scopes:             []string{"https://www.googleapis.com/auth/cloud-platform"},
				EnableJwtWithScope: false,
			},
			want: false,
		},
		{
			name: "GDU implicit SA on TPC client stays fail-closed",
			data: gduSAImplicit,
			ds: &DialSettings{
				Scopes:             []string{"https://www.googleapis.com/auth/cloud-platform"},
				EnableJwtWithScope: false,
				UniverseDomain:     "example.com",
			},
			want: true,
		},
		{
			name: "TPC authorized_user is not self-signed JWT",
			data: tpcAuthUser,
			ds: &DialSettings{
				Scopes:         []string{"https://www.googleapis.com/auth/cloud-platform"},
				UniverseDomain: "example.com",
			},
			want: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := isSelfSignedJWTFlow(tc.data, tc.ds)
			if err != nil {
				t.Fatalf("isSelfSignedJWTFlow() error = %v", err)
			}
			if got != tc.want {
				t.Errorf("isSelfSignedJWTFlow() = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestCreds_LegacyNonGDUServiceAccount_NoTokenExchange(t *testing.T) {
	t.Setenv("GOOGLE_API_GO_EXPERIMENTAL_DISABLE_NEW_AUTH_LIB", "true")
	gduTokenURI := "https://oauth2.googleapis.com/token"

	cases := []struct {
		name string
		json []byte
	}{
		{name: "empty token_uri", json: makeServiceAccountJSON(t, "example.com", nil)},
		{name: "GDU token_uri", json: makeServiceAccountJSON(t, "example.com", &gduTokenURI)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.WithValue(context.Background(), oauth2.HTTPClient, failOnRequestClient(t))
			ds := &DialSettings{
				CredentialsJSON:    tc.json,
				Scopes:             []string{"https://www.googleapis.com/auth/cloud-platform"},
				EnableJwtWithScope: false,
			}
			creds, err := Creds(ctx, ds)
			if err != nil {
				t.Fatalf("Creds() error = %v", err)
			}
			ud, err := creds.GetUniverseDomain()
			if err != nil {
				t.Fatalf("GetUniverseDomain() error = %v", err)
			}
			if ud != "example.com" {
				t.Errorf("GetUniverseDomain() = %q, want %q", ud, "example.com")
			}
			if got := creds.UniverseDomain(); got != "example.com" {
				t.Errorf("UniverseDomain() = %q, want %q", got, "example.com")
			}
			tok, err := creds.TokenSource.Token()
			if err != nil {
				t.Fatalf("Token() error = %v", err)
			}
			if strings.Count(tok.AccessToken, ".") != 2 {
				t.Errorf("Token().AccessToken = %q, want 3-part self-signed JWT", tok.AccessToken)
			}
		})
	}

	t.Run("nil context does not panic", func(t *testing.T) {
		ds := &DialSettings{
			Scopes: []string{"https://www.googleapis.com/auth/cloud-platform"},
		}
		creds, err := credentialsFromJSON(nil, makeServiceAccountJSON(t, "example.com", nil), ds, credentialstype.Unknown)
		if err != nil {
			t.Fatalf("credentialsFromJSON(nil, ...) error = %v", err)
		}
		if ud, err := creds.GetUniverseDomain(); err != nil || ud != "example.com" {
			t.Fatalf("GetUniverseDomain() = (%q, %v), want (%q, nil)", ud, err, "example.com")
		}
	})
}

func TestCreds_NonGDUAuthorizedUserRejected(t *testing.T) {
	tpcAuthUser := []byte(`{
		"type": "authorized_user",
		"client_id": "cid",
		"client_secret": "csec",
		"refresh_token": "rt",
		"universe_domain": "example.com"
	}`)
	authUserFile := filepath.Join(t.TempDir(), "tpc-user.json")
	if err := os.WriteFile(authUserFile, tpcAuthUser, 0600); err != nil {
		t.Fatalf("os.WriteFile: %v", err)
	}
	rawOauth2Creds, err := google.CredentialsFromJSON(context.Background(), tpcAuthUser, "https://www.googleapis.com/auth/cloud-platform")
	if err != nil {
		t.Fatalf("google.CredentialsFromJSON: %v", err)
	}

	cases := []struct {
		name           string
		disableNewAuth string
		ds             *DialSettings
	}{
		{
			name:           "legacy CredentialsJSON",
			disableNewAuth: "true",
			ds:             &DialSettings{CredentialsJSON: tpcAuthUser, Scopes: []string{"foo"}},
		},
		{
			name:           "legacy CredentialsFile",
			disableNewAuth: "true",
			ds:             &DialSettings{CredentialsFile: authUserFile, Scopes: []string{"foo"}},
		},
		{
			name:           "legacy WithCredentials from oauth2/google",
			disableNewAuth: "true",
			ds:             &DialSettings{Credentials: rawOauth2Creds, Scopes: []string{"foo"}},
		},
		{
			name:           "new auth CredentialsJSON",
			disableNewAuth: "false",
			ds:             &DialSettings{EnableNewAuthLibrary: true, CredentialsJSON: tpcAuthUser, Scopes: []string{"foo"}},
		},
		{
			name:           "new auth AuthCredentialsJSON",
			disableNewAuth: "false",
			ds:             &DialSettings{AuthCredentialsJSON: tpcAuthUser, AuthCredentialsType: credentialstype.AuthorizedUser, Scopes: []string{"foo"}},
		},
		{
			name:           "new auth WithCredentials from oauth2/google",
			disableNewAuth: "false",
			ds:             &DialSettings{EnableNewAuthLibrary: true, Credentials: rawOauth2Creds, Scopes: []string{"foo"}},
		},
	}

	for _, tc := range cases {
		t.Run("Creds/"+tc.name, func(t *testing.T) {
			t.Setenv("GOOGLE_API_GO_EXPERIMENTAL_DISABLE_NEW_AUTH_LIB", tc.disableNewAuth)
			ctx := context.WithValue(context.Background(), oauth2.HTTPClient, failOnRequestClient(t))
			if _, err := Creds(ctx, tc.ds); err == nil || !strings.Contains(err.Error(), "authorized_user") {
				t.Fatalf("Creds() err = %v, want authorized_user universe error", err)
			}
		})
		t.Run("AuthCreds/"+tc.name, func(t *testing.T) {
			t.Setenv("GOOGLE_API_GO_EXPERIMENTAL_DISABLE_NEW_AUTH_LIB", tc.disableNewAuth)
			ctx := context.WithValue(context.Background(), oauth2.HTTPClient, failOnRequestClient(t))
			if _, err := AuthCreds(ctx, tc.ds); err == nil || !strings.Contains(err.Error(), "authorized_user") {
				t.Fatalf("AuthCreds() err = %v, want authorized_user universe error", err)
			}
		})
	}
}

func TestCreds_GDCHEmptyTokenURIRejected(t *testing.T) {
	t.Setenv("GOOGLE_API_GO_EXPERIMENTAL_DISABLE_NEW_AUTH_LIB", "true")
	gdchJSON := []byte(`{
		"type": "gdch_service_account",
		"project": "proj",
		"name": "sa",
		"private_key_id": "kid",
		"private_key": "fake"
	}`)
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient, failOnRequestClient(t))
	if _, err := Creds(ctx, &DialSettings{CredentialsJSON: gdchJSON, Scopes: []string{"foo"}}); err == nil || !strings.Contains(err.Error(), "token_uri") {
		t.Fatalf("Creds() err = %v, want missing token_uri error", err)
	}
	rawCreds, err := google.CredentialsFromJSON(ctx, gdchJSON, "foo")
	if err != nil {
		t.Fatalf("google.CredentialsFromJSON: %v", err)
	}
	if _, err := SanitizeOauth2Credentials(ctx, rawCreds, &DialSettings{Scopes: []string{"foo"}}); err == nil || !strings.Contains(err.Error(), "token_uri") {
		t.Fatalf("SanitizeOauth2Credentials() err = %v, want missing token_uri error", err)
	}
}

func TestCreds_LegacyImpersonatedServiceAccount_NonGDU(t *testing.T) {
	t.Setenv("GOOGLE_API_GO_EXPERIMENTAL_DISABLE_NEW_AUTH_LIB", "true")

	cases := []struct {
		name       string
		sourceJSON []byte
	}{
		{
			name:       "TPC source SA without token_uri",
			sourceJSON: makeServiceAccountJSON(t, "example.com", nil),
		},
		{
			name:       "outer TPC impersonated SA with source SA omitting universe_domain",
			sourceJSON: makeServiceAccountJSON(t, "", nil),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			impJSON, err := json.Marshal(map[string]any{
				"type":                              "impersonated_service_account",
				"universe_domain":                   "example.com",
				"service_account_impersonation_url": "https://iamcredentials.example.com/v1/projects/-/serviceAccounts/target@proj.iam.gserviceaccount.com:generateAccessToken",
				"source_credentials":                json.RawMessage(tc.sourceJSON),
			})
			if err != nil {
				t.Fatalf("json.Marshal: %v", err)
			}

			var gotHost, gotAuth string
			client := &http.Client{
				Transport: roundTripFn(func(req *http.Request) (*http.Response, error) {
					if strings.Contains(req.URL.Host, "googleapis.com") {
						t.Fatalf("unexpected request to GDU host %q", req.URL.Host)
					}
					gotHost = req.URL.Host
					gotAuth = req.Header.Get("Authorization")
					body, _ := json.Marshal(map[string]string{
						"accessToken": "imp-tpc-token",
						"expireTime":  time.Now().Add(time.Hour).Format(time.RFC3339),
					})
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(bytes.NewReader(body)),
						Header:     http.Header{"Content-Type": []string{"application/json"}},
					}, nil
				}),
			}
			ctx := context.WithValue(context.Background(), oauth2.HTTPClient, client)
			creds, err := Creds(ctx, &DialSettings{
				CredentialsJSON: impJSON,
				Scopes:          []string{"https://www.googleapis.com/auth/cloud-platform"},
			})
			if err != nil {
				t.Fatalf("Creds() error = %v", err)
			}
			if ud, err := creds.GetUniverseDomain(); err != nil || ud != "example.com" {
				t.Fatalf("GetUniverseDomain() = (%q, %v), want (%q, nil)", ud, err, "example.com")
			}
			tok, err := creds.TokenSource.Token()
			if err != nil {
				t.Fatalf("Token() error = %v", err)
			}
			if tok.AccessToken != "imp-tpc-token" {
				t.Errorf("tok.AccessToken = %q, want %q", tok.AccessToken, "imp-tpc-token")
			}
			if gotHost != "iamcredentials.example.com" {
				t.Errorf("request host = %q, want %q", gotHost, "iamcredentials.example.com")
			}
			if !strings.HasPrefix(gotAuth, "Bearer ") || strings.Count(strings.TrimPrefix(gotAuth, "Bearer "), ".") != 2 {
				t.Errorf("Authorization header = %q, want Bearer self-signed JWT", gotAuth)
			}
		})
	}

	t.Run("nested non-GDU authorized_user is rejected", func(t *testing.T) {
		impJSON := []byte(`{
			"type": "impersonated_service_account",
			"universe_domain": "example.com",
			"service_account_impersonation_url": "https://iamcredentials.example.com/v1/projects/-/serviceAccounts/target@proj.iam.gserviceaccount.com:generateAccessToken",
			"source_credentials": {
				"type": "authorized_user",
				"client_id": "cid",
				"client_secret": "csec",
				"refresh_token": "rt",
				"universe_domain": "example.com"
			}
		}`)
		ctx := context.WithValue(context.Background(), oauth2.HTTPClient, failOnRequestClient(t))
		if _, err := Creds(ctx, &DialSettings{CredentialsJSON: impJSON, Scopes: []string{"foo"}}); err == nil || !strings.Contains(err.Error(), "authorized_user") {
			t.Fatalf("Creds() err = %v, want authorized_user error", err)
		}
	})
}

func TestSanitizeOauth2Credentials(t *testing.T) {
	tpcSA := makeServiceAccountJSON(t, "example.com", nil)

	t.Run("TPC SA from oauth2/google switches to self-signed JWT with scopes", func(t *testing.T) {
		ctx := context.WithValue(context.Background(), oauth2.HTTPClient, failOnRequestClient(t))
		raw, err := google.CredentialsFromJSON(ctx, tpcSA, "https://www.googleapis.com/auth/cloud-platform")
		if err != nil {
			t.Fatalf("google.CredentialsFromJSON: %v", err)
		}
		sanitized, err := SanitizeOauth2Credentials(ctx, raw, &DialSettings{
			Scopes: []string{"https://www.googleapis.com/auth/cloud-platform"},
		})
		if err != nil {
			t.Fatalf("SanitizeOauth2Credentials() error = %v", err)
		}
		if ud, err := sanitized.GetUniverseDomain(); err != nil || ud != "example.com" {
			t.Fatalf("GetUniverseDomain() = (%q, %v), want (%q, nil)", ud, err, "example.com")
		}
		tok, err := sanitized.TokenSource.Token()
		if err != nil {
			t.Fatalf("Token() error = %v", err)
		}
		if strings.Count(tok.AccessToken, ".") != 2 {
			t.Errorf("tok.AccessToken = %q, want 3-part JWT", tok.AccessToken)
		}
	})

	t.Run("TPC SA from oauth2/google without scopes fails closed without network", func(t *testing.T) {
		ctx := context.WithValue(context.Background(), oauth2.HTTPClient, failOnRequestClient(t))
		raw, err := google.CredentialsFromJSON(ctx, tpcSA, "https://www.googleapis.com/auth/cloud-platform")
		if err != nil {
			t.Fatalf("google.CredentialsFromJSON: %v", err)
		}
		sanitized, err := SanitizeOauth2Credentials(ctx, raw, &DialSettings{})
		if err != nil {
			t.Fatalf("SanitizeOauth2Credentials() error = %v", err)
		}
		if ud, err := sanitized.GetUniverseDomain(); err != nil || ud != "example.com" {
			t.Fatalf("GetUniverseDomain() = (%q, %v), want (%q, nil)", ud, err, "example.com")
		}
		if _, err := sanitized.TokenSource.Token(); err == nil || !strings.Contains(err.Error(), "non-default universe domain") {
			t.Fatalf("Token() err = %v, want fail-closed error", err)
		}
	})

	t.Run("SA with CredentialsParams.UniverseDomain override switches to self-signed JWT", func(t *testing.T) {
		ctx := context.WithValue(context.Background(), oauth2.HTTPClient, failOnRequestClient(t))
		gduSA := makeServiceAccountJSON(t, "", nil)
		raw, err := google.CredentialsFromJSONWithParams(ctx, gduSA, google.CredentialsParams{
			Scopes:         []string{"https://www.googleapis.com/auth/cloud-platform"},
			UniverseDomain: "example.com",
		})
		if err != nil {
			t.Fatalf("google.CredentialsFromJSONWithParams: %v", err)
		}
		sanitized, err := SanitizeOauth2Credentials(ctx, raw, &DialSettings{
			Scopes: []string{"https://www.googleapis.com/auth/cloud-platform"},
		})
		if err != nil {
			t.Fatalf("SanitizeOauth2Credentials() error = %v", err)
		}
		if ud, err := sanitized.GetUniverseDomain(); err != nil || ud != "example.com" {
			t.Fatalf("GetUniverseDomain() = (%q, %v), want (%q, nil)", ud, err, "example.com")
		}
		tok, err := sanitized.TokenSource.Token()
		if err != nil {
			t.Fatalf("Token() error = %v", err)
		}
		if strings.Count(tok.AccessToken, ".") != 2 {
			t.Errorf("tok.AccessToken = %q, want 3-part JWT", tok.AccessToken)
		}
	})

	t.Run("client_credentials preserves top-level universe_domain", func(t *testing.T) {
		clientCredsJSON := []byte(`{
			"universe_domain": "example.com",
			"installed": {
				"client_id": "cid",
				"client_secret": "csec",
				"auth_uri": "https://accounts.example.com/o/oauth2/auth",
				"token_uri": "https://oauth2.example.com/token",
				"redirect_uris": ["http://localhost"]
			}
		}`)
		raw, err := google.CredentialsFromJSON(context.Background(), clientCredsJSON, "foo")
		if err != nil {
			t.Fatalf("google.CredentialsFromJSON: %v", err)
		}
		sanitized, err := SanitizeOauth2Credentials(context.Background(), raw, &DialSettings{})
		if err != nil {
			t.Fatalf("SanitizeOauth2Credentials() error = %v", err)
		}
		if ud, err := sanitized.GetUniverseDomain(); err != nil || ud != "example.com" {
			t.Fatalf("GetUniverseDomain() = (%q, %v), want (%q, nil)", ud, err, "example.com")
		}
		if got := sanitized.UniverseDomain(); got != "example.com" {
			t.Fatalf("UniverseDomain() = %q, want %q", got, "example.com")
		}
	})

	t.Run("impersonated SA from oauth2/google disables redirects on default client", func(t *testing.T) {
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

		impJSON, err := json.Marshal(map[string]any{
			"type":                              "impersonated_service_account",
			"universe_domain":                   "example.com",
			"service_account_impersonation_url": origin.URL,
			"source_credentials":                json.RawMessage(tpcSA),
		})
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		raw, err := google.CredentialsFromJSON(context.Background(), impJSON, "https://www.googleapis.com/auth/cloud-platform")
		if err != nil {
			t.Fatalf("google.CredentialsFromJSON: %v", err)
		}
		sanitized, err := SanitizeOauth2Credentials(context.Background(), raw, &DialSettings{
			Scopes: []string{"https://www.googleapis.com/auth/cloud-platform"},
		})
		if err != nil {
			t.Fatalf("SanitizeOauth2Credentials() error = %v", err)
		}
		if _, err := sanitized.TokenSource.Token(); err == nil {
			t.Fatal("Token() = nil error on redirect, want error")
		}
		if got := targetHits.Load(); got != 0 {
			t.Errorf("redirect target received %d requests, want 0", got)
		}
	})
}
