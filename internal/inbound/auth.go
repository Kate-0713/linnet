// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package inbound

import (
	"strings"
)

// Authenticated reports whether the receiving mail server vouched for the
// sender (RFC 8601 Authentication-Results): DMARC pass, or DKIM or SPF
// pass for a domain aligned with the From address. Anyone can put any
// address in From, so without this a stranger could reply on someone
// else's ticket.
//
// headers are the message's Authentication-Results, topmost first. The
// topmost was added by the server that delivered to the mailbox; the
// sender can add any below it. With authservID set only headers from that
// server count (the sender could also add one on top if the receiving
// server doesn't strip them; most do).
func Authenticated(headers []string, fromAddr, authservID string) (bool, string) {
	dom := strings.ToLower(domainOf(fromAddr))
	if dom == "" {
		return false, "no sender domain"
	}
	var use []string
	for _, h := range headers {
		id, _ := authservOf(h)
		if authservID == "" || strings.EqualFold(id, authservID) {
			use = append(use, h)
			if authservID == "" {
				break // the topmost only
			}
		}
	}
	if len(use) == 0 {
		if authservID != "" {
			return false, "no Authentication-Results from " + authservID
		}
		return false, "no Authentication-Results"
	}
	for _, h := range use {
		_, results := authservOf(h)
		for _, r := range results {
			switch {
			case r.method == "dmarc" && r.result == "pass":
				if hf := r.props["header.from"]; hf == "" || strings.EqualFold(hf, dom) {
					return true, "dmarc=pass"
				}
			case r.method == "dkim" && r.result == "pass":
				if aligned(r.props["header.d"], dom) {
					return true, "dkim=pass"
				}
				if i := strings.LastIndexByte(r.props["header.i"], '@'); i >= 0 && aligned(r.props["header.i"][i+1:], dom) {
					return true, "dkim=pass"
				}
			case r.method == "spf" && r.result == "pass":
				mf := r.props["smtp.mailfrom"]
				if i := strings.LastIndexByte(mf, '@'); i >= 0 {
					mf = mf[i+1:]
				}
				if aligned(mf, dom) {
					return true, "spf=pass"
				}
			}
		}
	}
	return false, "the sender's domain didn't pass DMARC, DKIM or SPF"
}

// aligned is relaxed alignment, approximately: the same domain or one a
// subdomain of the other. Domains without a dot (a bare TLD) never align.
func aligned(d, from string) bool {
	d = strings.ToLower(strings.TrimSuffix(d, "."))
	if d == "" || !strings.Contains(d, ".") {
		return false
	}
	return d == from || strings.HasSuffix(from, "."+d) || strings.HasSuffix(d, "."+from)
}

type authResult struct {
	method, result string
	props          map[string]string
}

// authservOf splits an Authentication-Results value into its authserv-id
// and results. It's forgiving: unknown syntax is skipped, never trusted.
func authservOf(v string) (string, []authResult) {
	v = stripComments(v)
	parts := strings.Split(v, ";")
	id := strings.Fields(strings.TrimSpace(parts[0]))
	authserv := ""
	if len(id) > 0 {
		authserv = id[0]
	}
	var out []authResult
	for _, p := range parts[1:] {
		f := strings.Fields(p)
		if len(f) == 0 {
			continue
		}
		mr := strings.SplitN(f[0], "=", 2)
		if len(mr) != 2 {
			continue // "none" and friends
		}
		r := authResult{method: strings.ToLower(mr[0]), result: strings.ToLower(mr[1]), props: map[string]string{}}
		for _, kv := range f[1:] {
			if k, val, ok := strings.Cut(kv, "="); ok {
				r.props[strings.ToLower(k)] = strings.Trim(val, `"`)
			}
		}
		out = append(out, r)
	}
	return authserv, out
}

// stripComments removes (comments), which may nest.
func stripComments(s string) string {
	var b strings.Builder
	depth := 0
	for _, r := range s {
		switch {
		case r == '(':
			depth++
		case r == ')' && depth > 0:
			depth--
		case depth == 0:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func domainOf(addr string) string {
	if i := strings.LastIndexByte(addr, '@'); i >= 0 {
		return addr[i+1:]
	}
	return ""
}
