// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build darwin

package store

import "golang.org/x/sys/unix"

func filesystemOf(dir string) (string, diskVerdict, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return "", diskLocal, err
	}
	kind := unix.ByteSliceToString(st.Fstypename[:])
	switch kind {
	case "nfs", "smbfs", "afpfs", "webdav", "cifs":
		return kind, diskNetwork, nil
	case "macfuse", "osxfuse", "fusefs":
		return kind, diskUnsure, nil
	}
	return kind, diskLocal, nil
}
