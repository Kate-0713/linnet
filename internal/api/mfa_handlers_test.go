// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
)

func (h *harness) totpCode(secret string) string {
	h.t.Helper()
	c, err := totp.GenerateCodeCustom(secret, h.clock.Now(), totp.ValidateOpts{Period: 30, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1})
	if err != nil {
		h.t.Fatal(err)
	}
	return c
}

// The first admin must enrol in MFA before using anything else, then signs
// in with two steps.
func TestMFAOverHTTP(t *testing.T) {
	t.Parallel()
	h := newHarness(t, false, nil)

	resp, body := h.do("POST", "/api/v1/setup", setupBody(h.svc.SetupToken()), nil)
	expect(t, resp, 201)
	if body["mfa_enrolment_required"] != true || body["mfa_enabled"] != false {
		t.Fatalf("setup session = %v", body)
	}

	t.Run("restricted session reaches only auth endpoints", func(t *testing.T) {
		resp, body := h.do("GET", "/api/v1/setup", nil, nil)
		expect(t, resp, 403)
		if body["detail"] == nil {
			t.Error("no explanation in the 403")
		}
		resp, _ = h.do("GET", "/api/v1/auth/session", nil, nil)
		expect(t, resp, 200)
		resp, _ = h.do("GET", "/healthz", nil, nil)
		expect(t, resp, 200)
	})

	resp, _ = h.do("POST", "/api/v1/auth/mfa/totp", map[string]string{"password": "not it"}, h.withCSRF())
	expect(t, resp, 401)
	resp, _ = h.do("POST", "/api/v1/auth/mfa/totp", map[string]string{"password": testPassword}, nil)
	expect(t, resp, 403) // CSRF still applies

	resp, body = h.do("POST", "/api/v1/auth/mfa/totp", map[string]string{"password": testPassword}, h.withCSRF())
	expect(t, resp, 200)
	secret, _ := body["secret"].(string)
	if secret == "" || body["otpauth_url"] == nil {
		t.Fatalf("enrolment = %v", body)
	}

	resp, _ = h.do("POST", "/api/v1/auth/mfa/totp/confirm", map[string]string{"code": "000000"}, h.withCSRF())
	expect(t, resp, 422)
	resp, body = h.do("POST", "/api/v1/auth/mfa/totp/confirm", map[string]string{"code": h.totpCode(secret)}, h.withCSRF())
	expect(t, resp, 200)
	if codes, _ := body["recovery_codes"].([]any); len(codes) != 10 {
		t.Fatalf("recovery codes = %v", body["recovery_codes"])
	}
	h.clock.Add(30 * time.Second)

	resp, body = h.do("GET", "/api/v1/auth/session", nil, nil)
	expect(t, resp, 200)
	if body["mfa_enrolment_required"] != false || body["mfa_enabled"] != true {
		t.Errorf("session after enrolment = %v", body)
	}
	resp, _ = h.do("GET", "/api/v1/setup", nil, nil)
	expect(t, resp, 200)

	resp, _ = h.do("POST", "/api/v1/auth/mfa/totp/disable", map[string]string{"code": h.totpCode(secret)}, h.withCSRF())
	expect(t, resp, 409) // System admin requires MFA
	h.clock.Add(30 * time.Second)

	resp, _ = h.do("POST", "/api/v1/auth/logout", nil, h.withCSRF())
	expect(t, resp, 204)

	resp, body = h.do("POST", "/api/v1/auth/login", map[string]string{"username": "kate", "password": testPassword}, nil)
	expect(t, resp, 200)
	if sessionCookie(resp) != nil {
		t.Fatal("password step set a session cookie")
	}
	token, _ := body["mfa_token"].(string)
	if body["mfa_required"] != true || token == "" {
		t.Fatalf("login = %v", body)
	}
	resp, _ = h.do("GET", "/api/v1/auth/session", nil, nil)
	expect(t, resp, 401)

	resp, body = h.do("POST", "/api/v1/auth/login/mfa", map[string]string{"mfa_token": token, "code": "000000"}, nil)
	expect(t, resp, 401)
	if body["detail"] != "invalid code" {
		t.Errorf("detail = %v", body["detail"])
	}
	resp, _ = h.do("POST", "/api/v1/auth/login/mfa", map[string]string{"mfa_token": token, "code": h.totpCode(secret)}, nil)
	expect(t, resp, 200)
	if c := sessionCookie(resp); c == nil || !c.HttpOnly {
		t.Fatalf("no session cookie after MFA: %+v", c)
	}
	resp, _ = h.do("GET", "/api/v1/auth/session", nil, nil)
	expect(t, resp, 200)

	resp, _ = h.do("POST", "/api/v1/auth/login/mfa", map[string]string{"mfa_token": token, "code": h.totpCode(secret)}, h.withCSRF())
	expect(t, resp, http.StatusUnauthorized) // challenge is single-use
}
