// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"fmt"
	"log/slog"
)

// diskVerdict is what the start-up check makes of the data directory's
// filesystem.
type diskVerdict int

const (
	diskLocal   diskVerdict = iota
	diskUnsure              // a host or user-space share that may be remote
	diskNetwork             // a network filesystem: SQLite's locking isn't safe there
)

// checkLocalDisk refuses a data directory on a network filesystem (NFS,
// SMB and the like): SQLite's locks and WAL shared memory don't work
// reliably there, and the database can be corrupted. Host shares and FUSE
// filesystems (a VM's or container's bind mount, sshfs) only get a
// warning, since they are usually local disks seen through a layer.
func checkLocalDisk(dir string, log *slog.Logger) error {
	kind, verdict, err := filesystemOf(dir)
	if err != nil {
		log.Warn("couldn't tell what kind of disk the data directory is on", "dir", dir, "err", err)
		return nil
	}
	switch verdict {
	case diskNetwork:
		return fmt.Errorf("the data directory %s is on a network filesystem (%s); "+
			"SQLite isn't safe there, so Linnet needs a local disk", dir, kind)
	case diskUnsure:
		log.Warn("the data directory may be on a network or host share; it must be a local disk",
			"dir", dir, "filesystem", kind)
	}
	return nil
}
