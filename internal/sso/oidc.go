// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package sso

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/oauth2"

	"github.com/kate-0713/linnet/internal/auth"
	"github.com/kate-0713/linnet/internal/sso/ssodb"
)

const (
	// loginTTL is how long someone has at the provider before the
	// sign-in must start again.
	loginTTL = 10 * time.Minute
	// CallbackPath is the one redirect URI for every OIDC provider.
	CallbackPath = "/api/v1/auth/oidc/callback"
	maxReturnTo  = 512
)

var (
	// ErrLoginExpired means the state was missing, didn't match this
	// browser, was already used, or is too old: start again.
	ErrLoginExpired = errors.New("sso: sign-in expired or was started in another browser")
	// ErrProviderFailed means the provider's response didn't check out.
	ErrProviderFailed = errors.New("sso: the identity provider's response could not be verified")
)

// RedirectURI is the callback URL to register with every OIDC provider.
func (s *Service) RedirectURI() string { return s.baseURL + CallbackPath }

// oidcClient is a provider's discovered endpoints and keys, cached until
// the provider's settings change.
type oidcClient struct {
	updatedAt time.Time
	provider  *oidc.Provider
	oauth     oauth2.Config
	verifier  *oidc.IDTokenVerifier
	cfg       OIDCConfig
}

// providerContext carries Linnet's HTTP client (timeouts) to go-oidc and
// oauth2. Discovery results and the key set outlive any one request, so
// they are bound to a background context, not the request's.
func (s *Service) providerContext(ctx context.Context) context.Context {
	return oidc.ClientContext(ctx, s.http)
}

func (s *Service) oidcClient(ctx context.Context, r row) (*oidcClient, error) {
	s.oidcMu.Lock()
	c, ok := s.oidcCache[r.ID]
	s.oidcMu.Unlock()
	if ok && c.updatedAt.Equal(r.UpdatedAt) {
		return c, nil
	}
	var cfg OIDCConfig
	if err := json.Unmarshal(r.Config, &cfg); err != nil {
		return nil, fmt.Errorf("provider config: %w", err)
	}
	secret, err := s.box.Open(r.Secret, secretContext(r.ID))
	if err != nil {
		return nil, fmt.Errorf("decrypt client secret (was LINNET_SECRET_KEY changed?): %w", err)
	}
	// Discovery can't be cancelled by this request: the provider object it
	// returns keeps using the context for key refreshes.
	dctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	p, err := oidc.NewProvider(s.providerContext(dctx), cfg.Issuer)
	if err != nil {
		return nil, fmt.Errorf("discovery: %w", err)
	}
	keys := oidc.NewRemoteKeySet(s.providerContext(context.Background()), jwksURL(p))
	c = &oidcClient{
		updatedAt: r.UpdatedAt,
		provider:  p,
		cfg:       cfg,
		oauth: oauth2.Config{
			ClientID: cfg.ClientID, ClientSecret: string(secret), Endpoint: p.Endpoint(),
			RedirectURL: s.RedirectURI(), Scopes: cfg.Scopes,
		},
		verifier: oidc.NewVerifier(cfg.Issuer, keys, &oidc.Config{ClientID: cfg.ClientID, Now: s.now}),
	}
	s.oidcMu.Lock()
	s.oidcCache[r.ID] = c
	s.oidcMu.Unlock()
	return c, nil
}

func jwksURL(p *oidc.Provider) string {
	var m struct {
		JWKSURI string `json:"jwks_uri"`
	}
	_ = p.Claims(&m)
	return m.JWKSURI
}

func (s *Service) enabledOIDC(ctx context.Context, id uuid.UUID) (row, error) {
	r, err := s.q.GetProvider(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (!r.Enabled || r.Kind != KindOIDC)) {
		return row{}, ErrNotFound
	}
	if err != nil {
		return row{}, fmt.Errorf("load provider: %w", err)
	}
	return row(r), nil
}

// SignInOption is an enabled OIDC provider, for a sign-in button.
type SignInOption struct {
	ID   uuid.UUID
	Name string
}

// SignInOptions lists enabled OIDC providers. Public: names only.
func (s *Service) SignInOptions(ctx context.Context) ([]SignInOption, error) {
	rows, err := s.q.EnabledProviders(ctx, KindOIDC)
	if err != nil {
		return nil, fmt.Errorf("list providers: %w", err)
	}
	out := make([]SignInOption, len(rows))
	for i, r := range rows {
		out[i] = SignInOption{ID: r.ID, Name: r.Name}
	}
	return out, nil
}

func randomString() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashState(state string) []byte {
	h := sha256.Sum256([]byte(state))
	return h[:]
}

// SafeReturnTo keeps a post-sign-in destination on this site: a path
// starting with a single "/", or "/" if it's anything else.
func SafeReturnTo(p string) string {
	if p == "" || len(p) > maxReturnTo || p[0] != '/' || strings.HasPrefix(p, "//") ||
		strings.HasPrefix(p, `/\`) || strings.ContainsAny(p, "\r\n\t\\") {
		return "/"
	}
	return p
}

// StartOIDC begins a sign-in. It returns the provider URL to send the
// browser to, and the state, which the caller also sets as a cookie so
// the callback can check it comes back to the same browser.
func (s *Service) StartOIDC(ctx context.Context, providerID uuid.UUID, returnTo string) (redirect, state string, err error) {
	r, err := s.enabledOIDC(ctx, providerID)
	if err != nil {
		return "", "", err
	}
	c, err := s.oidcClient(ctx, r)
	if err != nil {
		s.log.Warn("OIDC provider unavailable", "provider", r.Name, "err", err)
		return "", "", fmt.Errorf("%w: %w", ErrProviderFailed, err)
	}
	state, nonce, verifier := randomString(), randomString(), oauth2.GenerateVerifier()
	if err := s.q.InsertOIDCLogin(ctx, ssodb.InsertOIDCLoginParams{
		ID: uuid.Must(uuid.NewV7()), StateHash: hashState(state), AuthProviderID: r.ID,
		Nonce: nonce, CodeVerifier: verifier, ReturnTo: SafeReturnTo(returnTo), ExpiresAt: s.now().Add(loginTTL),
	}); err != nil {
		return "", "", fmt.Errorf("save sign-in: %w", err)
	}
	return c.oauth.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)), state, nil
}

// FinishOIDC completes a sign-in from the provider's callback: it checks
// the state against the browser's cookie, exchanges the code (with the
// PKCE verifier), verifies the ID token (signature, issuer, audience,
// expiry, nonce), and reads the person's claims. It returns the identity
// and where to send the browser afterwards.
func (s *Service) FinishOIDC(ctx context.Context, state, cookieState, code string) (auth.ExternalIdentity, string, error) {
	if state == "" || code == "" || subtle.ConstantTimeCompare([]byte(state), []byte(cookieState)) != 1 {
		return auth.ExternalIdentity{}, "", ErrLoginExpired
	}
	login, err := s.q.ConsumeOIDCLogin(ctx, ssodb.ConsumeOIDCLoginParams{StateHash: hashState(state), Now: s.now()})
	if errors.Is(err, pgx.ErrNoRows) {
		return auth.ExternalIdentity{}, "", ErrLoginExpired
	}
	if err != nil {
		return auth.ExternalIdentity{}, "", fmt.Errorf("load sign-in: %w", err)
	}
	r, err := s.enabledOIDC(ctx, login.AuthProviderID)
	if err != nil {
		return auth.ExternalIdentity{}, "", auth.ErrProviderDisabled
	}
	c, err := s.oidcClient(ctx, r)
	if err != nil {
		return auth.ExternalIdentity{}, "", fmt.Errorf("%w: %w", ErrProviderFailed, err)
	}
	fail := func(what string, err error) (auth.ExternalIdentity, string, error) {
		s.log.Warn("OIDC sign-in rejected", "provider", r.Name, "step", what, "err", err)
		return auth.ExternalIdentity{}, "", fmt.Errorf("%w: %s", ErrProviderFailed, what)
	}

	pctx := s.providerContext(ctx)
	tok, err := c.oauth.Exchange(pctx, code, oauth2.VerifierOption(login.CodeVerifier))
	if err != nil {
		return fail("code exchange", err)
	}
	rawID, _ := tok.Extra("id_token").(string)
	if rawID == "" {
		return fail("no ID token", nil)
	}
	idt, err := c.verifier.Verify(pctx, rawID)
	if err != nil {
		return fail("ID token", err)
	}
	if subtle.ConstantTimeCompare([]byte(idt.Nonce), []byte(login.Nonce)) != 1 {
		return fail("nonce", nil)
	}
	claims := map[string]any{}
	if err := idt.Claims(&claims); err != nil {
		return fail("claims", err)
	}
	// Userinfo often carries what the ID token leaves out (groups, in
	// Keycloak and Authentik). The ID token wins where both have a claim,
	// and userinfo must be about the same person.
	if c.provider.UserInfoEndpoint() != "" {
		ui, err := c.provider.UserInfo(pctx, oauth2.StaticTokenSource(tok))
		if err != nil {
			return fail("userinfo", err)
		}
		if ui.Subject != idt.Subject {
			return fail("userinfo subject mismatch", nil)
		}
		extra := map[string]any{}
		if err := ui.Claims(&extra); err == nil {
			for k, v := range extra {
				if _, ok := claims[k]; !ok {
					claims[k] = v
				}
			}
		}
	}
	return identityFromClaims(r.ID, c.cfg, idt.Subject, claims), login.ReturnTo, nil
}

// identityFromClaims maps claims to an identity.
func identityFromClaims(providerID uuid.UUID, cfg OIDCConfig, subject string, claims map[string]any) auth.ExternalIdentity {
	username := claimString(claims, cfg.UsernameClaim)
	if cfg.StripDomain {
		if i := strings.LastIndexByte(username, '@'); i > 0 {
			username = username[:i]
		}
	}
	ext := auth.ExternalIdentity{
		ProviderID: providerID, Kind: KindOIDC, Subject: subject, Username: username,
		DisplayName: claimString(claims, cfg.DisplayNameClaim), Email: claimString(claims, cfg.EmailClaim),
	}
	for _, g := range claimStrings(claims, cfg.GroupsClaim) {
		ext.Groups = append(ext.Groups, g)
		// Keycloak group paths: "/IT/Helpdesk" also matches "Helpdesk".
		if strings.HasPrefix(g, "/") {
			if leaf := g[strings.LastIndexByte(g, '/')+1:]; leaf != "" {
				ext.Groups = append(ext.Groups, leaf)
			}
		}
	}
	// Entra ID leaves groups out when there are too many to list, saying
	// so in _claim_names (or hasgroups).
	if names, ok := claims["_claim_names"].(map[string]any); ok {
		if _, over := names[cfg.GroupsClaim]; over {
			ext.GroupsIncomplete = true
		}
	}
	if b, ok := claims["hasgroups"].(bool); ok && b {
		ext.GroupsIncomplete = true
	}
	return ext
}

// claimValue follows a dotted path through nested claims.
func claimValue(claims map[string]any, path string) any {
	var cur any = claims
	for _, part := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[part]
	}
	return cur
}

func claimString(claims map[string]any, path string) string {
	s, _ := claimValue(claims, path).(string)
	return strings.TrimSpace(s)
}

func claimStrings(claims map[string]any, path string) []string {
	switch v := claimValue(claims, path).(type) {
	case string:
		return []string{v}
	case []any:
		out := make([]string, 0, len(v))
		for _, x := range v {
			if s, ok := x.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// PurgeLogins removes sign-ins that were started and never finished.
func (s *Service) PurgeLogins(ctx context.Context) (int64, error) {
	return s.q.PurgeOIDCLogins(ctx, s.now())
}

// testOIDC fetches the discovery document, uncached.
func (s *Service) testOIDC(ctx context.Context, r row) TestResult {
	var cfg OIDCConfig
	if err := json.Unmarshal(r.Config, &cfg); err != nil {
		return TestResult{Error: err.Error()}
	}
	dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if _, err := oidc.NewProvider(s.providerContext(dctx), cfg.Issuer); err != nil {
		return TestResult{Error: err.Error()}
	}
	if _, err := s.box.Open(r.Secret, secretContext(r.ID)); err != nil {
		return TestResult{Error: "client secret can't be decrypted; enter it again"}
	}
	return TestResult{OK: true}
}
