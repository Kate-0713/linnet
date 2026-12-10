// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build windows

package store

import (
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func filesystemOf(dir string) (string, diskVerdict, error) {
	vol := filepath.VolumeName(dir)
	if strings.HasPrefix(vol, `\\`) {
		return "unc", diskNetwork, nil // \\server\share
	}
	root, err := windows.UTF16PtrFromString(vol + `\`)
	if err != nil {
		return "", diskLocal, err
	}
	if windows.GetDriveType(root) == windows.DRIVE_REMOTE {
		return "network drive", diskNetwork, nil
	}
	return "local", diskLocal, nil
}
