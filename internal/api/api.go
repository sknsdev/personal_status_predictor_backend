package api

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"

	"psp/internal/config"
	"psp/internal/model"
	"psp/internal/source"
	"psp/internal/store"
	"psp/internal/wellbeing"
)

type Server struct {
	store *store.Store
	agg   *source.Aggregator
	cfg   config.Config
}

func New(st *store.Store, agg *source.Aggregator, cfg config.Config) *Server {
	return &Server{store: st, agg: agg, cfg: cfg}
}

// Routes собирает роутер (Go 1.22+ pattern mux) + middleware.
func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.health)
	mux.HandleFunc("POST /api/v1/users", s.createUser)
	mux.HandleFunc("GET /api/v1/users/{id}", s.getUser)
	mux.HandleFunc("PATCH /api/v1/users/{id}", s.patchUser)
	mux.HandleFunc("GET /api/v1/users/{id}/history", s.history)
	mux.HandleFunc("POST /api/v1/users/{id}/ratings", s.postRating)
	mux.HandleFunc("GET /api/v1/users/{id}/ratings", s.listRatings)
	mux.HandleFunc("GET /api/v1/users/{id}/forecast", s.forecast)
	mux.HandleFunc("GET /api/v1/conditions", s.conditions)
	mux.HandleFunc("GET /api/v1/day-index", s.dayIndex)
	return recoverMW(logMW(mux))
}

// ---- middleware ----

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func logMW(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		log.Printf("%s %s -> %d (%s)", r.Method, r.URL.RequestURI(), sw.status, time.Since(start).Round(time.Millisecond))
	})
}

func recoverMW(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("panic: %v", rec)
				http.Error(w, `{"error":"internal"}`, http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// ---- helpers ----

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func pathID(r *http.Request) (int64, error) {
	return strconv.ParseInt(r.PathValue("id"), 10, 64)
}

// ---- handlers ----

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) createUser(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name      string  `json:"name"`
		Latitude  float64 `json:"latitude"`
		Longitude float64 `json:"longitude"`
		Timezone  string  `json:"timezone"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}
	if req.Name == "" {
		writeErr(w, http.StatusBadRequest, "name is required")
		return
	}
	if !validCoords(req.Latitude, req.Longitude) {
		writeErr(w, http.StatusBadRequest, "latitude must be in [-90,90], longitude in [-180,180]")
		return
	}
	u, err := s.store.CreateUser(r.Context(), req.Name, req.Latitude, req.Longitude, req.Timezone)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db: "+err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, u)
}

func (s *Server) getUser(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return
	}
	u, err := s.store.GetUser(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "user not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, u)
}

func (s *Server) patchUser(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return
	}
	var req struct {
		Name      *string  `json:"name"`
		Latitude  *float64 `json:"latitude"`
		Longitude *float64 `json:"longitude"`
		Timezone  *string  `json:"timezone"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}
	if req.Latitude != nil && req.Longitude != nil && !validCoords(*req.Latitude, *req.Longitude) {
		writeErr(w, http.StatusBadRequest, "latitude must be in [-90,90], longitude in [-180,180]")
		return
	}
	u, err := s.store.UpdateUserGeo(r.Context(), id, req.Name, req.Latitude, req.Longitude, req.Timezone)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "user not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, u)
}

// resolvePoint — общий разбор параметров: user_id (геолокация из БД)
// либо пара lat/lon. Пишет ошибку в w и возвращает ok=false при проблеме.
func (s *Server) resolvePoint(w http.ResponseWriter, r *http.Request) (userID int64, lat, lon float64, ok bool) {
	q := r.URL.Query()
	if uid := q.Get("user_id"); uid != "" {
		var err error
		userID, err = strconv.ParseInt(uid, 10, 64)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "invalid user_id")
			return 0, 0, 0, false
		}
		u, err := s.store.GetUser(r.Context(), userID)
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "user not found")
			return 0, 0, 0, false
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "db: "+err.Error())
			return 0, 0, 0, false
		}
		return u.ID, u.Latitude, u.Longitude, true
	}
	var err error
	lat, err = strconv.ParseFloat(q.Get("lat"), 64)
	if err == nil {
		lon, err = strconv.ParseFloat(q.Get("lon"), 64)
	}
	if err != nil || !validCoords(lat, lon) {
		writeErr(w, http.StatusBadRequest, "pass user_id or both lat and lon")
		return 0, 0, 0, false
	}
	return 0, lat, lon, true
}

// maybeSnapshot — записать снапшот условий в историю (не чаще SnapshotInterval).
func (s *Server) maybeSnapshot(ctx context.Context, userID int64, lat, lon float64, conds *model.Conditions) {
	last, err := s.store.LastObservationAt(ctx, userID)
	if err == nil && time.Since(last) >= s.cfg.SnapshotInterval {
		if payload, merr := json.Marshal(conds); merr == nil {
			if ierr := s.store.InsertObservation(ctx, userID, lat, lon, payload); ierr != nil {
				log.Printf("snapshot insert for user %d failed: %v", userID, ierr)
			}
		}
	}
}

// conditions — главный эндпоинт: условия по user_id (геолокация из БД)
// либо напрямую по lat/lon.
func (s *Server) conditions(w http.ResponseWriter, r *http.Request) {
	userID, lat, lon, ok := s.resolvePoint(w, r)
	if !ok {
		return
	}

	conds := s.agg.Conditions(r.Context(), lat, lon)

	// снапшот в историю — не чаще, чем SnapshotInterval
	if userID != 0 {
		s.maybeSnapshot(r.Context(), userID, lat, lon, conds)
	}
	writeJSON(w, http.StatusOK, conds)
}

// dayIndex — только индекс качества дня (легковесный вариант /conditions).
// Дополнительно пишет снапшот в историю, чтобы обучающие пары накапливались.
func (s *Server) dayIndex(w http.ResponseWriter, r *http.Request) {
	userID, lat, lon, ok := s.resolvePoint(w, r)
	if !ok {
		return
	}
	conds := s.agg.Conditions(r.Context(), lat, lon)
	if userID != 0 {
		s.maybeSnapshot(r.Context(), userID, lat, lon, conds)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"location":   conds.Location,
		"fetched_at": conds.FetchedAt,
		"day_index":  conds.DayIndex,
	})
}

// postRating — самооценка самочувствия 0-100 (одна на день, upsert).
func (s *Server) postRating(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return
	}
	if _, err := s.store.GetUser(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "user not found")
			return
		}
		writeErr(w, http.StatusInternalServerError, "db: "+err.Error())
		return
	}
	var req struct {
		Value   int    `json:"value"`
		Note    string `json:"note"`
		RatedAt string `json:"rated_at"` // RFC3339, опционально — день задним числом
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}
	if req.Value < 0 || req.Value > 100 {
		writeErr(w, http.StatusBadRequest, "value must be in [0,100]")
		return
	}
	ratedAt := time.Now().UTC()
	if req.RatedAt != "" {
		t, err := time.Parse(time.RFC3339, req.RatedAt)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "rated_at must be RFC3339")
			return
		}
		ratedAt = t
	}
	rt, err := s.store.UpsertRating(r.Context(), id, req.Value, req.Note, ratedAt)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db: "+err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, rt)
}

// listRatings — история самооценок пользователя.
func (s *Server) listRatings(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return
	}
	if _, err := s.store.GetUser(r.Context(), id); errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "user not found")
		return
	}
	limit := 100
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	if limit < 1 || limit > 1000 {
		writeErr(w, http.StatusBadRequest, "limit must be in [1,1000]")
		return
	}
	items, err := s.store.ListRatings(r.Context(), id, limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user_id": id,
		"count":   len(items),
		"items":   items,
	})
}

// forecast — предсказание самочувствия пользователя на завтра.
func (s *Server) forecast(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return
	}
	u, err := s.store.GetUser(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "user not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db: "+err.Error())
		return
	}

	// обучающие пары: оценки + ближайшие снапшоты условий
	raw, err := s.store.TrainingSamples(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db: "+err.Error())
		return
	}
	samples := make([]wellbeing.TrainSample, 0, len(raw))
	for _, smp := range raw {
		var c model.Conditions
		if json.Unmarshal(smp.Payload, &c) != nil {
			continue // битый снапшот — пропускаем
		}
		samples = append(samples, wellbeing.TrainSample{
			X: wellbeing.FeaturesFromConditions(&c),
			Y: float64(smp.Value),
		})
	}

	f, err := s.agg.Forecast(r.Context(), u.Latitude, u.Longitude)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "forecast sources: "+err.Error())
		return
	}
	if f.DayIndex == nil {
		f.DayIndex = wellbeing.ForecastDayIndex(f)
	}

	tomorrowIndex := f.DayIndex.Score
	pred, info := wellbeing.Predict(samples, wellbeing.FeaturesFromForecast(f), tomorrowIndex)

	writeJSON(w, http.StatusOK, map[string]any{
		"user_id":      id,
		"generated_at": time.Now().UTC(),
		"prediction":   pred,
		"model":        info,
		"tomorrow":     f,
	})
}

func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return
	}
	if _, err := s.store.GetUser(r.Context(), id); errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "user not found")
		return
	}

	q := r.URL.Query()
	limit := 100
	if v := q.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	if limit < 1 || limit > 1000 {
		writeErr(w, http.StatusBadRequest, "limit must be in [1,1000]")
		return
	}

	from := time.Time{}
	if v := q.Get("from"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "from must be RFC3339")
			return
		}
		from = t
	}
	to := time.Time{}
	if v := q.Get("to"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "to must be RFC3339")
			return
		}
		to = t
	}

	obs, err := s.store.History(r.Context(), id, from, to, limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db: "+err.Error())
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
		items = append(items, item{ID: o.ID, ObservedAt: o.ObservedAt, Latitude: o.Latitude, Longitude: o.Longitude, Conditions: o.Payload})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user_id": id,
		"count":   len(items),
		"items":   items,
	})
}

func validCoords(lat, lon float64) bool {
	return lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180
}
