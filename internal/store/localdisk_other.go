// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !linux && !darwin && !windows

package store

// filesystemOf can't tell on this platform; the docs carry the rule.
func filesystemOf(string) (string, diskVerdict, error) {
	return "unknown", diskLocal, nil
}
