// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package tickets

import "testing"

func TestMatrix(t *testing.T) {
	want := map[[2]Level]Priority{
		{LevelHigh, LevelHigh}: PriorityCritical, {LevelHigh, LevelMedium}: PriorityHigh, {LevelHigh, LevelLow}: PriorityMedium,
		{LevelMedium, LevelHigh}: PriorityHigh, {LevelMedium, LevelMedium}: PriorityMedium, {LevelMedium, LevelLow}: PriorityLow,
		{LevelLow, LevelHigh}: PriorityMedium, {LevelLow, LevelMedium}: PriorityLow, {LevelLow, LevelLow}: PriorityPlanning,
	}
	for in, w := range want {
		if got := matrix(in[0], in[1]); got != w {
			t.Errorf("matrix(impact=%s, urgency=%s) = %s, want %s", in[0], in[1], got, w)
		}
	}
}

func TestCanSetManually(t *testing.T) {
	all := []Status{StatusNew, StatusOpen, StatusWaitingRequester, StatusWaitingThirdParty, StatusResolved, StatusClosed}
	allowed := map[[2]Status]bool{}
	for _, from := range []Status{StatusNew, StatusOpen, StatusWaitingRequester, StatusWaitingThirdParty, StatusResolved} {
		for _, to := range []Status{StatusOpen, StatusWaitingRequester, StatusWaitingThirdParty, StatusResolved} {
			allowed[[2]Status{from, to}] = true
		}
	}
	allowed[[2]Status{StatusResolved, StatusClosed}] = true

	for _, from := range all {
		for _, to := range all {
			if got := canSetManually(from, to); got != allowed[[2]Status{from, to}] {
				t.Errorf("canSetManually(%s, %s) = %v", from, to, got)
			}
		}
	}
	if canSetManually(StatusOpen, "bogus") {
		t.Error("unknown status accepted")
	}
}

func TestEnumRoundTrips(t *testing.T) {
	for l, n := range levelNum {
		if levelFrom(n) != l {
			t.Errorf("level %s", l)
		}
	}
	for p, n := range priorityNum {
		if priorityFrom(n) != p {
			t.Errorf("priority %s", p)
		}
	}
	if ticketKey("IT", 1042) != "IT-1042" {
		t.Error("key format")
	}
}
