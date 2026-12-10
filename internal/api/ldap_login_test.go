// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/pquerna/otp/totp"

	"github.com/kate-0713/linnet/internal/testutil/ldaptest"
)

const (
	ldBase   = "DC=example,DC=org"
	ldPeople = "OU=People," + ldBase
	ldGroups = "OU=Groups," + ldBase
	ldSvc    = "CN=linnet-svc,OU=Service," + ldBase
	ldSvcPw  = "service-secret-do-not-echo"
)

type ldapWorld struct {
	t        *testing.T
	admin    *harness
	dir      *ldaptest.Directory
	provider string
	dept     string
}

func person(cn, user, pw string, guid byte, groups ...string) ldaptest.Entry {
	memberOf := make([]string, len(groups))
	for i, g := range groups {
		memberOf[i] = "CN=" + g + "," + ldGroups
	}
	return ldaptest.Person("CN="+cn+","+ldPeople, user, pw, map[string][]string{
		"displayName": {cn}, "mail": {user + "@example.org"}, "objectCategory": {"person"},
		"objectGUID": {ldaptest.GUID([16]byte{guid})}, "memberOf": memberOf,
	})
}

func newLDAPWorld(t *testing.T) *ldapWorld {
	t.Helper()
	admin := newHarness(t, false, nil)
	admin.relaxAdminMFA()
	resp, _ := admin.do("POST", "/api/v1/setup", setupBody(admin.svc.SetupToken()), nil)
	expect(t, resp, 201)

	dir := ldaptest.Start(t, true)
	dir.Add(
		ldaptest.Person(ldSvc, "", ldSvcPw, nil),
		person("Alice Smith", "alice", "alice-pw", 1, "Helpdesk"),
		person("Dan Brown", "dan", "dan-pw", 2, "Staff"),
		person("Bob Jones", "bob", "bob-pw", 3),
		person("Kate O'Grady", "kate", "kate-directory-pw", 4, "Helpdesk"),
	)
	resp, p := admin.do("POST", "/api/v1/auth-providers", map[string]any{
		"kind": "ldap", "name": "Example AD", "preset": "active_directory", "bind_password": ldSvcPw,
		"config": map[string]any{"url": dir.URL("ldaps"), "ca_cert": dir.CACert, "bind_dn": ldSvc, "user_base_dn": ldPeople},
	}, admin.withCSRF())
	expect(t, resp, 201)
	if strings.Contains(admin.lastRaw, ldSvcPw) || p["has_secret"] != true {
		t.Fatalf("provider response = %s", admin.lastRaw)
	}
	_, body := admin.do("GET", "/api/v1/departments", nil, nil)
	w := &ldapWorld{t: t, admin: admin, dir: dir, provider: p["id"].(string),
		dept: body["items"].([]any)[0].(map[string]any)["id"].(string)}
	w.mapGroup("Helpdesk", "technician", 10)
	w.mapGroup("Staff", "requester", 0)
	return w
}

func (w *ldapWorld) mapGroup(group, roleKey string, precedence int) {
	w.t.Helper()
	resp, _ := w.admin.do("POST", "/api/v1/departments/"+w.dept+"/group-mappings", map[string]any{
		"provider_id": w.provider, "group_name": group, "role_id": w.admin.roleID(roleKey), "precedence": precedence,
	}, w.admin.withCSRF())
	expect(w.t, resp, 201)
}

// login signs in with a fresh client.
func (w *ldapWorld) login(user, pw string) (*harness, int, map[string]any) {
	w.t.Helper()
	c := w.admin.newClient()
	resp, body := c.do("POST", "/api/v1/auth/login", map[string]string{"username": user, "password": pw}, nil)
	return c, resp.StatusCode, body
}

// user is the user object in a session response.
func user(body map[string]any) map[string]any {
	u, _ := body["user"].(map[string]any)
	return u
}

// role returns the user's role key and membership source in the department.
func (w *ldapWorld) role(username string) (string, string) {
	var key, source string
	err := w.admin.pool.QueryRowContext(w.t.Context(), `
		SELECT coalesce(r.key, r.name), m.source FROM memberships m
		JOIN users u ON u.id = m.user_id JOIN roles r ON r.id = m.role_id
		WHERE u.username = ?1 AND m.department_id = ?2`, username, w.dept).Scan(&key, &source)
	if err != nil {
		return "", ""
	}
	return key, source
}

func (w *ldapWorld) exec(sql string, args ...any) {
	w.t.Helper()
	if _, err := w.admin.pool.ExecContext(w.t.Context(), sql, args...); err != nil {
		w.t.Fatal(err)
	}
}

func (w *ldapWorld) count(sql string, args ...any) int {
	w.t.Helper()
	var n int
	if err := w.admin.pool.QueryRowContext(w.t.Context(), sql, args...).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

func TestLDAPSignIn(t *testing.T) {
	t.Parallel()
	w := newLDAPWorld(t)

	t.Run("first sign-in creates a mapped account", func(t *testing.T) {
		c, status, body := w.login("alice", "alice-pw")
		if u := user(body); status != 200 || u["username"] != "alice" || u["display_name"] != "Alice Smith" {
			t.Fatalf("login = %d %v", status, body)
		}
		if role, src := w.role("alice"); role != "technician" || src != "group_sync" {
			t.Errorf("membership = %s (%s)", role, src)
		}
		resp, _ := c.do("GET", "/api/v1/departments/"+w.dept+"/tickets", nil, nil)
		expect(t, resp, 200)
		if n := w.count(`SELECT count(*) FROM audit_log WHERE action IN ('auth.user_provisioned', 'auth.groups_synced')`); n != 2 {
			t.Errorf("audit entries = %d", n)
		}
	})

	t.Run("the users list names the directory", func(t *testing.T) {
		resp, body := w.admin.do("GET", "/api/v1/users?q=alice", nil, nil)
		expect(t, resp, 200)
		items := body["items"].([]any)
		if len(items) != 1 {
			t.Fatalf("items = %v", items)
		}
		u := items[0].(map[string]any)
		if u["source"] != "external" || fmt.Sprint(u["providers"]) != "[Example AD]" {
			t.Errorf("alice = %v", u)
		}
		resp, body = w.admin.do("GET", "/api/v1/users", nil, nil)
		expect(t, resp, 200)
		locals := 0
		for _, it := range body["items"].([]any) {
			if u := it.(map[string]any); u["source"] == "local" {
				locals++
				if fmt.Sprint(u["providers"]) != "[]" {
					t.Errorf("local user providers = %v", u["providers"])
				}
			}
		}
		if locals == 0 {
			t.Error("no local users listed")
		}
	})

	t.Run("nobody unmapped gets an account", func(t *testing.T) {
		_, status, body := w.login("bob", "bob-pw")
		if status != 403 || !strings.Contains(body["detail"].(string), "no access") {
			t.Errorf("login = %d %v", status, body)
		}
		if n := w.count(`SELECT count(*) FROM users WHERE username = 'bob'`); n != 0 {
			t.Error("bob's account was created")
		}
	})

	t.Run("wrong and unknown are the same answer", func(t *testing.T) {
		for _, c := range [][2]string{{"alice", "nope"}, {"mallory", "x"}, {"alice", ""}} {
			_, status, body := w.login(c[0], c[1])
			if status != 401 || body["detail"] != "invalid username or password" {
				t.Errorf("%v: %d %v", c, status, body)
			}
		}
	})

	t.Run("groups re-sync at each sign-in; manual memberships stay", func(t *testing.T) {
		w.dir.Set("CN=Alice Smith,"+ldPeople, "memberOf", "CN=Staff,"+ldGroups)
		if _, status, _ := w.login("alice", "alice-pw"); status != 200 {
			t.Fatal(status)
		}
		if role, _ := w.role("alice"); role != "requester" {
			t.Errorf("after demotion: %s", role)
		}
		w.dir.Set("CN=Alice Smith,"+ldPeople, "memberOf")
		if _, status, _ := w.login("alice", "alice-pw"); status != 200 {
			t.Fatalf("an existing account signs in even without groups: %d", status)
		}
		if role, _ := w.role("alice"); role != "" {
			t.Errorf("membership kept after leaving every group: %s", role)
		}

		// Dan is added by hand as a technician: sync leaves that alone.
		if _, status, _ := w.login("dan", "dan-pw"); status != 200 {
			t.Fatal(status)
		}
		w.exec(`UPDATE memberships SET source = 'manual', role_id = ?1
			WHERE user_id = (SELECT id FROM users WHERE username = 'dan')`, w.admin.roleID("technician"))
		w.login("dan", "dan-pw")
		if role, src := w.role("dan"); role != "technician" || src != "manual" {
			t.Errorf("manual membership changed: %s (%s)", role, src)
		}
	})

	t.Run("directory renames follow the person", func(t *testing.T) {
		w.dir.Set("CN=Dan Brown,"+ldPeople, "displayName", "Daniel Brown")
		_, _, body := w.login("dan", "dan-pw")
		if user(body)["display_name"] != "Daniel Brown" {
			t.Errorf("display name = %v", body)
		}
	})

	t.Run("lockout protects the directory", func(t *testing.T) {
		for range 5 {
			w.login("dan", "wrong")
		}
		before := w.dir.Binds()
		_, status, _ := w.login("dan", "dan-pw")
		if status != 401 {
			t.Errorf("locked account signed in: %d", status)
		}
		if w.dir.Binds() != before {
			t.Error("the directory was asked while the account was locked")
		}
		w.exec(`UPDATE identities SET failed_attempts = 0, locked_until = NULL`)
	})

	t.Run("deactivated accounts stay out", func(t *testing.T) {
		w.exec(`UPDATE users SET active = false WHERE username = 'dan'`)
		defer w.exec(`UPDATE users SET active = true WHERE username = 'dan'`)
		if _, status, _ := w.login("dan", "dan-pw"); status != 401 {
			t.Errorf("deactivated: %d", status)
		}
	})

	t.Run("directory outage is a 503", func(t *testing.T) {
		resp, _ := w.admin.do("PATCH", "/api/v1/auth-providers/"+w.provider,
			map[string]any{"config": map[string]any{"url": "ldaps://localhost:1"}}, w.admin.withCSRF())
		expect(t, resp, 200)
		_, status, _ := w.login("alice", "alice-pw")
		resp, _ = w.admin.do("PATCH", "/api/v1/auth-providers/"+w.provider,
			map[string]any{"config": map[string]any{"url": w.dir.URL("ldaps")}}, w.admin.withCSRF())
		expect(t, resp, 200)
		if status != 503 {
			t.Errorf("status = %d", status)
		}
	})
}

func TestLDAPLinking(t *testing.T) {
	t.Parallel()
	w := newLDAPWorld(t)

	// "kate" is the local admin from setup, and also in the directory.
	if _, status, body := w.login("kate", "kate-directory-pw"); status != 401 {
		t.Fatalf("directory password worked without linking: %d %v", status, body)
	}
	resp, _ := w.admin.do("PATCH", "/api/v1/auth-providers/"+w.provider, map[string]any{"link_by_username": true}, w.admin.withCSRF())
	expect(t, resp, 200)

	// With linking on, the directory password moves the account over...
	_, status, body := w.login("kate", "kate-directory-pw")
	if status != 200 || user(body)["username"] != "kate" {
		t.Fatalf("link = %d %v", status, body)
	}
	if n := w.count(`SELECT count(*) FROM users WHERE username = 'kate'`); n != 1 {
		t.Errorf("%d kate accounts", n)
	}
	// ...and the old local password stops working.
	if _, status, _ := w.login("kate", testPassword); status != 401 {
		t.Errorf("local password still works after linking: %d", status)
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'auth.identity_linked' AND details->>'local_password_removed' = 1`); n != 1 {
		t.Errorf("link audit entries = %d", n)
	}
	// Still System admin: the link keeps the account and its roles.
	resp, _ = w.admin.do("GET", "/api/v1/auth-providers", nil, nil)
	expect(t, resp, 200)
}

func TestLDAPMFA(t *testing.T) {
	t.Parallel()
	w := newLDAPWorld(t)
	// Department admin requires MFA for this test.
	w.mapGroup("IT Admins", "department_admin", 20)
	w.dir.Set("CN=Alice Smith,"+ldPeople, "memberOf", "CN=Helpdesk,"+ldGroups, "CN=IT Admins,"+ldGroups)
	w.exec(`UPDATE roles SET require_mfa = true WHERE key = 'department_admin'`)

	c, status, body := w.login("alice", "alice-pw")
	if status != 200 || body["mfa_enrolment_required"] != true {
		t.Fatalf("login = %d %v", status, body)
	}
	// Enrolment checks the directory password.
	resp, _ := c.do("POST", "/api/v1/auth/mfa/totp", map[string]string{"password": "wrong"}, c.withCSRF())
	expect(t, resp, 401)
	resp, enr := c.do("POST", "/api/v1/auth/mfa/totp", map[string]string{"password": "alice-pw"}, c.withCSRF())
	expect(t, resp, 200)
	code, _ := totp.GenerateCode(enr["secret"].(string), w.admin.clock.Now())
	resp, _ = c.do("POST", "/api/v1/auth/mfa/totp/confirm", map[string]string{"code": code}, c.withCSRF())
	expect(t, resp, 200)

	// The next sign-in asks for the code after the directory password.
	w.admin.clock.Add(60e9)
	c2, status, body := w.login("alice", "alice-pw")
	if status != 200 || body["mfa_required"] != true {
		t.Fatalf("second login = %d %v", status, body)
	}
	code, _ = totp.GenerateCode(enr["secret"].(string), w.admin.clock.Now())
	resp, sess := c2.do("POST", "/api/v1/auth/login/mfa", map[string]string{"mfa_token": body["mfa_token"].(string), "code": code}, nil)
	expect(t, resp, 200)
	if user(sess)["username"] != "alice" || sess["mfa_enrolment_required"] == true {
		t.Errorf("session = %v", sess)
	}
}

func TestProviderAdminOverHTTP(t *testing.T) {
	t.Parallel()
	w := newLDAPWorld(t)
	tech := w.admin.member("techuser", "technician")
	deptAdmin := w.admin.member("deptadmin", "department_admin")
	base := "/api/v1/auth-providers"

	for _, c := range []*harness{tech, deptAdmin} {
		for _, rt := range []struct{ method, path string }{
			{"GET", base}, {"POST", base}, {"GET", base + "/" + w.provider},
			{"PATCH", base + "/" + w.provider}, {"DELETE", base + "/" + w.provider}, {"POST", base + "/" + w.provider + "/test"},
		} {
			resp, _ := c.do(rt.method, rt.path, map[string]any{}, c.withCSRF())
			if resp.StatusCode != http.StatusForbidden {
				t.Errorf("non-admin %s %s = %d", rt.method, rt.path, resp.StatusCode)
			}
		}
	}

	resp, body := w.admin.do("POST", base+"/"+w.provider+"/test", map[string]string{"username": "alice"}, w.admin.withCSRF())
	expect(t, resp, 200)
	u, _ := body["user"].(map[string]any)
	if body["ok"] != true || u["dn"] != "CN=Alice Smith,"+ldPeople || len(u["groups"].([]any)) != 2 {
		t.Errorf("test = %v", body)
	}
	resp, body = w.admin.do("POST", base, map[string]any{"kind": "ldap", "name": "Plain", "preset": "openldap",
		"config": map[string]any{"url": "ldap://dir.example.org", "user_base_dn": ldPeople}}, w.admin.withCSRF())
	expect(t, resp, 422)
	if errs := body["errors"].(map[string]any); errs["config.url"] == nil {
		t.Errorf("errors = %v", errs)
	}

	// Once someone has signed in with it, it can only be disabled.
	w.login("alice", "alice-pw")
	resp, _ = w.admin.do("DELETE", base+"/"+w.provider, nil, w.admin.withCSRF())
	expect(t, resp, 409)
	resp, _ = w.admin.do("PATCH", base+"/"+w.provider, map[string]any{"enabled": false}, w.admin.withCSRF())
	expect(t, resp, 200)
	if _, status, _ := w.login("alice", "alice-pw"); status != 401 {
		t.Errorf("disabled provider signed someone in: %d", status)
	}
}
