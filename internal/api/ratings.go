package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"psp/internal/store"
)

// postRating — самооценка самочувствия 0-100 (одна на МЕСТНЫЙ день, upsert).
// День считается в таймзоне пользователя: вечер в Токио и утро в Нью-Йорке —
// разные дни, даже когда UTC-дата совпадает.
func (s *Server) postRating(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	u, err := s.store.GetUser(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.fail(w, r, http.StatusNotFound, "user_not_found")
			return
		}
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	var req struct {
		Value   int    `json:"value"`
		Note    string `json:"note"`
		RatedAt string `json:"rated_at"` // RFC3339, опционально — день задним числом
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		s.failUser(w, r, u, http.StatusBadRequest, "invalid_json")
		return
	}
	if req.Value < 0 || req.Value > 100 {
		s.failUser(w, r, u, http.StatusBadRequest, "value_range")
		return
	}
	ratedAt := time.Now().UTC()
	if req.RatedAt != "" {
		t, err := time.Parse(time.RFC3339, req.RatedAt)
		if err != nil {
			s.failUser(w, r, u, http.StatusBadRequest, "rated_at_invalid")
			return
		}
		ratedAt = t
	}
	rt, err := s.store.UpsertRating(r.Context(), id, req.Value, req.Note, ratedAt, u.Timezone)
	if err != nil {
		s.failUser(w, r, u, http.StatusInternalServerError, "internal")
		return
	}
	writeJSON(w, http.StatusCreated, rt)
}

// listRatings — история самооценок пользователя, свежие первыми.
func (s *Server) listRatings(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	u, err := s.store.GetUser(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.fail(w, r, http.StatusNotFound, "user_not_found")
			return
		}
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	limit := 100
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := parseInt(v); err == nil {
			limit = n
		}
	}
	if limit < 1 || limit > 1000 {
		s.failUser(w, r, u, http.StatusBadRequest, "limit_range")
		return
	}
	items, err := s.store.ListRatings(r.Context(), id, limit)
	if err != nil {
		s.failUser(w, r, u, http.StatusInternalServerError, "internal")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user_id": id,
		"count":   len(items),
		"items":   items,
	})
}
