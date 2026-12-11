// Copyright 2017 Google LLC.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package internal

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"time"

	"cloud.google.com/go/auth"
	"cloud.google.com/go/auth/credentials"
	"cloud.google.com/go/auth/oauth2adapt"
	"golang.org/x/oauth2"
	"google.golang.org/api/internal/cert"
	"google.golang.org/api/internal/credentialstype"
	"google.golang.org/api/internal/impersonate"

	"golang.org/x/oauth2/google"
)

const quotaProjectEnvVar = "GOOGLE_CLOUD_QUOTA_PROJECT"

// Creds returns credential information obtained from DialSettings, or if none, then
// it returns default credential information.
func Creds(ctx context.Context, ds *DialSettings) (*google.Credentials, error) {
	var creds *google.Credentials
	var err error
	if ds.IsNewAuthLibraryEnabled() {
		creds, err = credsNewAuth(ctx, ds)
	} else {
		creds, err = baseCreds(ctx, ds)
	}
	if err != nil {
		return nil, err
	}
	if ds.ImpersonationConfig != nil {
		return impersonateCredentials(ctx, creds, ds)
	}
	return creds, nil
}

// AuthCreds returns [cloud.google.com/go/auth.Credentials] based on credentials
// options provided via [option.ClientOption], including legacy oauth2/google
// options. If there are no applicable options, then it returns the result of
// [cloud.google.com/go/auth/credentials.DetectDefault].
// Note: If NoAuth is true, when [google.golang.org/api/option.WithoutAuthentication]
// is passed, then no authentication will be performed and this function will
// return nil, nil.
func AuthCreds(ctx context.Context, settings *DialSettings) (*auth.Credentials, error) {
	if settings.NoAuth {
		return nil, nil
	}
	if settings.AuthCredentials != nil {
		return settings.AuthCredentials, nil
	}
	// Support oauth2/google options
	var oauth2Creds *google.Credentials
	if settings.InternalCredentials != nil {
		oauth2Creds = settings.InternalCredentials
	} else if settings.Credentials != nil {
		oauth2Creds = settings.Credentials
	} else if settings.TokenSource != nil {
		oauth2Creds = &google.Credentials{TokenSource: settings.TokenSource}
	}
	if oauth2Creds != nil {
		var err error
		oauth2Creds, err = SanitizeOauth2Credentials(ctx, oauth2Creds, settings)
		if err != nil {
			return nil, err
		}
		return oauth2adapt.AuthCredentialsFromOauth2Credentials(oauth2Creds), nil
	}

	return detectDefaultFromDialSettings(ctx, settings)
}

// GetOAuth2Configuration determines configurations for the OAuth2 transport, which is separate from the API transport.
// The OAuth2 transport and endpoint will be configured for mTLS if applicable.
func GetOAuth2Configuration(ctx context.Context, settings *DialSettings) (string, *http.Client, error) {
	clientCertSource, err := getClientCertificateSource(settings)
	if err != nil {
		return "", nil, err
	}
	tokenURL := oAuth2Endpoint(clientCertSource)
	var oauth2Client *http.Client
	if clientCertSource != nil {
		tlsConfig := &tls.Config{
			GetClientCertificate: clientCertSource,
		}
		oauth2Client = customHTTPClient(tlsConfig)
	} else {
		oauth2Client = ContextClient(ctx)
	}
	return tokenURL, oauth2Client, nil
}

func credsNewAuth(ctx context.Context, settings *DialSettings) (*google.Credentials, error) {
	// Preserve old options behavior
	if settings.InternalCredentials != nil {
		return SanitizeOauth2Credentials(ctx, settings.InternalCredentials, settings)
	} else if settings.Credentials != nil {
		return SanitizeOauth2Credentials(ctx, settings.Credentials, settings)
	} else if settings.TokenSource != nil {
		return &google.Credentials{TokenSource: settings.TokenSource}, nil
	}

	if settings.AuthCredentials != nil {
		return oauth2adapt.Oauth2CredentialsFromAuthCredentials(settings.AuthCredentials), nil
	}

	creds, err := detectDefaultFromDialSettings(ctx, settings)
	if err != nil {
		return nil, err
	}
	return oauth2adapt.Oauth2CredentialsFromAuthCredentials(creds), nil
}

func detectDefaultFromDialSettings(ctx context.Context, settings *DialSettings) (*auth.Credentials, error) {
	var useSelfSignedJWT bool
	var aud string
	var scopes []string
	// If scoped JWTs are enabled, user provided an aud, or a non-GDU universe
	// domain is configured on the client, prefer self-signed JWT so service
	// accounts never attempt a 2LO token exchange against oauth2.googleapis.com.
	if settings.EnableJwtWithScope || len(settings.Audiences) > 0 || !settings.IsUniverseDomainGDU() {
		useSelfSignedJWT = true
	}

	if len(settings.Scopes) > 0 {
		scopes = make([]string, len(settings.Scopes))
		copy(scopes, settings.Scopes)
	}
	if len(settings.Audiences) > 0 {
		aud = settings.Audiences[0]
	}
	// Only default scopes if user did not also set an audience.
	if len(settings.Scopes) == 0 && aud == "" && len(settings.DefaultScopes) > 0 {
		scopes = make([]string, len(settings.DefaultScopes))
		copy(scopes, settings.DefaultScopes)
	}
	if len(scopes) == 0 && aud == "" {
		aud = settings.DefaultAudience
	}

	credsFile, credsJSON, err := settings.GetAuthCredentialsWithTypeCheck()
	if err != nil {
		return nil, err
	}
	credsFile, credsJSON, err = validateExplicitCredentialsJSON(credsFile, credsJSON, false)
	if err != nil {
		return nil, err
	}
	creds, err := credentials.DetectDefault(&credentials.DetectOptions{
		Scopes:           scopes,
		Audience:         aud,
		CredentialsFile:  credsFile,
		CredentialsJSON:  credsJSON,
		UseSelfSignedJWT: useSelfSignedJWT,
		Client:           ContextClient(ctx),
		Logger:           settings.Logger,
	})
	if err != nil {
		return nil, err
	}
	if len(creds.JSON()) > 0 {
		if _, err := validateCredentialsJSON(creds.JSON(), false); err != nil {
			return nil, err
		}
	}
	return creds, nil
}

// GetAuthCredentialsWithTypeCheck returns the credentials file path or JSON bytes
// for use with credentials.DetectOptions. When AuthCredentialsFile or
// AuthCredentialsJSON is configured, it checks that the JSON's "type" field
// matches AuthCredentialsType (reading AuthCredentialsFile once and returning
// the bytes as credsJSON to avoid re-reading the file).
func (ds *DialSettings) GetAuthCredentialsWithTypeCheck() (credsFile string, credsJSON []byte, err error) {
	if ds.AuthCredentialsFile != "" {
		b, err := os.ReadFile(ds.AuthCredentialsFile)
		if err != nil {
			return "", nil, fmt.Errorf("cannot read credentials file: %w", err)
		}
		if err := credentialstype.CheckCredentialType(b, ds.AuthCredentialsType); err != nil {
			return "", nil, err
		}
		return "", b, nil
	}
	if len(ds.AuthCredentialsJSON) > 0 {
		if err := credentialstype.CheckCredentialType(ds.AuthCredentialsJSON, ds.AuthCredentialsType); err != nil {
			return "", nil, err
		}
		return "", ds.AuthCredentialsJSON, nil
	}
	return ds.CredentialsFile, ds.CredentialsJSON, nil
}

func baseCreds(ctx context.Context, ds *DialSettings) (*google.Credentials, error) {
	if ds.InternalCredentials != nil {
		return SanitizeOauth2Credentials(ctx, ds.InternalCredentials, ds)
	}
	if ds.Credentials != nil {
		return SanitizeOauth2Credentials(ctx, ds.Credentials, ds)
	}
	if credsJSON, checkCredType := ds.GetAuthCredentialsJSON(); len(credsJSON) > 0 {
		return credentialsFromJSON(ctx, credsJSON, ds, checkCredType)
	}
	if credsFile, checkCredType := ds.GetAuthCredentialsFile(); credsFile != "" {
		data, err := os.ReadFile(credsFile)
		if err != nil {
			return nil, fmt.Errorf("cannot read credentials file: %v", err)
		}
		return credentialsFromJSON(ctx, data, ds, checkCredType)
	}
	if ds.TokenSource != nil {
		return &google.Credentials{TokenSource: ds.TokenSource}, nil
	}
	cred, err := google.FindDefaultCredentials(ctx, ds.GetScopes()...)
	if err != nil {
		return nil, err
	}
	if len(cred.JSON) > 0 {
		return credentialsFromJSON(ctx, cred.JSON, ds, credentialstype.Unknown)
	}
	// For GAE and GCE, the JSON is empty so return the default credentials directly.
	return cred, nil
}

// JSON key file types.
const (
	serviceAccountKey             = "service_account"
	authorizedUserKey             = "authorized_user"
	impersonatedServiceAccountKey = "impersonated_service_account"
	gdchServiceAccountKey         = "gdch_service_account"

	maxCredentialsNestingDepth = 8
)

type credentialsMetadata struct {
	Type              string          `json:"type"`
	UniverseDomain    string          `json:"universe_domain"`
	TokenURL          string          `json:"token_uri"`
	SourceCredentials json.RawMessage `json:"source_credentials"`
}

func parseCredentialsMetadata(data []byte) (credentialsMetadata, error) {
	var m credentialsMetadata
	if err := json.Unmarshal(data, &m); err != nil {
		return credentialsMetadata{}, err
	}
	return m, nil
}

func isNonGDUUniverseDomain(ud string) bool {
	return ud != "" && ud != defaultUniverseDomain
}

func (m credentialsMetadata) effectiveUniverseDomain() string {
	if m.UniverseDomain == "" {
		return defaultUniverseDomain
	}
	return m.UniverseDomain
}

func validateCredentialsJSON(data []byte, checkGDCHEmptyTokenURL bool) (credentialsMetadata, error) {
	meta, err := parseCredentialsMetadata(data)
	if err != nil {
		return credentialsMetadata{}, err
	}
	if err := validateCredentialsMetadataRecursive(meta, checkGDCHEmptyTokenURL, 0); err != nil {
		return credentialsMetadata{}, err
	}
	return meta, nil
}

func validateCredentialsMetadataRecursive(meta credentialsMetadata, checkGDCHEmptyTokenURL bool, depth int) error {
	if depth > maxCredentialsNestingDepth {
		return errors.New("credentials: source_credentials nesting exceeds maximum depth")
	}
	switch meta.Type {
	case authorizedUserKey:
		if isNonGDUUniverseDomain(meta.UniverseDomain) {
			return fmt.Errorf("credentials: authorized_user credentials are not supported for non-default universe domain %q", meta.UniverseDomain)
		}
	case gdchServiceAccountKey:
		if checkGDCHEmptyTokenURL && meta.TokenURL == "" {
			return errors.New("credentials: gdch_service_account credentials require a non-empty token_uri")
		}
	case impersonatedServiceAccountKey:
		if len(meta.SourceCredentials) > 0 {
			src, err := parseCredentialsMetadata(meta.SourceCredentials)
			if err != nil {
				return err
			}
			if err := validateCredentialsMetadataRecursive(src, checkGDCHEmptyTokenURL, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

func hasNonGDUSourceServiceAccount(meta credentialsMetadata) (bool, error) {
	return hasNonGDUSourceServiceAccountRecursive(meta, isNonGDUUniverseDomain(meta.UniverseDomain), 0)
}

func hasNonGDUSourceServiceAccountRecursive(meta credentialsMetadata, parentNonGDU bool, depth int) (bool, error) {
	if depth > maxCredentialsNestingDepth {
		return false, errors.New("credentials: source_credentials nesting exceeds maximum depth")
	}
	if meta.Type != impersonatedServiceAccountKey || len(meta.SourceCredentials) == 0 {
		return false, nil
	}
	src, err := parseCredentialsMetadata(meta.SourceCredentials)
	if err != nil {
		return false, err
	}
	nonGDU := parentNonGDU || isNonGDUUniverseDomain(src.UniverseDomain)
	if src.Type == serviceAccountKey && nonGDU {
		return true, nil
	}
	if src.Type == impersonatedServiceAccountKey {
		return hasNonGDUSourceServiceAccountRecursive(src, nonGDU, depth+1)
	}
	return false, nil
}

func hasAuthorizedUserSource(meta credentialsMetadata, depth int) (bool, error) {
	if depth > maxCredentialsNestingDepth {
		return false, errors.New("credentials: source_credentials nesting exceeds maximum depth")
	}
	if meta.Type == authorizedUserKey {
		return true, nil
	}
	if meta.Type != impersonatedServiceAccountKey || len(meta.SourceCredentials) == 0 {
		return false, nil
	}
	src, err := parseCredentialsMetadata(meta.SourceCredentials)
	if err != nil {
		return false, err
	}
	return hasAuthorizedUserSource(src, depth+1)
}

func validateExplicitCredentialsJSON(credsFile string, credsJSON []byte, checkGDCHEmptyTokenURL bool) (string, []byte, error) {
	if len(credsJSON) == 0 && credsFile != "" {
		b, err := os.ReadFile(credsFile)
		if err != nil {
			return "", nil, fmt.Errorf("cannot read credentials file: %w", err)
		}
		credsFile = ""
		credsJSON = b
	}
	if len(credsJSON) > 0 {
		if _, err := validateCredentialsJSON(credsJSON, checkGDCHEmptyTokenURL); err != nil {
			return "", nil, err
		}
	}
	return credsFile, credsJSON, nil
}

// ValidateJSONCredentialsForTransport validates explicit JSON/file credentials
// before passing them to cloud.google.com/go/auth transport builders. It rejects
// non-GDU authorized_user credentials and, when universe validation is active,
// rejects GDU authorized_user credentials configured with a non-GDU client so
// no refresh-token exchange is attempted against oauth2.googleapis.com.
func ValidateJSONCredentialsForTransport(credsFile string, credsJSON []byte, ds *DialSettings, skipValidation bool) (string, []byte, error) {
	credsFile, credsJSON, err := validateExplicitCredentialsJSON(credsFile, credsJSON, false)
	if err != nil {
		return "", nil, err
	}
	if len(credsJSON) == 0 || skipValidation || ds == nil || ds.IsUniverseDomainGDU() {
		return credsFile, credsJSON, nil
	}
	meta, err := parseCredentialsMetadata(credsJSON)
	if err != nil {
		return "", nil, err
	}
	hasAuthUser, err := hasAuthorizedUserSource(meta, 0)
	if err != nil {
		return "", nil, err
	}
	if hasAuthUser {
		return "", nil, ValidateUniverseDomain(ds.GetUniverseDomain(), meta.effectiveUniverseDomain())
	}
	return credsFile, credsJSON, nil
}

func withResolvedUniverseDomain(cred *google.Credentials, ud string) *google.Credentials {
	if cred == nil {
		return nil
	}
	if ud == "" {
		ud = defaultUniverseDomain
	}
	out := &google.Credentials{
		ProjectID:              cred.ProjectID,
		TokenSource:            cred.TokenSource,
		JSON:                   cred.JSON,
		UniverseDomainProvider: func() (string, error) { return ud, nil },
	}
	// Populate the cached universeDomain field so both GetUniverseDomain() and
	// deprecated UniverseDomain() report ud consistently.
	_, _ = out.GetUniverseDomain()
	return out
}

func credentialsFromJSONNewAuth(data []byte, ds *DialSettings, client *http.Client, useSelfSignedJWT bool) (*google.Credentials, error) {
	authCreds, err := credentials.DetectDefault(&credentials.DetectOptions{
		Scopes:           ds.GetScopes(),
		CredentialsJSON:  data,
		UseSelfSignedJWT: useSelfSignedJWT,
		Client:           client,
		Logger:           ds.Logger,
	})
	if err != nil {
		return nil, err
	}
	cred := oauth2adapt.Oauth2CredentialsFromAuthCredentials(authCreds)
	_, _ = cred.GetUniverseDomain()
	return cred, nil
}

type failingTokenSource struct {
	err error
}

func (f failingTokenSource) Token() (*oauth2.Token, error) {
	return nil, f.err
}

// SanitizeOauth2Credentials inspects caller-supplied *google.Credentials (which
// may have been constructed by golang.org/x/oauth2/google) and mitigates
// oauth2/google's non-GDU credential gaps without modifying oauth2/google:
//   - Rejects non-GDU authorized_user credentials (whose universe_domain
//     oauth2/google forces to "googleapis.com").
//   - Rejects gdch_service_account credentials missing token_uri when built by
//     oauth2/google (which otherwise defaults TokenURL to oauth2.googleapis.com).
//   - Preserves top-level universe_domain dropped on client_credentials JSON.
//   - Replaces oauth2/google's 2LO TokenSource for non-GDU service_account and
//     impersonated_service_account credentials so Token() never posts signed
//     assertions to oauth2.googleapis.com/token.
func SanitizeOauth2Credentials(ctx context.Context, creds *google.Credentials, ds *DialSettings) (*google.Credentials, error) {
	if creds == nil || len(creds.JSON) == 0 {
		return creds, nil
	}
	fromOauth2Google := creds.UniverseDomainProvider == nil
	meta, err := validateCredentialsJSON(creds.JSON, fromOauth2Google)
	if err != nil {
		return nil, err
	}
	if !fromOauth2Google {
		return creds, nil
	}

	effectiveUD := meta.UniverseDomain
	if effectiveUD == "" {
		if credUD, err := creds.GetUniverseDomain(); err == nil && credUD != "" {
			effectiveUD = credUD
		}
	}

	switch meta.Type {
	case serviceAccountKey:
		if !isNonGDUUniverseDomain(effectiveUD) {
			return creds, nil
		}
		var ts oauth2.TokenSource
		if ds != nil && (len(ds.GetScopes()) > 0 || ds.GetAudience() != "") {
			ts, err = selfSignedJWTTokenSource(creds.JSON, ds)
			if err != nil {
				return nil, err
			}
		} else {
			ts = failingTokenSource{
				err: fmt.Errorf("credentials: cannot use oauth2/google service_account credentials for non-default universe domain %q without scopes or audience; pass option.WithScopes, option.WithAudiences, or use cloud.google.com/go/auth/credentials", effectiveUD),
			}
		}
		return withResolvedUniverseDomain(&google.Credentials{
			ProjectID:   creds.ProjectID,
			TokenSource: ts,
			JSON:        creds.JSON,
		}, effectiveUD), nil
	case impersonatedServiceAccountKey:
		nonGDUSource, err := hasNonGDUSourceServiceAccount(meta)
		if err != nil {
			return nil, err
		}
		if !isNonGDUUniverseDomain(effectiveUD) && !nonGDUSource {
			return creds, nil
		}
		var settings *DialSettings
		if ds != nil {
			settings = ds
		} else {
			settings = &DialSettings{}
		}
		return credentialsFromJSONNewAuth(creds.JSON, settings, ContextClient(ctx), true)
	case "":
		if isNonGDUUniverseDomain(effectiveUD) {
			return withResolvedUniverseDomain(creds, effectiveUD), nil
		}
	}
	return creds, nil
}

// ValidateUniverseDomain verifies that the universe domain configured for the
// client matches the universe domain configured for the credentials.
func ValidateUniverseDomain(clientUD, credsUD string) error {
	if clientUD != credsUD {
		return fmt.Errorf(
			"the configured universe domain (%q) does not match the universe "+
				"domain found in the credentials (%q). If you haven't configured "+
				"the universe domain explicitly, \"googleapis.com\" is the default",
			clientUD,
			credsUD)
	}
	return nil
}

type universeValidatingTokenSource struct {
	ts       oauth2.TokenSource
	creds    *google.Credentials
	clientUD string
}

func (u *universeValidatingTokenSource) Token() (*oauth2.Token, error) {
	credUD, err := u.creds.GetUniverseDomain()
	if err != nil {
		return nil, err
	}
	if err := ValidateUniverseDomain(u.clientUD, credUD); err != nil {
		return nil, err
	}
	return u.ts.Token()
}

// WrapTokenSourceWithUniverseValidation wraps ts so JSON-backed credentials
// validate their universe domain against ds before invoking ts.Token(). GCE
// metadata credentials (empty JSON) are not wrapped to avoid MDS latency.
func WrapTokenSourceWithUniverseValidation(ts oauth2.TokenSource, creds *google.Credentials, ds *DialSettings) oauth2.TokenSource {
	if ts == nil || creds == nil || ds == nil || ds.SkipValidation || ds.InternalCredentials != nil || len(creds.JSON) == 0 {
		return ts
	}
	return &universeValidatingTokenSource{
		ts:       ts,
		creds:    creds,
		clientUD: ds.GetUniverseDomain(),
	}
}

type universeValidatingTokenProvider struct {
	creds    *auth.Credentials
	clientUD string
}

func (u *universeValidatingTokenProvider) Token(ctx context.Context) (*auth.Token, error) {
	credUD, err := u.creds.UniverseDomain(ctx)
	if err != nil {
		return nil, err
	}
	if err := ValidateUniverseDomain(u.clientUD, credUD); err != nil {
		return nil, err
	}
	return u.creds.TokenProvider.Token(ctx)
}

// WrapAuthCredentialsWithUniverseValidation returns credentials whose
// TokenProvider validates the universe domain of JSON-backed credentials before
// fetching a token, preventing token exchanges from firing on mismatches.
func WrapAuthCredentialsWithUniverseValidation(creds *auth.Credentials, ds *DialSettings) *auth.Credentials {
	if creds == nil || creds.TokenProvider == nil || ds == nil || ds.SkipValidation || ds.InternalCredentials != nil || len(creds.JSON()) == 0 {
		return creds
	}
	return auth.NewCredentials(&auth.CredentialsOptions{
		TokenProvider: &universeValidatingTokenProvider{
			creds:    creds,
			clientUD: ds.GetUniverseDomain(),
		},
		JSON:                   creds.JSON(),
		ProjectIDProvider:      auth.CredentialsPropertyFunc(creds.ProjectID),
		QuotaProjectIDProvider: auth.CredentialsPropertyFunc(creds.QuotaProjectID),
		UniverseDomainProvider: auth.CredentialsPropertyFunc(creds.UniverseDomain),
	})
}

// credentialsFromJSON returns a google.Credentials from the JSON data
//
// - A self-signed JWT flow will be executed if the following conditions are
// met:
//
//	(1) The key file or client specifies a non-GDU universe domain, OR
//	(2) At least one of the following is true AND there is no service account impersonation:
//	    (a) Scope for self-signed JWT flow is enabled
//	    (b) Audiences are explicitly provided by users
//
// - Otherwise, executes standard OAuth 2.0 flow
// More details: google.aip.dev/auth/4111
func credentialsFromJSON(ctx context.Context, data []byte, ds *DialSettings, checkCredType credentialstype.CredType) (*google.Credentials, error) {
	if checkCredType != credentialstype.Unknown {
		if err := credentialstype.CheckCredentialType(data, checkCredType); err != nil {
			return nil, err
		}
	}
	meta, err := validateCredentialsJSON(data, true)
	if err != nil {
		return nil, err
	}

	// oauth2/google does not switch nested service_account source_credentials
	// inside impersonated_service_account to self-signed JWTs outside GDU.
	// Delegate non-GDU impersonated_service_account loading to cloud.google.com/go/auth.
	// mTLS client certificates are GDU-only, so use ContextClient(ctx) directly.
	if meta.Type == impersonatedServiceAccountKey {
		nonGDUSource, err := hasNonGDUSourceServiceAccount(meta)
		if err != nil {
			return nil, err
		}
		if isNonGDUUniverseDomain(meta.UniverseDomain) || !ds.IsUniverseDomainGDU() || nonGDUSource {
			return credentialsFromJSONNewAuth(data, ds, ContextClient(ctx), true)
		}
	}

	tokenURL, oauth2Client, err := GetOAuth2Configuration(ctx, ds)
	if err != nil {
		return nil, err
	}

	var params google.CredentialsParams
	params.Scopes = ds.GetScopes()
	params.TokenURL = tokenURL
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = context.WithValue(ctx, oauth2.HTTPClient, oauth2Client)

	// By default, a standard OAuth 2.0 token source is created
	cred, err := google.CredentialsFromJSONWithParams(ctx, data, params)
	if err != nil {
		return nil, err
	}

	// Override the token source to use self-signed JWT if conditions are met
	isJWTFlow, err := isSelfSignedJWTFlow(data, ds)
	if err != nil {
		return nil, err
	}
	if isJWTFlow {
		ts, err := selfSignedJWTTokenSource(data, ds)
		if err != nil {
			return nil, err
		}
		cred.TokenSource = ts
	}

	return withResolvedUniverseDomain(cred, meta.effectiveUniverseDomain()), nil
}

func oAuth2Endpoint(clientCertSource cert.Source) string {
	if isMTLS(clientCertSource) {
		return google.MTLSTokenURL
	}
	return google.Endpoint.TokenURL
}

func isSelfSignedJWTFlow(data []byte, ds *DialSettings) (bool, error) {
	meta, err := parseCredentialsMetadata(data)
	if err != nil {
		return false, err
	}
	if meta.Type != serviceAccountKey {
		return false, nil
	}
	// For non-GDU universe domains (configured either in the key file or on
	// the client), token exchange is impossible and services must support
	// self-signed JWTs with scopes.
	if isNonGDUUniverseDomain(meta.UniverseDomain) || !ds.IsUniverseDomainGDU() {
		return true, nil
	}
	if (ds.EnableJwtWithScope || ds.HasCustomAudience()) && ds.ImpersonationConfig == nil {
		return true, nil
	}
	return false, nil
}

func selfSignedJWTTokenSource(data []byte, ds *DialSettings) (oauth2.TokenSource, error) {
	if len(ds.GetScopes()) > 0 && !ds.HasCustomAudience() {
		// Scopes are preferred in self-signed JWT unless the scope is not available
		// or a custom audience is used.
		return google.JWTAccessTokenSourceWithScope(data, ds.GetScopes()...)
	} else if ds.GetAudience() != "" {
		// Fallback to audience if scope is not provided
		return google.JWTAccessTokenSourceFromJSON(data, ds.GetAudience())
	} else {
		return nil, errors.New("neither scopes or audience are available for the self-signed JWT")
	}
}

// GetQuotaProject retrieves quota project with precedence being: client option,
// environment variable, creds file.
func GetQuotaProject(creds *google.Credentials, clientOpt string) string {
	if clientOpt != "" {
		return clientOpt
	}
	if env := os.Getenv(quotaProjectEnvVar); env != "" {
		return env
	}
	if creds == nil {
		return ""
	}
	var v struct {
		QuotaProject string `json:"quota_project_id"`
	}
	if err := json.Unmarshal(creds.JSON, &v); err != nil {
		return ""
	}
	return v.QuotaProject
}

func impersonateCredentials(ctx context.Context, creds *google.Credentials, ds *DialSettings) (*google.Credentials, error) {
	cfg := *ds.ImpersonationConfig
	if len(cfg.Scopes) == 0 {
		cfg.Scopes = ds.GetScopes()
	}
	clientUD := ds.GetUniverseDomain()
	if creds != nil && (len(creds.JSON) > 0 || creds.UniverseDomainProvider != nil) {
		credUD, err := creds.GetUniverseDomain()
		if err != nil {
			return nil, err
		}
		if credUD != "" && credUD != clientUD {
			return nil, fmt.Errorf("impersonate: configured universe domain (%q) does not match credentials universe domain (%q)", clientUD, credUD)
		}
	}
	cfg.UniverseDomain = clientUD
	ts, err := impersonate.TokenSource(ctx, creds.TokenSource, &cfg)
	if err != nil {
		return nil, err
	}
	return &google.Credentials{
		TokenSource:            ts,
		ProjectID:              creds.ProjectID,
		UniverseDomainProvider: func() (string, error) { return clientUD, nil },
	}, nil
}

// customHTTPClient constructs an HTTPClient using the provided tlsConfig, to
// support mTLS. HTTP redirects are disabled by default.
func customHTTPClient(tlsConfig *tls.Config) *http.Client {
	trans := baseTransport()
	trans.TLSClientConfig = tlsConfig
	return &http.Client{
		Transport:     trans,
		CheckRedirect: DisableRedirects,
	}
}

func baseTransport() *http.Transport {
	return &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
			DualStack: true,
		}).DialContext,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}
