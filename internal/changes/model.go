// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package changes is each department's change control: change requests,
// their status flow and audit trail (ADR 37).
//
// change.read sees every change in the department; anyone else gets
// ErrNotFound, so numbers can't be probed. Changing one needs
// change.manage, or change.create on a change the caller raised.
package changes

import (
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/rbac"
)

// Limits.
const (
	MaxTitleLen = 300
	MaxPlanLen  = 100_000
	MaxNoteLen  = 2000
	// MaxTicketsPerChange bounds the tickets linked to one change.
	MaxTicketsPerChange = 50
)

var (
	// ErrNotFound means there is no such change or link for this caller.
	ErrNotFound = errors.New("changes: not found")
	// ErrForbidden means the caller lacks the permission.
	ErrForbidden = errors.New("changes: not allowed")
	// ErrStale means the change moved on from the version the caller had.
	ErrStale = errors.New("changes: changed since that version")
	// ErrLocked means the change can no longer be edited.
	ErrLocked = errors.New("changes: this change can no longer be edited")
	// ErrTransition means the status can't move that way.
	ErrTransition = errors.New("changes: the status can't change like that")
	// ErrNeedsApproval means an approval is missing.
	ErrNeedsApproval = errors.New("changes: this change needs approval first")
)

// Type is how a change gets approved.
type Type string

const (
	// Standard changes are pre-approved; only templates make them.
	Standard Type = "standard"
	// Normal changes are approved before they're carried out.
	Normal Type = "normal"
	// Emergency changes may be carried out first and approved after.
	Emergency Type = "emergency"
)

// Risk is how much could go wrong.
type Risk string

const (
	RiskLow    Risk = "low"
	RiskMedium Risk = "medium"
	RiskHigh   Risk = "high"
)

func (r Risk) valid() bool { return r == RiskLow || r == RiskMedium || r == RiskHigh }

// Status is where a change has got to.
type Status string

const (
	Draft            Status = "draft"
	AwaitingApproval Status = "awaiting_approval"
	Scheduled        Status = "scheduled"
	InProgress       Status = "in_progress"
	Completed        Status = "completed"
	Failed           Status = "failed"
	RolledBack       Status = "rolled_back"
	Reviewed         Status = "reviewed"
)

var statuses = []Status{Draft, AwaitingApproval, Scheduled, InProgress, Completed, Failed, RolledBack, Reviewed}

func (s Status) finished() bool { return s == Completed || s == Failed || s == RolledBack }

// removable reports whether files can be taken off: only before the work.
func removable(s Status) bool { return s == Draft || s == AwaitingApproval || s == Scheduled }

// next lists where a status can be moved by hand. Nothing leads to
// Scheduled: only approval does, or a template (step 6).
func next(t Type, s Status) []Status {
	switch s {
	case Draft:
		if t == Emergency {
			return []Status{InProgress}
		}
		if t == Normal {
			return []Status{AwaitingApproval}
		}
	case AwaitingApproval:
		return []Status{Draft}
	case Scheduled:
		return []Status{InProgress, Draft}
	case InProgress:
		return []Status{Completed, Failed, RolledBack}
	case Completed, Failed, RolledBack:
		return []Status{Reviewed}
	}
	return nil
}

// Caller is the signed-in user and their permissions in one department.
type Caller struct {
	UserID       uuid.UUID
	DepartmentID uuid.UUID
	Perms        rbac.Set
}

// owns reports whether the caller may change a change raised by raisedBy.
func (c Caller) owns(raisedBy uuid.UUID) bool {
	return c.Perms.Has(rbac.ChangeManage) || (c.Perms.Has(rbac.ChangeCreate) && raisedBy == c.UserID)
}

// editable reports whether the content can still be edited. An emergency
// change is often written up while or after it's carried out.
func editable(t Type, s Status) bool {
	switch s {
	case Draft, AwaitingApproval, Scheduled:
		return true
	case InProgress, Completed, Failed, RolledBack:
		return t == Emergency
	}
	return false
}

// Window is when the change is planned for.
type Window struct {
	Start, End time.Time
}

// Change is a change request.
type Change struct {
	ID             uuid.UUID
	Number         int64
	Key            string // e.g. IT-C12
	Title          string
	Type           Type
	Risk           Risk
	Status         Status
	Implementation string
	Rollback       string
	Planned        *Window
	RaisedBy       uuid.UUID
	RaisedByName   string
	StartedBy      uuid.NullUUID
	StartedByName  string
	StartedAt      *time.Time
	FinishedAt     *time.Time
	ReviewedAt     *time.Time
	Version        int64
	PlanVersion    int64
	CreatedAt      time.Time
	UpdatedAt      time.Time
	// Editable and Next are what this caller may do now.
	Editable bool
	Next     []Status
	Files    []File
	// FilesRemovable is false once work has started: files can then only be
	// added, so nothing an approver should see can disappear.
	FilesRemovable bool
	// TemplateID is what pre-approved a standard change, while it exists.
	TemplateID uuid.NullUUID
	// Approvals are the listed approvers; Approved means all have.
	Approvals []Approval
	Approved  bool
	// NeedsApprover means the list is empty or someone waiting on it can no
	// longer approve.
	NeedsApprover bool
	// CanDecide is whether this caller can approve or reject it now.
	CanDecide bool
	// CanSetApprovers is whether this caller can change who is listed now.
	CanSetApprovers bool
}

// Key is how people quote a change: IT-C12.
func Key(prefix string, number int64) string {
	return prefix + "-C" + strconv.FormatInt(number, 10)
}

// allowed narrows next to what the caller may do.
func (c Caller) allowed(t Type, s Status, raisedBy uuid.UUID, approved bool) []Status {
	if !c.owns(raisedBy) {
		return nil
	}
	return slices.DeleteFunc(next(t, s), func(to Status) bool {
		// Review is a second look, for those who manage changes. An
		// emergency change also needs its approval first.
		return to == Reviewed && (!c.Perms.Has(rbac.ChangeManage) || (t == Emergency && !approved))
	})
}

// IfMatch makes a change conditional: it only happens if the change is at
// one of these versions. Nil means no condition; empty never matches.
type IfMatch *[]int64
