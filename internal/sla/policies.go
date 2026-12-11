// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package sla

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/audit"
	"github.com/kate-0713/linnet/internal/sla/sladb"
	"github.com/kate-0713/linnet/internal/store"
	"github.com/kate-0713/linnet/internal/tickets"
	"github.com/kate-0713/linnet/internal/validate"
)

// Policy limits.
const (
	MaxPolicies   = 100 // per department
	MaxTargetMins = 525600
)

// Policy is an SLA policy: targets for the tickets its conditions match.
// Department admins manage a department's ordered list; the first active
// policy that matches a ticket applies (spec).
type Policy struct {
	ID       uuid.UUID
	Name     string
	Position int
	Active   bool
	// Conditions. Each group is "any of"; an empty group matches anything;
	// every non-empty group must match.
	Priorities  []tickets.Priority
	CategoryIDs []uuid.UUID
	TagIDs      []uuid.UUID
	// Targets in business minutes; nil: none of that kind.
	ResponseMins *int
	ResolveMins  *int
	// CalendarID overrides the department's calendar.
	CalendarID   *uuid.UUID
	CalendarName string
}

// Matches reports whether the policy applies to a ticket with these facts
// (ignoring Active).
func (p Policy) Matches(f tickets.SLAFacts) bool {
	if len(p.Priorities) > 0 && !slices.Contains(p.Priorities, f.Priority) {
		return false
	}
	if len(p.CategoryIDs) > 0 && (f.Category == nil || !slices.Contains(p.CategoryIDs, *f.Category)) {
		return false
	}
	if len(p.TagIDs) > 0 && !slices.ContainsFunc(f.Tags, func(t uuid.UUID) bool { return slices.Contains(p.TagIDs, t) }) {
		return false
	}
	return true
}

// PolicyInput is a new policy, or changes to one (unset: unchanged).
type PolicyInput struct {
	Name         *string
	Active       *bool
	Priorities   *[]tickets.Priority
	CategoryIDs  *[]uuid.UUID
	TagIDs       *[]uuid.UUID
	ResponseMins tickets.Field[int]
	ResolveMins  tickets.Field[int]
	Calendar     tickets.Field[uuid.UUID]
}

func (in PolicyInput) apply(p *Policy) {
	if in.Name != nil {
		p.Name = strings.TrimSpace(*in.Name)
	}
	if in.Active != nil {
		p.Active = *in.Active
	}
	if in.Priorities != nil {
		p.Priorities = dedupe(*in.Priorities)
	}
	if in.CategoryIDs != nil {
		p.CategoryIDs = dedupe(*in.CategoryIDs)
	}
	if in.TagIDs != nil {
		p.TagIDs = dedupe(*in.TagIDs)
	}
	if in.ResponseMins.Set {
		p.ResponseMins = in.ResponseMins.Value
	}
	if in.ResolveMins.Set {
		p.ResolveMins = in.ResolveMins.Value
	}
	if in.Calendar.Set {
		p.CalendarID = in.Calendar.Value
	}
}

func dedupe[T comparable](xs []T) []T {
	var out []T
	for _, x := range xs {
		if !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

func checkPolicy(p *Policy) error {
	f := validate.FieldErrors{}
	if !validate.NonBlank(p.Name, 100) {
		f.Add("name", "is required (at most 100 characters)")
	}
	for _, pr := range p.Priorities {
		if !pr.Valid() {
			f.Add("priorities", "must be critical, high, medium, low or planning")
			break
		}
	}
	if p.ResponseMins == nil && p.ResolveMins == nil {
		f.Add("response_mins", "set a response target, a resolution target or both")
	}
	for field, v := range map[string]*int{"response_mins": p.ResponseMins, "resolve_mins": p.ResolveMins} {
		if v != nil && (*v < 1 || *v > MaxTargetMins) {
			f.Add(field, "must be between 1 minute and a year")
		}
	}
	if len(p.CategoryIDs) > 50 || len(p.TagIDs) > 50 {
		f.Add("conditions", "at most 50 categories and 50 tags")
	}
	return f.Err()
}

// Policies lists a department's policies in order.
func (s *Service) Policies(ctx context.Context, dept uuid.UUID) ([]Policy, error) {
	return s.policies(ctx, s.q, dept)
}

func (s *Service) policies(ctx context.Context, q *sladb.Queries, dept uuid.UUID) ([]Policy, error) {
	rows, err := q.ListPolicies(ctx, dept)
	if err != nil {
		return nil, fmt.Errorf("list policies: %w", err)
	}
	out := make([]Policy, len(rows))
	byID := map[uuid.UUID]*Policy{}
	for i, r := range rows {
		out[i] = policyFrom(r.ID, r.Name, r.Position, r.Active, r.Priorities, r.ResponseMins, r.ResolveMins, r.CalendarID, r.CalendarName)
		byID[r.ID] = &out[i]
	}
	if err := s.loadConditions(ctx, q, dept, byID); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) loadConditions(ctx context.Context, q *sladb.Queries, dept uuid.UUID, byID map[uuid.UUID]*Policy) error {
	cats, err := q.PolicyCategories(ctx, dept)
	if err != nil {
		return fmt.Errorf("policy categories: %w", err)
	}
	for _, c := range cats {
		if p := byID[c.PolicyID]; p != nil {
			p.CategoryIDs = append(p.CategoryIDs, c.CategoryID)
		}
	}
	tags, err := q.PolicyTags(ctx, dept)
	if err != nil {
		return fmt.Errorf("policy tags: %w", err)
	}
	for _, t := range tags {
		if p := byID[t.PolicyID]; p != nil {
			p.TagIDs = append(p.TagIDs, t.TagID)
		}
	}
	return nil
}

func policyFrom(id uuid.UUID, name string, pos int64, active bool, prios store.StringList, resp, res *int64, cal uuid.NullUUID, calName *string) Policy {
	p := Policy{ID: id, Name: name, Position: int(pos), Active: active, CategoryIDs: []uuid.UUID{}, TagIDs: []uuid.UUID{}, Priorities: []tickets.Priority{}}
	for _, x := range prios {
		p.Priorities = append(p.Priorities, tickets.Priority(x))
	}
	toInt := func(v *int64) *int {
		if v == nil {
			return nil
		}
		n := int(*v)
		return &n
	}
	p.ResponseMins, p.ResolveMins = toInt(resp), toInt(res)
	if cal.Valid {
		p.CalendarID = &cal.UUID
		if calName != nil {
			p.CalendarName = *calName
		}
	}
	return p
}

// GetPolicy returns one of a department's policies.
func (s *Service) GetPolicy(ctx context.Context, dept, id uuid.UUID) (Policy, error) {
	return s.getPolicy(ctx, s.q, dept, id)
}

func (s *Service) getPolicy(ctx context.Context, q *sladb.Queries, dept, id uuid.UUID) (Policy, error) {
	r, err := q.GetPolicy(ctx, sladb.GetPolicyParams{ID: id, DepartmentID: dept})
	if errors.Is(err, sql.ErrNoRows) {
		return Policy{}, ErrNotFound
	}
	if err != nil {
		return Policy{}, fmt.Errorf("get policy: %w", err)
	}
	p := policyFrom(r.ID, r.Name, r.Position, r.Active, r.Priorities, r.ResponseMins, r.ResolveMins, r.CalendarID, r.CalendarName)
	if err := s.loadConditions(ctx, q, dept, map[uuid.UUID]*Policy{p.ID: &p}); err != nil {
		return Policy{}, err
	}
	return p, nil
}

func ptr64(v *int) *int64 {
	if v == nil {
		return nil
	}
	n := int64(*v)
	return &n
}

func nullID(id *uuid.UUID) uuid.NullUUID {
	if id == nil {
		return uuid.NullUUID{}
	}
	return uuid.NullUUID{UUID: *id, Valid: true}
}

func priorityStrings(ps []tickets.Priority) store.StringList {
	out := store.StringList{}
	for _, p := range ps {
		out = append(out, string(p))
	}
	return out
}

// savePolicy writes p's row (insert or update) and its conditions, mapping
// constraint failures to field errors.
func savePolicy(ctx context.Context, q *sladb.Queries, dept uuid.UUID, p Policy, insert bool) error {
	var err error
	if insert {
		err = q.InsertPolicy(ctx, sladb.InsertPolicyParams{
			ID: p.ID, DepartmentID: dept, Name: p.Name, Position: int64(p.Position), Active: p.Active,
			Priorities: priorityStrings(p.Priorities), ResponseMins: ptr64(p.ResponseMins), ResolveMins: ptr64(p.ResolveMins),
			CalendarID: nullID(p.CalendarID),
		})
	} else {
		err = q.UpdatePolicy(ctx, sladb.UpdatePolicyParams{
			ID: p.ID, DepartmentID: dept, Name: p.Name, Active: p.Active,
			Priorities: priorityStrings(p.Priorities), ResponseMins: ptr64(p.ResponseMins), ResolveMins: ptr64(p.ResolveMins),
			CalendarID: nullID(p.CalendarID),
		})
	}
	switch {
	case store.UniqueTarget(err) == "sla_policies_dept_name_key":
		return validate.FieldErrors{"name": "is already used in this department"}
	case store.ConstraintOf(err) == store.ForeignKey:
		return validate.FieldErrors{"calendar_id": "unknown calendar"}
	case err != nil:
		return fmt.Errorf("save policy: %w", err)
	}
	if err := q.ClearPolicyCategories(ctx, sladb.ClearPolicyCategoriesParams{PolicyID: p.ID, DepartmentID: dept}); err != nil {
		return fmt.Errorf("clear categories: %w", err)
	}
	if err := q.ClearPolicyTags(ctx, sladb.ClearPolicyTagsParams{PolicyID: p.ID, DepartmentID: dept}); err != nil {
		return fmt.Errorf("clear tags: %w", err)
	}
	for _, c := range p.CategoryIDs {
		if err := q.AddPolicyCategory(ctx, sladb.AddPolicyCategoryParams{PolicyID: p.ID, DepartmentID: dept, CategoryID: c}); err != nil {
			if store.ConstraintOf(err) == store.ForeignKey {
				return validate.FieldErrors{"category_ids": "must be categories of this department"}
			}
			return fmt.Errorf("add category: %w", err)
		}
	}
	for _, t := range p.TagIDs {
		if err := q.AddPolicyTag(ctx, sladb.AddPolicyTagParams{PolicyID: p.ID, DepartmentID: dept, TagID: t}); err != nil {
			if store.ConstraintOf(err) == store.ForeignKey {
				return validate.FieldErrors{"tag_ids": "must be tags of this department"}
			}
			return fmt.Errorf("add tag: %w", err)
		}
	}
	return nil
}

// CreatePolicy adds a policy at the end of the department's list.
func (s *Service) CreatePolicy(ctx context.Context, actor audit.Actor, dept uuid.UUID, in PolicyInput) (Policy, error) {
	p := Policy{ID: uuid.Must(uuid.NewV7()), Active: true}
	in.apply(&p)
	if err := checkPolicy(&p); err != nil {
		return Policy{}, err
	}
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		pos, err := q.NextPolicyPosition(ctx, dept)
		if err != nil {
			return fmt.Errorf("next position: %w", err)
		}
		if pos >= MaxPolicies {
			return validate.FieldErrors{"name": fmt.Sprintf("a department can have at most %d policies", MaxPolicies)}
		}
		p.Position = int(pos)
		if err := savePolicy(ctx, q, dept, p, true); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "sla.policy_created", TargetType: "department", TargetID: dept,
			Details: map[string]any{"policy_id": p.ID, "name": p.Name},
		})
	})
	if err != nil {
		return Policy{}, err
	}
	return s.GetPolicy(ctx, dept, p.ID)
}

// UpdatePolicy changes a policy. Open tickets keep their policy until one
// of their own matching fields changes (ADR 16).
func (s *Service) UpdatePolicy(ctx context.Context, actor audit.Actor, dept, id uuid.UUID, in PolicyInput) (Policy, error) {
	err := s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		p, err := s.getPolicy(ctx, q, dept, id)
		if err != nil {
			return err
		}
		in.apply(&p)
		if err := checkPolicy(&p); err != nil {
			return err
		}
		if err := savePolicy(ctx, q, dept, p, false); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "sla.policy_updated", TargetType: "department", TargetID: dept,
			Details: map[string]any{"policy_id": p.ID, "name": p.Name},
		})
	})
	if err != nil {
		return Policy{}, err
	}
	// Its calendar may have changed: running clocks get new deadlines.
	if _, err := s.Recompute(ctx); err != nil {
		return Policy{}, err
	}
	return s.GetPolicy(ctx, dept, id)
}

// DeletePolicy removes a policy no open ticket uses (ErrPolicyInUse):
// deactivate it instead, and open tickets keep it until they're re-matched.
// Resolved and closed tickets lose the link; their history keeps it.
func (s *Service) DeletePolicy(ctx context.Context, actor audit.Actor, dept, id uuid.UUID) error {
	return s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		p, err := s.getPolicy(ctx, q, dept, id)
		if err != nil {
			return err
		}
		if open, err := q.PolicyTickets(ctx, sladb.PolicyTicketsParams{DepartmentID: dept, PolicyID: uuid.NullUUID{UUID: id, Valid: true}}); err != nil {
			return fmt.Errorf("count tickets: %w", err)
		} else if open > 0 {
			return ErrPolicyInUse
		}
		if _, err := q.DeletePolicy(ctx, sladb.DeletePolicyParams{ID: id, DepartmentID: dept}); err != nil {
			return fmt.Errorf("delete policy: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "sla.policy_deleted", TargetType: "department", TargetID: dept,
			Details: map[string]any{"policy_id": id, "name": p.Name},
		})
	})
}

// ErrPolicyInUse means open tickets use the policy.
var ErrPolicyInUse = errors.New("sla: open tickets use this policy")

// ReorderPolicies sets the order; ids must be exactly the department's
// policies.
func (s *Service) ReorderPolicies(ctx context.Context, actor audit.Actor, dept uuid.UUID, ids []uuid.UUID) error {
	return s.db.InTx(ctx, func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		cur, err := s.policies(ctx, q, dept)
		if err != nil {
			return err
		}
		if len(ids) != len(cur) || len(dedupe(ids)) != len(ids) {
			return validate.FieldErrors{"ids": "must list each of the department's policies once"}
		}
		have := map[uuid.UUID]bool{}
		for _, p := range cur {
			have[p.ID] = true
		}
		for i, id := range ids {
			if !have[id] {
				return validate.FieldErrors{"ids": "must list each of the department's policies once"}
			}
			if err := q.SetPolicyPosition(ctx, sladb.SetPolicyPositionParams{ID: id, DepartmentID: dept, Position: int64(i)}); err != nil {
				return fmt.Errorf("set position: %w", err)
			}
		}
		return audit.Record(ctx, tx, audit.Entry{
			Actor: actor, Action: "sla.policies_reordered", TargetType: "department", TargetID: dept,
			Details: map[string]any{"order": ids},
		})
	})
}

// PickPolicy is the first active policy, in order, that matches f (for
// tickets.SLAPicker). It reads committed policies only, so it can run
// beside the ticket's write transaction.
func (s *Service) PickPolicy(ctx context.Context, dept uuid.UUID, f tickets.SLAFacts) (*tickets.SLAPolicyRef, error) {
	ps, err := s.policies(ctx, s.q, dept)
	if err != nil {
		return nil, err
	}
	for _, p := range ps {
		if p.Active && p.Matches(f) {
			return &tickets.SLAPolicyRef{ID: p.ID, Name: p.Name}, nil
		}
	}
	return nil, nil
}
