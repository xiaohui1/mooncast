package server

import (
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"mooncast/internal/scraper"
)

func writeScraperError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, scraper.ErrInput):
		writeJSONError(w, 400, "validation", err.Error())
	case errors.Is(err, scraper.ErrExpired):
		writeJSONError(w, 409, "expired", err.Error())
	default:
		msg := scraper.ErrUnavailable.Error()
		if err != nil && strings.TrimSpace(err.Error()) != "" {
			msg = err.Error()
		}
		writeJSONError(w, 502, "unavailable", msg)
	}
}

func (h *Handler) scraperSources(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, h.scraper.Sources(r.Context()))
}

func (h *Handler) checkScraperSources(w http.ResponseWriter, r *http.Request) {
	h.scraper.InvalidateCaches()
	writeJSON(w, 200, h.scraper.CheckSources(r.Context(), true))
}

func (h *Handler) scraperSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	query := scraper.Query{Text: strings.TrimSpace(q.Get("q")), Source: q.Get("source"), KeywordType: q.Get("keyword_type"), Type: q.Get("type"), Year: q.Get("year")}
	if query.Type == "" {
		query.Type = "auto"
	}
	if query.Source == "" {
		query.Source = "auto"
	}
	if query.KeywordType == "" {
		query.KeywordType = "title"
	}
	hits, err := h.scraper.SearchCandidates(r.Context(), GetClaims(r.Context()).UserID, query)
	if err != nil {
		writeScraperError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, 200, hits)
}

func (h *Handler) scraperDetail(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	m, err := h.scraper.ResolveSelection(r.Context(), GetClaims(r.Context()).UserID, q.Get("source"), q.Get("source_id"), q.Get("media_type"))
	if err != nil {
		writeScraperError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, 200, m)
}

func (h *Handler) scraperThumbnail(w http.ResponseWriter, r *http.Request) {
	path := h.scraper.Thumbnail(r.Context(), chi.URLParam(r, "token"))
	if path == "" {
		http.NotFound(w, r)
		return
	}
	http.Redirect(w, r, path, http.StatusFound)
}
