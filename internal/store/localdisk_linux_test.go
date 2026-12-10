// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build linux

package store

import (
	"log/slog"
	"testing"

	"golang.org/x/sys/unix"
)

func TestClassifyMagic(t *testing.T) {
	for _, tc := range []struct {
		magic uint32
		want  diskVerdict
	}{
		{unix.EXT4_SUPER_MAGIC, diskLocal},
		{unix.XFS_SUPER_MAGIC, diskLocal},
		{unix.BTRFS_SUPER_MAGIC, diskLocal},
		{unix.TMPFS_MAGIC, diskLocal},
		{unix.OVERLAYFS_SUPER_MAGIC, diskLocal}, // a container's own filesystem
		{unix.NFS_SUPER_MAGIC, diskNetwork},
		{unix.SMB_SUPER_MAGIC, diskNetwork},
		{unix.SMB2_SUPER_MAGIC, diskNetwork},
		{unix.CIFS_SUPER_MAGIC, diskNetwork},
		{unix.CEPH_SUPER_MAGIC, diskNetwork},
		{unix.V9FS_MAGIC, diskUnsure},
		{unix.FUSE_SUPER_MAGIC, diskUnsure},
	} {
		if kind, got := classifyMagic(tc.magic); got != tc.want {
			t.Errorf("0x%x (%s): verdict %d, want %d", tc.magic, kind, got, tc.want)
		}
	}
}

func TestCheckLocalDiskAcceptsTempDir(t *testing.T) {
	if err := checkLocalDisk(t.TempDir(), slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
}
