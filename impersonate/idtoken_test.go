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
	"testing"

	"google.golang.org/api/option"
)

func TestIDTokenSource(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name            string
		aud             string
		targetPrincipal string
		opts            []option.ClientOption
		envUD           string
		wantErr         bool
		wantHost        string
		wantPath        string
	}{
		{
			name:            "missing aud",
			targetPrincipal: "foo@project-id.iam.gserviceaccount.com",
			wantErr:         true,
		},
		{
			name:    "missing targetPrincipal",
			aud:     "http://example.com/",
			wantErr: true,
		},
		{
			name:            "works",
			aud:             "http://example.com/",
			targetPrincipal: "foo@project-id.iam.gserviceaccount.com",
			wantErr:         false,
			wantHost:        "iamcredentials.googleapis.com",
			wantPath:        "/v1/projects/-/serviceAccounts/foo@project-id.iam.gserviceaccount.com:generateIdToken",
		},
		{
			name:            "custom universe domain option",
			aud:             "http://example.com/",
			targetPrincipal: "foo@project-id.iam.gserviceaccount.com",
			opts:            []option.ClientOption{option.WithUniverseDomain("example.com")},
			wantErr:         false,
			wantHost:        "iamcredentials.example.com",
			wantPath:        "/v1/projects/-/serviceAccounts/foo@project-id.iam.gserviceaccount.com:generateIdToken",
		},
		{
			name:            "custom universe domain env",
			aud:             "http://example.com/",
			targetPrincipal: "foo@project-id.iam.gserviceaccount.com",
			envUD:           "env.example.com",
			wantErr:         false,
			wantHost:        "iamcredentials.env.example.com",
			wantPath:        "/v1/projects/-/serviceAccounts/foo@project-id.iam.gserviceaccount.com:generateIdToken",
		},
		{
			name:            "custom endpoint with trailing slash",
			aud:             "http://example.com/",
			targetPrincipal: "foo@project-id.iam.gserviceaccount.com",
			opts:            []option.ClientOption{option.WithEndpoint("https://custom.iamcredentials.local/")},
			wantErr:         false,
			wantHost:        "custom.iamcredentials.local",
			wantPath:        "/v1/projects/-/serviceAccounts/foo@project-id.iam.gserviceaccount.com:generateIdToken",
		},
	}

	for _, tt := range tests {
		name := tt.name
		t.Run(name, func(t *testing.T) {
			if tt.envUD != "" {
				t.Setenv("GOOGLE_CLOUD_UNIVERSE_DOMAIN", tt.envUD)
			}
			idTok := "id-token"
			var gotHost, gotPath string
			client := &http.Client{
				Transport: RoundTripFn(func(req *http.Request) *http.Response {
					gotHost = req.URL.Host
					gotPath = req.URL.Path
					resp := generateIDTokenResponse{
						Token: idTok,
					}
					b, err := json.Marshal(&resp)
					if err != nil {
						t.Fatalf("unable to marshal response: %v", err)
					}
					return &http.Response{
						StatusCode: 200,
						Body:       io.NopCloser(bytes.NewReader(b)),
						Header:     make(http.Header),
					}
				}),
			}
			opts := append([]option.ClientOption{option.WithHTTPClient(client)}, tt.opts...)
			ts, err := IDTokenSource(ctx, IDTokenConfig{
				Audience:        tt.aud,
				TargetPrincipal: tt.targetPrincipal,
			}, opts...)
			if tt.wantErr && err != nil {
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			tok, err := ts.Token()
			if err != nil {
				t.Fatal(err)
			}
			if tok.AccessToken != idTok {
				t.Fatalf("got %q, want %q", tok.AccessToken, idTok)
			}
			if tt.wantHost != "" && gotHost != tt.wantHost {
				t.Fatalf("request host: got %q, want %q", gotHost, tt.wantHost)
			}
			if tt.wantPath != "" && gotPath != tt.wantPath {
				t.Fatalf("request path: got %q, want %q", gotPath, tt.wantPath)
			}
		})
	}
}
