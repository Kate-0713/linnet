// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package tickets

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/validate"
)

func TestParseQuery(t *testing.T) {
	me := uuid.Must(uuid.NewV7())
	tests := []struct {
		q    string
		want Filter
	}{
		{"", Filter{}},
		{"printer jam", Filter{Text: "printer jam"}},
		{`"printer jam" -toner OR fuser`, Filter{Text: `"printer jam" -toner OR fuser`}},
		{"status:open,waiting_requester", Filter{Statuses: []Status{StatusOpen, StatusWaitingRequester}}},
		{"STATUS:Open", Filter{Statuses: []Status{StatusOpen}}},
		{"is:open", Filter{Statuses: []Status{StatusNew, StatusOpen, StatusWaitingRequester, StatusWaitingThirdParty}}},
		{"is:done", Filter{Statuses: []Status{StatusResolved, StatusClosed}}},
		{"priority:critical,high", Filter{Priorities: []Priority{PriorityCritical, PriorityHigh}}},
		{"assignee:me", Filter{Assignee: &me}},
		{"assignee:none", Filter{Unassigned: true}},
		{"assignee:Sam", Filter{AssigneeName: "Sam"}},
		{"assignee:sam assignee:me", Filter{Assignee: &me}}, // last wins
		{"requester:me", Filter{Requester: &me}},
		{"requester:kate", Filter{RequesterName: "kate"}},
		{"category:Hardware", Filter{CategoryName: "Hardware"}},
		{`category:"Office 365"`, Filter{CategoryName: "Office 365"}},
		// Quoting the whole token searches for it literally: the escape
		// hatch for text that looks like a filter.
		{`"category:Office 365"`, Filter{Text: `"category:Office 365"`}},
		{"category:none", Filter{NoCategory: true}},
		{"tag:vpn", Filter{Tags: [][]string{{"vpn"}}}},
		{"tag:VPN,Urgent", Filter{Tags: [][]string{{"VPN", "Urgent"}}}}, // case kept; matched case-insensitively
		{`tag:vpn tag:"on hold"`, Filter{Tags: [][]string{{"vpn"}, {"on hold"}}}},
		{"tag:none", Filter{NoTags: true}},
		{"sla:breached", Filter{SLA: SLABreached}},
		{"SLA:At_Risk", Filter{SLA: SLAAtRisk}},
		{"tag:a,,b", Filter{Tags: [][]string{{"a", "b"}}}},
		{"due:overdue", Filter{Due: DueOverdue}},
		{"sort:priority", Filter{Sort: SortPriority}},
		{"error:404 at 10:30", Filter{Text: "error:404 at 10:30"}},
		{"is:open assignee:me vpn", Filter{
			Statuses: []Status{StatusNew, StatusOpen, StatusWaitingRequester, StatusWaitingThirdParty},
			Assignee: &me, Text: "vpn",
		}},
		{"  spaced   out  ", Filter{Text: "spaced out"}},
	}
	for _, tt := range tests {
		t.Run(tt.q, func(t *testing.T) {
			got, err := ParseQuery(tt.q, me)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got  %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

func TestParseQueryErrors(t *testing.T) {
	bad := []string{
		"status:bogus",
		"status:",
		"is:maybe",
		"priority:urgent",
		"due:someday",
		"created:2026-13-01",
		"created:2026-12-07..2026-12-01",
		"updated:0d",
		"created:>soon",
		"sort:random",
		`"unclosed`,
		`category:"Office 365`,
		"tag:",
		"sla:late",
		"tag:,",
		strings.Repeat("a", MaxQueryLen+1),
	}
	for _, q := range bad {
		t.Run(q[:min(len(q), 20)], func(t *testing.T) {
			_, err := ParseQuery(q, uuid.Nil)
			var fe validate.FieldErrors
			if !errors.As(err, &fe) || fe["q"] == "" {
				t.Fatalf("err = %v, want a field error on q", err)
			}
		})
	}
}
