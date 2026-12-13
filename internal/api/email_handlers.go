// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/notify"
	"github.com/kate-0713/linnet/internal/outbox"
	"github.com/kate-0713/linnet/internal/validate"
)

// Email to requesters (ADR 19): the SMTP server is a system admin's;
// each department's switch and From are its admins'.
type emailHandlers struct {
	svc *notify.Service
	log *slog.Logger
}

type emailSettingsJSON struct {
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Security    string `json:"security"`
	Username    string `json:"username"`
	HasPassword bool   `json:"has_password"`
	FromName    string `json:"from_name"`
	FromAddress string `json:"from_address"`
	Configured  bool   `json:"configured"`
}

func toEmailSettingsJSON(e notify.EmailSettings) emailSettingsJSON {
	return emailSettingsJSON{
		Host: e.Host, Port: e.Port, Security: e.Security, Username: e.Username, HasPassword: e.HasPassword,
		FromName: e.FromName, FromAddress: e.FromAddress, Configured: e.Configured(),
	}
}

func (h *emailHandlers) writeError(w http.ResponseWriter, err error, op string) {
	var fe validate.FieldErrors
	switch {
	case errors.As(err, &fe):
		writeValidation(w, fe)
	case errors.Is(err, notify.ErrNotFound):
		writeProblem(w, http.StatusNotFound, "")
	default:
		h.log.Error(op, "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
	}
}

// GET /api/v1/settings/email   (system admins)
func (h *emailHandlers) get(w http.ResponseWriter, r *http.Request) {
	e, err := h.svc.EmailSettings(r.Context())
	if err != nil {
		h.writeError(w, err, "email settings")
		return
	}
	writeJSON(w, http.StatusOK, toEmailSettingsJSON(e))
}

type emailSettingsRequest struct {
	Host        *string `json:"host"`
	Port        *int    `json:"port"`
	Security    *string `json:"security"`
	Username    *string `json:"username"`
	Password    *string `json:"password"`
	FromName    *string `json:"from_name"`
	FromAddress *string `json:"from_address"`
}

// PATCH /api/v1/settings/email   (system admins; password "" removes it)
func (h *emailHandlers) update(w http.ResponseWriter, r *http.Request) {
	var in emailSettingsRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	e, err := h.svc.SetEmailSettings(r.Context(), actorFrom(r), notify.EmailSettingsInput{
		Host: in.Host, Port: in.Port, Security: in.Security, Username: in.Username, Password: in.Password,
		FromName: in.FromName, FromAddress: in.FromAddress,
	})
	if err != nil {
		h.writeError(w, err, "set email settings")
		return
	}
	writeJSON(w, http.StatusOK, toEmailSettingsJSON(e))
}

// testResult reports a test send: 200 either way, ok says if it went.
func (h *emailHandlers) testResult(w http.ResponseWriter, to string, err error) {
	var fe validate.FieldErrors
	if errors.As(err, &fe) || errors.Is(err, notify.ErrNotFound) {
		h.writeError(w, err, "test email")
		return
	}
	out := deliveryTestJSON{OK: err == nil, To: to}
	if err != nil {
		out.Error, out.Permanent = err.Error(), outbox.IsPermanent(err)
	}
	writeJSON(w, http.StatusOK, out)
}

type testEmailRequest struct {
	To string `json:"to"`
}

// POST /api/v1/settings/email/test  {to}   (system admins)
func (h *emailHandlers) test(w http.ResponseWriter, r *http.Request) {
	var in testEmailRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	h.testResult(w, in.To, h.svc.TestEmail(r.Context(), uuid.Nil, in.To))
}

type deptEmailJSON struct {
	Enabled     bool   `json:"enabled"`
	FromName    string `json:"from_name"`
	FromAddress string `json:"from_address"`
	// What the instance provides, so the UI can show what applies.
	Configured         bool   `json:"configured"`
	DefaultFromAddress string `json:"default_from_address"`
}

func (h *emailHandlers) deptJSON(r *http.Request, d notify.DepartmentEmail) (deptEmailJSON, error) {
	e, err := h.svc.EmailSettings(r.Context())
	if err != nil {
		return deptEmailJSON{}, err
	}
	return deptEmailJSON{
		Enabled: d.Enabled, FromName: d.FromName, FromAddress: d.FromAddress,
		Configured: e.Configured(), DefaultFromAddress: e.FromAddress,
	}, nil
}

// GET /api/v1/departments/{dept}/email   (department admins)
func (h *emailHandlers) getDept(w http.ResponseWriter, r *http.Request) {
	d, err := h.svc.GetDepartmentEmail(r.Context(), caller(r).DepartmentID)
	if err != nil {
		h.writeError(w, err, "department email")
		return
	}
	out, err := h.deptJSON(r, d)
	if err != nil {
		h.writeError(w, err, "department email")
		return
	}
	writeJSON(w, http.StatusOK, out)
}

type departmentEmailRequest struct {
	Enabled     *bool   `json:"enabled"`
	FromName    *string `json:"from_name"`
	FromAddress *string `json:"from_address"`
}

// PATCH /api/v1/departments/{dept}/email   (department admins)
func (h *emailHandlers) updateDept(w http.ResponseWriter, r *http.Request) {
	var in departmentEmailRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	d, err := h.svc.SetDepartmentEmail(r.Context(), actorFrom(r), caller(r).DepartmentID,
		notify.DepartmentEmailInput{Enabled: in.Enabled, FromName: in.FromName, FromAddress: in.FromAddress})
	if err != nil {
		h.writeError(w, err, "set department email")
		return
	}
	out, err := h.deptJSON(r, d)
	if err != nil {
		h.writeError(w, err, "department email")
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// POST /api/v1/departments/{dept}/email/test   (department admins; to
// their own address)
func (h *emailHandlers) testDept(w http.ResponseWriter, r *http.Request) {
	c := caller(r)
	to, err := h.svc.TestEmailToSelf(r.Context(), c.DepartmentID, c.UserID)
	h.testResult(w, to, err)
}
