// Copyright 2020 Google LLC.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package internal

import (
	"crypto/tls"
	"net/http"
	"testing"
	"time"
)

const (
	testMTLSEndpoint           = "https://test.mtls.googleapis.com/"
	testRegularEndpoint        = "https://test.googleapis.com/"
	testEndpointTemplate       = "https://test.UNIVERSE_DOMAIN/"
	testOverrideEndpoint       = "https://test.override.example.com/"
	testUniverseDomain         = "example.com"
	testUniverseDomainEndpoint = "https://test.example.com/"
)

var dummyClientCertSource = func(info *tls.CertificateRequestInfo) (*tls.Certificate, error) { return nil, nil }

func TestGetEndpoint(t *testing.T) {
	testCases := []struct {
		UserEndpoint            string
		DefaultEndpoint         string
		DefaultEndpointTemplate string
		Want                    string
		WantErr                 bool
	}{
		{
			DefaultEndpointTemplate: "https://foo.UNIVERSE_DOMAIN/bar/baz",
			Want:                    "https://foo.googleapis.com/bar/baz",
		},
		{
			UserEndpoint:            "myhost:3999",
			DefaultEndpointTemplate: "https://foo.UNIVERSE_DOMAIN/bar/baz",
			Want:                    "https://myhost:3999/bar/baz",
		},
		{
			UserEndpoint:            "https://host/path/to/bar",
			DefaultEndpointTemplate: "https://foo.UNIVERSE_DOMAIN/bar/baz",
			Want:                    "https://host/path/to/bar",
		},
		{
			UserEndpoint:    "host:123",
			DefaultEndpoint: "",
			Want:            "host:123",
		},
		{
			UserEndpoint:    "host:123",
			DefaultEndpoint: "default:443",
			Want:            "host:123",
		},
		{
			UserEndpoint:    "host:123",
			DefaultEndpoint: "default:443/bar/baz",
			Want:            "host:123/bar/baz",
		},
	}

	for _, tc := range testCases {
		got, err := getEndpoint(&DialSettings{
			Endpoint:                tc.UserEndpoint,
			DefaultEndpoint:         tc.DefaultEndpoint,
			DefaultEndpointTemplate: tc.DefaultEndpointTemplate,
		}, nil)
		if tc.WantErr && err == nil {
			t.Errorf("want err, got nil err")
			continue
		}
		if !tc.WantErr && err != nil {
			t.Errorf("want nil err, got %v", err)
			continue
		}
		if tc.Want != got {
			t.Errorf("getEndpoint(%q, %q): got %v; want %v", tc.UserEndpoint, tc.DefaultEndpointTemplate, got, tc.Want)
		}
	}
}

func TestGetEndpointWithClientCertSource(t *testing.T) {

	testCases := []struct {
		UserEndpoint        string
		DefaultEndpoint     string
		DefaultMTLSEndpoint string
		Want                string
		WantErr             bool
	}{
		{
			DefaultEndpoint:     "https://foo.googleapis.com/bar/baz",
			DefaultMTLSEndpoint: "https://foo.mtls.googleapis.com/bar/baz",
			Want:                "https://foo.mtls.googleapis.com/bar/baz",
		},
		{
			DefaultEndpoint:     "https://staging-foo.sandbox.googleapis.com/bar/baz",
			DefaultMTLSEndpoint: "https://staging-foo.mtls.sandbox.googleapis.com/bar/baz",
			Want:                "https://staging-foo.mtls.sandbox.googleapis.com/bar/baz",
		},
		{
			UserEndpoint:    "myhost:3999",
			DefaultEndpoint: "https://foo.googleapis.com/bar/baz",
			Want:            "https://myhost:3999/bar/baz",
		},
		{
			UserEndpoint:    "https://host/path/to/bar",
			DefaultEndpoint: "https://foo.googleapis.com/bar/baz",
			Want:            "https://host/path/to/bar",
		},
		{
			UserEndpoint:    "host:port",
			DefaultEndpoint: "",
			Want:            "host:port",
		},
	}

	for _, tc := range testCases {
		got, err := getEndpoint(&DialSettings{
			Endpoint:            tc.UserEndpoint,
			DefaultEndpoint:     tc.DefaultEndpoint,
			DefaultMTLSEndpoint: tc.DefaultMTLSEndpoint,
		}, dummyClientCertSource)
		if tc.WantErr && err == nil {
			t.Errorf("want err, got nil err")
			continue
		}
		if !tc.WantErr && err != nil {
			t.Errorf("want nil err, got %v", err)
			continue
		}
		if tc.Want != got {
			t.Errorf("getEndpoint(%q, %q): got %v; want %v", tc.UserEndpoint, tc.DefaultEndpoint, got, tc.Want)
		}
	}
}

func TestGetGRPCTransportConfigAndEndpoint(t *testing.T) {
	testCases := []struct {
		name          string
		InputSettings *DialSettings
		envUseS2A     bool
		S2ARespFunc   func() (string, error)
		WantEndpoint  string
	}{
		{
			name: "has client cert",
			InputSettings: &DialSettings{
				DefaultMTLSEndpoint: testMTLSEndpoint,
				DefaultEndpoint:     testRegularEndpoint,
				ClientCertSource:    dummyClientCertSource,
			},
			S2ARespFunc:  validConfigResp,
			WantEndpoint: testMTLSEndpoint,
		},
		{
			name: "no client cert, S2A address not empty",
			InputSettings: &DialSettings{
				DefaultMTLSEndpoint: testMTLSEndpoint,
				DefaultEndpoint:     testRegularEndpoint,
			},
			envUseS2A:    true,
			S2ARespFunc:  validConfigResp,
			WantEndpoint: testMTLSEndpoint,
		},
		{
			name: "no client cert, S2A address not empty, EnableDirectPath == true",
			InputSettings: &DialSettings{
				DefaultMTLSEndpoint: testMTLSEndpoint,
				DefaultEndpoint:     testRegularEndpoint,
				EnableDirectPath:    true,
			},
			S2ARespFunc:  validConfigResp,
			WantEndpoint: testRegularEndpoint,
		},
		{
			name: "no client cert, S2A address not empty, EnableDirectPathXds == true",
			InputSettings: &DialSettings{
				DefaultMTLSEndpoint: testMTLSEndpoint,
				DefaultEndpoint:     testRegularEndpoint,
				EnableDirectPathXds: true,
			},
			S2ARespFunc:  validConfigResp,
			WantEndpoint: testRegularEndpoint,
		},
		{
			name: "no client cert, S2A address empty",
			InputSettings: &DialSettings{
				DefaultMTLSEndpoint: testMTLSEndpoint,
				DefaultEndpoint:     testRegularEndpoint,
			},
			S2ARespFunc:  invalidConfigResp,
			WantEndpoint: testRegularEndpoint,
		},
		{
			name: "no client cert, S2A address not empty, override endpoint",
			InputSettings: &DialSettings{
				DefaultMTLSEndpoint:     testMTLSEndpoint,
				DefaultEndpointTemplate: testEndpointTemplate,
				Endpoint:                testOverrideEndpoint,
			},
			S2ARespFunc:  validConfigResp,
			WantEndpoint: testOverrideEndpoint,
		},
		{
			name: "no client cert, S2A address not empty, DefaultMTLSEndpoint not set",
			InputSettings: &DialSettings{
				DefaultMTLSEndpoint:     "",
				DefaultEndpointTemplate: testEndpointTemplate,
			},
			S2ARespFunc:  validConfigResp,
			WantEndpoint: testRegularEndpoint,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			defer setupTest(t)()
			httpGetMetadataMTLSConfig = tc.S2ARespFunc
			if tc.InputSettings.ClientCertSource != nil {
				t.Setenv("GOOGLE_API_USE_CLIENT_CERTIFICATE", "true")
			}
			if tc.envUseS2A {
				t.Setenv(googleAPIUseS2AEnv, "true")
			}
			_, endpoint, _ := GetGRPCTransportConfigAndEndpoint(tc.InputSettings)
			if tc.WantEndpoint != endpoint {
				t.Errorf("want endpoint: [%s], got [%s]", tc.WantEndpoint, endpoint)
			}
			// Let the cached MTLS config expire at the end of each test case.
			time.Sleep(2 * time.Millisecond)
		})
	}
}

func TestGetHTTPTransportConfigAndEndpoint_s2a(t *testing.T) {
	testCases := []struct {
		name          string
		InputSettings *DialSettings
		envUseS2A     bool
		S2ARespFunc   func() (string, error)
		WantEndpoint  string
		DialFuncNil   bool
	}{
		{
			name: "has client cert",
			InputSettings: &DialSettings{
				DefaultMTLSEndpoint: testMTLSEndpoint,
				DefaultEndpoint:     testRegularEndpoint,
				ClientCertSource:    dummyClientCertSource,
			},
			S2ARespFunc:  validConfigResp,
			WantEndpoint: testMTLSEndpoint,
			DialFuncNil:  true,
		},
		{
			name: "no client cert, S2A address not empty",
			InputSettings: &DialSettings{
				DefaultMTLSEndpoint: testMTLSEndpoint,
				DefaultEndpoint:     testRegularEndpoint,
			},
			envUseS2A:    true,
			S2ARespFunc:  validConfigResp,
			WantEndpoint: testMTLSEndpoint,
			DialFuncNil:  false,
		},
		{
			name: "no client cert, S2A address not empty, EnableDirectPath == true",
			InputSettings: &DialSettings{
				DefaultMTLSEndpoint: testMTLSEndpoint,
				DefaultEndpoint:     testRegularEndpoint,
				EnableDirectPath:    true,
			},
			S2ARespFunc:  validConfigResp,
			WantEndpoint: testRegularEndpoint,
			DialFuncNil:  true,
		},
		{
			name: "no client cert, S2A address not empty, EnableDirectPathXds == true",
			InputSettings: &DialSettings{
				DefaultMTLSEndpoint: testMTLSEndpoint,
				DefaultEndpoint:     testRegularEndpoint,
				EnableDirectPathXds: true,
			},
			S2ARespFunc:  validConfigResp,
			WantEndpoint: testRegularEndpoint,
			DialFuncNil:  true,
		},
		{
			name: "no client cert, S2A address empty",
			InputSettings: &DialSettings{
				DefaultMTLSEndpoint: testMTLSEndpoint,
				DefaultEndpoint:     testRegularEndpoint,
			},
			S2ARespFunc:  invalidConfigResp,
			WantEndpoint: testRegularEndpoint,
			DialFuncNil:  true,
		},
		{
			name: "no client cert, S2A address not empty, override endpoint",
			InputSettings: &DialSettings{
				DefaultMTLSEndpoint: testMTLSEndpoint,
				DefaultEndpoint:     testRegularEndpoint,
				Endpoint:            testOverrideEndpoint,
			},
			S2ARespFunc:  validConfigResp,
			WantEndpoint: testOverrideEndpoint,
			DialFuncNil:  true,
		},
		{
			name: "no client cert, S2A address not empty, but DefaultMTLSEndpoint is not set",
			InputSettings: &DialSettings{
				DefaultMTLSEndpoint: "",
				DefaultEndpoint:     testRegularEndpoint,
			},
			S2ARespFunc:  validConfigResp,
			WantEndpoint: testRegularEndpoint,
			DialFuncNil:  true,
		},
		{
			name: "no client cert, S2A address not empty, custom HTTP client",
			InputSettings: &DialSettings{
				DefaultMTLSEndpoint: testMTLSEndpoint,
				DefaultEndpoint:     testRegularEndpoint,
				HTTPClient:          http.DefaultClient,
			},
			S2ARespFunc:  validConfigResp,
			WantEndpoint: testRegularEndpoint,
			DialFuncNil:  true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			defer setupTest(t)()

			httpGetMetadataMTLSConfig = tc.S2ARespFunc
			if tc.InputSettings.ClientCertSource != nil {
				t.Setenv("GOOGLE_API_USE_CLIENT_CERTIFICATE", "true")
			}
			if tc.envUseS2A {
				t.Setenv(googleAPIUseS2AEnv, "true")
			}
			_, dialFunc, endpoint, err := GetHTTPTransportConfigAndEndpoint(tc.InputSettings)
			if err != nil {
				t.Fatalf("err: %v", err)
			}
			if tc.WantEndpoint != endpoint {
				t.Errorf("want endpoint: [%s], got [%s]", tc.WantEndpoint, endpoint)
			}
			if want, got := tc.DialFuncNil, dialFunc == nil; want != got {
				t.Errorf("expecting returned dialFunc is nil: [%v], got [%v]", tc.DialFuncNil, got)
			}
			// Let MTLS config expire at end of each test case.
			time.Sleep(2 * time.Millisecond)
		})
	}
}

// setupTest is invoked to clear common env variables, and returns a function to be deferred
// in test code to restore state.
func setupTest(t *testing.T) func() {
	// clear env variables that can effect outcomes.
	t.Setenv("GOOGLE_API_USE_CLIENT_CERTIFICATE", "")
	t.Setenv(googleAPIUseS2AEnv, "")

	// capture pre-test values
	oldHTTPGet := httpGetMetadataMTLSConfig
	oldExpiry := configExpiry

	// Set a new expiry appropriate for testing.
	configExpiry = time.Millisecond

	return func() {
		httpGetMetadataMTLSConfig = oldHTTPGet
		configExpiry = oldExpiry
	}
}

func TestGetHTTPTransportConfigAndEndpoint_UniverseDomain(t *testing.T) {
	testCases := []struct {
		name         string
		ds           *DialSettings
		wantEndpoint string
		wantErr      error
	}{
		{
			name: "google default universe (GDU), no client cert",
			ds: &DialSettings{
				DefaultEndpoint:         testRegularEndpoint,
				DefaultEndpointTemplate: testEndpointTemplate,
				DefaultMTLSEndpoint:     testMTLSEndpoint,
			},
			wantEndpoint: testRegularEndpoint,
		},
		{
			name: "google default universe (GDU), client cert",
			ds: &DialSettings{
				DefaultEndpoint:         testRegularEndpoint,
				DefaultEndpointTemplate: testEndpointTemplate,
				DefaultMTLSEndpoint:     testMTLSEndpoint,
				ClientCertSource:        dummyClientCertSource,
			},
			wantEndpoint: testMTLSEndpoint,
		},
		{
			name: "UniverseDomain, no client cert",
			ds: &DialSettings{
				DefaultEndpoint:         testRegularEndpoint,
				DefaultEndpointTemplate: testEndpointTemplate,
				DefaultMTLSEndpoint:     testMTLSEndpoint,
				UniverseDomain:          testUniverseDomain,
			},
			wantEndpoint: testUniverseDomainEndpoint,
		},
		{
			name: "UniverseDomain, client cert",
			ds: &DialSettings{
				DefaultEndpoint:         testRegularEndpoint,
				DefaultEndpointTemplate: testEndpointTemplate,
				DefaultMTLSEndpoint:     testMTLSEndpoint,
				UniverseDomain:          testUniverseDomain,
				ClientCertSource:        dummyClientCertSource,
			},
			wantEndpoint: testUniverseDomainEndpoint,
			wantErr:      errUniverseNotSupportedMTLS,
		},
		{
			name: "UniverseDomain, no template, no DefaultEndpoint",
			ds: &DialSettings{
				UniverseDomain: testUniverseDomain,
			},
			wantEndpoint: "",
		},
		{
			name: "UniverseDomain, no template, DefaultEndpoint set",
			ds: &DialSettings{
				DefaultEndpoint: testRegularEndpoint,
				UniverseDomain:  testUniverseDomain,
			},
			wantErr: errUniverseWithNoTemplate,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			defer setupTest(t)()
			if tc.ds.ClientCertSource != nil {
				t.Setenv("GOOGLE_API_USE_CLIENT_CERTIFICATE", "true")
			}
			_, _, endpoint, err := GetHTTPTransportConfigAndEndpoint(tc.ds)
			if err != nil {
				if err != tc.wantErr {
					t.Fatalf("%s: err: %v", tc.name, err)
				}
			} else {
				if tc.wantEndpoint != endpoint {
					t.Errorf("%s: want endpoint: [%s], got [%s]", tc.name, tc.wantEndpoint, endpoint)
				}
			}
		})
	}
}

func TestGetGRPCTransportConfigAndEndpoint_UniverseDomain(t *testing.T) {
	testCases := []struct {
		name           string
		ds             *DialSettings
		envDisableMTLS bool
		wantEndpoint   string
		wantErr        error
	}{
		{
			name: "google default universe (GDU), no client cert",
			ds: &DialSettings{
				DefaultEndpoint:         testRegularEndpoint,
				DefaultEndpointTemplate: testEndpointTemplate,
				DefaultMTLSEndpoint:     testMTLSEndpoint,
			},
			wantEndpoint: testRegularEndpoint,
		},
		{
			name: "google default universe (GDU), no client cert, endpoint",
			ds: &DialSettings{
				DefaultEndpoint:         testRegularEndpoint,
				DefaultEndpointTemplate: testEndpointTemplate,
				DefaultMTLSEndpoint:     testMTLSEndpoint,
				Endpoint:                testOverrideEndpoint,
			},
			wantEndpoint: testOverrideEndpoint,
		},
		{
			name: "google default universe (GDU), client cert",
			ds: &DialSettings{
				DefaultEndpoint:         testRegularEndpoint,
				DefaultEndpointTemplate: testEndpointTemplate,
				DefaultMTLSEndpoint:     testMTLSEndpoint,
				ClientCertSource:        dummyClientCertSource,
			},
			wantEndpoint: testMTLSEndpoint,
		},
		{
			name: "google default universe (GDU), client cert, endpoint",
			ds: &DialSettings{
				DefaultEndpoint:         testRegularEndpoint,
				DefaultEndpointTemplate: testEndpointTemplate,
				DefaultMTLSEndpoint:     testMTLSEndpoint,
				ClientCertSource:        dummyClientCertSource,
				Endpoint:                testOverrideEndpoint,
			},
			wantEndpoint: testOverrideEndpoint,
		},
		{
			name: "UniverseDomain, no client cert",
			ds: &DialSettings{
				DefaultEndpoint:         testRegularEndpoint,
				DefaultEndpointTemplate: testEndpointTemplate,
				DefaultMTLSEndpoint:     testMTLSEndpoint,
				UniverseDomain:          testUniverseDomain,
			},
			wantEndpoint: testUniverseDomainEndpoint,
		},
		{
			name: "UniverseDomain, no client cert, endpoint",
			ds: &DialSettings{
				DefaultEndpoint:         testRegularEndpoint,
				DefaultEndpointTemplate: testEndpointTemplate,
				DefaultMTLSEndpoint:     testMTLSEndpoint,
				UniverseDomain:          testUniverseDomain,
				Endpoint:                testOverrideEndpoint,
			},
			wantEndpoint: testOverrideEndpoint,
		},
		{
			name: "UniverseDomain, client cert",
			ds: &DialSettings{
				DefaultEndpoint:         testRegularEndpoint,
				DefaultEndpointTemplate: testEndpointTemplate,
				DefaultMTLSEndpoint:     testMTLSEndpoint,
				UniverseDomain:          testUniverseDomain,
				ClientCertSource:        dummyClientCertSource,
			},
			wantErr: errUniverseNotSupportedMTLS,
		},
		{
			name: "UniverseDomain, client cert, endpoint",
			ds: &DialSettings{
				DefaultEndpoint:         testRegularEndpoint,
				DefaultEndpointTemplate: testEndpointTemplate,
				DefaultMTLSEndpoint:     testMTLSEndpoint,
				UniverseDomain:          testUniverseDomain,
				ClientCertSource:        dummyClientCertSource,
				Endpoint:                testOverrideEndpoint,
			},
			wantEndpoint: testOverrideEndpoint,
		},
		{
			name: "UniverseDomain, no template, no DefaultEndpoint, no MTLS",
			ds: &DialSettings{
				UniverseDomain:   testUniverseDomain,
				ClientCertSource: dummyClientCertSource,
			},
			envDisableMTLS: true,
			wantEndpoint:   "",
		},
		{
			name: "UniverseDomain, no template, DefaultEndpoint set, no MTLS",
			ds: &DialSettings{
				DefaultEndpoint:  testRegularEndpoint,
				UniverseDomain:   testUniverseDomain,
				ClientCertSource: dummyClientCertSource,
			},
			envDisableMTLS: true,
			wantErr:        errUniverseWithNoTemplate,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			defer setupTest(t)()
			if tc.ds.ClientCertSource != nil {
				t.Setenv("GOOGLE_API_USE_CLIENT_CERTIFICATE", "true")
			}
			if tc.envDisableMTLS {
				t.Setenv("GOOGLE_API_USE_MTLS_ENDPOINT", "never")
			}
			_, endpoint, err := GetGRPCTransportConfigAndEndpoint(tc.ds)
			if err != nil {
				if err != tc.wantErr {
					t.Fatalf("%s: err: %v", tc.name, err)
				}
			} else {
				if tc.wantEndpoint != endpoint {
					t.Errorf("%s: want endpoint: [%s], got [%s]", tc.name, tc.wantEndpoint, endpoint)
				}
			}
		})
	}
}
