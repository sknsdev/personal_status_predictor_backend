package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"psp/internal/model"
	"psp/internal/store"
	"psp/internal/wellbeing"
)

// resolvePoint — общий разбор параметров: user_id (геолокация и локаль из БД)
// либо пара lat/lon. Пишет ошибку в w и возвращает ok=false при проблеме.
func (s *Server) resolvePoint(w http.ResponseWriter, r *http.Request) (u *model.User, lat, lon float64, ok bool) {
	q := r.URL.Query()
	if uid := q.Get("user_id"); uid != "" {
		userID, err := strconv.ParseInt(uid, 10, 64)
		if err != nil {
			s.fail(w, r, http.StatusBadRequest, "invalid_id")
			return nil, 0, 0, false
		}
		u, err := s.store.GetUser(r.Context(), userID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				s.fail(w, r, http.StatusNotFound, "user_not_found")
				return nil, 0, 0, false
			}
			s.fail(w, r, http.StatusInternalServerError, "internal")
			return nil, 0, 0, false
		}
		return u, u.Latitude, u.Longitude, true
	}
	var err error
	lat, err = strconv.ParseFloat(q.Get("lat"), 64)
	if err == nil {
		lon, err = strconv.ParseFloat(q.Get("lon"), 64)
	}
	if err != nil || !validCoords(lat, lon) {
		s.fail(w, r, http.StatusBadRequest, "point_required")
		return nil, 0, 0, false
	}
	return nil, lat, lon, true
}

// maybeSnapshot — записать снапшот условий в историю (не чаще SnapshotInterval).
func (s *Server) maybeSnapshot(ctx context.Context, userID int64, lat, lon float64, conds *model.Conditions) {
	last, err := s.store.LastObservationAt(ctx, userID)
	if err == nil && time.Since(last) >= s.cfg.SnapshotInterval {
		if payload, merr := json.Marshal(conds); merr == nil {
			if ierr := s.store.InsertObservation(ctx, userID, lat, lon, payload); ierr != nil {
				logSnapshotErr(userID, ierr)
			}
		}
	}
}

// conditions — все природные условия по user_id (геолокация из БД)
// либо напрямую по lat/lon.
func (s *Server) conditions(w http.ResponseWriter, r *http.Request) {
	u, lat, lon, ok := s.resolvePoint(w, r)
	if !ok {
		return
	}
	conds := s.agg.Conditions(r.Context(), lat, lon)
	if u != nil {
		s.maybeSnapshot(r.Context(), u.ID, lat, lon, conds)
	}
	writeJSON(w, http.StatusOK, conds)
}

// dayIndex — только индекс качества дня (легковесный вариант /conditions).
// Дополнительно пишет снапшот в историю, чтобы обучающие пары накапливались.
func (s *Server) dayIndex(w http.ResponseWriter, r *http.Request) {
	u, lat, lon, ok := s.resolvePoint(w, r)
	if !ok {
		return
	}
	conds := s.agg.Conditions(r.Context(), lat, lon)
	if u != nil {
		s.maybeSnapshot(r.Context(), u.ID, lat, lon, conds)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"location":   conds.Location,
		"fetched_at": conds.FetchedAt,
		"day_index":  conds.DayIndex,
	})
}

// forecast — предсказание самочувствия пользователя на завтра.
func (s *Server) forecast(w http.ResponseWriter, r *http.Request) {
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

	// обучающие пары: оценки + ближайшие снапшоты условий
	raw, err := s.store.TrainingSamples(r.Context(), id)
	if err != nil {
		s.failUser(w, r, u, http.StatusInternalServerError, "internal")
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
		s.failUser(w, r, u, http.StatusBadGateway, "forecast_failed")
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
