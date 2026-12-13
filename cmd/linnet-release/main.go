// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Command linnet-release signs releases (ADR 28). It isn't shipped.
//
//	linnet-release keygen             make a key pair: the public key goes in
//	                                  internal/release/keys.go, the private
//	                                  key in the RELEASE_SIGNING_KEY secret
//	linnet-release sign SHA256SUMS    write SHA256SUMS.sig, with the private
//	                                  key from $RELEASE_SIGNING_KEY
//	linnet-release verify SHA256SUMS  check SHA256SUMS.sig against the keys
//	                                  this build trusts
package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/kate-0713/linnet/internal/release"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "linnet-release:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("want keygen, sign <file> or verify <file>")
	}
	switch args[0] {
	case "keygen":
		pub, priv, err := release.GenerateKey()
		if err != nil {
			return err
		}
		fmt.Printf("public key (add to release.PublicKeys):\n  %s\n", pub)
		fmt.Printf("private key (the RELEASE_SIGNING_KEY secret; keep it nowhere else but a password manager):\n  %s\n", priv)
		return nil
	case "sign", "verify":
		if len(args) != 2 {
			return fmt.Errorf("%s needs the SHA256SUMS file", args[0])
		}
		sums, err := os.ReadFile(args[1]) //nolint:gosec // the file to sign is the operator's argument
		if err != nil {
			return err
		}
		if _, err := release.Sums(sums); err != nil {
			return err
		}
		if args[0] == "verify" {
			sig, err := os.ReadFile(args[1] + ".sig") //nolint:gosec // beside the operator's argument
			if err != nil {
				return err
			}
			if err := release.Verify(release.PublicKeys, sums, sig); err != nil {
				return err
			}
			fmt.Println("ok")
			return nil
		}
		key, err := release.PrivateKey(os.Getenv("RELEASE_SIGNING_KEY"))
		if err != nil {
			return err
		}
		// The signature must verify with a key this build trusts, or
		// installs would refuse the release.
		sig := release.Sign(key, sums)
		if err := release.Verify(release.PublicKeys, sums, sig); err != nil {
			return fmt.Errorf("the signing key isn't one of release.PublicKeys: %w", err)
		}
		return os.WriteFile(args[1]+".sig", sig, 0o644) //nolint:gosec // a public release asset
	}
	return fmt.Errorf("unknown command %q", args[0])
}
