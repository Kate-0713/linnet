// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package notify

import (
	"crypto/tls"
	"crypto/x509"
)

// TrustForTests makes senders trust an httptest TLS server's certificate.
func TrustForTests(roots *x509.CertPool) {
	testRoots = func() *tls.Config { return &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12} }
}
