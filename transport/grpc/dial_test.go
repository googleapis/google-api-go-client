// Copyright 2016 Google LLC.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package grpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/auth/grpctransport"
	"cloud.google.com/go/compute/metadata"
	"github.com/google/go-cmp/cmp"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"golang.org/x/time/rate"
	"google.golang.org/api/internal"
	"google.golang.org/api/internal/credentialstype"
	"google.golang.org/grpc"
	grpccreds "google.golang.org/grpc/credentials"
)

func TestDial(t *testing.T) {
	oldDialContext := dialContext
	// Replace package var in order to assert DialContext args.
	dialContext = func(ctxGot context.Context, target string, opts ...grpc.DialOption) (conn *grpc.ClientConn, err error) {
		if len(opts) != 3 {
			t.Fatalf("got: %d, want: 3", len(opts))
		}
		return nil, nil
	}
	defer func() {
		dialContext = oldDialContext
	}()

	var o internal.DialSettings
	dial(context.Background(), false, &o)
}

func TestDialPoolNewAuthDialOptions(t *testing.T) {
	oldDialContextNewAuth := dialContextNewAuth
	var wantNumOpts int
	var universeDomain string
	var wantInterconnect bool
	// Replace package var in order to assert DialContext args.
	dialContextNewAuth = func(ctx context.Context, secure bool, opts *grpctransport.Options) (grpctransport.GRPCClientConnPool, error) {
		if len(opts.GRPCDialOpts) != wantNumOpts {
			t.Fatalf("got: %d, want: %d", len(opts.GRPCDialOpts), wantNumOpts)
		}
		if opts.UniverseDomain != universeDomain {
			t.Fatalf("got: %q, want: %q", opts.UniverseDomain, universeDomain)
		}
		if opts.InternalOptions == nil || opts.InternalOptions.EnableDirectPathXdsOverInterconnect != wantInterconnect {
			t.Fatalf("got EnableDirectPathXdsOverInterconnect: %v, want: %v", opts.InternalOptions.EnableDirectPathXdsOverInterconnect, wantInterconnect)
		}
		return nil, nil
	}
	defer func() {
		dialContextNewAuth = oldDialContextNewAuth
	}()

	for _, testcase := range []struct {
		name        string
		ds          *internal.DialSettings
		wantNumOpts int
	}{
		{
			name:        "no dial options",
			ds:          &internal.DialSettings{},
			wantNumOpts: 0,
		},
		{
			name: "with user agent",
			ds: &internal.DialSettings{
				UserAgent: "test",
			},
			wantNumOpts: 1,
		},
		{
			name: "universe domain",
			ds: &internal.DialSettings{
				UniverseDomain: "example.com",
			},
			wantNumOpts: 0,
		},
		{
			name: "enable direct path xds over interconnect",
			ds: &internal.DialSettings{
				EnableDirectPathXdsOverInterconnect: true,
			},
			wantNumOpts: 0,
		},
	} {
		t.Run(testcase.name, func(t *testing.T) {
			wantNumOpts = testcase.wantNumOpts
			universeDomain = testcase.ds.GetUniverseDomain()
			wantInterconnect = testcase.ds.EnableDirectPathXdsOverInterconnect
			dialPoolNewAuth(context.Background(), false, 1, testcase.ds)
		})
	}
}

func TestPrepareDialOptsNewAuth(t *testing.T) {
	for _, testcase := range []struct {
		name        string
		ds          *internal.DialSettings
		wantNumOpts int
	}{
		{
			name:        "empty",
			ds:          &internal.DialSettings{},
			wantNumOpts: 0,
		},
		{
			name: "user agent",
			ds: &internal.DialSettings{
				UserAgent: "test",
			},
			wantNumOpts: 1,
		},
	} {
		t.Run(testcase.name, func(t *testing.T) {
			got := prepareDialOptsNewAuth(testcase.ds)
			if len(got) != testcase.wantNumOpts {
				t.Fatalf("got %d options, want %d options", len(got), testcase.wantNumOpts)
			}
		})
	}
}

func TestCheckDirectPathEndPoint(t *testing.T) {
	for _, testcase := range []struct {
		name     string
		endpoint string
		want     bool
	}{
		{
			name:     "empty endpoint are disallowed",
			endpoint: "",
			want:     false,
		},
		{
			name:     "dns schemes are allowed",
			endpoint: "dns:///foo",
			want:     true,
		},
		{
			name:     "host without no prefix are allowed",
			endpoint: "foo",
			want:     true,
		},
		{
			name:     "host with port are allowed",
			endpoint: "foo:1234",
			want:     true,
		},
		{
			name:     "non-dns schemes are disallowed",
			endpoint: "https://foo",
			want:     false,
		},
	} {
		t.Run(testcase.name, func(t *testing.T) {
			if got := checkDirectPathEndPoint(testcase.endpoint); got != testcase.want {
				t.Fatalf("got %v, want %v", got, testcase.want)
			}
		})
	}
}

func TestLogDirectPathMisconfigAttrempDirectPathNotSet(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}
	t.Setenv(disableDirectPath, "")
	t.Setenv("GOOGLE_CLOUD_UNIVERSE_DOMAIN", "")
	o := &internal.DialSettings{}
	o.EnableDirectPathXds = true

	endpoint := "abc.googleapis.com"

	creds, err := internal.Creds(context.Context(context.Background()), o)
	if err != nil {
		t.Fatalf("failed to create creds")
	}

	buf := bytes.Buffer{}
	origOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	reason, _ := canUseDirectPath(t.Context(), endpoint, creds, o)
	logDirectPathMisconfig(o, reason)

	wantedLog := "WARNING: DirectPath is misconfigured. Please set the EnableDirectPath option along with the EnableDirectPathXds option."
	if !strings.Contains(buf.String(), wantedLog) {
		t.Fatalf("got: %v, want: %v", buf.String(), wantedLog)
	}

}

func TestLogDirectPathMisconfigWrongCredential(t *testing.T) {
	t.Setenv(disableDirectPath, "")
	t.Setenv("GOOGLE_CLOUD_UNIVERSE_DOMAIN", "")
	o := &internal.DialSettings{}
	o.EnableDirectPath = true
	o.EnableDirectPathXds = true

	endpoint := "abc.googleapis.com"

	creds := &google.Credentials{}

	buf := bytes.Buffer{}
	origOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	reason, _ := canUseDirectPath(t.Context(), endpoint, creds, o)
	logDirectPathMisconfig(o, reason)

	wantedLog := "WARNING: DirectPath is misconfigured. Please make sure the token source is fetched from GCE metadata server and the default service account is used."
	if !strings.Contains(buf.String(), wantedLog) {
		t.Fatalf("got: %v, want: %v", buf.String(), wantedLog)
	}

}

func TestLogDirectPathMisconfigNotOnGCE(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}
	t.Setenv(disableDirectPath, "")
	t.Setenv("GOOGLE_CLOUD_UNIVERSE_DOMAIN", "")
	o := &internal.DialSettings{}
	o.EnableDirectPath = true
	o.EnableDirectPathXds = true

	endpoint := "abc.googleapis.com"

	creds, err := internal.Creds(context.Context(context.Background()), o)
	if err != nil {
		t.Fatalf("failed to create creds")
	}

	buf := bytes.Buffer{}
	origOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	reason, _ := canUseDirectPath(t.Context(), endpoint, creds, o)
	logDirectPathMisconfig(o, reason)

	if !metadata.OnGCE() {
		wantedLog := "WARNING: DirectPath is misconfigured. DirectPath is only available in a GCE environment."
		if !strings.Contains(buf.String(), wantedLog) {
			t.Fatalf("got: %v, want: %v", buf.String(), wantedLog)
		}
	}

}

func TestGRPCAPIKey_GetRequestMetadata(t *testing.T) {
	for _, test := range []struct {
		apiKey string
		reason string
	}{
		{
			apiKey: "MY_API_KEY",
			reason: "MY_REQUEST_REASON",
		},
	} {
		ts := grpcAPIKey{
			apiKey:        test.apiKey,
			requestReason: test.reason,
		}
		got, err := ts.GetRequestMetadata(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]string{
			"X-goog-api-key":        ts.apiKey,
			"X-goog-request-reason": ts.requestReason,
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("mismatch (-want +got):\n%s", diff)
		}
	}
}

type fakeComputeTokenSource struct {
	extra map[string]any
}

func (f fakeComputeTokenSource) Token() (*oauth2.Token, error) {
	tok := &oauth2.Token{AccessToken: "fake-token"}
	if f.extra != nil {
		tok = tok.WithExtra(f.extra)
	}
	return tok, nil
}

func defaultComputeTokenSource() oauth2.TokenSource {
	return fakeComputeTokenSource{
		extra: map[string]any{
			"oauth2.google.tokenSource":    "compute-metadata",
			"oauth2.google.serviceAccount": "default",
		},
	}
}

func nonComputeTokenSource() oauth2.TokenSource {
	return fakeComputeTokenSource{}
}

func stubGCEState(t *testing.T, gce bool, mdsUD string, mdsErr error) {
	t.Helper()
	origOnGCE := onGCE
	origMDS := metadataUniverseDomain
	onGCE = func() bool { return gce }
	metadataUniverseDomain = func(context.Context) (string, error) {
		return mdsUD, mdsErr
	}
	t.Cleanup(func() {
		onGCE = origOnGCE
		metadataUniverseDomain = origMDS
	})
}

func TestHasUniverseDomainHost(t *testing.T) {
	tests := []struct {
		name           string
		endpoint       string
		universeDomain string
		want           bool
	}{
		{
			name:           "host_with_port",
			endpoint:       "storage.googleapis.com:443",
			universeDomain: "googleapis.com",
			want:           true,
		},
		{
			name:           "host_without_port",
			endpoint:       "storage.googleapis.com",
			universeDomain: "googleapis.com",
			want:           true,
		},
		{
			name:           "exact_universe_domain_with_port",
			endpoint:       "googleapis.com:443",
			universeDomain: "googleapis.com",
			want:           true,
		},
		{
			name:           "exact_universe_domain",
			endpoint:       "googleapis.com",
			universeDomain: "googleapis.com",
			want:           true,
		},
		{
			name:           "sandbox_subdomain",
			endpoint:       "storage-preprod.sandbox.googleapis.com:443",
			universeDomain: "googleapis.com",
			want:           true,
		},
		{
			name:           "dns_scheme_with_port",
			endpoint:       "dns:///storage.googleapis.com:443",
			universeDomain: "googleapis.com",
			want:           true,
		},
		{
			name:           "dns_scheme_without_port",
			endpoint:       "dns:///storage.googleapis.com",
			universeDomain: "googleapis.com",
			want:           true,
		},
		{
			name:           "uppercase_host",
			endpoint:       "STORAGE.GOOGLEAPIS.COM:443",
			universeDomain: "googleapis.com",
			want:           true,
		},
		{
			name:           "tpc_endpoint",
			endpoint:       "storage.example.com:443",
			universeDomain: "googleapis.com",
			want:           false,
		},
		{
			name:           "tpc_dns_endpoint",
			endpoint:       "dns:///storage.example.com:443",
			universeDomain: "googleapis.com",
			want:           false,
		},
		{
			name:           "lookalike_suffix_domain",
			endpoint:       "storage.googleapis.com.evil.com:443",
			universeDomain: "googleapis.com",
			want:           false,
		},
		{
			name:           "missing_dot_boundary",
			endpoint:       "evilgoogleapis.com:443",
			universeDomain: "googleapis.com",
			want:           false,
		},
		{
			name:           "leading_dot",
			endpoint:       ".googleapis.com:443",
			universeDomain: "googleapis.com",
			want:           false,
		},
		{
			name:           "empty_label",
			endpoint:       "foo..googleapis.com:443",
			universeDomain: "googleapis.com",
			want:           false,
		},
		{
			name:           "userinfo_smuggling",
			endpoint:       "evil.com@storage.googleapis.com:443",
			universeDomain: "googleapis.com",
			want:           false,
		},
		{
			name:           "dns_userinfo_smuggling",
			endpoint:       "dns:///evil.com@storage.googleapis.com:443",
			universeDomain: "googleapis.com",
			want:           false,
		},
		{
			name:           "path_smuggling",
			endpoint:       "evil.com/storage.googleapis.com:443",
			universeDomain: "googleapis.com",
			want:           false,
		},
		{
			name:           "dns_custom_authority",
			endpoint:       "dns://8.8.8.8/storage.googleapis.com:443",
			universeDomain: "googleapis.com",
			want:           false,
		},
		{
			name:           "https_scheme",
			endpoint:       "https://storage.googleapis.com:443",
			universeDomain: "googleapis.com",
			want:           false,
		},
		{
			name:           "query_string",
			endpoint:       "storage.googleapis.com:443?foo=bar",
			universeDomain: "googleapis.com",
			want:           false,
		},
		{
			name:           "localhost",
			endpoint:       "localhost:8080",
			universeDomain: "googleapis.com",
			want:           false,
		},
		{
			name:           "ipv4_loopback",
			endpoint:       "127.0.0.1:8080",
			universeDomain: "googleapis.com",
			want:           false,
		},
		{
			name:           "ipv6_loopback",
			endpoint:       "[::1]:8080",
			universeDomain: "googleapis.com",
			want:           false,
		},
		{
			name:           "empty_endpoint",
			endpoint:       "",
			universeDomain: "googleapis.com",
			want:           false,
		},
		{
			name:           "empty_dns_target",
			endpoint:       "dns:///",
			universeDomain: "googleapis.com",
			want:           false,
		},
		{
			name:           "empty_universe_domain",
			endpoint:       "storage.googleapis.com:443",
			universeDomain: "",
			want:           false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := hasUniverseDomainHost(tc.endpoint, tc.universeDomain); got != tc.want {
				t.Errorf("hasUniverseDomainHost(%q, %q) = %v, want %v", tc.endpoint, tc.universeDomain, got, tc.want)
			}
		})
	}
}

func TestIsDirectPathEnabled(t *testing.T) {
	tests := []struct {
		name       string
		endpoint   string
		settings   *internal.DialSettings
		disableEnv string
		udEnv      string
		want       bool
	}{
		{
			name:     "gdu_default_endpoint",
			endpoint: "storage.googleapis.com:443",
			settings: &internal.DialSettings{EnableDirectPath: true},
			want:     true,
		},
		{
			name:     "gdu_dns_endpoint",
			endpoint: "dns:///storage.googleapis.com:443",
			settings: &internal.DialSettings{EnableDirectPath: true},
			want:     true,
		},
		{
			name:     "gdu_explicit_universe_domain",
			endpoint: "storage.googleapis.com:443",
			settings: &internal.DialSettings{
				EnableDirectPath: true,
				UniverseDomain:   "googleapis.com",
			},
			want: true,
		},
		{
			name:     "direct_path_disabled_in_settings",
			endpoint: "storage.googleapis.com:443",
			settings: &internal.DialSettings{},
			want:     false,
		},
		{
			name:     "nil_settings",
			endpoint: "storage.googleapis.com:443",
			want:     false,
		},
		{
			name:       "disabled_by_env",
			endpoint:   "storage.googleapis.com:443",
			settings:   &internal.DialSettings{EnableDirectPath: true},
			disableEnv: "true",
			want:       false,
		},
		{
			name:     "non_gdu_universe_domain_option",
			endpoint: "storage.googleapis.com:443",
			settings: &internal.DialSettings{
				EnableDirectPath: true,
				UniverseDomain:   "example.com",
			},
			want: false,
		},
		{
			name:     "non_gdu_universe_domain_env",
			endpoint: "storage.googleapis.com:443",
			settings: &internal.DialSettings{EnableDirectPath: true},
			udEnv:    "example.com",
			want:     false,
		},
		{
			name:     "non_gdu_endpoint_without_universe_domain",
			endpoint: "storage.example.com:443",
			settings: &internal.DialSettings{EnableDirectPath: true},
			want:     false,
		},
		{
			name:     "non_gdu_dns_endpoint_without_universe_domain",
			endpoint: "dns:///storage.example.com:443",
			settings: &internal.DialSettings{EnableDirectPath: true},
			want:     false,
		},
		{
			name:     "lookalike_endpoint",
			endpoint: "storage.googleapis.com.evil.com:443",
			settings: &internal.DialSettings{EnableDirectPath: true},
			want:     false,
		},
		{
			name:     "non_dns_scheme",
			endpoint: "https://storage.googleapis.com:443",
			settings: &internal.DialSettings{EnableDirectPath: true},
			want:     false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(disableDirectPath, tc.disableEnv)
			t.Setenv("GOOGLE_CLOUD_UNIVERSE_DOMAIN", tc.udEnv)

			if got := isDirectPathEnabled(tc.endpoint, tc.settings); got != tc.want {
				t.Errorf("isDirectPathEnabled(%q, %+v) = %v, want %v", tc.endpoint, tc.settings, got, tc.want)
			}
		})
	}
}

func TestCanUseDirectPath(t *testing.T) {
	tests := []struct {
		name       string
		endpoint   string
		settings   *internal.DialSettings
		creds      *google.Credentials
		disableEnv string
		udEnv      string
		gce        bool
		mdsUD      string
		mdsErr     error
		want       bool
		wantReason string
	}{
		{
			name:     "gdu_gce_adc",
			endpoint: "storage.googleapis.com:443",
			settings: &internal.DialSettings{EnableDirectPath: true},
			creds: &google.Credentials{
				TokenSource: defaultComputeTokenSource(),
				UniverseDomainProvider: func() (string, error) {
					return "googleapis.com", nil
				},
			},
			gce:  true,
			want: true,
		},
		{
			name:     "gdu_gce_adc_with_trailing_newline",
			endpoint: "storage.googleapis.com:443",
			settings: &internal.DialSettings{EnableDirectPath: true},
			creds: &google.Credentials{
				TokenSource: defaultComputeTokenSource(),
				UniverseDomainProvider: func() (string, error) {
					return "googleapis.com\n", nil
				},
			},
			gce:  true,
			want: true,
		},
		{
			name:       "direct_path_disabled",
			endpoint:   "storage.googleapis.com:443",
			settings:   &internal.DialSettings{},
			creds:      &google.Credentials{TokenSource: defaultComputeTokenSource()},
			gce:        true,
			want:       false,
			wantReason: directPathNotEnabledReason,
		},
		{
			name:       "disabled_by_env",
			endpoint:   "storage.googleapis.com:443",
			settings:   &internal.DialSettings{EnableDirectPath: true},
			creds:      &google.Credentials{TokenSource: defaultComputeTokenSource()},
			disableEnv: "true",
			gce:        true,
			want:       false,
		},
		{
			name:     "non_dns_scheme_no_warning",
			endpoint: "https://storage.googleapis.com:443",
			settings: &internal.DialSettings{EnableDirectPath: true},
			creds:    &google.Credentials{TokenSource: defaultComputeTokenSource()},
			gce:      true,
			want:     false,
		},
		{
			name:     "tpc_gce_adc_with_trailing_newline",
			endpoint: "storage.googleapis.com:443",
			settings: &internal.DialSettings{EnableDirectPath: true},
			creds: &google.Credentials{
				TokenSource: defaultComputeTokenSource(),
				UniverseDomainProvider: func() (string, error) {
					return "example.com\n", nil
				},
			},
			gce:        true,
			want:       false,
			wantReason: directPathUnsupportedUniverseReason,
		},
		{
			name:     "tpc_gce_adc_without_client_universe_domain",
			endpoint: "storage.googleapis.com:443",
			settings: &internal.DialSettings{EnableDirectPath: true},
			creds: &google.Credentials{
				TokenSource: defaultComputeTokenSource(),
				UniverseDomainProvider: func() (string, error) {
					return "example.com", nil
				},
			},
			gce:        true,
			want:       false,
			wantReason: directPathUnsupportedUniverseReason,
		},
		{
			name:     "creds_universe_domain_error_fails_closed",
			endpoint: "storage.googleapis.com:443",
			settings: &internal.DialSettings{EnableDirectPath: true},
			creds: &google.Credentials{
				TokenSource: defaultComputeTokenSource(),
				UniverseDomainProvider: func() (string, error) {
					return "", errors.New("mds unavailable")
				},
			},
			gce:        true,
			want:       false,
			wantReason: directPathUnsupportedUniverseReason,
		},
		{
			name:     "token_source_without_provider_blocked_by_tpc_mds",
			endpoint: "storage.googleapis.com:443",
			settings: &internal.DialSettings{EnableDirectPath: true},
			creds: &google.Credentials{
				TokenSource: defaultComputeTokenSource(),
			},
			gce:        true,
			mdsUD:      "example.com",
			want:       false,
			wantReason: directPathUnsupportedUniverseReason,
		},
		{
			name:     "token_source_without_provider_mds_error_fails_closed",
			endpoint: "storage.googleapis.com:443",
			settings: &internal.DialSettings{EnableDirectPath: true},
			creds: &google.Credentials{
				TokenSource: defaultComputeTokenSource(),
			},
			gce:        true,
			mdsErr:     errors.New("mds error"),
			want:       false,
			wantReason: directPathUnsupportedUniverseReason,
		},
		{
			name:     "token_source_without_provider_allowed_by_gdu_mds",
			endpoint: "storage.googleapis.com:443",
			settings: &internal.DialSettings{EnableDirectPath: true},
			creds: &google.Credentials{
				TokenSource: defaultComputeTokenSource(),
			},
			gce:   true,
			mdsUD: "googleapis.com",
			want:  true,
		},
		{
			name:     "tpc_endpoint_without_client_universe_domain",
			endpoint: "storage.example.com:443",
			settings: &internal.DialSettings{EnableDirectPath: true},
			creds: &google.Credentials{
				TokenSource: defaultComputeTokenSource(),
				UniverseDomainProvider: func() (string, error) {
					return "googleapis.com", nil
				},
			},
			gce:        true,
			want:       false,
			wantReason: directPathUnsupportedUniverseReason,
		},
		{
			name:     "tpc_client_universe_domain_with_gdu_endpoint",
			endpoint: "storage.googleapis.com:443",
			settings: &internal.DialSettings{
				EnableDirectPath: true,
				UniverseDomain:   "example.com",
			},
			creds: &google.Credentials{
				TokenSource: defaultComputeTokenSource(),
				UniverseDomainProvider: func() (string, error) {
					return "googleapis.com", nil
				},
			},
			gce:        true,
			want:       false,
			wantReason: directPathUnsupportedUniverseReason,
		},
		{
			name:     "tpc_env_var_with_gdu_endpoint",
			endpoint: "storage.googleapis.com:443",
			settings: &internal.DialSettings{EnableDirectPath: true},
			creds: &google.Credentials{
				TokenSource: defaultComputeTokenSource(),
				UniverseDomainProvider: func() (string, error) {
					return "googleapis.com", nil
				},
			},
			udEnv:      "example.com",
			gce:        true,
			want:       false,
			wantReason: directPathUnsupportedUniverseReason,
		},
		{
			name:     "not_on_gce",
			endpoint: "storage.googleapis.com:443",
			settings: &internal.DialSettings{EnableDirectPath: true},
			creds: &google.Credentials{
				TokenSource: defaultComputeTokenSource(),
				UniverseDomainProvider: func() (string, error) {
					return "googleapis.com", nil
				},
			},
			gce:        false,
			want:       false,
			wantReason: directPathNotOnGCEReason,
		},
		{
			name:       "nil_creds",
			endpoint:   "storage.googleapis.com:443",
			settings:   &internal.DialSettings{EnableDirectPath: true},
			gce:        true,
			want:       false,
			wantReason: directPathIncompatibleCredReason,
		},
		{
			name:       "creds_with_nil_token_source",
			endpoint:   "storage.googleapis.com:443",
			settings:   &internal.DialSettings{EnableDirectPath: true},
			creds:      &google.Credentials{},
			gce:        true,
			want:       false,
			wantReason: directPathIncompatibleCredReason,
		},
		{
			name:     "non_compute_token_source_disallowed",
			endpoint: "storage.googleapis.com:443",
			settings: &internal.DialSettings{EnableDirectPath: true},
			creds: &google.Credentials{
				TokenSource: nonComputeTokenSource(),
				UniverseDomainProvider: func() (string, error) {
					return "googleapis.com", nil
				},
			},
			gce:        true,
			want:       false,
			wantReason: directPathIncompatibleCredReason,
		},
		{
			name:     "allow_non_default_sa_tpc_creds_rejected",
			endpoint: "storage.googleapis.com:443",
			settings: &internal.DialSettings{
				EnableDirectPath:              true,
				AllowNonDefaultServiceAccount: true,
			},
			creds: &google.Credentials{
				TokenSource: nonComputeTokenSource(),
				UniverseDomainProvider: func() (string, error) {
					return "example.com", nil
				},
			},
			gce:        true,
			want:       false,
			wantReason: directPathUnsupportedUniverseReason,
		},
		{
			name:     "allow_non_default_sa_gdu_creds_on_tpc_vm_rejected",
			endpoint: "storage.googleapis.com:443",
			settings: &internal.DialSettings{
				EnableDirectPath:              true,
				AllowNonDefaultServiceAccount: true,
			},
			creds: &google.Credentials{
				TokenSource: nonComputeTokenSource(),
			},
			gce:        true,
			mdsUD:      "example.com",
			want:       false,
			wantReason: directPathUnsupportedUniverseReason,
		},
		{
			name:     "allow_non_default_sa_gdu_creds_on_gdu_vm_allowed",
			endpoint: "storage.googleapis.com:443",
			settings: &internal.DialSettings{
				EnableDirectPath:              true,
				AllowNonDefaultServiceAccount: true,
			},
			creds: &google.Credentials{
				TokenSource: nonComputeTokenSource(),
			},
			gce:   true,
			mdsUD: "googleapis.com",
			want:  true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(disableDirectPath, tc.disableEnv)
			t.Setenv("GOOGLE_CLOUD_UNIVERSE_DOMAIN", tc.udEnv)
			stubGCEState(t, tc.gce, tc.mdsUD, tc.mdsErr)

			gotReason, got := canUseDirectPath(t.Context(), tc.endpoint, tc.creds, tc.settings)
			if got != tc.want || gotReason != tc.wantReason {
				t.Errorf("canUseDirectPath(%q) = (%q, %v), want (%q, %v)", tc.endpoint, gotReason, got, tc.wantReason, tc.want)
			}
		})
	}
}

func TestDial_DirectPathUniverseDomainGating(t *testing.T) {
	tests := []struct {
		name        string
		settings    *internal.DialSettings
		udEnv       string
		mdsUD       string
		mdsErr      error
		wantTarget  string
		wantNumOpts int
	}{
		{
			name: "gdu_gce_xds_rewrites_to_google_c2p",
			settings: &internal.DialSettings{
				DefaultEndpointTemplate: "storage.UNIVERSE_DOMAIN:443",
				EnableDirectPath:        true,
				EnableDirectPathXds:     true,
				TelemetryDisabled:       true,
				Credentials: &google.Credentials{
					TokenSource: defaultComputeTokenSource(),
					UniverseDomainProvider: func() (string, error) {
						return "googleapis.com", nil
					},
				},
			},
			wantTarget:  "google-c2p:///storage.googleapis.com",
			wantNumOpts: 1,
		},
		{
			name: "gdu_gce_xds_dns_scheme_with_port_rewrites_to_google_c2p",
			settings: &internal.DialSettings{
				Endpoint:            "dns:///storage.googleapis.com:443",
				EnableDirectPath:    true,
				EnableDirectPathXds: true,
				TelemetryDisabled:   true,
				Credentials: &google.Credentials{
					TokenSource: defaultComputeTokenSource(),
					UniverseDomainProvider: func() (string, error) {
						return "googleapis.com", nil
					},
				},
			},
			wantTarget:  "google-c2p:///storage.googleapis.com",
			wantNumOpts: 1,
		},
		{
			name: "gdu_gce_xds_dns_scheme_without_port_rewrites_to_google_c2p",
			settings: &internal.DialSettings{
				Endpoint:            "dns:///storage.googleapis.com",
				EnableDirectPath:    true,
				EnableDirectPathXds: true,
				TelemetryDisabled:   true,
				Credentials: &google.Credentials{
					TokenSource: defaultComputeTokenSource(),
					UniverseDomainProvider: func() (string, error) {
						return "googleapis.com", nil
					},
				},
			},
			wantTarget:  "google-c2p:///storage.googleapis.com",
			wantNumOpts: 1,
		},
		{
			name: "gdu_gce_grpclb_rewrites_to_dns",
			settings: &internal.DialSettings{
				DefaultEndpointTemplate: "storage.UNIVERSE_DOMAIN:443",
				EnableDirectPath:        true,
				TelemetryDisabled:       true,
				Credentials: &google.Credentials{
					TokenSource: defaultComputeTokenSource(),
					UniverseDomainProvider: func() (string, error) {
						return "googleapis.com", nil
					},
				},
			},
			wantTarget:  "dns:///storage.googleapis.com:443",
			wantNumOpts: 3,
		},
		{
			name: "tpc_universe_domain_option_blocks_directpath",
			settings: &internal.DialSettings{
				DefaultEndpointTemplate: "storage.UNIVERSE_DOMAIN:443",
				UniverseDomain:          "example.com",
				EnableDirectPath:        true,
				EnableDirectPathXds:     true,
				TelemetryDisabled:       true,
				Credentials: &google.Credentials{
					TokenSource: defaultComputeTokenSource(),
					UniverseDomainProvider: func() (string, error) {
						return "example.com", nil
					},
				},
			},
			wantTarget:  "storage.example.com:443",
			wantNumOpts: 2,
		},
		{
			name: "tpc_env_var_blocks_directpath",
			settings: &internal.DialSettings{
				DefaultEndpointTemplate: "storage.UNIVERSE_DOMAIN:443",
				EnableDirectPath:        true,
				EnableDirectPathXds:     true,
				TelemetryDisabled:       true,
				Credentials: &google.Credentials{
					TokenSource: defaultComputeTokenSource(),
					UniverseDomainProvider: func() (string, error) {
						return "example.com", nil
					},
				},
			},
			udEnv:       "example.com",
			wantTarget:  "storage.example.com:443",
			wantNumOpts: 2,
		},
		{
			name: "tpc_endpoint_without_universe_domain_blocks_directpath",
			settings: &internal.DialSettings{
				DefaultEndpointTemplate: "storage.UNIVERSE_DOMAIN:443",
				Endpoint:                "storage.example.com:443",
				EnableDirectPath:        true,
				EnableDirectPathXds:     true,
				TelemetryDisabled:       true,
				Credentials: &google.Credentials{
					TokenSource: defaultComputeTokenSource(),
					UniverseDomainProvider: func() (string, error) {
						return "googleapis.com", nil
					},
				},
			},
			wantTarget:  "storage.example.com:443",
			wantNumOpts: 2,
		},
		{
			name: "tpc_creds_without_client_universe_domain_blocks_xds_directpath",
			settings: &internal.DialSettings{
				DefaultEndpointTemplate: "storage.UNIVERSE_DOMAIN:443",
				EnableDirectPath:        true,
				EnableDirectPathXds:     true,
				TelemetryDisabled:       true,
				Credentials: &google.Credentials{
					TokenSource: defaultComputeTokenSource(),
					UniverseDomainProvider: func() (string, error) {
						return "example.com", nil
					},
				},
			},
			wantTarget:  "storage.googleapis.com:443",
			wantNumOpts: 2,
		},
		{
			name: "tpc_creds_without_client_universe_domain_blocks_grpclb_directpath",
			settings: &internal.DialSettings{
				DefaultEndpointTemplate: "storage.UNIVERSE_DOMAIN:443",
				EnableDirectPath:        true,
				TelemetryDisabled:       true,
				Credentials: &google.Credentials{
					TokenSource: defaultComputeTokenSource(),
					UniverseDomainProvider: func() (string, error) {
						return "example.com", nil
					},
				},
			},
			wantTarget:  "storage.googleapis.com:443",
			wantNumOpts: 2,
		},
		{
			name: "creds_universe_domain_error_blocks_directpath",
			settings: &internal.DialSettings{
				DefaultEndpointTemplate: "storage.UNIVERSE_DOMAIN:443",
				EnableDirectPath:        true,
				EnableDirectPathXds:     true,
				TelemetryDisabled:       true,
				Credentials: &google.Credentials{
					TokenSource: defaultComputeTokenSource(),
					UniverseDomainProvider: func() (string, error) {
						return "", errors.New("mds timeout")
					},
				},
			},
			wantTarget:  "storage.googleapis.com:443",
			wantNumOpts: 2,
		},
		{
			name: "token_source_on_tpc_vm_blocks_directpath",
			settings: &internal.DialSettings{
				DefaultEndpointTemplate: "storage.UNIVERSE_DOMAIN:443",
				EnableDirectPath:        true,
				EnableDirectPathXds:     true,
				TelemetryDisabled:       true,
				TokenSource:             defaultComputeTokenSource(),
			},
			mdsUD:       "example.com",
			wantTarget:  "storage.googleapis.com:443",
			wantNumOpts: 2,
		},
		{
			name: "token_source_with_mds_error_blocks_directpath",
			settings: &internal.DialSettings{
				DefaultEndpointTemplate: "storage.UNIVERSE_DOMAIN:443",
				EnableDirectPath:        true,
				EnableDirectPathXds:     true,
				TelemetryDisabled:       true,
				TokenSource:             defaultComputeTokenSource(),
			},
			mdsErr:      errors.New("mds error"),
			wantTarget:  "storage.googleapis.com:443",
			wantNumOpts: 2,
		},
		{
			name: "token_source_on_gdu_vm_enables_directpath",
			settings: &internal.DialSettings{
				DefaultEndpointTemplate: "storage.UNIVERSE_DOMAIN:443",
				EnableDirectPath:        true,
				EnableDirectPathXds:     true,
				TelemetryDisabled:       true,
				TokenSource:             defaultComputeTokenSource(),
			},
			mdsUD:       "googleapis.com",
			wantTarget:  "google-c2p:///storage.googleapis.com",
			wantNumOpts: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(disableDirectPath, "")
			t.Setenv(enableDirectPathXds, "")
			t.Setenv("GOOGLE_CLOUD_UNIVERSE_DOMAIN", tc.udEnv)
			t.Setenv("GOOGLE_API_USE_CLIENT_CERTIFICATE", "false")
			t.Setenv("EXPERIMENTAL_GOOGLE_API_USE_S2A", "false")
			stubGCEState(t, true, tc.mdsUD, tc.mdsErr)

			origDialContext := dialContext
			origTimeoutDialer := timeoutDialerOption
			timeoutDialerOption = nil
			var gotTarget string
			var gotNumOpts int
			dialContext = func(_ context.Context, target string, opts ...grpc.DialOption) (*grpc.ClientConn, error) {
				gotTarget = target
				gotNumOpts = len(opts)
				return nil, nil
			}
			t.Cleanup(func() {
				dialContext = origDialContext
				timeoutDialerOption = origTimeoutDialer
			})

			if _, err := dial(t.Context(), false, tc.settings); err != nil {
				t.Fatalf("dial() unexpected error: %v", err)
			}
			if gotTarget != tc.wantTarget {
				t.Errorf("dial() target = %q, want %q", gotTarget, tc.wantTarget)
			}
			if gotNumOpts != tc.wantNumOpts {
				t.Errorf("dial() len(opts) = %d, want %d", gotNumOpts, tc.wantNumOpts)
			}
		})
	}
}

func TestFetchMetadataUniverseDomain(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		body       string
		want       string
		wantErr    bool
	}{
		{
			name:       "gdu_response",
			statusCode: http.StatusOK,
			body:       "googleapis.com",
			want:       "googleapis.com",
		},
		{
			name:       "tpc_response_trimmed",
			statusCode: http.StatusOK,
			body:       "example.com\n",
			want:       "example.com",
		},
		{
			name:       "empty_response_defaults_to_gdu",
			statusCode: http.StatusOK,
			body:       "",
			want:       "googleapis.com",
		},
		{
			name:       "not_found_defaults_to_gdu",
			statusCode: http.StatusNotFound,
			body:       "not found",
			want:       "googleapis.com",
		},
		{
			name:       "non_404_error_fails_closed",
			statusCode: http.StatusForbidden,
			body:       "forbidden",
			wantErr:    true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/computeMetadata/v1/universe/universe-domain" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.WriteHeader(tc.statusCode)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)

			t.Setenv("GCE_METADATA_HOST", strings.TrimPrefix(srv.URL, "http://"))

			got, err := fetchMetadataUniverseDomain(t.Context())
			if (err != nil) != tc.wantErr {
				t.Fatalf("fetchMetadataUniverseDomain() error = %v, wantErr %v", err, tc.wantErr)
			}
			if err != nil {
				return
			}
			if got != tc.want {
				t.Errorf("fetchMetadataUniverseDomain() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLogDirectPathMisconfig_NonDefaultUniverseDomain(t *testing.T) {
	const wantWarning = "WARNING: DirectPath is disabled. Non-default universe domain is not supported."

	tests := []struct {
		name     string
		endpoint string
		settings *internal.DialSettings
		creds    *google.Credentials
		mdsUD    string
		mdsErr   error
	}{
		{
			name:     "non_gdu_universe_domain_option",
			endpoint: "storage.googleapis.com:443",
			settings: &internal.DialSettings{
				EnableDirectPath:    true,
				EnableDirectPathXds: true,
				UniverseDomain:      "example.com",
			},
			creds: &google.Credentials{TokenSource: defaultComputeTokenSource()},
		},
		{
			name:     "non_gdu_endpoint_host",
			endpoint: "storage.example.com:443",
			settings: &internal.DialSettings{
				EnableDirectPath:    true,
				EnableDirectPathXds: true,
			},
			creds: &google.Credentials{TokenSource: defaultComputeTokenSource()},
		},
		{
			name:     "non_gdu_credentials_universe_domain",
			endpoint: "storage.googleapis.com:443",
			settings: &internal.DialSettings{
				EnableDirectPath:    true,
				EnableDirectPathXds: true,
			},
			creds: &google.Credentials{
				TokenSource: defaultComputeTokenSource(),
				UniverseDomainProvider: func() (string, error) {
					return "example.com", nil
				},
			},
		},
		{
			name:     "credentials_universe_domain_error",
			endpoint: "storage.googleapis.com:443",
			settings: &internal.DialSettings{
				EnableDirectPath:    true,
				EnableDirectPathXds: true,
			},
			creds: &google.Credentials{
				TokenSource: defaultComputeTokenSource(),
				UniverseDomainProvider: func() (string, error) {
					return "", errors.New("mds error")
				},
			},
		},
		{
			name:     "non_gdu_mds_without_provider",
			endpoint: "storage.googleapis.com:443",
			settings: &internal.DialSettings{
				EnableDirectPath:    true,
				EnableDirectPathXds: true,
			},
			creds: &google.Credentials{TokenSource: defaultComputeTokenSource()},
			mdsUD: "example.com",
		},
		{
			name:     "mds_error_without_provider",
			endpoint: "storage.googleapis.com:443",
			settings: &internal.DialSettings{
				EnableDirectPath:    true,
				EnableDirectPathXds: true,
			},
			creds:  &google.Credentials{TokenSource: defaultComputeTokenSource()},
			mdsErr: errors.New("mds error"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(disableDirectPath, "")
			t.Setenv("GOOGLE_CLOUD_UNIVERSE_DOMAIN", "")
			stubGCEState(t, true, tc.mdsUD, tc.mdsErr)

			var buf bytes.Buffer
			origOut := log.Writer()
			log.SetOutput(&buf)
			t.Cleanup(func() { log.SetOutput(origOut) })

			reason, _ := canUseDirectPath(t.Context(), tc.endpoint, tc.creds, tc.settings)
			logDirectPathMisconfig(tc.settings, reason)

			if !strings.Contains(buf.String(), wantWarning) {
				t.Errorf("logDirectPathMisconfig(%q) logged %q, want substring %q", tc.endpoint, buf.String(), wantWarning)
			}
		})
	}
}

func TestLogDirectPathMisconfig(t *testing.T) {
	tests := []struct {
		name     string
		settings *internal.DialSettings
		xdsEnv   string
		reason   string
		want     string
	}{
		{
			name:     "xds_option_logs_warning",
			settings: &internal.DialSettings{EnableDirectPath: true, EnableDirectPathXds: true},
			reason:   directPathUnsupportedUniverseReason,
			want:     "WARNING: " + directPathUnsupportedUniverseReason,
		},
		{
			name:     "xds_env_logs_warning",
			settings: &internal.DialSettings{EnableDirectPath: true},
			xdsEnv:   "true",
			reason:   directPathNotOnGCEReason,
			want:     "WARNING: " + directPathNotOnGCEReason,
		},
		{
			name:     "xds_disabled_logs_nothing",
			settings: &internal.DialSettings{EnableDirectPath: true},
			reason:   directPathUnsupportedUniverseReason,
		},
		{
			name:     "empty_reason_logs_nothing",
			settings: &internal.DialSettings{EnableDirectPath: true, EnableDirectPathXds: true},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(enableDirectPathXds, tc.xdsEnv)

			var buf bytes.Buffer
			origOut := log.Writer()
			log.SetOutput(&buf)
			t.Cleanup(func() { log.SetOutput(origOut) })

			logDirectPathMisconfig(tc.settings, tc.reason)

			if tc.want == "" {
				if buf.Len() != 0 {
					t.Errorf("logDirectPathMisconfig(%q) logged %q, want empty output", tc.reason, buf.String())
				}
				return
			}
			if !strings.Contains(buf.String(), tc.want) {
				t.Errorf("logDirectPathMisconfig(%q) logged %q, want substring %q", tc.reason, buf.String(), tc.want)
			}
		})
	}
}

func TestLogDirectPathMisconfig_ValidGDU(t *testing.T) {
	tests := []struct {
		name  string
		creds *google.Credentials
		mdsUD string
	}{
		{
			name: "with_universe_domain_provider",
			creds: &google.Credentials{
				TokenSource: defaultComputeTokenSource(),
				UniverseDomainProvider: func() (string, error) {
					return "googleapis.com\n", nil
				},
			},
		},
		{
			name:  "without_provider_gdu_mds",
			creds: &google.Credentials{TokenSource: defaultComputeTokenSource()},
			mdsUD: "googleapis.com",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(disableDirectPath, "")
			t.Setenv("GOOGLE_CLOUD_UNIVERSE_DOMAIN", "")
			stubGCEState(t, true, tc.mdsUD, nil)

			var buf bytes.Buffer
			origOut := log.Writer()
			log.SetOutput(&buf)
			t.Cleanup(func() { log.SetOutput(origOut) })

			settings := &internal.DialSettings{
				EnableDirectPath:    true,
				EnableDirectPathXds: true,
			}
			reason, _ := canUseDirectPath(t.Context(), "storage.googleapis.com:443", tc.creds, settings)
			logDirectPathMisconfig(settings, reason)

			if buf.Len() != 0 {
				t.Errorf("logDirectPathMisconfig() logged %q, want empty output", buf.String())
			}
		})
	}
}

type countingTokenSource struct {
	base  oauth2.TokenSource
	calls int
}

func (c *countingTokenSource) Token() (*oauth2.Token, error) {
	c.calls++
	return c.base.Token()
}

func TestDial_DirectPathDoesNotDuplicateLookups(t *testing.T) {
	tests := []struct {
		name        string
		mdsUD       string
		wantWarning string
	}{
		{
			name:  "healthy_gdu",
			mdsUD: "googleapis.com",
		},
		{
			name:        "rejected_non_gdu_mds",
			mdsUD:       "example.com",
			wantWarning: "WARNING: " + directPathUnsupportedUniverseReason,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(disableDirectPath, "")
			t.Setenv(enableDirectPathXds, "")
			t.Setenv("GOOGLE_CLOUD_UNIVERSE_DOMAIN", "")
			t.Setenv("GOOGLE_API_USE_CLIENT_CERTIFICATE", "false")
			t.Setenv("EXPERIMENTAL_GOOGLE_API_USE_S2A", "false")

			origOnGCE := onGCE
			origMDS := metadataUniverseDomain
			origDialContext := dialContext
			origOut := log.Writer()
			onGCE = func() bool { return true }
			mdsCalls := 0
			metadataUniverseDomain = func(context.Context) (string, error) {
				mdsCalls++
				return tc.mdsUD, nil
			}
			dialContext = func(context.Context, string, ...grpc.DialOption) (*grpc.ClientConn, error) {
				return nil, nil
			}
			var buf bytes.Buffer
			log.SetOutput(&buf)
			logRateLimiter = rate.Sometimes{Interval: time.Second}
			t.Cleanup(func() {
				onGCE = origOnGCE
				metadataUniverseDomain = origMDS
				dialContext = origDialContext
				log.SetOutput(origOut)
				logRateLimiter = rate.Sometimes{Interval: time.Second}
			})

			ts := &countingTokenSource{base: defaultComputeTokenSource()}
			settings := &internal.DialSettings{
				DefaultEndpointTemplate: "storage.UNIVERSE_DOMAIN:443",
				EnableDirectPath:        true,
				EnableDirectPathXds:     true,
				TelemetryDisabled:       true,
				TokenSource:             ts,
			}

			if _, err := dial(t.Context(), false, settings); err != nil {
				t.Fatalf("dial() unexpected error: %v", err)
			}
			if ts.calls != 1 {
				t.Errorf("dial() token lookups = %d, want 1", ts.calls)
			}
			if mdsCalls != 1 {
				t.Errorf("dial() metadata universe domain lookups = %d, want 1", mdsCalls)
			}
			if tc.wantWarning == "" {
				if buf.Len() != 0 {
					t.Errorf("dial() logged %q, want empty output", buf.String())
				}
			} else if !strings.Contains(buf.String(), tc.wantWarning) {
				t.Errorf("dial() logged %q, want substring %q", buf.String(), tc.wantWarning)
			}
		})
	}
}

func TestFetchMetadataUniverseDomain_Timeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)

	origTimeout := metadataUniverseDomainTimeout
	metadataUniverseDomainTimeout = 50 * time.Millisecond
	t.Cleanup(func() { metadataUniverseDomainTimeout = origTimeout })

	t.Setenv("GCE_METADATA_HOST", strings.TrimPrefix(srv.URL, "http://"))

	got, err := fetchMetadataUniverseDomain(t.Context())
	if err == nil {
		t.Fatalf("fetchMetadataUniverseDomain() = (%q, nil), want timeout error", got)
	}
}

func TestDialPoolNewAuth_AuthCredentialsTypeValidation(t *testing.T) {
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

	oldDialContextNewAuth := dialContextNewAuth
	t.Cleanup(func() { dialContextNewAuth = oldDialContextNewAuth })

	tests := []struct {
		name        string
		ds          *internal.DialSettings
		wantErr     bool
		errContains string
	}{
		{
			name: "AuthCredentialsJSON rejects mismatched type",
			ds: &internal.DialSettings{
				AuthCredentialsJSON: externalAccountJSON,
				AuthCredentialsType: credentialstype.ServiceAccount,
			},
			wantErr:     true,
			errContains: "credential type mismatch",
		},
		{
			name: "AuthCredentialsFile rejects mismatched type",
			ds: &internal.DialSettings{
				AuthCredentialsFile: extFile,
				AuthCredentialsType: credentialstype.ServiceAccount,
			},
			wantErr:     true,
			errContains: "credential type mismatch",
		},
		{
			name: "AuthCredentialsFile accepts matching ServiceAccount and passes validated JSON",
			ds: &internal.DialSettings{
				AuthCredentialsFile: "../../internal/testdata/service-account.json",
				AuthCredentialsType: credentialstype.ServiceAccount,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dialCalled := false
			dialContextNewAuth = func(ctx context.Context, secure bool, opts *grpctransport.Options) (grpctransport.GRPCClientConnPool, error) {
				dialCalled = true
				if opts.DetectOpts == nil {
					t.Fatal("DetectOpts = nil, want non-nil")
				}
				if opts.DetectOpts.CredentialsFile != "" {
					t.Errorf("DetectOpts.CredentialsFile = %q, want empty (validated JSON should be passed directly)", opts.DetectOpts.CredentialsFile)
				}
				if len(opts.DetectOpts.CredentialsJSON) == 0 {
					t.Error("DetectOpts.CredentialsJSON is empty, want validated JSON bytes")
				}
				return nil, nil
			}

			_, err := dialPoolNewAuth(context.Background(), true, 1, tc.ds)
			if tc.wantErr {
				if err == nil {
					t.Fatal("dialPoolNewAuth() = nil error, want error")
				}
				if !strings.Contains(err.Error(), tc.errContains) {
					t.Fatalf("dialPoolNewAuth() err = %q, want substring %q", err, tc.errContains)
				}
				if dialCalled {
					t.Fatal("dialContextNewAuth was called despite credential type mismatch")
				}
				return
			}
			if err != nil {
				t.Fatalf("dialPoolNewAuth() unexpected error: %v", err)
			}
			if !dialCalled {
				t.Fatal("dialContextNewAuth was not called")
			}
		})
	}
}

type grpcTestRoundTripFunc func(*http.Request) (*http.Response, error)

func (f grpcTestRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func makeGRPCTestSAJSON(t *testing.T, universeDomain string) []byte {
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
	delete(m, "token_uri")
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return out
}

func TestDialPoolNewAuth_Oauth2CredentialsSanitizationAndValidation(t *testing.T) {
	tpcSA := makeGRPCTestSAJSON(t, "example.com")
	tpcAuthUser := []byte(`{"type":"authorized_user","client_id":"cid","client_secret":"csec","refresh_token":"rt","universe_domain":"example.com"}`)
	gduAuthUser := []byte(`{"type":"authorized_user","client_id":"cid","client_secret":"csec","refresh_token":"rt"}`)

	oldDialContextNewAuth := dialContextNewAuth
	t.Cleanup(func() { dialContextNewAuth = oldDialContextNewAuth })

	failCtx := func(t *testing.T) context.Context {
		t.Helper()
		hc := &http.Client{
			Transport: grpcTestRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				t.Errorf("unexpected outbound HTTP request to %s", req.URL.String())
				return nil, fmt.Errorf("unexpected outbound HTTP request to %s", req.URL.String())
			}),
		}
		return context.WithValue(context.Background(), oauth2.HTTPClient, hc)
	}

	t.Run("GDU client with oauth2/google TPC SA fails pre-token without HTTP call", func(t *testing.T) {
		ctx := failCtx(t)
		rawCreds, err := google.CredentialsFromJSON(ctx, tpcSA, "https://www.googleapis.com/auth/cloud-platform")
		if err != nil {
			t.Fatalf("google.CredentialsFromJSON: %v", err)
		}
		var captured *grpctransport.Options
		dialContextNewAuth = func(ctx context.Context, secure bool, opts *grpctransport.Options) (grpctransport.GRPCClientConnPool, error) {
			captured = opts
			return nil, nil
		}
		_, err = dialPoolNewAuth(ctx, true, 1, &internal.DialSettings{Credentials: rawCreds})
		if err != nil {
			t.Fatalf("dialPoolNewAuth() error = %v", err)
		}
		if captured == nil || captured.Credentials == nil {
			t.Fatal("expected captured Credentials")
		}
		if _, err := captured.Credentials.Token(ctx); err == nil || !strings.Contains(err.Error(), "universe domain") {
			t.Fatalf("Token() err = %v, want universe domain mismatch error", err)
		}
	})

	t.Run("TPC client with oauth2/google TPC SA produces self-signed JWT without HTTP call", func(t *testing.T) {
		ctx := failCtx(t)
		rawCreds, err := google.CredentialsFromJSON(ctx, tpcSA, "https://www.googleapis.com/auth/cloud-platform")
		if err != nil {
			t.Fatalf("google.CredentialsFromJSON: %v", err)
		}
		var captured *grpctransport.Options
		dialContextNewAuth = func(ctx context.Context, secure bool, opts *grpctransport.Options) (grpctransport.GRPCClientConnPool, error) {
			captured = opts
			return nil, nil
		}
		_, err = dialPoolNewAuth(ctx, true, 1, &internal.DialSettings{
			Credentials:    rawCreds,
			Scopes:         []string{"https://www.googleapis.com/auth/cloud-platform"},
			UniverseDomain: "example.com",
		})
		if err != nil {
			t.Fatalf("dialPoolNewAuth() error = %v", err)
		}
		tok, err := captured.Credentials.Token(ctx)
		if err != nil {
			t.Fatalf("Token() error = %v", err)
		}
		if strings.Count(tok.Value, ".") != 2 {
			t.Errorf("tok.Value = %q, want 3-part JWT", tok.Value)
		}
	})

	t.Run("non-GDU client sets UseSelfSignedJWT on DetectOpts without overriding Client or UniverseDomain", func(t *testing.T) {
		var captured *grpctransport.Options
		dialContextNewAuth = func(ctx context.Context, secure bool, opts *grpctransport.Options) (grpctransport.GRPCClientConnPool, error) {
			captured = opts
			return nil, nil
		}
		_, err := dialPoolNewAuth(context.Background(), true, 1, &internal.DialSettings{
			UniverseDomain: "example.com",
		})
		if err != nil {
			t.Fatalf("dialPoolNewAuth() error = %v", err)
		}
		if captured == nil || captured.DetectOpts == nil {
			t.Fatal("expected DetectOpts")
		}
		if !captured.DetectOpts.UseSelfSignedJWT {
			t.Error("DetectOpts.UseSelfSignedJWT = false, want true")
		}
		if captured.DetectOpts.UniverseDomain != "" {
			t.Errorf("DetectOpts.UniverseDomain = %q, want empty", captured.DetectOpts.UniverseDomain)
		}
		if captured.DetectOpts.Client != nil {
			t.Error("DetectOpts.Client != nil, want nil so S2A eligibility is preserved")
		}
	})

	t.Run("rejects non-GDU authorized_user and GDU authorized_user on TPC client", func(t *testing.T) {
		dialContextNewAuth = func(ctx context.Context, secure bool, opts *grpctransport.Options) (grpctransport.GRPCClientConnPool, error) {
			t.Fatal("dialContextNewAuth should not be called")
			return nil, nil
		}
		if _, err := dialPoolNewAuth(context.Background(), true, 1, &internal.DialSettings{
			CredentialsJSON: tpcAuthUser,
		}); err == nil || !strings.Contains(err.Error(), "authorized_user") {
			t.Fatalf("dialPoolNewAuth(tpcAuthUser) err = %v, want authorized_user error", err)
		}
		if _, err := dialPoolNewAuth(context.Background(), true, 1, &internal.DialSettings{
			CredentialsJSON: gduAuthUser,
			UniverseDomain:  "example.com",
		}); err == nil || !strings.Contains(err.Error(), "universe domain") {
			t.Fatalf("dialPoolNewAuth(gduAuthUser, TPC) err = %v, want universe domain error", err)
		}
	})
}

func TestDial_LegacyUniverseDomainValidation(t *testing.T) {
	t.Setenv("GOOGLE_API_GO_EXPERIMENTAL_DISABLE_NEW_AUTH_LIB", "true")
	stubGCEState(t, false, "", nil)

	tpcSA := makeGRPCTestSAJSON(t, "example.com")

	oldDialContext := dialContext
	oldWithPerRPCCreds := withPerRPCCredentials
	t.Cleanup(func() {
		dialContext = oldDialContext
		withPerRPCCredentials = oldWithPerRPCCreds
	})
	dialContext = func(ctx context.Context, target string, opts ...grpc.DialOption) (*grpc.ClientConn, error) {
		return nil, nil
	}

	failCtx := func(t *testing.T) context.Context {
		t.Helper()
		hc := &http.Client{
			Transport: grpcTestRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				t.Errorf("unexpected outbound HTTP request to %s", req.URL.String())
				return nil, fmt.Errorf("unexpected outbound HTTP request to %s", req.URL.String())
			}),
		}
		return context.WithValue(context.Background(), oauth2.HTTPClient, hc)
	}

	t.Run("GDU client with TPC SA JSON rejects before token fetch", func(t *testing.T) {
		var captured grpccreds.PerRPCCredentials
		withPerRPCCredentials = func(c grpccreds.PerRPCCredentials) grpc.DialOption {
			captured = c
			return grpc.WithPerRPCCredentials(c)
		}
		_, err := dial(failCtx(t), false, &internal.DialSettings{
			CredentialsJSON: tpcSA,
			Scopes:          []string{"https://www.googleapis.com/auth/cloud-platform"},
		})
		if err != nil {
			t.Fatalf("dial() error = %v", err)
		}
		gts, ok := captured.(grpcTokenSource)
		if !ok {
			t.Fatalf("captured creds type = %T, want grpcTokenSource", captured)
		}
		if _, err := gts.TokenSource.Token(); err == nil || !strings.Contains(err.Error(), "universe domain") {
			t.Fatalf("Token() err = %v, want universe domain mismatch error", err)
		}
	})

	t.Run("GDU client with oauth2/google TPC SA Credentials rejects before token fetch", func(t *testing.T) {
		ctx := failCtx(t)
		rawCreds, err := google.CredentialsFromJSON(ctx, tpcSA, "https://www.googleapis.com/auth/cloud-platform")
		if err != nil {
			t.Fatalf("google.CredentialsFromJSON: %v", err)
		}
		var captured grpccreds.PerRPCCredentials
		withPerRPCCredentials = func(c grpccreds.PerRPCCredentials) grpc.DialOption {
			captured = c
			return grpc.WithPerRPCCredentials(c)
		}
		_, err = dial(ctx, false, &internal.DialSettings{Credentials: rawCreds})
		if err != nil {
			t.Fatalf("dial() error = %v", err)
		}
		gts := captured.(grpcTokenSource)
		if _, err := gts.TokenSource.Token(); err == nil || !strings.Contains(err.Error(), "universe domain") {
			t.Fatalf("Token() err = %v, want universe domain mismatch error", err)
		}
	})

	t.Run("TPC client with oauth2/google TPC SA Credentials returns self-signed JWT", func(t *testing.T) {
		ctx := failCtx(t)
		rawCreds, err := google.CredentialsFromJSON(ctx, tpcSA, "https://www.googleapis.com/auth/cloud-platform")
		if err != nil {
			t.Fatalf("google.CredentialsFromJSON: %v", err)
		}
		var captured grpccreds.PerRPCCredentials
		withPerRPCCredentials = func(c grpccreds.PerRPCCredentials) grpc.DialOption {
			captured = c
			return grpc.WithPerRPCCredentials(c)
		}
		_, err = dial(ctx, false, &internal.DialSettings{
			Credentials:    rawCreds,
			Scopes:         []string{"https://www.googleapis.com/auth/cloud-platform"},
			UniverseDomain: "example.com",
		})
		if err != nil {
			t.Fatalf("dial() error = %v", err)
		}
		gts := captured.(grpcTokenSource)
		tok, err := gts.TokenSource.Token()
		if err != nil {
			t.Fatalf("Token() error = %v", err)
		}
		if strings.Count(tok.AccessToken, ".") != 2 {
			t.Errorf("tok.AccessToken = %q, want 3-part JWT", tok.AccessToken)
		}
	})
}
