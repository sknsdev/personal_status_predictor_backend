package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"psp/internal/model"
)

// postRating — самооценка самочувствия 0-100 (одна на МЕСТНЫЙ день подачи,
// upsert). День считается в таймзоне пользователя: вечер в Токио и утро
// в Нью-Йорке — разные дни, даже когда UTC-дата совпадает.
// rated_for — опциональный день, к которому ОТНОСИТСЯ оценка (сегодня или
// вчера по местному календарю): утренний бот оценивает «за вчера».
func (s *Server) postRating(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	u, ok := s.authUser(w, r, id)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	var req struct {
		Checklist *model.Checklist `json:"checklist"`
		Value     *int             `json:"value"`
		Note      string           `json:"note"`
		RatedAt   string           `json:"rated_at"`  // RFC3339, опционально — момент подачи задним числом
		RatedFor  string           `json:"rated_for"` // YYYY-MM-DD, опционально — день, к которому относится оценка
		RequestID string           `json:"request_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		s.failUser(w, r, u, http.StatusBadRequest, "invalid_json")
		return
	}
	if req.Value == nil || *req.Value < 0 || *req.Value > 100 {
		s.failUser(w, r, u, http.StatusBadRequest, "value_range")
		return
	}
	requestID := strings.TrimSpace(req.RequestID)
	if requestID == "" {
		requestID = strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	}
	if len(requestID) > 128 {
		s.failUser(w, r, u, http.StatusBadRequest, "request_id_invalid")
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

	ratedFor, ok := ratedForDay(req.RatedFor, userLocation(u.Timezone), time.Now())
	if !ok {
		s.failUser(w, r, u, http.StatusBadRequest, "rated_for_invalid")
		return
	}
	if req.Checklist != nil {
		if req.RatedFor == "" {
			ratedFor = ratedAt.In(userLocation(u.Timezone)).Format(time.DateOnly)
		}
		if !s.validChecklist(w, r, u, ratedFor, *req.Checklist) {
			return
		}
	}
	rt, err := s.store.UpsertRatingWithDiaryRequest(r.Context(), id, *req.Value, req.Note, ratedAt, ratedFor, u.Timezone, requestID, req.Checklist)
	if err != nil {
		s.failUser(w, r, u, http.StatusInternalServerError, "internal")
		return
	}
	s.featureCache.invalidate(id)
	s.invalidateML(id)
	writeJSON(w, http.StatusCreated, rt)
}

// listRatings — история самооценок пользователя, свежие первыми.
func (s *Server) listRatings(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	u, ok := s.authUser(w, r, id)
	if !ok {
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

// ratedForDay — валидация rated_for из запроса: YYYY-MM-DD, не позже
// местного сегодня и не старше вчерашнего дня. Пустая строка допустима —
// оценка «за сегодня» (store посчитает rated_for = день rated_at).
func ratedForDay(v string, loc *time.Location, now time.Time) (string, bool) {
	if v == "" {
		return "", true
	}
	forDay, err := time.Parse("2006-01-02", v)
	if err != nil {
		return "", false
	}
	// сравниваем календарные дни, а не мгновения: полночь дня в зоне
	// пользователя и полночь разобранной даты — одна система координат
	local := now.In(loc)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	forDay = time.Date(forDay.Year(), forDay.Month(), forDay.Day(), 0, 0, 0, 0, loc)
	if forDay.Before(today.AddDate(0, 0, -1)) || forDay.After(today) {
		return "", false
	}
	return v, true
}
