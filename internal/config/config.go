// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package config loads Linnet's bootstrap configuration.
//
// Only what is needed before the database is reachable lives here: the
// database URL, the public base URL, the secret key, the listen address
// and the data directory.
// Everything else is configured in the admin UI and stored in Postgres.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// MinSecretKeyLen is the minimum length of LINNET_SECRET_KEY in bytes.
// The key encrypts TOTP and provider secrets at rest and signs tokens, so it
// must carry at least 256 bits even if it is plain ASCII.
const MinSecretKeyLen = 32

// Config is the bootstrap configuration.
type Config struct {
	DatabaseURL string
	BaseURL     *url.URL
	SecretKey   []byte
	ListenAddr  string
	// DataDir holds files that live outside Postgres (attachments). Back
	// it up together with the database.
	DataDir string
}

// SecureCookies reports whether session cookies should carry the Secure flag.
// It follows the scheme of the public base URL, so a TLS-terminating reverse
// proxy in front of Linnet still gets Secure cookies.
func (c Config) SecureCookies() bool {
	return c.BaseURL.Scheme == "https"
}

// FromEnv builds a Config from a lookup function (os.LookupEnv in production,
// a map in tests).
func FromEnv(lookup func(string) (string, bool)) (Config, error) {
	get := func(k string) string {
		v, _ := lookup(k)
		return strings.TrimSpace(v)
	}

	var errs []error
	cfg := Config{
		DatabaseURL: get("LINNET_DATABASE_URL"),
		ListenAddr:  get("LINNET_LISTEN_ADDR"),
	}
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = ":8080"
	}
	cfg.DataDir = get("LINNET_DATA_DIR")
	if cfg.DataDir == "" {
		cfg.DataDir = "data"
	}

	if cfg.DatabaseURL == "" {
		errs = append(errs, errors.New("LINNET_DATABASE_URL is required"))
	}

	base, err := parseBaseURL(get("LINNET_BASE_URL"))
	if err != nil {
		errs = append(errs, err)
	}
	cfg.BaseURL = base

	// Not trimmed: whitespace in a secret is the operator's business.
	secret, _ := lookup("LINNET_SECRET_KEY")
	switch {
	case secret == "":
		errs = append(errs, errors.New("LINNET_SECRET_KEY is required"))
	case len(secret) < MinSecretKeyLen:
		errs = append(errs, fmt.Errorf("LINNET_SECRET_KEY must be at least %d bytes, got %d", MinSecretKeyLen, len(secret)))
	default:
		cfg.SecretKey = []byte(secret)
	}

	if len(errs) > 0 {
		return Config{}, errors.Join(errs...)
	}
	return cfg, nil
}

func parseBaseURL(raw string) (*url.URL, error) {
	if raw == "" {
		return nil, errors.New("LINNET_BASE_URL is required")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("LINNET_BASE_URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("LINNET_BASE_URL must use http or https, got %q", u.Scheme)
	}
	if u.Host == "" {
		return nil, errors.New("LINNET_BASE_URL must include a host")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("LINNET_BASE_URL must not contain credentials, a query or a fragment")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	return u, nil
}
