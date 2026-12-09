// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package sso manages identity providers (LDAP now, OIDC next) and
// authenticates people against them. What happens after (linking,
// accounts, group sync, sessions) is the auth package's job.
package sso

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/auth"
	"github.com/kate-0713/linnet/internal/secretbox"
	"github.com/kate-0713/linnet/internal/sso/ssodb"
	"github.com/kate-0713/linnet/internal/validate"
)

var (
	// ErrNotFound means no such provider.
	ErrNotFound = errors.New("sso: provider not found")
	// ErrInUse means people sign in with the provider; disable it instead.
	ErrInUse = errors.New("sso: provider has linked accounts")
)

// Kinds of provider.
const (
	KindLDAP = "ldap"
	KindOIDC = "oidc"
)

// maxConcurrentLogins bounds directory sign-ins in flight, so a burst of
// guesses can't open hundreds of directory connections.
const maxConcurrentLogins = 8

// DB is what the service needs from the pool.
type DB interface {
	ssodb.DBTX
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Service manages providers and talks to them.
type Service struct {
	db      DB
	q       *ssodb.Queries
	box     *secretbox.Box
	log     *slog.Logger
	sem     chan struct{}
	baseURL string
	http    *http.Client
	now     func() time.Time

	oidcMu    sync.Mutex
	oidcCache map[uuid.UUID]*oidcClient
}

// NewService returns a Service. secretKey is LINNET_SECRET_KEY: provider
// secrets are encrypted with it.
func NewService(db DB, secretKey []byte, log *slog.Logger) (*Service, error) {
	box, err := secretbox.New(secretKey)
	if err != nil {
		return nil, err
	}
	return &Service{
		db: db, q: ssodb.New(db), box: box, log: log, sem: make(chan struct{}, maxConcurrentLogins),
		http: &http.Client{Timeout: 10 * time.Second}, now: time.Now,
		oidcCache: map[uuid.UUID]*oidcClient{},
	}, nil
}

// SetBaseURL sets Linnet's public URL, from which the OIDC redirect URI
// is built.
func (s *Service) SetBaseURL(u string) { s.baseURL = strings.TrimRight(u, "/") }

// SetHTTPClient replaces the client used to reach OIDC providers (tests).
func (s *Service) SetHTTPClient(c *http.Client) { s.http = c }

// SetClock replaces the clock (tests).
func (s *Service) SetClock(now func() time.Time) { s.now = now }

func secretContext(id uuid.UUID) string { return "auth_provider:" + id.String() }

// Provider is an identity provider. Its secret (bind password or client
// secret) is never returned; HasSecret says whether one is set.
type Provider struct {
	ID             uuid.UUID
	Kind           string
	Name           string
	Enabled        bool
	LinkByUsername bool
	Position       int32
	LDAP           *LDAPConfig
	OIDC           *OIDCConfig
	HasSecret      bool
	IdentityCount  int64
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// Input creates or changes a provider; nil fields are left alone (create
// has its own defaults). Config is merged into the current configuration,
// so a PATCH may send only the fields it changes.
type Input struct {
	Kind           string
	Name           *string
	Enabled        *bool
	LinkByUsername *bool
	Position       *int32
	Config         json.RawMessage
	// Preset fills empty configuration fields: "active_directory" or
	// "openldap" for LDAP; "entra", "authentik" or "keycloak" for OIDC.
	// Create only.
	Preset string
	// Secret: Set with nil Value clears it.
	Secret struct {
		Set   bool
		Value *string
	}
}

// row mirrors the generated provider rows (same field order, so they
// convert directly).
type row struct {
	ID             uuid.UUID
	Kind           string
	Name           string
	Enabled        bool
	Config         []byte
	Secret         []byte
	CreatedAt      time.Time
	UpdatedAt      time.Time
	LinkByUsername bool
	Position       int32
	IdentityCount  int64
}

func (s *Service) toProvider(r row) (Provider, error) {
	p := Provider{
		ID: r.ID, Kind: r.Kind, Name: r.Name, Enabled: r.Enabled, LinkByUsername: r.LinkByUsername,
		Position: r.Position, HasSecret: len(r.Secret) > 0, IdentityCount: r.IdentityCount,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
	var err error
	switch r.Kind {
	case KindLDAP:
		p.LDAP = &LDAPConfig{}
		err = json.Unmarshal(r.Config, p.LDAP)
	case KindOIDC:
		p.OIDC = &OIDCConfig{}
		err = json.Unmarshal(r.Config, p.OIDC)
	}
	if err != nil {
		return Provider{}, fmt.Errorf("provider %s config: %w", r.ID, err)
	}
	return p, nil
}

// Providers lists every provider in sign-in order.
func (s *Service) Providers(ctx context.Context) ([]Provider, error) {
	rows, err := s.q.ListProviders(ctx)
	if err != nil {
		return nil, fmt.Errorf("list providers: %w", err)
	}
	out := make([]Provider, 0, len(rows))
	for _, r := range rows {
		p, err := s.toProvider(row(r))
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// Get returns one provider.
func (s *Service) Get(ctx context.Context, id uuid.UUID) (Provider, error) {
	r, err := s.q.GetProvider(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Provider{}, ErrNotFound
	}
	if err != nil {
		return Provider{}, fmt.Errorf("get provider: %w", err)
	}
	return s.toProvider(row(r))
}

// apply merges an input into a row and validates the result.
func (s *Service) apply(r *row, in Input, creating bool) error {
	f := validate.FieldErrors{}
	if in.Name != nil {
		r.Name = strings.TrimSpace(*in.Name)
	}
	if !validate.NonBlank(r.Name, 100) {
		f.Add("name", "is required (at most 100 characters)")
	}
	if in.Enabled != nil {
		r.Enabled = *in.Enabled
	}
	if in.LinkByUsername != nil {
		r.LinkByUsername = *in.LinkByUsername
	}
	if in.Position != nil {
		r.Position = *in.Position
	}
	if in.Secret.Set {
		r.Secret = nil
		if in.Secret.Value != nil && *in.Secret.Value != "" {
			r.Secret = s.box.Seal([]byte(*in.Secret.Value), secretContext(r.ID))
		}
	}
	switch r.Kind {
	case KindLDAP:
		var c LDAPConfig
		if !mergeConfig(f, r.Config, in.Config, &c) {
			return f.Err()
		}
		if creating && in.Preset != "" && !c.applyPreset(in.Preset) {
			f.Add("preset", "must be active_directory or openldap")
		}
		c.check(f, len(r.Secret) > 0)
		r.Config, _ = json.Marshal(c)
	case KindOIDC:
		var c OIDCConfig
		if !mergeConfig(f, r.Config, in.Config, &c) {
			return f.Err()
		}
		if creating && in.Preset != "" && !c.applyPreset(in.Preset) {
			f.Add("preset", "must be entra, authentik or keycloak")
		}
		c.check(f, len(r.Secret) > 0)
		r.Config, _ = json.Marshal(c)
	default:
		f.Add("kind", "must be ldap or oidc")
	}
	return f.Err()
}

// mergeConfig decodes the saved configuration, then the input over it,
// refusing unknown fields.
func mergeConfig(f validate.FieldErrors, saved, in json.RawMessage, dst any) bool {
	if len(saved) > 0 {
		if err := json.Unmarshal(saved, dst); err != nil {
			f.Add("config", "saved configuration is unreadable")
			return false
		}
	}
	if len(in) > 0 {
		dec := json.NewDecoder(bytes.NewReader(in))
		dec.DisallowUnknownFields()
		if err := dec.Decode(dst); err != nil {
			f.Add("config", "has an unknown field or the wrong type: "+err.Error())
			return false
		}
	}
	return true
}

// Create adds a provider (enabled unless said otherwise).
func (s *Service) Create(ctx context.Context, actor audit.Actor, in Input) (Provider, error) {
	r := row{ID: uuid.Must(uuid.NewV7()), Kind: in.Kind, Enabled: true}
	if err := s.apply(&r, in, true); err != nil {
		return Provider{}, err
	}
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := s.q.WithTx(tx).InsertProvider(ctx, ssodb.InsertProviderParams{
			ID: r.ID, Kind: r.Kind, Name: r.Name, Enabled: r.Enabled, Config: r.Config, Secret: r.Secret,
			LinkByUsername: r.LinkByUsername, Position: r.Position,
		}); err != nil {
			return nameClash(err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "sso.provider_created", TargetType: "auth_provider", TargetID: r.ID,
			Details: auditDetails(r),
		})
	})
	if err != nil {
		return Provider{}, err
	}
	return s.Get(ctx, r.ID)
}

// Update changes a provider. The kind can't change.
func (s *Service) Update(ctx context.Context, actor audit.Actor, id uuid.UUID, in Input) (Provider, error) {
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		cur, err := q.GetProvider(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("load provider: %w", err)
		}
		if in.Kind != "" && in.Kind != cur.Kind {
			return validate.FieldErrors{"kind": "can't be changed; create a new provider"}
		}
		r := row(cur)
		in.Preset = ""
		if err := s.apply(&r, in, false); err != nil {
			return err
		}
		if err := q.UpdateProvider(ctx, ssodb.UpdateProviderParams{
			ID: id, Name: r.Name, Enabled: r.Enabled, Config: r.Config, Secret: r.Secret,
			LinkByUsername: r.LinkByUsername, Position: r.Position,
		}); err != nil {
			return nameClash(err)
		}
		d := auditDetails(r)
		d["secret_changed"] = in.Secret.Set
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "sso.provider_updated", TargetType: "auth_provider", TargetID: id, Details: d,
		})
	})
	if err != nil {
		return Provider{}, err
	}
	return s.Get(ctx, id)
}

// Delete removes a provider nobody signs in with, and its group mappings.
// One with linked accounts must be disabled instead, so history keeps
// pointing somewhere real.
func (s *Service) Delete(ctx context.Context, actor audit.Actor, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		cur, err := q.GetProvider(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("load provider: %w", err)
		}
		if cur.IdentityCount > 0 {
			return ErrInUse
		}
		if _, err := q.DeleteProvider(ctx, id); err != nil {
			var pe *pgconn.PgError
			if errors.As(err, &pe) && pe.Code == "23503" {
				return ErrInUse
			}
			return fmt.Errorf("delete provider: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "sso.provider_deleted", TargetType: "auth_provider", TargetID: id,
			Details: map[string]any{"name": cur.Name, "kind": cur.Kind},
		})
	})
}

func auditDetails(r row) map[string]any {
	return map[string]any{
		"name": r.Name, "kind": r.Kind, "enabled": r.Enabled, "link_by_username": r.LinkByUsername,
		"config": json.RawMessage(r.Config),
	}
}

func nameClash(err error) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		return validate.FieldErrors{"name": "is already used by another provider"}
	}
	return fmt.Errorf("save provider: %w", err)
}

// ---- Directory sign-in (auth.PasswordDirectory) ----

type ldapProvider struct {
	id     uuid.UUID
	name   string
	cfg    LDAPConfig
	secret string
}

func (s *Service) ldapProviders(ctx context.Context) ([]ldapProvider, error) {
	rows, err := s.q.EnabledProviders(ctx, KindLDAP)
	if err != nil {
		return nil, fmt.Errorf("list directories: %w", err)
	}
	out := make([]ldapProvider, 0, len(rows))
	for _, r := range rows {
		p, err := s.ldapProvider(row{ID: r.ID, Kind: r.Kind, Name: r.Name, Config: r.Config, Secret: r.Secret})
		if err != nil {
			s.log.Error("directory configuration unusable", "provider", r.Name, "err", err)
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

func (s *Service) ldapProvider(r row) (ldapProvider, error) {
	p := ldapProvider{id: r.ID, name: r.Name}
	if err := json.Unmarshal(r.Config, &p.cfg); err != nil {
		return p, err
	}
	if len(r.Secret) > 0 {
		b, err := s.box.Open(r.Secret, secretContext(r.ID))
		if err != nil {
			return p, fmt.Errorf("decrypt bind password (was LINNET_SECRET_KEY changed?): %w", err)
		}
		p.secret = string(b)
	}
	return p, nil
}

func (s *Service) acquire(ctx context.Context) (func(), error) {
	select {
	case s.sem <- struct{}{}:
		return func() { <-s.sem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (p ldapProvider) identity(e ldapEntry) auth.ExternalIdentity {
	return auth.ExternalIdentity{
		ProviderID: p.id, Kind: KindLDAP, Subject: e.Subject, Username: e.Username,
		DisplayName: e.DisplayName, Email: e.Email, Groups: e.Groups,
	}
}

// AuthenticatePassword tries each enabled directory in order. The first
// that knows the username decides: a wrong password there is final, so
// a password can't be tried against every directory in turn.
func (s *Service) AuthenticatePassword(ctx context.Context, username, password string) (auth.ExternalIdentity, error) {
	if len(username) > 256 || strings.ContainsRune(username, 0) {
		return auth.ExternalIdentity{}, auth.ErrInvalidCredentials
	}
	release, err := s.acquire(ctx)
	if err != nil {
		return auth.ExternalIdentity{}, err
	}
	defer release()
	ps, err := s.ldapProviders(ctx)
	if err != nil {
		return auth.ExternalIdentity{}, err
	}
	unreachable := false
	for _, p := range ps {
		e, err := p.cfg.authenticate(ctx, p.secret, username, password)
		switch {
		case err == nil:
			return p.identity(e), nil
		case errors.Is(err, errNoSuchUser):
			continue
		case errors.Is(err, auth.ErrInvalidCredentials):
			return auth.ExternalIdentity{}, auth.ErrInvalidCredentials
		default:
			s.log.Warn("directory sign-in failed", "provider", p.name, "err", err)
			unreachable = true
		}
	}
	if unreachable {
		return auth.ExternalIdentity{}, auth.ErrDirectoryUnavailable
	}
	return auth.ExternalIdentity{}, auth.ErrInvalidCredentials
}

// VerifyPassword checks a password with one directory.
func (s *Service) VerifyPassword(ctx context.Context, providerID uuid.UUID, username, password string) error {
	release, err := s.acquire(ctx)
	if err != nil {
		return err
	}
	defer release()
	r, err := s.q.GetProvider(ctx, providerID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (!r.Enabled || r.Kind != KindLDAP)) {
		return auth.ErrInvalidCredentials
	}
	if err != nil {
		return fmt.Errorf("load provider: %w", err)
	}
	p, err := s.ldapProvider(row(r))
	if err != nil {
		return err
	}
	_, err = p.cfg.authenticate(ctx, p.secret, username, password)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errNoSuchUser), errors.Is(err, auth.ErrInvalidCredentials):
		return auth.ErrInvalidCredentials
	default:
		s.log.Warn("directory password check failed", "provider", p.name, "err", err)
		return auth.ErrDirectoryUnavailable
	}
}

// TestResult is what Test found.
type TestResult struct {
	OK       bool
	Error    string // for the admin; may include the directory's message
	Found    bool
	DN       string
	Identity auth.ExternalIdentity
}

// Test checks a provider's saved settings. For LDAP it connects and,
// given a username, looks the person up (no password involved), showing
// which groups would be matched. For OIDC it fetches the discovery
// document and checks the client secret can be read.
func (s *Service) Test(ctx context.Context, id uuid.UUID, username string) (TestResult, error) {
	r, err := s.q.GetProvider(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return TestResult{}, ErrNotFound
	}
	if err != nil {
		return TestResult{}, fmt.Errorf("load provider: %w", err)
	}
	if r.Kind == KindOIDC {
		return s.testOIDC(ctx, row(r)), nil
	}
	p, err := s.ldapProvider(row(r))
	if err != nil {
		return TestResult{Error: err.Error()}, nil
	}
	conn, err := p.cfg.connect(ctx, p.secret)
	if err != nil {
		return TestResult{Error: err.Error()}, nil
	}
	defer conn.Close()
	res := TestResult{OK: true}
	if username = strings.TrimSpace(username); username == "" {
		return res, nil
	}
	e, err := p.cfg.lookup(conn, username)
	switch {
	case errors.Is(err, errNoSuchUser):
		res.Error = "no single entry matches that username"
	case err != nil:
		res.OK, res.Error = false, err.Error()
	default:
		res.Found, res.DN, res.Identity = true, e.DN, p.identity(e)
	}
	return res, nil
}
