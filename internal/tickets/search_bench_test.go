// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package tickets_test

import (
	"context"
	"database/sql"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/rbac"
	"github.com/kate-0713/linnet/internal/store"
	"github.com/kate-0713/linnet/internal/testutil/storetest"
	"github.com/kate-0713/linnet/internal/tickets"
)

// BenchmarkSearch measures List on 20,000 tickets in one department (plus
// 5,000 in another, which scoping must skip), each with two messages, one
// of them internal: the scale ADR 9's Postgres numbers were taken at.
//
//	go test ./internal/tickets -run '^$' -bench Search -benchtime 20x
func BenchmarkSearch(b *testing.B) {
	ctx := context.Background()
	var db *store.DB
	seeded := false
	if dir := os.Getenv("LINNET_BENCH_DIR"); dir != "" {
		// Keep the seeded database between runs while tuning queries.
		var err error
		if db, err = store.Open(ctx, dir, store.Options{}); err != nil {
			b.Fatal(err)
		}
		b.Cleanup(func() { _ = db.Close() })
		_ = db.QueryRowContext(ctx, `SELECT count(*) > 0 FROM tickets`).Scan(&seeded)
	} else {
		db = storetest.New(b)
	}
	roles := rbac.NewStore(db)
	if err := roles.EnsureBuiltinRoles(ctx); err != nil {
		b.Fatal(err)
	}
	it, fac := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	tech, req := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	if seeded {
		for _, r := range []struct {
			id *uuid.UUID
			q  string
		}{
			{&it, `SELECT id FROM departments WHERE slug = 'it'`},
			{&tech, `SELECT id FROM users WHERE username = 'tech'`},
			{&req, `SELECT id FROM users WHERE username = 'req'`},
		} {
			if err := db.QueryRowContext(ctx, r.q).Scan(r.id); err != nil {
				b.Fatal(err)
			}
		}
	}
	exec := func(tx *sql.Tx, q string, args ...any) {
		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			b.Fatalf("%s: %v", q, err)
		}
	}
	start := time.Now()
	err := db.InTx(ctx, func(tx *sql.Tx) error {
		if seeded {
			return nil
		}
		exec(tx, `INSERT INTO departments (id, name, slug, ticket_prefix) VALUES (?, 'IT', 'it', 'IT'), (?, 'Facilities', 'facilities', 'FAC')`, it, fac)
		exec(tx, `INSERT INTO users (id, username, display_name) VALUES (?, 'tech', 'Tech'), (?, 'req', 'Req')`, tech, req)
		exec(tx, `INSERT INTO memberships (user_id, department_id, role_id) SELECT ?, ?, id FROM roles WHERE key = 'technician'`, tech, it)
		exec(tx, `INSERT INTO memberships (user_id, department_id, role_id) SELECT ?, ?, id FROM roles WHERE key = 'requester'`, req, it)
		rng := rand.New(rand.NewPCG(1, 2))
		for d, n := range map[uuid.UUID]int{it: 20000, fac: 5000} {
			for i := 1; i <= n; i++ {
				id := uuid.Must(uuid.NewV7())
				requester := tech
				if i%3 == 0 {
					requester = req
				}
				exec(tx, `INSERT INTO tickets (id, department_id, number, title, description_md, requester_id, priority, status)
					VALUES (?, ?, ?, ?, ?, ?, 3, ?)`, id, d, i, benchText(rng, 3, 6), benchText(rng, 20, 40), requester,
					[]string{"new", "open", "waiting_requester"}[i%3])
				for k, vis := range []string{"public", "internal"} {
					exec(tx, `INSERT INTO messages (id, ticket_id, department_id, author_id, body_md, visibility) VALUES (?, ?, ?, ?, ?, ?)`,
						uuid.Must(uuid.NewV7()), id, d, tech, benchText(rng, 10, 25)+fmt.Sprint(" m", k), vis)
				}
			}
		}
		return nil
	})
	if err != nil {
		b.Fatal(err)
	}
	b.Logf("seeded 25,000 tickets and 50,000 messages in %v", time.Since(start))
	if _, err := db.ExecContext(ctx, `PRAGMA optimize`); err != nil {
		b.Fatal(err)
	}

	svc := tickets.NewService(db, roles, time.Now)
	caller := func(user uuid.UUID) tickets.Caller {
		p, err := roles.PermissionsFor(ctx, user, it)
		if err != nil {
			b.Fatal(err)
		}
		return tickets.Caller{UserID: user, DepartmentID: it, Perms: p}
	}
	techC, reqC := caller(tech), caller(req)

	for _, bc := range []struct {
		name string
		c    tickets.Caller
		f    tickets.Filter
	}{
		{"no text, newest", techC, tickets.Filter{}},
		{"rare word", techC, tickets.Filter{Text: "kerberos"}},
		{"common word", techC, tickets.Filter{Text: "printer"}},
		{"common word, oldest", techC, tickets.Filter{Text: "printer", Sort: tickets.SortOldest}},
		{"two words", techC, tickets.Filter{Text: "printer toner"}},
		{"phrase and exclusion", techC, tickets.Filter{Text: `"printer toner" -laptop`}},
		{"typo", techC, tickets.Filter{Text: "printr"}},
		{"short typo", techC, tickets.Filter{Text: "vpm"}},
		{"matches nothing", techC, tickets.Filter{Text: "zzqxvbnm"}},
		{"requester, common word", reqC, tickets.Filter{Text: "printer"}},
		{"status filter", techC, tickets.Filter{Statuses: []tickets.Status{tickets.StatusOpen}}},
	} {
		b.Run(bc.name, func(b *testing.B) {
			bc.f.Limit = 50
			var n int
			for b.Loop() {
				ts, _, err := svc.List(ctx, bc.c, bc.f)
				if err != nil {
					b.Fatal(err)
				}
				n = len(ts)
			}
			b.ReportMetric(float64(n), "results")
		})
	}
}

// Words a helpdesk sees, with a long tail: the first few are common.
var benchWords = strings.Fields(`printer email laptop password vpn network outlook teams wifi monitor
	keyboard mouse toner scanner backup server licence account login error crash slow update install
	phone headset desk chair office meeting room projector badge door access folder share drive
	sharepoint onedrive calendar invite mailbox quota disk memory battery charger dock cable port
	firewall proxy certificate browser chrome edge download upload sync token reset unlock locked
	expired renew new starter leaver order request broken cracked screen display flicker noise
	kerberos ldap directory group permission role policy intune device enrol compliance patch`)

// benchText makes lo to hi words. One word in ten is helpdesk vocabulary,
// skewed so the first few are common ("printer" ends up in roughly one
// ticket in four, "kerberos" in about one in 200); the rest is a long
// tail of 5,000 filler words, as real text has.
func benchText(rng *rand.Rand, lo, hi int) string {
	n := lo + rng.IntN(hi-lo+1)
	w := make([]string, n)
	for i := range w {
		if rng.IntN(10) == 0 {
			f := rng.Float64()
			w[i] = benchWords[int(f*f*float64(len(benchWords)))]
		} else {
			w[i] = fmt.Sprintf("w%04d", rng.IntN(5000))
		}
	}
	w[0] = strings.ToUpper(w[0][:1]) + w[0][1:]
	return strings.Join(w, " ")
}
