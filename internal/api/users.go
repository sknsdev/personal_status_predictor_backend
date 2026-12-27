package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"psp/internal/astro"
	"psp/internal/i18n"
	"psp/internal/store"
)

// createUser — регистрация: имя, координаты, опционально локаль и дата рождения.
// Таймзона резолвится по координатам (IANA из ответа погоды),
// локаль — нормализуется к поддержанному языку (ru-RU → ru),
// по birth_date вычисляется солнечный знак (тропический, локальный счёт).
func (s *Server) createUser(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name      string  `json:"name"`
		Latitude  float64 `json:"latitude"`
		Longitude float64 `json:"longitude"`
		Locale    string  `json:"locale"`     // опционально: en, ru, ru-RU, …
		BirthDate *string `json:"birth_date"` // опционально: YYYY-MM-DD
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_json")
		return
	}
	if req.Name == "" {
		s.fail(w, r, http.StatusBadRequest, "name_required")
		return
	}
	if !validCoords(req.Latitude, req.Longitude) {
		s.fail(w, r, http.StatusBadRequest, "invalid_coords")
		return
	}
	birthDate, sunSign, ok := s.resolveBirthDate(w, r, req.BirthDate)
	if !ok {
		return
	}
	locale := i18n.Get(req.Locale).Language
	tz := s.agg.TimezoneAt(r.Context(), req.Latitude, req.Longitude)

	u, err := s.store.CreateUser(r.Context(), req.Name, req.Latitude, req.Longitude, tz, locale, birthDate, sunSign)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	writeJSON(w, http.StatusCreated, u)
}

// resolveBirthDate валидирует дату рождения и вычисляет солнечный знак.
// nil-указатель — не задан (не трогаем); "" — очистить; иначе YYYY-MM-DD.
func (s *Server) resolveBirthDate(w http.ResponseWriter, r *http.Request, bd *string) (*string, string, bool) {
	if bd == nil {
		return nil, "", true
	}
	if *bd == "" {
		empty := ""
		return &empty, "", true
	}
	sign, err := astro.SunSignAt(*bd)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "birth_date_invalid")
		return nil, "", false
	}
	return bd, sign, true
}

func (s *Server) getUser(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	u, ok := s.authUser(w, r, id)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, hideToken(u))
}

// resetToken — перевыпуск API-токена: старый мгновенно перестаёт работать.
// Ответ — единственное место (кроме регистрации), где токен виден целиком.
func (s *Server) resetToken(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	if _, ok := s.authPrimaryUser(w, r, id); !ok {
		return
	}
	token, err := s.store.ResetToken(r.Context(), id)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"user_id": strconv.FormatInt(id, 10), "api_token": token})
}

// patchUser — частичное обновление: имя, координаты, локаль.
// При смене координат таймзона пересчитывается автоматически
// (если не передана явно).
func (s *Server) patchUser(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	if _, ok := s.authUser(w, r, id); !ok {
		return
	}
	var req struct {
		Name      *string  `json:"name"`
		Latitude  *float64 `json:"latitude"`
		Longitude *float64 `json:"longitude"`
		Locale    *string  `json:"locale"`
		BirthDate *string  `json:"birth_date"` // null/нет — не трогать; "" — очистить
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_json")
		return
	}
	if req.Latitude != nil && req.Longitude != nil && !validCoords(*req.Latitude, *req.Longitude) {
		s.fail(w, r, http.StatusBadRequest, "invalid_coords")
		return
	}
	birthDate, sunSign, ok := s.resolveBirthDate(w, r, req.BirthDate)
	if !ok {
		return
	}

	geoChanged := req.Latitude != nil && req.Longitude != nil
	var locale *string
	if req.Locale != nil {
		v := i18n.Get(*req.Locale).Language
		locale = &v
	}
	var tz *string
	if geoChanged {
		// координаты сменились — пересчитываем таймзону по новому месту
		v := s.agg.TimezoneAt(r.Context(), *req.Latitude, *req.Longitude)
		tz = &v
	}

	u, err := s.store.UpdateUser(r.Context(), id, req.Name, req.Latitude, req.Longitude, tz, locale, birthDate, sunSign)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.fail(w, r, http.StatusNotFound, "user_not_found")
			return
		}
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	writeJSON(w, http.StatusOK, hideToken(u))
}

// history — сохранённые снимки условий (диапазон RFC3339, limit ≤ 1000).
func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	u, ok := s.authUser(w, r, id)
	if !ok {
		return
	}

	q := r.URL.Query()
	limit := 100
	if v := q.Get("limit"); v != "" {
		if n, err := parseInt(v); err == nil {
			limit = n
		}
	}
	if limit < 1 || limit > 1000 {
		s.failUser(w, r, u, http.StatusBadRequest, "limit_range")
		return
	}

	from := time.Time{}
	if v := q.Get("from"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			s.failUser(w, r, u, http.StatusBadRequest, "from_invalid")
			return
		}
		from = t
	}
	to := time.Time{}
	if v := q.Get("to"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			s.failUser(w, r, u, http.StatusBadRequest, "to_invalid")
			return
		}
		to = t
	}

	obs, err := s.store.History(r.Context(), id, from, to, limit)
	if err != nil {
		s.failUser(w, r, u, http.StatusInternalServerError, "internal")
		return
	}

	type item struct {
		ID         int64           `json:"id"`
		ObservedAt time.Time       `json:"observed_at"`
		Latitude   float64         `json:"latitude"`
		Longitude  float64         `json:"longitude"`
		Conditions json.RawMessage `json:"conditions"`
	}
	items := make([]item, 0, len(obs))
	for _, o := range obs {
		items = append(items, item{ID: o.ID, ObservedAt: o.ObservedAt, Latitude: o.Latitude, Longitude: o.Longitude, Conditions: reclassifyConditionsPayload(o.Payload)})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user_id": id,
		"count":   len(items),
		"items":   items,
	})
}
