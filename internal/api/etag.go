// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/kate-0713/linnet/internal/tickets"
)

// A ticket's ETag is its version (ADR 22): "v12". It names the ticket's
// state, not the bytes of one response, which differ by caller (a
// requester sees less) and by time (SLA clocks).
func versionETag(version int64) string { return `"v` + strconv.FormatInt(version, 10) + `"` }

func ticketETag(version int64) string { return versionETag(version) }

func setTicketETag(w http.ResponseWriter, t tickets.Ticket) {
	w.Header().Set("ETag", ticketETag(t.Version))
}

// ifMatch reads If-Match as ticket versions for a conditional update. No
// header: no condition. "*": any version (the ticket must exist, which
// every update checks anyway). Weak tags and tags that aren't versions
// can never match, so a header with only those fails the condition.
func ifMatch(r *http.Request) tickets.IfMatch {
	h := strings.TrimSpace(r.Header.Get("If-Match"))
	if h == "" || h == "*" {
		return nil
	}
	versions := []int64{}
	for _, tag := range strings.Split(h, ",") {
		tag = strings.TrimSpace(tag)
		if !strings.HasPrefix(tag, `"v`) || !strings.HasSuffix(tag, `"`) || len(tag) < 4 {
			continue // weak (W/"…") or not ours
		}
		if v, err := strconv.ParseInt(tag[2:len(tag)-1], 10, 64); err == nil && v > 0 {
			versions = append(versions, v)
		}
	}
	return &versions
}
