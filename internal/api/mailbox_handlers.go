// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/inbound"
	"github.com/kate-0713/linnet/internal/validate"
)

// Email to tickets (ADR 25): a department's IMAP mailbox, managed by its
// admins.
type mailboxHandlers struct {
	svc *inbound.Service
	log *slog.Logger
}

type mailboxJSON struct {
	Configured       bool       `json:"configured" doc:"false: no mailbox yet, and the rest are defaults"`
	Address          string     `json:"address" doc:"the address people write to; replies to Linnet's emails go here"`
	Host             string     `json:"host"`
	Port             int        `json:"port"`
	Security         string     `json:"security" enum:"tls,starttls"`
	Username         string     `json:"username"`
	Folder           string     `json:"folder"`
	Active           bool       `json:"active"`
	CreateRequesters bool       `json:"create_requesters" doc:"unknown senders get a requester account; otherwise their mail is ignored"`
	RequireAuth      bool       `json:"require_auth" doc:"only mail that passed DMARC, DKIM or SPF at the receiving server is used"`
	AuthservID       string     `json:"authserv_id" doc:"whose Authentication-Results to trust; empty: the topmost"`
	LastPolledAt     *time.Time `json:"last_polled_at"`
	LastError        string     `json:"last_error"`
}

func toMailboxJSON(m inbound.Mailbox) mailboxJSON {
	return mailboxJSON{
		Configured: true, Address: m.Address, Host: m.Host, Port: m.Port, Security: m.Security, Username: m.Username,
		Folder: m.Folder, Active: m.Active, CreateRequesters: m.CreateRequesters, RequireAuth: m.RequireAuth,
		AuthservID: m.AuthservID, LastPolledAt: m.LastPolledAt, LastError: m.LastError,
	}
}

type mailboxRequest struct {
	Address          string  `json:"address"`
	Host             string  `json:"host"`
	Port             int     `json:"port" doc:"default 993 (tls) or 143 (starttls)"`
	Security         string  `json:"security" enum:"tls,starttls" doc:"default tls"`
	Username         string  `json:"username"`
	Password         *string `json:"password" doc:"required at first and when the host, port or username changes; never returned"`
	Folder           string  `json:"folder" doc:"default INBOX"`
	Active           bool    `json:"active"`
	CreateRequesters bool    `json:"create_requesters"`
	RequireAuth      bool    `json:"require_auth"`
	AuthservID       string  `json:"authserv_id"`
}

type inboundMessageJSON struct {
	ID         uuid.UUID `json:"id"`
	From       string    `json:"from"`
	Subject    string    `json:"subject"`
	Outcome    string    `json:"outcome" enum:"created,replied,ignored,rejected"`
	Reason     string    `json:"reason"`
	TicketKey  string    `json:"ticket_key" doc:"empty when no ticket"`
	ReceivedAt time.Time `json:"received_at"`
}

func (h *mailboxHandlers) writeError(w http.ResponseWriter, err error, op string) {
	var fe validate.FieldErrors
	switch {
	case errors.As(err, &fe):
		writeValidation(w, fe)
	case errors.Is(err, inbound.ErrNotFound):
		writeProblem(w, http.StatusNotFound, "this department has no mailbox")
	default:
		h.log.Error(op, "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
	}
}

// GET /api/v1/departments/{dept}/mailbox: defaults, not a 404, when
// there's none yet.
func (h *mailboxHandlers) get(w http.ResponseWriter, r *http.Request) {
	m, err := h.svc.Get(r.Context(), caller(r).DepartmentID)
	if errors.Is(err, inbound.ErrNotFound) {
		writeJSON(w, http.StatusOK, mailboxJSON{Port: 993, Security: inbound.SecurityTLS, Folder: "INBOX", Active: true, RequireAuth: true})
		return
	}
	if err != nil {
		h.writeError(w, err, "mailbox")
		return
	}
	writeJSON(w, http.StatusOK, toMailboxJSON(m))
}

// PUT /api/v1/departments/{dept}/mailbox
func (h *mailboxHandlers) put(w http.ResponseWriter, r *http.Request) {
	var in mailboxRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	m, err := h.svc.Save(r.Context(), actorFrom(r), caller(r).DepartmentID, inbound.Input{
		Address: in.Address, Host: in.Host, Port: in.Port, Security: in.Security, Username: in.Username,
		Password: in.Password, Folder: in.Folder, Active: in.Active, CreateRequesters: in.CreateRequesters,
		RequireAuth: in.RequireAuth, AuthservID: in.AuthservID,
	})
	if err != nil {
		h.writeError(w, err, "save mailbox")
		return
	}
	writeJSON(w, http.StatusOK, toMailboxJSON(m))
}

// DELETE /api/v1/departments/{dept}/mailbox
func (h *mailboxHandlers) remove(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.Delete(r.Context(), actorFrom(r), caller(r).DepartmentID); err != nil {
		h.writeError(w, err, "delete mailbox")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// POST /api/v1/departments/{dept}/mailbox/test: connect, sign in and open
// the folder. Only problems an admin can act on are described; anything
// else is in the server log.
func (h *mailboxHandlers) test(w http.ResponseWriter, r *http.Request) {
	err := h.svc.Test(r.Context(), caller(r).DepartmentID)
	if errors.Is(err, inbound.ErrNotFound) {
		h.writeError(w, err, "test mailbox")
		return
	}
	out := deliveryTestJSON{OK: err == nil}
	var te *inbound.TestError
	switch {
	case err == nil:
	case errors.As(err, &te):
		out.Error = te.Msg
	default:
		h.log.Error("test mailbox", "err", err)
		out.Error = "couldn't connect: see the server log"
	}
	writeJSON(w, http.StatusOK, out)
}

// GET /api/v1/departments/{dept}/mailbox/messages
func (h *mailboxHandlers) messages(w http.ResponseWriter, r *http.Request) {
	ms, err := h.svc.Recent(r.Context(), caller(r).DepartmentID)
	if err != nil {
		h.writeError(w, err, "mailbox messages")
		return
	}
	out := make([]inboundMessageJSON, len(ms))
	for i, m := range ms {
		out[i] = inboundMessageJSON{ID: m.ID, From: m.From, Subject: m.Subject, Outcome: m.Outcome, Reason: m.Reason, TicketKey: m.TicketKey, ReceivedAt: m.ReceivedAt}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}
