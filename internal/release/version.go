// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package release knows about Linnet's published releases (ADR 28): which
// is newest, and whether a downloaded one is genuine.
package release

import (
	"strconv"
	"strings"
)

// Version is a release version, vMAJOR.MINOR.PATCH with an optional
// pre-release suffix.
type Version struct {
	Major, Minor, Patch int
	Pre                 string
}

// ParseVersion reads "v1.2.3" or "1.2.3-rc.1". Builds that aren't
// releases ("dev", "v1.2.3-4-gabcdef", "-dirty") don't parse.
func ParseVersion(s string) (Version, bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	core, pre, _ := strings.Cut(s, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return Version{}, false
	}
	var n [3]int
	for i, p := range parts {
		v, err := strconv.Atoi(p)
		if err != nil || v < 0 || (len(p) > 1 && p[0] == '0') {
			return Version{}, false
		}
		n[i] = v
	}
	// git describe between tags ("1.2.3-4-gabcdef") and local changes
	// ("-dirty") aren't releases.
	if strings.Contains(pre, "dirty") || describeSuffix(pre) {
		return Version{}, false
	}
	return Version{n[0], n[1], n[2], pre}, true
}

func describeSuffix(pre string) bool {
	f := strings.Split(pre, "-")
	if len(f) < 2 {
		return false
	}
	_, err := strconv.Atoi(f[0])
	return err == nil && strings.HasPrefix(f[1], "g")
}

func (v Version) String() string {
	s := "v" + strconv.Itoa(v.Major) + "." + strconv.Itoa(v.Minor) + "." + strconv.Itoa(v.Patch)
	if v.Pre != "" {
		s += "-" + v.Pre
	}
	return s
}

// Less orders versions; a pre-release comes before its release.
// Pre-release identifiers compare as strings, which is enough for rc.N
// with single digits and for how Linnet tags.
func (v Version) Less(o Version) bool {
	switch {
	case v.Major != o.Major:
		return v.Major < o.Major
	case v.Minor != o.Minor:
		return v.Minor < o.Minor
	case v.Patch != o.Patch:
		return v.Patch < o.Patch
	case v.Pre == o.Pre:
		return false
	case v.Pre == "":
		return false
	case o.Pre == "":
		return true
	}
	return v.Pre < o.Pre
}
