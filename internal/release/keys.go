// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package release

// PublicKeys are the release-signing keys this build trusts (base64
// Ed25519, from `go run ./cmd/linnet-release keygen`). Releases are signed
// with the matching private key, the RELEASE_SIGNING_KEY Actions secret.
//
// To replace a key: add the new one here and release; sign with it from
// the next release on; then remove the old one. Empty: this build can't
// verify releases, so in-app updates are off.
var PublicKeys = []string{"DHcdndb0zHUoD8Hsftx2D9jcPldTx0f+4UAnkbj/wQ0="}

// buildKey adds a trusted key at build time, without editing this file:
// -ldflags "-X github.com/kate-0713/linnet/internal/release.buildKey=<key>"
// (forks; the update tests).
var buildKey string

func init() {
	if buildKey != "" {
		PublicKeys = append(PublicKeys, buildKey)
	}
}
