// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/kate-0713/linnet/internal/calendar"
	"github.com/kate-0713/linnet/internal/sla"
	"github.com/kate-0713/linnet/internal/validate"
)

type calendarsHandlers struct {
	svc *sla.Service
	log *slog.Logger
	now func() time.Time
}

// hoursJSON is seven lists (Sunday first) of ["09:00", "17:30"] pairs;
// "24:00" ends a day.
type hoursJSON [7][][2]string

type closureJSON struct {
	Date string `json:"date"` // 2026-06-12, or --12-24 for every year
	Name string `json:"name"`
}

type holidayJSON struct {
	Date string `json:"date"`
	Name string `json:"name"`
}

type calendarJSON struct {
	ID          string        `json:"id"`
	Name        string        `json:"name"`
	Timezone    string        `json:"timezone"`
	Hours       hoursJSON     `json:"hours"`
	Regions     []string      `json:"regions"`
	Closures    []closureJSON `json:"closures"`
	Departments int           `json:"departments"`
	// The next year's closed days, built-in and the organisation's own.
	Upcoming  []holidayJSON `json:"upcoming"`
	CreatedAt time.Time     `json:"created_at"`
	UpdatedAt time.Time     `json:"updated_at"`
}

func clock(min int) string { return fmt.Sprintf("%02d:%02d", min/60, min%60) }

func parseClock(s string) (int, bool) {
	if s == "24:00" {
		return calendar.MinutesPerDay, true
	}
	t, err := time.Parse("15:04", s)
	if err != nil || t.Format("15:04") != s {
		return 0, false
	}
	return t.Hour()*60 + t.Minute(), true
}

func (h *calendarsHandlers) toJSON(c sla.Calendar) calendarJSON {
	out := calendarJSON{
		ID: c.ID.String(), Name: c.Name, Timezone: c.Timezone, Regions: []string{}, Closures: []closureJSON{},
		Departments: c.Departments, Upcoming: []holidayJSON{}, CreatedAt: c.CreatedAt.UTC(), UpdatedAt: c.UpdatedAt.UTC(),
	}
	for d, day := range c.Hours {
		out.Hours[d] = [][2]string{}
		for _, iv := range day {
			out.Hours[d] = append(out.Hours[d], [2]string{clock(iv.Start), clock(iv.End)})
		}
	}
	for _, r := range c.Regions {
		out.Regions = append(out.Regions, string(r))
	}
	for _, x := range c.Closures {
		out.Closures = append(out.Closures, closureJSON{Date: x.Date.String(), Name: x.Name})
	}
	for _, x := range c.Upcoming(h.now(), 366) {
		out.Upcoming = append(out.Upcoming, holidayJSON{Date: x.Date.Format(time.DateOnly), Name: x.Name})
	}
	return out
}

func (h *calendarsHandlers) writeError(w http.ResponseWriter, err error, op string) {
	var fe validate.FieldErrors
	switch {
	case errors.As(err, &fe):
		writeValidation(w, fe)
	case errors.Is(err, sla.ErrNotFound):
		writeProblem(w, http.StatusNotFound, "")
	case errors.Is(err, sla.ErrInUse):
		writeProblem(w, http.StatusConflict, "a department or SLA policy uses this calendar; move it to another calendar first")
	default:
		h.log.Error(op, "err", err)
		writeProblem(w, http.StatusInternalServerError, "")
	}
}

// GET /api/v1/calendars   (anyone signed in: department admins pick one)
func (h *calendarsHandlers) list(w http.ResponseWriter, r *http.Request) {
	if _, ok := requirePrincipal(w, r); !ok {
		return
	}
	cs, err := h.svc.Calendars(r.Context())
	if err != nil {
		h.writeError(w, err, "list calendars")
		return
	}
	out := make([]calendarJSON, len(cs))
	for i, c := range cs {
		out[i] = h.toJSON(c)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

// GET /api/v1/calendars/regions: the built-in holiday sets, with this
// year's and next year's dates.
func (h *calendarsHandlers) regions(w http.ResponseWriter, r *http.Request) {
	if _, ok := requirePrincipal(w, r); !ok {
		return
	}
	names := map[calendar.Region]string{
		calendar.EnglandWales: "England and Wales", calendar.Scotland: "Scotland", calendar.NorthernIreland: "Northern Ireland",
	}
	type regionJSON struct {
		ID       string        `json:"id"`
		Name     string        `json:"name"`
		Holidays []holidayJSON `json:"holidays"`
	}
	y := h.now().Year()
	out := []regionJSON{}
	for _, rg := range calendar.Regions {
		x := regionJSON{ID: string(rg), Name: names[rg], Holidays: []holidayJSON{}}
		for _, yr := range []int{y, y + 1} {
			for _, hd := range calendar.RegionHolidays(rg, yr) {
				x.Holidays = append(x.Holidays, holidayJSON{Date: hd.Date.Format(time.DateOnly), Name: hd.Name})
			}
		}
		out = append(out, x)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

type calendarRequest struct {
	Name     *string        `json:"name"`
	Timezone *string        `json:"timezone"`
	Hours    *hoursJSON     `json:"hours"`
	Regions  *[]string      `json:"regions"`
	Closures *[]closureJSON `json:"closures"`
}

func (in calendarRequest) input() (sla.CalendarInput, error) {
	out := sla.CalendarInput{Name: in.Name, Timezone: in.Timezone}
	f := validate.FieldErrors{}
	if in.Hours != nil {
		var wk calendar.Week
		for d, day := range in.Hours {
			for _, p := range day {
				from, ok1 := parseClock(p[0])
				to, ok2 := parseClock(p[1])
				if !ok1 || !ok2 {
					f.Add("hours", "times must be HH:MM, 00:00 to 24:00")
					break
				}
				wk[d] = append(wk[d], calendar.Interval{Start: from, End: to})
			}
		}
		out.Hours = &wk
	}
	if in.Regions != nil {
		rs := []calendar.Region{}
		for _, r := range *in.Regions {
			rs = append(rs, calendar.Region(r))
		}
		out.Regions = &rs
	}
	if in.Closures != nil {
		cs := []sla.Closure{}
		for _, x := range *in.Closures {
			d, err := calendar.ParseDate(x.Date)
			if err != nil {
				f.Add("closures", "dates must be like 2026-06-12, or --12-24 for every year")
				break
			}
			cs = append(cs, sla.Closure{Date: d, Name: x.Name})
		}
		out.Closures = &cs
	}
	return out, f.Err()
}

// POST /api/v1/calendars   (system admins)
func (h *calendarsHandlers) create(w http.ResponseWriter, r *http.Request) {
	var in calendarRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	ci, err := in.input()
	if err != nil {
		h.writeError(w, err, "create calendar")
		return
	}
	c, err := h.svc.CreateCalendar(r.Context(), actorFrom(r), ci)
	if err != nil {
		h.writeError(w, err, "create calendar")
		return
	}
	w.Header().Set("Location", r.URL.Path+"/"+c.ID.String())
	writeJSON(w, http.StatusCreated, h.toJSON(c))
}

// PATCH /api/v1/calendars/{id}   (system admins)
func (h *calendarsHandlers) update(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var in calendarRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	ci, err := in.input()
	if err != nil {
		h.writeError(w, err, "update calendar")
		return
	}
	c, err := h.svc.UpdateCalendar(r.Context(), actorFrom(r), id, ci)
	if err != nil {
		h.writeError(w, err, "update calendar")
		return
	}
	writeJSON(w, http.StatusOK, h.toJSON(c))
}

// DELETE /api/v1/calendars/{id}   (system admins)
func (h *calendarsHandlers) remove(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	if err := h.svc.DeleteCalendar(r.Context(), actorFrom(r), id); err != nil {
		h.writeError(w, err, "delete calendar")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
