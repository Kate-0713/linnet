// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package tickets

import (
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/rbac"
)

// Caller is who is acting, in which department, with what permissions:
// the resolved scope from the API layer. Every service method takes one.
type Caller struct {
	UserID       uuid.UUID
	DepartmentID uuid.UUID
	Perms        rbac.Set
}

// Status is a ticket's lifecycle state.
type Status string

const (
	StatusNew               Status = "new"
	StatusOpen              Status = "open"
	StatusWaitingRequester  Status = "waiting_requester"
	StatusWaitingThirdParty Status = "waiting_third_party"
	StatusResolved          Status = "resolved"
	StatusClosed            Status = "closed"
)

// Valid reports whether s is a known status.
func (s Status) Valid() bool {
	switch s {
	case StatusNew, StatusOpen, StatusWaitingRequester, StatusWaitingThirdParty, StatusResolved, StatusClosed:
		return true
	}
	return false
}

// canSetManually reports whether a technician may move a ticket from one
// status to another. New is only ever the starting state, Closed is final,
// and only a resolved ticket can be closed early (the auto-close job
// handles the rest).
func canSetManually(from, to Status) bool {
	switch {
	case from == StatusClosed:
		return false
	case to == StatusClosed:
		return from == StatusResolved
	case to == StatusNew:
		return false
	default:
		return to.Valid()
	}
}

// Level is an impact or urgency rating.
type Level string

const (
	LevelHigh   Level = "high"
	LevelMedium Level = "medium"
	LevelLow    Level = "low"
)

var levelNum = map[Level]int64{LevelHigh: 1, LevelMedium: 2, LevelLow: 3}

func levelFrom(n int64) Level {
	for l, v := range levelNum {
		if v == n {
			return l
		}
	}
	return LevelMedium
}

// Valid reports whether l is a known level.
func (l Level) Valid() bool { _, ok := levelNum[l]; return ok }

// Priority is the ticket's priority, 1 (critical) to 5 (planning).
type Priority string

const (
	PriorityCritical Priority = "critical"
	PriorityHigh     Priority = "high"
	PriorityMedium   Priority = "medium"
	PriorityLow      Priority = "low"
	PriorityPlanning Priority = "planning"
)

var priorityNum = map[Priority]int64{
	PriorityCritical: 1, PriorityHigh: 2, PriorityMedium: 3, PriorityLow: 4, PriorityPlanning: 5,
}

func priorityFrom(n int64) Priority {
	for p, v := range priorityNum {
		if v == n {
			return p
		}
	}
	return PriorityMedium
}

// Valid reports whether p is a known priority.
func (p Priority) Valid() bool { _, ok := priorityNum[p]; return ok }

// matrix is the ITIL priority matrix:
//
//	            impact
//	urgency   high  medium  low
//	high        1     2      3
//	medium      2     3      4
//	low         3     4      5
func matrix(impact, urgency Level) Priority {
	return priorityFrom(levelNum[impact] + levelNum[urgency] - 1)
}

// Person is a user as shown on a ticket.
type Person struct {
	ID          uuid.UUID
	Username    string
	DisplayName string
}

// Ticket is a ticket as the API shows it.
type Ticket struct {
	ID                 uuid.UUID
	DepartmentID       uuid.UUID
	Number             int64
	Key                string // e.g. IT-1042
	Title              string
	DescriptionMD      string
	Requester          Person
	Assignee           *Person
	Category           *Category
	Status             Status
	Impact             Level
	Urgency            Level
	Priority           Priority
	PriorityOverridden bool
	DueAt              *time.Time
	ResolvedAt         *time.Time
	ClosedAt           *time.Time
	CreatedAt          time.Time
	UpdatedAt          time.Time
	// Version goes up with every change to the ticket: its ETag (ADR 22).
	Version int64
	// Set on tickets raised by a recurring schedule. The IDs survive only
	// while the template or schedule exists.
	TemplateID *uuid.UUID
	ScheduleID *uuid.UUID
	// CatchUp marks a ticket raised late, standing in for missed runs.
	CatchUp bool
	// Tags are staff-only: nil unless the caller has ticket.read_internal
	// (then non-nil, possibly empty).
	Tags []TagRef
	// SLAPolicy is staff-only too: nil for others, or when none applies.
	SLAPolicy *SLAPolicyRef
	// SLA is the ticket's clocks (staff-only): nil for others.
	SLA *SLAStatus
}

func ticketKey(prefix string, number int64) string {
	return prefix + "-" + strconv.FormatInt(number, 10)
}

// Category is a ticket's category (per department).
type Category struct {
	ID   uuid.UUID
	Name string
}

// Visibility says who may see a message or event.
type Visibility string

const (
	Public   Visibility = "public"
	Internal Visibility = "internal"
)

// Message is a public reply or an internal note.
type Message struct {
	ID          uuid.UUID
	Author      Person
	BodyMD      string
	Visibility  Visibility
	Attachments []Attachment
	CreatedAt   time.Time
}

// Event is one entry in a ticket's activity trail.
type Event struct {
	ID         uuid.UUID
	Actor      *Person // nil for the system
	Type       string
	Visibility Visibility
	Before     map[string]any
	After      map[string]any
	CreatedAt  time.Time
}

// Event types.
const (
	EventCreated          = "created"
	EventStatusChanged    = "status_changed"
	EventAssigned         = "assigned"
	EventPriorityChanged  = "priority_changed"
	EventDueChanged       = "due_changed"
	EventFieldsChanged    = "fields_changed" // title or description
	EventCategoryChanged  = "category_changed"
	EventMessageAdded     = "message_added"
	EventTagsChanged      = "tags_changed"
	EventSLAPolicyChanged = "sla_policy_changed"
	EventAlertFired       = "alert_fired"     // a monitoring alert fired again (ADR 26)
	EventAlertRecovered   = "alert_recovered" // and recovered
)

// eventVisibility fixes who sees each event type. Requesters see the whole
// ticket (assignee, priority, due date included), so they see the history
// of those fields too: hiding the event while showing the value would
// protect nothing. The one internal thing is an internal note, so
// EventMessageAdded takes the message's own visibility.
//
// A type missing here makes eventWriter fail, so a new event type can't
// be written without someone deciding who sees it.
var eventVisibility = map[string]Visibility{
	EventCreated:          Public,
	EventStatusChanged:    Public,
	EventFieldsChanged:    Public,
	EventAssigned:         Public,
	EventPriorityChanged:  Public,
	EventDueChanged:       Public,
	EventCategoryChanged:  Public,
	EventTagsChanged:      Internal, // tags are staff-only
	EventSLAPolicyChanged: Internal, // so are SLA policies
	// Alert details come from monitoring tools: staff-only, like notes.
	EventAlertFired:     Internal,
	EventAlertRecovered: Internal,
}

// Num and the From functions give the stored encodings, for other
// packages that keep levels and priorities (ticket templates).
func (l Level) Num() int64 { return levelNum[l] }

// LevelFromNum decodes a stored level.
func LevelFromNum(n int64) Level { return levelFrom(n) }

// Num gives the stored encoding of a priority.
func (p Priority) Num() int64 { return priorityNum[p] }

// PriorityFromNum decodes a stored priority.
func PriorityFromNum(n int64) Priority { return priorityFrom(n) }
