// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package sso

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/auth"
	"github.com/kate-0713/linnet/internal/database"
	"github.com/kate-0713/linnet/internal/testutil/ldaptest"
	"github.com/kate-0713/linnet/internal/testutil/pgtest"
	"github.com/kate-0713/linnet/internal/validate"
)

const (
	base     = "DC=example,DC=org"
	people   = "OU=People," + base
	groups   = "OU=Groups," + base
	svcDN    = "CN=linnet-svc,OU=Service," + base
	svcPass  = "service-secret"
	alicePwd = "alice-password"
)

var aliceGUID = [16]byte{0x67, 0x45, 0x23, 0x01, 0xab, 0x89, 0xef, 0xcd, 0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef}

// adDirectory is an Active Directory-shaped tree: alice is in Helpdesk,
// which is nested in IT Staff.
func adDirectory(t *testing.T, useTLS bool) *ldaptest.Directory {
	d := ldaptest.Start(t, useTLS)
	alice := "CN=Alice Smith," + people
	d.Add(
		ldaptest.Person(svcDN, "", svcPass, nil),
		ldaptest.Person(alice, "alice", alicePwd, map[string][]string{
			"displayName": {"Alice Smith"}, "mail": {"alice@example.org"},
			"objectGUID": {ldaptest.GUID(aliceGUID)}, "objectCategory": {"person"},
			"memberOf": {"CN=Helpdesk," + groups},
		}),
		ldaptest.Person("CN=Bob Jones,"+people, "bob", "bob-password", map[string][]string{
			"displayName": {"Bob Jones"}, "objectGUID": {ldaptest.GUID([16]byte{1})}, "objectCategory": {"person"},
		}),
		ldaptest.Group("CN=Helpdesk,"+groups, alice),
		ldaptest.Group("CN=IT Staff,"+groups, "CN=Helpdesk,"+groups),
	)
	return d
}

func newService(t *testing.T) *Service {
	t.Helper()
	pool := pgtest.New(t)
	if err := database.Migrate(context.Background(), pool, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	s, err := NewService(pool, []byte("0123456789abcdef0123456789abcdef"), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

var actor = audit.Actor{Username: "admin"}

func ldapInput(name string, cfg LDAPConfig, secret string) Input {
	raw, _ := json.Marshal(cfg)
	in := Input{Kind: KindLDAP, Name: &name, Config: raw, Preset: "active_directory"}
	in.Secret.Set, in.Secret.Value = true, &secret
	return in
}

func (d *dirFixture) cfg() LDAPConfig {
	return LDAPConfig{URL: d.dir.URL("ldaps"), CACert: d.dir.CACert, BindDN: svcDN, UserBaseDN: people}
}

type dirFixture struct {
	dir *ldaptest.Directory
	svc *Service
}

func setup(t *testing.T) *dirFixture {
	return &dirFixture{dir: adDirectory(t, true), svc: newService(t)}
}

func (d *dirFixture) create(t *testing.T, name string, mod func(*LDAPConfig), secret string) Provider {
	t.Helper()
	c := d.cfg()
	if mod != nil {
		mod(&c)
	}
	p, err := d.svc.Create(context.Background(), actor, ldapInput(name, c, secret))
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	return p
}

func TestLDAPConfigValidation(t *testing.T) {
	ok := LDAPConfig{URL: "ldaps://dc1.example.org", BindDN: svcDN, UserBaseDN: people}
	ok.applyPreset("active_directory")
	tests := []struct {
		name      string
		mod       func(*LDAPConfig)
		hasSecret bool
		field     string
	}{
		{"valid", func(*LDAPConfig) {}, true, ""},
		{"plain ldap refused", func(c *LDAPConfig) { c.URL = "ldap://dc1" }, true, "config.url"},
		{"plain ldap allowed explicitly", func(c *LDAPConfig) { c.URL = "ldap://dc1"; c.AllowPlaintext = true }, true, ""},
		{"ldap with StartTLS", func(c *LDAPConfig) { c.URL = "ldap://dc1:389"; c.StartTLS = true }, true, ""},
		{"StartTLS on ldaps", func(c *LDAPConfig) { c.StartTLS = true }, true, "config.start_tls"},
		{"other scheme", func(c *LDAPConfig) { c.URL = "https://dc1" }, true, "config.url"},
		{"path in URL", func(c *LDAPConfig) { c.URL = "ldaps://dc1/dc=example" }, true, "config.url"},
		{"credentials in URL", func(c *LDAPConfig) { c.URL = "ldaps://u:p@dc1" }, true, "config.url"},
		{"bind DN without password", func(*LDAPConfig) {}, false, "bind_password"},
		{"password without bind DN", func(c *LDAPConfig) { c.BindDN = "" }, true, "config.bind_dn"},
		{"anonymous search", func(c *LDAPConfig) { c.BindDN = "" }, false, ""},
		{"bad base DN", func(c *LDAPConfig) { c.UserBaseDN = "people" }, true, "config.user_base_dn"},
		{"filter without placeholder", func(c *LDAPConfig) { c.UserFilter = "(uid=alice)" }, true, "config.user_filter"},
		{"filter with two placeholders", func(c *LDAPConfig) { c.UserFilter = "(|(uid={username})(cn={username}))" }, true, "config.user_filter"},
		{"broken filter", func(c *LDAPConfig) { c.UserFilter = "(uid={username}" }, true, "config.user_filter"},
		{"bad attribute", func(c *LDAPConfig) { c.IDAttr = "object GUID" }, true, "config.id_attr"},
		{"bad CA", func(c *LDAPConfig) { c.CACert = "not a cert" }, true, "config.ca_cert"},
		{"group search needs {dn}", func(c *LDAPConfig) { c.GroupBaseDN = groups; c.GroupFilter = "(member=x)" }, true, "config.group_filter"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := ok
			tt.mod(&c)
			f := validate.FieldErrors{}
			c.check(f, tt.hasSecret)
			switch {
			case tt.field == "" && len(f) > 0:
				t.Errorf("unexpected errors %v", f)
			case tt.field != "" && f[tt.field] == "":
				t.Errorf("errors = %v, want %s", f, tt.field)
			}
		})
	}
}

func TestSubjectFrom(t *testing.T) {
	if got := subjectFrom("objectGUID", aliceGUID[:]); got != "01234567-89ab-cdef-0123-456789abcdef" {
		t.Errorf("objectGUID = %s", got)
	}
	if got := subjectFrom("entryUUID", []byte("5f3c-uuid")); got != "5f3c-uuid" {
		t.Errorf("entryUUID = %s", got)
	}
	if got := subjectFrom("x", []byte{0xff, 0x00}); got != "ff00" {
		t.Errorf("binary = %s", got)
	}
}

func TestAuthenticatePassword(t *testing.T) {
	t.Parallel()
	d := setup(t)
	ctx := context.Background()
	p := d.create(t, "Example AD", nil, svcPass)
	if !p.HasSecret || p.LDAP.UsernameAttr != "sAMAccountName" {
		t.Fatalf("provider = %+v", p)
	}

	ext, err := d.svc.AuthenticatePassword(ctx, "alice", alicePwd)
	if err != nil {
		t.Fatal(err)
	}
	want := auth.ExternalIdentity{
		ProviderID: p.ID, Kind: KindLDAP, Subject: "01234567-89ab-cdef-0123-456789abcdef",
		Username: "alice", DisplayName: "Alice Smith", Email: "alice@example.org",
		Groups: []string{"CN=Helpdesk," + groups, "Helpdesk"},
	}
	if ext.Subject != want.Subject || ext.Username != want.Username || ext.Email != want.Email || !slices.Equal(ext.Groups, want.Groups) {
		t.Errorf("identity = %+v\nwant %+v", ext, want)
	}

	fails := []struct {
		name, user, pass string
		want             error
	}{
		{"wrong password", "alice", "nope", auth.ErrInvalidCredentials},
		{"unknown user", "mallory", "x", auth.ErrInvalidCredentials},
		{"wildcard is escaped", "*", alicePwd, auth.ErrInvalidCredentials},
		{"injection is escaped", "alice)(sAMAccountName=*", alicePwd, auth.ErrInvalidCredentials},
		{"NUL", "alice\x00", alicePwd, auth.ErrInvalidCredentials},
	}
	for _, f := range fails {
		t.Run(f.name, func(t *testing.T) {
			if _, err := d.svc.AuthenticatePassword(ctx, f.user, f.pass); !errors.Is(err, f.want) {
				t.Errorf("err = %v, want %v", err, f.want)
			}
		})
	}

	t.Run("an empty password never reaches the directory", func(t *testing.T) {
		before := d.dir.Binds()
		if _, err := d.svc.AuthenticatePassword(ctx, "alice", ""); !errors.Is(err, auth.ErrInvalidCredentials) {
			t.Errorf("err = %v", err)
		}
		if d.dir.Binds() != before {
			t.Error("bind sent for an empty password")
		}
	})

	t.Run("ambiguous usernames match nobody", func(t *testing.T) {
		d.dir.Add(ldaptest.Person("CN=Alice Two,"+people, "alice", alicePwd, map[string][]string{"objectCategory": {"person"}}))
		defer d.dir.Set("CN=Alice Two,"+people, "sAMAccountName", "alice2")
		if _, err := d.svc.AuthenticatePassword(ctx, "alice", alicePwd); !errors.Is(err, auth.ErrInvalidCredentials) {
			t.Errorf("err = %v", err)
		}
	})

	t.Run("nested groups through group search", func(t *testing.T) {
		_, err := d.svc.Update(ctx, actor, p.ID, Input{Config: json.RawMessage(`{"group_base_dn":"` + groups + `"}`)})
		if err != nil {
			t.Fatal(err)
		}
		ext, err := d.svc.AuthenticatePassword(ctx, "alice", alicePwd)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(ext.Groups, "IT Staff") || !slices.Contains(ext.Groups, "Helpdesk") {
			t.Errorf("groups = %v", ext.Groups)
		}
	})
}

func TestDirectoryFailures(t *testing.T) {
	t.Parallel()
	d := setup(t)
	ctx := context.Background()

	t.Run("wrong service password is an outage, not a bad login", func(t *testing.T) {
		p := d.create(t, "Bad service account", nil, "wrong")
		if _, err := d.svc.AuthenticatePassword(ctx, "alice", alicePwd); !errors.Is(err, auth.ErrDirectoryUnavailable) {
			t.Errorf("err = %v", err)
		}
		_ = d.svc.Delete(ctx, actor, p.ID)
	})
	t.Run("untrusted certificate", func(t *testing.T) {
		p := d.create(t, "No CA", func(c *LDAPConfig) { c.CACert = "" }, svcPass)
		if _, err := d.svc.AuthenticatePassword(ctx, "alice", alicePwd); !errors.Is(err, auth.ErrDirectoryUnavailable) {
			t.Errorf("err = %v", err)
		}
		_ = d.svc.Delete(ctx, actor, p.ID)
	})
	t.Run("unreachable", func(t *testing.T) {
		p := d.create(t, "Nowhere", func(c *LDAPConfig) { c.URL = "ldaps://localhost:1" }, svcPass)
		if _, err := d.svc.AuthenticatePassword(ctx, "alice", alicePwd); !errors.Is(err, auth.ErrDirectoryUnavailable) {
			t.Errorf("err = %v", err)
		}
		res, err := d.svc.Test(ctx, p.ID, "")
		if err != nil || res.OK || res.Error == "" {
			t.Errorf("Test = %+v, %v", res, err)
		}
		_ = d.svc.Delete(ctx, actor, p.ID)
	})
	t.Run("StartTLS", func(t *testing.T) {
		plain := ldaptest.Start(t, false)
		plain.Add(adDirectoryEntries()...)
		raw, _ := json.Marshal(LDAPConfig{URL: plain.URL("ldap"), StartTLS: true, CACert: plain.CACert, BindDN: svcDN, UserBaseDN: people})
		name := "StartTLS"
		in := Input{Kind: KindLDAP, Name: &name, Config: raw, Preset: "active_directory"}
		pw := svcPass
		in.Secret.Set, in.Secret.Value = true, &pw
		p, err := d.svc.Create(ctx, actor, in)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.svc.AuthenticatePassword(ctx, "alice", alicePwd); err != nil {
			t.Errorf("err = %v", err)
		}
		_ = d.svc.Delete(ctx, actor, p.ID)
	})
}

// adDirectoryEntries is the AD tree for a second server.
func adDirectoryEntries() []ldaptest.Entry {
	alice := "CN=Alice Smith," + people
	return []ldaptest.Entry{
		ldaptest.Person(svcDN, "", svcPass, nil),
		ldaptest.Person(alice, "alice", alicePwd, map[string][]string{
			"objectGUID": {ldaptest.GUID(aliceGUID)}, "objectCategory": {"person"},
		}),
	}
}

func TestDirectoryOrder(t *testing.T) {
	t.Parallel()
	d := setup(t)
	ctx := context.Background()
	other := ldaptest.Start(t, true)
	other.Add(ldaptest.Person(svcDN, "", svcPass, nil),
		ldaptest.Person("CN=Carol,"+people, "carol", "carol-pw", map[string][]string{
			"objectGUID": {ldaptest.GUID([16]byte{9})}, "objectCategory": {"person"},
		}),
		ldaptest.Person("CN=Alice Elsewhere,"+people, "alice", "other-password", map[string][]string{
			"objectGUID": {ldaptest.GUID([16]byte{8})}, "objectCategory": {"person"},
		}))
	first := d.create(t, "First", nil, svcPass)
	second := d.create(t, "Second", func(c *LDAPConfig) { c.URL, c.CACert = other.URL("ldaps"), other.CACert }, svcPass)
	pos := int32(1)
	if _, err := d.svc.Update(ctx, actor, second.ID, Input{Position: &pos}); err != nil {
		t.Fatal(err)
	}

	// Carol is only in the second directory.
	ext, err := d.svc.AuthenticatePassword(ctx, "carol", "carol-pw")
	if err != nil || ext.ProviderID != second.ID {
		t.Fatalf("carol: %+v, %v", ext, err)
	}
	// Alice is in both: the first directory decides, and a wrong password
	// there is not retried against the second.
	before := other.Binds()
	if _, err := d.svc.AuthenticatePassword(ctx, "alice", "other-password"); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Errorf("err = %v", err)
	}
	if other.Binds() != before {
		t.Error("password tried against the second directory")
	}
	// Disabled directories are skipped.
	off := false
	if _, err := d.svc.Update(ctx, actor, first.ID, Input{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	if ext, err := d.svc.AuthenticatePassword(ctx, "alice", "other-password"); err != nil || ext.ProviderID != second.ID {
		t.Errorf("after disabling: %+v, %v", ext, err)
	}
}

func TestProviderAdmin(t *testing.T) {
	t.Parallel()
	d := setup(t)
	ctx := context.Background()
	p := d.create(t, "Example AD", nil, svcPass)

	t.Run("secrets are encrypted and never echoed", func(t *testing.T) {
		var raw []byte
		if err := d.svc.db.QueryRow(ctx, `SELECT secret FROM auth_providers WHERE id = $1`, p.ID).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), svcPass) {
			t.Error("bind password stored in the clear")
		}
		cfg, _ := json.Marshal(p.LDAP)
		if strings.Contains(string(cfg), svcPass) {
			t.Error("bind password in config")
		}
	})

	t.Run("partial config updates merge", func(t *testing.T) {
		u, err := d.svc.Update(ctx, actor, p.ID, Input{Config: json.RawMessage(`{"email_attr":"userPrincipalName"}`)})
		if err != nil || u.LDAP.EmailAttr != "userPrincipalName" || u.LDAP.UsernameAttr != "sAMAccountName" || !u.HasSecret {
			t.Errorf("update = %+v, %v", u.LDAP, err)
		}
		_, err = d.svc.Update(ctx, actor, p.ID, Input{Config: json.RawMessage(`{"bogus":1}`)})
		var fe validate.FieldErrors
		if !errors.As(err, &fe) {
			t.Errorf("unknown field: %v", err)
		}
		// Clearing the password leaves a bind DN without one.
		in := Input{}
		in.Secret.Set = true
		if _, err := d.svc.Update(ctx, actor, p.ID, in); !errors.As(err, &fe) || fe["bind_password"] == "" {
			t.Errorf("clearing the secret: %v", err)
		}
	})

	t.Run("names are unique, kinds fixed", func(t *testing.T) {
		_, err := d.svc.Create(ctx, actor, ldapInput("example ad", d.cfg(), svcPass))
		var fe validate.FieldErrors
		if !errors.As(err, &fe) || fe["name"] == "" {
			t.Errorf("duplicate name: %v", err)
		}
		if _, err := d.svc.Update(ctx, actor, p.ID, Input{Kind: KindOIDC}); !errors.As(err, &fe) {
			t.Errorf("kind change: %v", err)
		}
	})

	t.Run("test lookup", func(t *testing.T) {
		res, err := d.svc.Test(ctx, p.ID, "alice")
		if err != nil || !res.OK || !res.Found || res.Identity.DisplayName != "Alice Smith" {
			t.Errorf("Test = %+v, %v", res, err)
		}
		res, _ = d.svc.Test(ctx, p.ID, "nobody")
		if !res.OK || res.Found {
			t.Errorf("Test(nobody) = %+v", res)
		}
	})

	t.Run("in-use providers can't be deleted", func(t *testing.T) {
		uid := uuid.Must(uuid.NewV7())
		_, err := d.svc.db.Exec(ctx, `INSERT INTO users (id, username, display_name) VALUES ($1, 'alice', 'Alice')`, uid)
		if err == nil {
			_, err = d.svc.db.Exec(ctx, `INSERT INTO identities (id, user_id, provider, auth_provider_id, subject) VALUES ($1, $2, 'ldap', $3, 'x')`,
				uuid.Must(uuid.NewV7()), uid, p.ID)
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := d.svc.Delete(ctx, actor, p.ID); !errors.Is(err, ErrInUse) {
			t.Errorf("err = %v", err)
		}
	})
}
