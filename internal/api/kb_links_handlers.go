// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"net/http"

	"github.com/google/uuid"
)

type linkedArticleJSON struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Visibility string `json:"visibility" enum:"internal,requesters"`
	Published  bool   `json:"published"`
	Archived   bool   `json:"archived,omitempty" doc:"kb.write only"`
}

type linkArticleRequest struct {
	ArticleID uuid.UUID `json:"article_id"`
}

type suggestionJSON struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// GET /api/v1/departments/{dept}/tickets/{number}/articles
func (h *kbHandlers) links(w http.ResponseWriter, r *http.Request) {
	n, ok := pathNumber(w, r)
	if !ok {
		return
	}
	links, err := h.svc.TicketLinks(r.Context(), kbCaller(r), n)
	if err != nil {
		h.writeError(w, err, "ticket articles")
		return
	}
	out := make([]linkedArticleJSON, len(links))
	for i, l := range links {
		out[i] = linkedArticleJSON{
			ID: l.ID.String(), Title: l.Title, Visibility: string(l.Visibility), Published: l.Published, Archived: l.Archived,
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

// POST /api/v1/departments/{dept}/tickets/{number}/articles
func (h *kbHandlers) link(w http.ResponseWriter, r *http.Request) {
	n, ok := pathNumber(w, r)
	if !ok {
		return
	}
	var in linkArticleRequest
	if decodeJSON(w, r, &in) != nil {
		return
	}
	if err := h.svc.Link(r.Context(), kbCaller(r), actorFrom(r), n, in.ArticleID); err != nil {
		h.writeError(w, err, "link article")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// DELETE /api/v1/departments/{dept}/tickets/{number}/articles/{id}
func (h *kbHandlers) unlink(w http.ResponseWriter, r *http.Request) {
	n, ok := pathNumber(w, r)
	if !ok {
		return
	}
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	if err := h.svc.Unlink(r.Context(), kbCaller(r), actorFrom(r), n, id); err != nil {
		h.writeError(w, err, "unlink article")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// GET /api/v1/departments/{dept}/kb/suggestions
func (h *kbHandlers) suggestions(w http.ResponseWriter, r *http.Request) {
	text := r.URL.Query().Get("text")
	if len(text) > maxSearchLen {
		writeProblem(w, http.StatusBadRequest, "text is too long")
		return
	}
	found, err := h.svc.Suggest(r.Context(), kbCaller(r), text)
	if err != nil {
		h.writeError(w, err, "suggest articles")
		return
	}
	out := make([]suggestionJSON, len(found))
	for i, s := range found {
		out[i] = suggestionJSON{ID: s.ID.String(), Title: s.Title}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}
