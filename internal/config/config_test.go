// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package config

import (
	"strings"
	"testing"
)

const goodSecret = "0123456789abcdef0123456789abcdef"

func env(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
}

func valid() map[string]string {
	return map[string]string{
		"LINNET_BASE_URL":   "https://help.example.org/",
		"LINNET_SECRET_KEY": goodSecret,
	}
}

func TestFromEnv(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(map[string]string)
		wantErr []string // substrings; nil means success
		check   func(t *testing.T, c Config)
	}{
		{
			name: "valid with defaults",
			check: func(t *testing.T, c Config) {
				if c.ListenAddr != ":8080" {
					t.Errorf("ListenAddr = %q, want :8080", c.ListenAddr)
				}
				if c.DataDir != "data" {
					t.Errorf("DataDir = %q, want data", c.DataDir)
				}
				if got := c.BaseURL.String(); got != "https://help.example.org" {
					t.Errorf("BaseURL = %q, trailing slash not trimmed", got)
				}
				if !c.SecureCookies() {
					t.Error("SecureCookies() = false for https base URL")
				}
			},
		},
		{
			name: "custom listen addr, data dir and http base",
			mutate: func(m map[string]string) {
				m["LINNET_LISTEN_ADDR"] = "127.0.0.1:9000"
				m["LINNET_BASE_URL"] = "http://localhost:9000"
				m["LINNET_DATA_DIR"] = "/var/lib/linnet"
			},
			check: func(t *testing.T, c Config) {
				if c.DataDir != "/var/lib/linnet" {
					t.Errorf("DataDir = %q", c.DataDir)
				}
				if c.ListenAddr != "127.0.0.1:9000" {
					t.Errorf("ListenAddr = %q", c.ListenAddr)
				}
				if c.SecureCookies() {
					t.Error("SecureCookies() = true for http base URL")
				}
			},
		},
		{
			name:    "everything missing reports every error",
			mutate:  func(m map[string]string) { clear(m) },
			wantErr: []string{"LINNET_BASE_URL is required", "LINNET_SECRET_KEY is required"},
		},
		{
			name:    "short secret",
			mutate:  func(m map[string]string) { m["LINNET_SECRET_KEY"] = "too-short" },
			wantErr: []string{"at least 32 bytes"},
		},
		{
			name:    "non-http scheme",
			mutate:  func(m map[string]string) { m["LINNET_BASE_URL"] = "ftp://help.example.org" },
			wantErr: []string{"must use http or https"},
		},
		{
			name:    "missing host",
			mutate:  func(m map[string]string) { m["LINNET_BASE_URL"] = "https:///path" },
			wantErr: []string{"must include a host"},
		},
		{
			name:    "credentials in base URL",
			mutate:  func(m map[string]string) { m["LINNET_BASE_URL"] = "https://user:pw@help.example.org" },
			wantErr: []string{"must not contain credentials"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := valid()
			if tt.mutate != nil {
				tt.mutate(m)
			}
			c, err := FromEnv(env(m))
			if tt.wantErr == nil {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if tt.check != nil {
					tt.check(t, c)
				}
				return
			}
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			for _, want := range tt.wantErr {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %q", err, want)
				}
			}
		})
	}
}

// backup and restore must run with only the data directory set: no base
// URL or secret key in their environment.
func TestDataDirFromEnv(t *testing.T) {
	for _, tc := range []struct {
		env  map[string]string
		want string
	}{
		{nil, "data"},
		{map[string]string{"LINNET_DATA_DIR": "  "}, "data"},
		{map[string]string{"LINNET_DATA_DIR": " /var/lib/linnet "}, "/var/lib/linnet"},
	} {
		if got := DataDirFromEnv(env(tc.env)); got != tc.want {
			t.Errorf("DataDirFromEnv(%v) = %q, want %q", tc.env, got, tc.want)
		}
	}
	if got := ListenAddrFromEnv(env(nil)); got != ":8080" {
		t.Errorf("ListenAddrFromEnv default = %q", got)
	}
	if got := ListenAddrFromEnv(env(map[string]string{"LINNET_LISTEN_ADDR": "127.0.0.1:9000"})); got != "127.0.0.1:9000" {
		t.Errorf("ListenAddrFromEnv = %q", got)
	}
}
