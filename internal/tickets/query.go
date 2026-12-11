// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package tickets

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/validate"
)

// Ticket query language, shared by ?q= and saved views:
//
//	status:open,waiting_requester   any of these statuses
//	is:open                         not resolved or closed (is:done: the opposite)
//	priority:critical,high          any of these priorities
//	assignee:me | none | <username>
//	requester:me | <username>
//	category:<name> | none          quote names with spaces: category:"Office 365"
//	tag:<name>,<name> | none        any of these tags; repeat tag: to need several
//	                                (tag:vpn tag:urgent); staff only
//	sla:breached | at_risk          an SLA target missed, or past 80% and still
//	                                running (staff only)
//	due:overdue | week | none | any  overdue = past due and not done; week = due in the next 7 days
//	created:<date>  updated:<date>  due:<date>
//	                                <date> is 2026-12-01, today, yesterday or tomorrow, optionally
//	                                with >, >=, < or <=; a range 2026-12-01..2026-12-07; or a
//	                                window: 7d or 2w = the last N days (for due: the next N days).
//	                                Days follow the instance timezone.
//	sort:newest | oldest | updated | priority | relevance
//	                                relevance is the default when there's search text
//	anything else                   full-text search over title, description and
//	                                (visible) messages, with "quoted phrases",
//	                                OR and -exclusions; IT-42 or 42 finds the ticket
//
// Words with an unknown key (error:404, 10:30) are searched as text, and so
// is anything quoted as a whole ("status:open" finds that literal text).

// Sort orders.
const (
	SortNewest    = "newest"
	SortOldest    = "oldest"
	SortUpdated   = "updated"
	SortPriority  = "priority"
	SortRelevance = "relevance"
)

const dateHelp = "2026-12-01, >2026-12-01, 2026-12-01..2026-12-07, today, yesterday, tomorrow or 7d"

// Due filters.
const (
	DueOverdue = "overdue"
	DueWeek    = "week"
	DueNone    = "none"
	DueAny     = "any"
)

// MaxQueryLen bounds a query string (and a saved view).
const MaxQueryLen = 2000

// ParseQuery turns a query string into a Filter. me resolves "me".
func ParseQuery(q string, me uuid.UUID) (Filter, error) {
	if len(q) > MaxQueryLen {
		return Filter{}, queryErr("is longer than %d characters", MaxQueryLen)
	}
	toks, err := tokenize(q)
	if err != nil {
		return Filter{}, err
	}
	var f Filter
	var text []string
	for _, t := range toks {
		key, val, ok := splitKey(t)
		if !ok {
			text = append(text, t.raw)
			continue
		}
		if val == "" {
			return Filter{}, queryErr("%s: needs a value", key)
		}
		if err := f.apply(key, val, me); err != nil {
			return Filter{}, err
		}
	}
	f.Text = strings.Join(text, " ")
	return f, nil
}

func queryErr(format string, args ...any) error {
	return validate.FieldErrors{"q": fmt.Sprintf(format, args...)}
}

var queryKeys = map[string]bool{
	"status": true, "is": true, "priority": true, "assignee": true, "requester": true,
	"category": true, "due": true, "sort": true, "created": true, "updated": true,
	"tag": true, "sla": true,
}

type token struct {
	raw    string // as written, for free text (keeps quotes for phrase search)
	quoted bool   // the value part was quoted
	value  string
}

// tokenize splits on whitespace, honouring double quotes both for whole
// phrases ("printer jam") and values (category:"Office 365").
func tokenize(q string) ([]token, error) {
	var out []token
	rs := []rune(q)
	for i := 0; i < len(rs); {
		if unicode.IsSpace(rs[i]) {
			i++
			continue
		}
		start := i
		var tok token
		var b strings.Builder
		for i < len(rs) && !unicode.IsSpace(rs[i]) {
			if rs[i] == '"' {
				end := i + 1
				for end < len(rs) && rs[end] != '"' {
					end++
				}
				if end == len(rs) {
					return nil, queryErr("has an unclosed quote")
				}
				b.WriteString(string(rs[i+1 : end]))
				tok.quoted = true
				i = end + 1
				continue
			}
			b.WriteRune(rs[i])
			i++
		}
		tok.raw = string(rs[start:i])
		tok.value = b.String()
		out = append(out, tok)
	}
	return out, nil
}

// splitKey recognises key:value for known keys.
func splitKey(t token) (string, string, bool) {
	k, v, found := strings.Cut(t.raw, ":")
	if !found || !queryKeys[strings.ToLower(k)] {
		return "", "", false
	}
	if t.quoted {
		_, v, _ = strings.Cut(t.value, ":")
	}
	return strings.ToLower(k), v, true
}

func (f *Filter) apply(key, val string, me uuid.UUID) error {
	list := func() []string {
		var out []string
		for _, p := range strings.Split(val, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, strings.ToLower(p))
			}
		}
		return out
	}
	switch key {
	case "status":
		for _, s := range list() {
			if !Status(s).Valid() {
				return queryErr("status: unknown status %q", s)
			}
			f.Statuses = append(f.Statuses, Status(s))
		}
	case "is":
		switch strings.ToLower(val) {
		case "open":
			f.Statuses = append(f.Statuses, StatusNew, StatusOpen, StatusWaitingRequester, StatusWaitingThirdParty)
		case "done":
			f.Statuses = append(f.Statuses, StatusResolved, StatusClosed)
		default:
			return queryErr("is: must be open or done")
		}
	case "priority":
		for _, p := range list() {
			if !Priority(p).Valid() {
				return queryErr("priority: unknown priority %q", p)
			}
			f.Priorities = append(f.Priorities, Priority(p))
		}
	case "assignee":
		switch strings.ToLower(val) {
		case "me":
			f.Assignee, f.AssigneeName, f.Unassigned = &me, "", false
		case "none":
			f.Assignee, f.AssigneeName, f.Unassigned = nil, "", true
		default:
			f.Assignee, f.AssigneeName, f.Unassigned = nil, val, false
		}
	case "requester":
		if strings.EqualFold(val, "me") {
			f.Requester, f.RequesterName = &me, ""
		} else {
			f.Requester, f.RequesterName = nil, val
		}
	case "category":
		if strings.EqualFold(val, "none") {
			f.NoCategory, f.CategoryName = true, ""
		} else {
			f.NoCategory, f.CategoryName = false, val
		}
	case "tag":
		if strings.EqualFold(val, "none") {
			f.NoTags = true
			break
		}
		var names []string // case kept: matched with casefold() in SQL
		for _, n := range strings.Split(val, ",") {
			if n = strings.TrimSpace(n); n != "" {
				names = append(names, n)
			}
		}
		if len(names) == 0 {
			return queryErr("tag: needs a value")
		}
		f.Tags = append(f.Tags, names)
	case "sla":
		switch v := strings.ToLower(val); v {
		case SLABreached, SLAAtRisk:
			f.SLA = v
		default:
			return queryErr("sla: must be breached or at_risk")
		}
	case "due":
		switch d := strings.ToLower(val); d {
		case DueOverdue, DueWeek, DueNone, DueAny:
			f.Due, f.DueOn = d, nil
		default:
			r, ok := parseDateRange(val, true)
			if !ok {
				return queryErr("due: must be overdue, week, none, any or a date (%s)", dateHelp)
			}
			f.Due, f.DueOn = "", &r
		}
	case "created", "updated":
		r, ok := parseDateRange(val, false)
		if !ok {
			return queryErr("%s: must be a date (%s)", key, dateHelp)
		}
		if key == "created" {
			f.Created = &r
		} else {
			f.Updated = &r
		}
	case "sort":
		switch s := strings.ToLower(val); s {
		case SortNewest, SortOldest, SortUpdated, SortPriority, SortRelevance:
			f.Sort = s
		default:
			return queryErr("sort: must be newest, oldest, updated, priority or relevance")
		}
	}
	return nil
}
