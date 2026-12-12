// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package tickets_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/page"
	"github.com/kate-0713/linnet/internal/tickets"
	"github.com/kate-0713/linnet/internal/validate"
)

// searchWorld seeds IT with a handful of distinctive tickets.
//
//	IT-1  "Printer jammed again"      req   high/high (critical), Hardware, assigned tech, overdue
//	IT-2  "VPN drops every hour"      req2  low/low (planning), internal note mentions "firmware"
//	IT-3  "New starter laptop"        req   due in 3 days, public reply mentions "docking"
//	IT-4  "Paper jam in tray 2"       req2  resolved
type searchWorld struct {
	*world
	keys map[string]int64
}

func newSearchWorld(t *testing.T) *searchWorld {
	t.Helper()
	w := newWorld(t)
	ctx := context.Background()
	tech, req, req2 := w.as(w.tech, w.it), w.as(w.req, w.it), w.as(w.req2, w.it)
	hw := w.category(w.it, "Hardware", false)
	mk := func(c tickets.Caller, in tickets.CreateInput) int64 {
		t.Helper()
		tk, err := w.svc.Create(ctx, c, in)
		if err != nil {
			t.Fatal(err)
		}
		w.clock.Add(time.Minute) // distinct created/updated times
		return tk.Number
	}
	sw := &searchWorld{world: w, keys: map[string]int64{}}
	sw.keys["printer"] = mk(req, tickets.CreateInput{Title: "Printer jammed again", Description: "The office printers keep jamming", Impact: tickets.LevelHigh, Urgency: tickets.LevelHigh, Category: &hw})
	sw.keys["vpn"] = mk(req2, tickets.CreateInput{Title: "VPN drops every hour", Impact: tickets.LevelLow, Urgency: tickets.LevelLow})
	sw.keys["laptop"] = mk(req, tickets.CreateInput{Title: "New starter laptop", Description: "For Monday"})
	sw.keys["paper"] = mk(req2, tickets.CreateInput{Title: "Paper jam in tray 2", Description: "toner smudges too"})

	past, soon := w.clock.Now().Add(-48*time.Hour), w.clock.Now().Add(72*time.Hour)
	must := func(_ tickets.Ticket, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(w.svc.Update(ctx, tech, sw.keys["printer"], tickets.Patch{
		Assignee: tickets.Field[uuid.UUID]{Set: true, Value: &w.tech}, DueAt: tickets.Field[time.Time]{Set: true, Value: &past},
	}))
	must(w.svc.Update(ctx, tech, sw.keys["laptop"], tickets.Patch{DueAt: tickets.Field[time.Time]{Set: true, Value: &soon}}))
	must(w.svc.Update(ctx, tech, sw.keys["paper"], tickets.Patch{Status: ptr(tickets.StatusResolved)}))
	// updated_at comes from the database clock, which has millisecond
	// precision: keep the last two touches in distinct milliseconds.
	time.Sleep(2 * time.Millisecond)
	if _, _, err := w.svc.AddMessage(ctx, tech, sw.keys["vpn"], tickets.MessageInput{Body: "Probably the firmware on the gateway", Visibility: tickets.Internal}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	if _, _, err := w.svc.AddMessage(ctx, tech, sw.keys["laptop"], tickets.MessageInput{Body: "A docking station is on order"}); err != nil {
		t.Fatal(err)
	}
	return sw
}

func (sw *searchWorld) find(t *testing.T, c tickets.Caller, q string) []int64 {
	t.Helper()
	f, err := tickets.ParseQuery(q, c.UserID)
	if err != nil {
		t.Fatalf("parse %q: %v", q, err)
	}
	f.Limit = 50
	ts, _, err := sw.svc.List(context.Background(), c, f)
	if err != nil {
		t.Fatalf("search %q: %v", q, err)
	}
	out := []int64{}
	for _, tk := range ts {
		out = append(out, tk.Number)
	}
	slices.Sort(out)
	return out
}

func TestSearch(t *testing.T) {
	t.Parallel()
	sw := newSearchWorld(t)
	k := sw.keys
	tech := sw.as(sw.tech, sw.it)
	nums := func(names ...string) []int64 {
		out := []int64{}
		for _, n := range names {
			out = append(out, k[n])
		}
		slices.Sort(out)
		return out
	}

	tests := []struct {
		q    string
		want []int64
	}{
		{"printer", nums("printer")},
		{"jamming", nums("printer", "paper")}, // stemming: jamming ~ jammed ~ jam
		{`"paper jam"`, nums("paper")},
		{"jam -toner", nums("printer")},
		{"vpn OR laptop", nums("vpn", "laptop")},
		{"printr", nums("printer")}, // typo, via trigram title match
		// Every word must match: fuzzy title matching mustn't let "printer"
		// alone through when another word rules the ticket out.
		{"printer smudges", []int64{}},
		{"printers jammed", nums("printer")},
		{"docking", nums("laptop")}, // public reply text
		{"firmware", nums("vpn")},   // internal note text, for a technician
		{"IT-3", nums("laptop")},
		{"3", nums("laptop")},
		{"nothing matches this", []int64{}},
		{"priority:critical", nums("printer")},
		{"priority:critical,planning", nums("printer", "vpn")},
		{"assignee:tech", nums("printer")},
		{"assignee:none is:open", nums("vpn", "laptop")},
		{"assignee:me", nums("printer")},
		{"requester:req2", nums("vpn", "paper")},
		{"category:hardware", nums("printer")},
		{"category:none", nums("vpn", "laptop", "paper")},
		{"category:Nonexistent", []int64{}},
		{"due:overdue", nums("printer")},
		{"due:week", nums("laptop")},
		{"due:none", nums("vpn", "paper")},
		{"is:done", nums("paper")},
		{"is:open jam", nums("printer")},
		{"assignee:nobody-by-that-name", []int64{}},
	}
	for _, tt := range tests {
		t.Run(tt.q, func(t *testing.T) {
			if got := sw.find(t, tech, tt.q); !slices.Equal(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

// Search must not become a side channel around visibility rules.
func TestSearchRespectsVisibility(t *testing.T) {
	t.Parallel()
	sw := newSearchWorld(t)
	req, req2, auditor := sw.as(sw.req, sw.it), sw.as(sw.req2, sw.it), sw.as(sw.auditor, sw.it)

	// req2 owns the VPN ticket, but "firmware" only appears in an internal note.
	if got := sw.find(t, req2, "firmware"); len(got) != 0 {
		t.Errorf("requester found a ticket through an internal note: %v", got)
	}
	if got := sw.find(t, auditor, "firmware"); !slices.Equal(got, []int64{sw.keys["vpn"]}) {
		t.Errorf("auditor (may read notes) got %v", got)
	}
	// Requesters never see other people's tickets, however they search.
	for _, q := range []string{"vpn", "requester:req2", "IT-2", "paper", ""} {
		for _, n := range sw.find(t, req, q) {
			if n != sw.keys["printer"] && n != sw.keys["laptop"] {
				t.Errorf("req searching %q found someone else's ticket #%d", q, n)
			}
		}
	}
	if got := sw.find(t, req, "docking"); !slices.Equal(got, []int64{sw.keys["laptop"]}) {
		t.Errorf("requester can't find own ticket by public reply: %v", got)
	}
	// Another department's technician can't search IT through IT's scope.
	if got := sw.find(t, sw.as(sw.facTech, sw.it), "printer"); len(got) != 0 {
		t.Errorf("Facilities tech found IT tickets: %v", got)
	}
}

func TestSearchSortAndPaging(t *testing.T) {
	t.Parallel()
	sw := newSearchWorld(t)
	ctx := context.Background()
	tech := sw.as(sw.tech, sw.it)
	k := sw.keys

	all := func(sort string) []int64 {
		t.Helper()
		var out []int64
		cursor := ""
		for range 10 {
			ts, next, err := sw.svc.List(ctx, tech, tickets.Filter{Sort: sort, Limit: 1, Cursor: cursor})
			if err != nil {
				t.Fatal(err)
			}
			for _, tk := range ts {
				out = append(out, tk.Number)
			}
			if next == "" {
				return out
			}
			cursor = next
		}
		t.Fatal("paging didn't end")
		return nil
	}
	// Updates happened in seeding order printer, laptop, paper, then the
	// replies touched vpn and laptop last.
	tests := map[string][]int64{
		tickets.SortNewest:   {k["paper"], k["laptop"], k["vpn"], k["printer"]},
		tickets.SortOldest:   {k["printer"], k["vpn"], k["laptop"], k["paper"]},
		tickets.SortPriority: {k["printer"], k["paper"], k["laptop"], k["vpn"]}, // critical, medium (newest first), planning
	}
	for sort, want := range tests {
		t.Run(sort, func(t *testing.T) {
			if got := all(sort); !slices.Equal(got, want) {
				t.Errorf("got %v, want %v", got, want)
			}
		})
	}
	t.Run(tickets.SortUpdated, func(t *testing.T) {
		got := all(tickets.SortUpdated)
		if len(got) != 4 || got[0] != k["laptop"] || got[1] != k["vpn"] {
			t.Errorf("got %v: last touched (laptop reply, then vpn note) should lead", got)
		}
	})

	t.Run("bad cursors", func(t *testing.T) {
		_, next, _ := sw.svc.List(ctx, tech, tickets.Filter{Sort: tickets.SortNewest, Limit: 1})
		for name, f := range map[string]tickets.Filter{
			"garbage":         {Cursor: "!!!", Limit: 1},
			"from other sort": {Cursor: next, Sort: tickets.SortPriority, Limit: 1},
		} {
			_, _, err := sw.svc.List(ctx, tech, f)
			if !errors.Is(err, page.ErrCursor) {
				t.Errorf("%s: err = %v", name, err)
			}
		}
	})
}

// User input only ever travels as parameters.
func TestSearchInjection(t *testing.T) {
	t.Parallel()
	sw := newSearchWorld(t)
	tech := sw.as(sw.tech, sw.it)
	for _, q := range []string{
		`'; DROP TABLE tickets; --`,
		`assignee:"x' OR '1'='1"`,
		`category:"') OR true --"`,
		`requester:%`,
		`\x00 $1 :: ; '`,
	} {
		if got := sw.find(t, tech, q); len(got) != 0 {
			t.Errorf("%q matched %v", q, got)
		}
	}
	if got := sw.find(t, tech, ""); len(got) != 4 {
		t.Fatalf("tickets table damaged: %v", got)
	}
	// FTS5 query syntax is searched as plain words, never interpreted: a
	// column filter can't reach another column, and nothing is a syntax
	// error (find fails the test on any error).
	for _, q := range []string{
		`title:printer`, `description_md:toner`, `{title description_md}: jam`, `NEAR(printer jam)`,
		`print*`, `^printer`, `printer AND NOT`, `(((`, `"" "" ""`, `-`, `OR`, `- OR -`,
	} {
		sw.find(t, tech, q)
	}
	if got := sw.find(t, tech, `title:toner`); len(got) != 0 {
		t.Errorf("title:toner matched %v: the text was read as a column filter", got)
	}
}

func TestDateFiltersAndTimezone(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	tech := w.as(w.tech, w.it)
	// Fix "now" at 00:30 BST on Thu 2 July 2026 (23:30 UTC on 1 July).
	w.clock.t = time.Date(2026, 7, 1, 23, 30, 0, 0, time.UTC)
	at := func(title string, created time.Time) int64 {
		t.Helper()
		tk := w.create(tech, title)
		w.exec(`UPDATE tickets SET created_at = ?1 WHERE id = ?2`, created, tk.ID)
		return tk.Number
	}
	justNow := at("just now", time.Date(2026, 7, 1, 23, 20, 0, 0, time.UTC))        // 00:20 BST, 2 July
	lateLast := at("late on the 1st", time.Date(2026, 7, 1, 22, 0, 0, 0, time.UTC)) // 23:00 BST, 1 July
	old := at("June", time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC))

	find := func(q string) []int64 {
		t.Helper()
		f, err := tickets.ParseQuery(q, w.tech)
		if err != nil {
			t.Fatal(err)
		}
		f.Limit = 50
		ts, _, err := w.svc.List(ctx, tech, f)
		if err != nil {
			t.Fatal(err)
		}
		out := []int64{}
		for _, tk := range ts {
			out = append(out, tk.Number)
		}
		slices.Sort(out)
		return out
	}
	sorted := func(n ...int64) []int64 { slices.Sort(n); return n }

	// Without a timezone setting, days are UTC: it's still 1 July.
	if got := find("created:today"); !slices.Equal(got, sorted(justNow, lateLast)) {
		t.Errorf("UTC today = %v", got)
	}
	london, _ := time.LoadLocation("Europe/London")
	w.svc.SetTimezone(func(context.Context) (*time.Location, error) { return london, nil })

	tests := map[string][]int64{
		"created:today":                  {justNow},
		"created:yesterday":              {lateLast},
		"created:2026-07-01":             {lateLast},
		"created:<2026-07-01":            {old},
		"created:2026-06-01..2026-06-30": {old},
		"created:7d":                     sorted(justNow, lateLast),
		"created:>=2026-06-10":           sorted(justNow, lateLast, old),
		"created:2026-07-02 just":        {justNow},
	}
	for q, want := range tests {
		t.Run(q, func(t *testing.T) {
			if got := find(q); !slices.Equal(got, sorted(want...)) {
				t.Errorf("got %v, want %v", got, want)
			}
		})
	}

	t.Run("due dates", func(t *testing.T) {
		due := time.Date(2026, 7, 2, 16, 0, 0, 0, london) // 4pm today, London
		if _, err := w.svc.Update(ctx, tech, old, tickets.Patch{DueAt: tickets.Field[time.Time]{Set: true, Value: &due}}); err != nil {
			t.Fatal(err)
		}
		for q, want := range map[string][]int64{"due:today": {old}, "due:tomorrow": {}, "due:7d": {old}, "due:<=today": {old}} {
			if got := find(q); !slices.Equal(got, want) {
				t.Errorf("%s = %v, want %v", q, got, want)
			}
		}
	})
}

func TestRelevance(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	tech := w.as(w.tech, w.it)
	mk := func(title, desc string) int64 {
		tk, err := w.svc.Create(ctx, tech, tickets.CreateInput{Title: title, Description: desc})
		if err != nil {
			t.Fatal(err)
		}
		return tk.Number
	}
	inBody := mk("Laptop issue", "The VPN client crashes on start")
	inTitle := mk("VPN down", "")
	both := mk("VPN slow", "VPN throughput halves after an hour on VPN")
	inMessage := mk("Remote access", "")
	if _, _, err := w.svc.AddMessage(ctx, tech, inMessage, tickets.MessageInput{Body: "Could be the VPN"}); err != nil {
		t.Fatal(err)
	}
	mk("Unrelated", "printer")

	page := func(f tickets.Filter) ([]int64, string) {
		t.Helper()
		ts, next, err := w.svc.List(ctx, tech, f)
		if err != nil {
			t.Fatal(err)
		}
		out := []int64{}
		for _, tk := range ts {
			out = append(out, tk.Number)
		}
		return out, next
	}

	// Text with no sort given orders by relevance: title + body beats title
	// beats body; a message-only match comes last.
	got, _ := page(tickets.Filter{Text: "vpn", Limit: 10})
	want := []int64{both, inTitle, inBody, inMessage}
	if !slices.Equal(got, want) {
		t.Errorf("relevance order = %v, want %v", got, want)
	}

	// Paging one at a time gives the same order.
	var paged []int64
	cursor := ""
	for range 10 {
		p, next := page(tickets.Filter{Text: "vpn", Sort: tickets.SortRelevance, Limit: 1, Cursor: cursor})
		paged = append(paged, p...)
		if next == "" {
			break
		}
		cursor = next
	}
	if !slices.Equal(paged, want) {
		t.Errorf("paged = %v, want %v", paged, want)
	}

	// An explicit sort still wins over relevance.
	if got, _ := page(tickets.Filter{Text: "vpn", Sort: tickets.SortOldest, Limit: 10}); !slices.Equal(got, []int64{inBody, inTitle, both, inMessage}) {
		t.Errorf("sort:oldest with text = %v", got)
	}
	_, _, err := w.svc.List(ctx, tech, tickets.Filter{Sort: tickets.SortRelevance})
	var fe validate.FieldErrors
	if !errors.As(err, &fe) || fe["sort"] == "" {
		t.Errorf("relevance without text: %v", err)
	}
}
