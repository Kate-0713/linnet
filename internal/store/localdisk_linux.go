// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build linux

package store

import (
	"fmt"

	"golang.org/x/sys/unix"
)

func filesystemOf(dir string) (string, diskVerdict, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return "", diskLocal, err
	}
	// The field is int64 or int32 depending on the architecture; magic
	// numbers are 32-bit, and some (CIFS) have the top bit set.
	kind, verdict := classifyMagic(uint32(st.Type)) //nolint:gosec // see above
	return kind, verdict, nil
}

// classifyMagic names a Linux filesystem by its statfs magic number.
func classifyMagic(magic uint32) (string, diskVerdict) {
	switch magic {
	case unix.NFS_SUPER_MAGIC:
		return "nfs", diskNetwork
	case unix.SMB_SUPER_MAGIC, unix.SMB2_SUPER_MAGIC, unix.CIFS_SUPER_MAGIC:
		return "smb", diskNetwork
	case unix.AFS_SUPER_MAGIC, 0x6b414653: // AFS, kAFS
		return "afs", diskNetwork
	case unix.CEPH_SUPER_MAGIC:
		return "ceph", diskNetwork
	case unix.CODA_SUPER_MAGIC:
		return "coda", diskNetwork
	case unix.NCP_SUPER_MAGIC:
		return "ncp", diskNetwork
	case unix.V9FS_MAGIC:
		return "9p", diskUnsure
	case unix.FUSE_SUPER_MAGIC:
		return "fuse", diskUnsure
	}
	return fmt.Sprintf("0x%x", magic), diskLocal
}
