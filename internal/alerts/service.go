// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package alerts

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/alerts/alertsdb"
	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/store"
	"github.com/kate-0713/linnet/internal/tickets"
	"github.com/kate-0713/linnet/internal/validate"
)

// Errors.
var (
	ErrNotFound    = errors.New("alerts: not found")
	ErrRateLimited = errors.New("alerts: too many new tickets from this source")
)

// MaxSources bounds a department's alert sources.
const MaxSources = 20

// MaxOpenedPerHour bounds the tickets one source opens in an hour, so a
// misconfigured rule can't bury a department. Updates aren't limited.
const MaxOpenedPerHour = 30

// keepAlerts is how long a recovered alert on a closed ticket is kept.
const keepAlerts = 90 * 24 * time.Hour

// DB is what the service needs: queries plus transactions.
type DB interface {
	alertsdb.DBTX
	InTx(ctx context.Context, fn func(*sql.Tx) error) error
}

// Tickets is the part of the tickets service alerts use.
type Tickets interface {
	CreateAlert(ctx context.Context, tx *sql.Tx, in tickets.AlertInput) (tickets.Ticket, error)
	ApplyAlert(ctx context.Context, tx *sql.Tx, dept, ticketID uuid.UUID, ch tickets.AlertChange) (tickets.Ticket, tickets.AlertResult, error)
}

// Service manages alert sources and receives their webhooks.
type Service struct {
	db      DB
	q       *alertsdb.Queries
	tickets Tickets
	now     func() time.Time
}

// NewService returns a Service; now may be nil for the real clock.
func NewService(db DB, t Tickets, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{db: db, q: alertsdb.New(db), tickets: t, now: now}
}

// Source is a department's alert source. Its token is never returned
// except once, when made or rotated.
type Source struct {
	ID             uuid.UUID
	Name           string
	Format         string
	Requester      uuid.UUID
	RequesterName  string
	Impact         tickets.Level
	Urgency        tickets.Level
	Active         bool
	LastReceivedAt *time.Time
	LastError      string
	Firing         int64
}

// Input is a new source or its changes.
type Input struct {
	Name      string
	Format    string
	Requester uuid.UUID
	Impact    tickets.Level // default medium
	Urgency   tickets.Level
	Active    bool
}

func toSource(r alertsdb.GetSourceRow) Source {
	name := r.RequesterName
	if name == "" {
		name = r.RequesterUsername
	}
	return Source{
		ID: r.ID, Name: r.Name, Format: r.Format, Requester: r.RequesterID, RequesterName: name,
		Impact: tickets.LevelFromNum(r.Impact), Urgency: tickets.LevelFromNum(r.Urgency), Active: r.Active,
		LastReceivedAt: r.LastReceivedAt, LastError: r.LastError, Firing: r.Firing,
	}
}

// List returns the department's sources.
func (s *Service) List(ctx context.Context, dept uuid.UUID) ([]Source, error) {
	rows, err := s.q.ListSources(ctx, dept)
	if err != nil {
		return nil, err
	}
	out := make([]Source, len(rows))
	for i, r := range rows {
		out[i] = toSource(alertsdb.GetSourceRow(r))
	}
	return out, nil
}

// Get returns one source.
func (s *Service) Get(ctx context.Context, dept, id uuid.UUID) (Source, error) {
	r, err := s.q.GetSource(ctx, alertsdb.GetSourceParams{ID: id, DepartmentID: dept})
	if errors.Is(err, sql.ErrNoRows) {
		return Source{}, ErrNotFound
	}
	if err != nil {
		return Source{}, err
	}
	return toSource(r), nil
}

func (s *Service) check(ctx context.Context, q *alertsdb.Queries, dept uuid.UUID, in *Input) error {
	f := validate.FieldErrors{}
	in.Name = strings.TrimSpace(in.Name)
	if !validate.NonBlank(in.Name, 100) {
		f.Add("name", "is required (at most 100 characters)")
	}
	if !slices.Contains(Formats, in.Format) {
		f.Add("format", "must be one of "+strings.Join(Formats, ", "))
	}
	if in.Impact == "" {
		in.Impact = tickets.LevelMedium
	}
	if in.Urgency == "" {
		in.Urgency = tickets.LevelMedium
	}
	if !in.Impact.Valid() {
		f.Add("impact", "must be high, medium or low")
	}
	if !in.Urgency.Valid() {
		f.Add("urgency", "must be high, medium or low")
	}
	if in.Requester == uuid.Nil {
		f.Add("requester_id", "is required: the account alert tickets are raised for")
	} else {
		ok, err := q.RequesterOK(ctx, alertsdb.RequesterOKParams{UserID: in.Requester, DepartmentID: dept})
		if err != nil {
			return err
		}
		if !ok {
			f.Add("requester_id", "must be an active member of this department")
		}
	}
	return f.Err()
}

func newToken() (string, []byte) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	tok := "lna_" + base64.RawURLEncoding.EncodeToString(b)
	return tok, hashToken(tok)
}

func hashToken(tok string) []byte {
	h := sha256.Sum256([]byte(tok))
	return h[:]
}

var nameUnique = validate.FieldErrors{"name": "another alert source in this department has this name"}

// Create adds a source and returns its token, shown this once.
func (s *Service) Create(ctx context.Context, actor audit.Actor, dept uuid.UUID, in Input) (Source, string, error) {
	id := uuid.Must(uuid.NewV7())
	tok, hash := newToken()
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		if err := s.check(ctx, q, dept, &in); err != nil {
			return err
		}
		n, err := q.CountSources(ctx, dept)
		if err != nil {
			return err
		}
		if n >= MaxSources {
			return validate.FieldErrors{"name": fmt.Sprintf("a department can have at most %d alert sources", MaxSources)}
		}
		if err := q.InsertSource(ctx, alertsdb.InsertSourceParams{
			ID: id, DepartmentID: dept, Name: in.Name, Format: in.Format, TokenHash: hash, RequesterID: in.Requester,
			Impact: in.Impact.Num(), Urgency: in.Urgency.Num(), Active: in.Active,
		}); err != nil {
			if store.UniqueTarget(err) == "alert_sources_dept_name_key" {
				return nameUnique
			}
			return fmt.Errorf("save alert source: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "alert_source.created", TargetType: "department", TargetID: dept,
			Details: map[string]any{"source_id": id, "name": in.Name, "format": in.Format, "requester_id": in.Requester},
		})
	})
	if err != nil {
		return Source{}, "", err
	}
	src, err := s.Get(ctx, dept, id)
	return src, tok, err
}

// Update changes a source; its token stays.
func (s *Service) Update(ctx context.Context, actor audit.Actor, dept, id uuid.UUID, in Input) (Source, error) {
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		if err := s.check(ctx, q, dept, &in); err != nil {
			return err
		}
		n, err := q.UpdateSource(ctx, alertsdb.UpdateSourceParams{
			ID: id, DepartmentID: dept, Name: in.Name, Format: in.Format, RequesterID: in.Requester,
			Impact: in.Impact.Num(), Urgency: in.Urgency.Num(), Active: in.Active,
		})
		if store.UniqueTarget(err) == "alert_sources_dept_name_key" {
			return nameUnique
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "alert_source.updated", TargetType: "department", TargetID: dept,
			Details: map[string]any{"source_id": id, "name": in.Name, "format": in.Format, "requester_id": in.Requester, "active": in.Active},
		})
	})
	if err != nil {
		return Source{}, err
	}
	return s.Get(ctx, dept, id)
}

// RotateToken replaces a source's token at once and returns the new one.
func (s *Service) RotateToken(ctx context.Context, actor audit.Actor, dept, id uuid.UUID) (string, error) {
	tok, hash := newToken()
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		n, err := s.q.WithTx(tx).SetToken(ctx, alertsdb.SetTokenParams{TokenHash: hash, ID: id, DepartmentID: dept})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		return audit.Record(ctx, tx, audit.Entry{Actor: actor, Action: "alert_source.token_rotated", TargetType: "department", TargetID: dept, Details: map[string]any{"source_id": id}})
	})
	if err != nil {
		return "", err
	}
	return tok, nil
}

// Delete removes a source and its alert history; tickets stay.
func (s *Service) Delete(ctx context.Context, actor audit.Actor, dept, id uuid.UUID) error {
	return s.db.InTx(ctx, func(tx *sql.Tx) error {
		n, err := s.q.WithTx(tx).DeleteSource(ctx, alertsdb.DeleteSourceParams{ID: id, DepartmentID: dept})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		return audit.Record(ctx, tx, audit.Entry{Actor: actor, Action: "alert_source.deleted", TargetType: "department", TargetID: dept, Details: map[string]any{"source_id": id}})
	})
}

// Alert is one alert a source has sent, for the settings page.
type Alert struct {
	ID           uuid.UUID
	Key          string
	State        string // firing, resolved
	Count        int64
	OpenedAt     time.Time
	LastSeenAt   time.Time
	TicketKey    string
	TicketTitle  string
	TicketStatus tickets.Status
}

// Alerts lists a source's 50 most recently seen alerts.
func (s *Service) Alerts(ctx context.Context, dept, id uuid.UUID) ([]Alert, error) {
	if _, err := s.Get(ctx, dept, id); err != nil {
		return nil, err
	}
	rows, err := s.q.RecentAlerts(ctx, alertsdb.RecentAlertsParams{SourceID: id, DepartmentID: dept})
	if err != nil {
		return nil, err
	}
	out := make([]Alert, len(rows))
	for i, r := range rows {
		out[i] = Alert{
			ID: r.ID, Key: r.AlertKey, State: r.State, Count: r.Count, OpenedAt: r.OpenedAt, LastSeenAt: r.LastSeenAt,
			TicketKey: fmt.Sprintf("%s-%d", r.TicketPrefix, r.TicketNumber), TicketTitle: r.TicketTitle,
			TicketStatus: tickets.Status(r.TicketStatus),
		}
	}
	return out, nil
}

// Prune deletes recovered alerts on closed tickets after 90 days.
func (s *Service) Prune(ctx context.Context) {
	if _, err := s.q.PruneAlerts(ctx, s.now().Add(-keepAlerts)); err != nil {
		slog.Error("alerts: prune", "err", err)
	}
}
