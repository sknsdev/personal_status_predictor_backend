package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"psp/internal/astro"
	"psp/internal/model"
	"psp/internal/wellbeing"
)

// resolvePoint — общий разбор параметров: user_id (геолокация и локаль из БД,
// требует API-токен этого пользователя) либо пара lat/lon (публично,
// только rate limit). Пишет ошибку в w и возвращает ok=false при проблеме.
func (s *Server) resolvePoint(w http.ResponseWriter, r *http.Request) (u *model.User, lat, lon float64, ok bool) {
	q := r.URL.Query()
	if uid := q.Get("user_id"); uid != "" {
		userID, err := strconv.ParseInt(uid, 10, 64)
		if err != nil {
			s.fail(w, r, http.StatusBadRequest, "invalid_id")
			return nil, 0, 0, false
		}
		u, ok := s.authUser(w, r, userID)
		if !ok {
			return nil, 0, 0, false
		}
		if !u.LocationSet {
			// OAuth/email-пользователь без координат: условия по нему не считаются,
			// пока не задана локация (PATCH /users/{id} с latitude+longitude).
			s.failUser(w, r, u, http.StatusBadRequest, "location_required")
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
			if _, ierr := s.store.InsertObservationIfDue(ctx, userID, lat, lon, payload, s.cfg.SnapshotInterval); ierr != nil {
				logSnapshotErr(userID, ierr)
			}
		}
	}
}

// attachPersonal добавляет справочные данные и отдельную физическую оценку.
func (s *Server) attachPersonal(ctx context.Context, u *model.User, conds *model.Conditions) {
	if u == nil || conds.DayIndex == nil {
		return
	}
	dayIndex := conds.DayIndex.Score
	var p *model.Personal
	if u.BirthDate != nil && conds.Astro != nil {
		if ap, err := astro.PersonalFor(*u.BirthDate, dayIndex, conds.Astro); err == nil {
			p = ap
		}
	}

	// личная ML-поправка: индивидуальная чувствительность к отклонениям
	ml := s.mlFor(ctx, u)
	if p == nil && (ml == nil || ml.N == 0) {
		return // ни астро, ни личных данных — блока нет
	}
	if p == nil {
		p = &model.Personal{}
	}
	date := time.Now().In(userLocation(u.Timezone)).Format(time.DateOnly)
	applyPersonalDay(p, dayIndex, ml, wellbeing.AggFromConditions(conds), date, conds.DayIndex.Coverage/100)
	conds.Personal = p
}

// conditions — все природные условия по user_id (геолокация из БД)
// либо напрямую по lat/lon.
func (s *Server) conditions(w http.ResponseWriter, r *http.Request) {
	u, lat, lon, ok := s.resolvePoint(w, r)
	if !ok {
		return
	}
	conds := s.agg.Conditions(r.Context(), lat, lon)
	s.attachPersonal(r.Context(), u, conds)
	if u != nil {
		s.maybeSnapshot(r.Context(), u.ID, lat, lon, conds)
	}
	s.enrichWeatherKit(r.Context(), u, conds)
	if conds.WeatherKit != nil {
		w.Header().Set("Cache-Control", "private, no-store")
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
	s.attachPersonal(r.Context(), u, conds)
	if u != nil {
		s.maybeSnapshot(r.Context(), u.ID, lat, lon, conds)
	}
	s.enrichWeatherKit(r.Context(), u, conds)
	response := map[string]any{
		"location":   conds.Location,
		"fetched_at": conds.FetchedAt,
		"day_index":  conds.DayIndex,
		"personal":   conds.Personal,
	}
	if data := conds.WeatherKit; data != nil && data.DayIndex != nil {
		response["weatherkit_attribution"] = data.Attribution
		response["weatherkit_day_index"] = data.DayIndex
		response["weatherkit_used"] = conds.DayIndex == data.DayIndex
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) enrichWeatherKit(ctx context.Context, u *model.User, conds *model.Conditions) {
	var zone string
	if u != nil {
		zone = u.Timezone
	}
	if s.agg.EnrichWeatherKit(ctx, conds, zone) {
		s.attachPersonal(ctx, u, conds)
	}
}

// planningWindows — окна 07:00–22:00 на ближайшие 48 ч для прогулки/проветривания.
// Тот же разбор точки, что у /conditions: ?user_id= или ?lat=&lon=.
func (s *Server) planningWindows(w http.ResponseWriter, r *http.Request) {
	_, lat, lon, ok := s.resolvePoint(w, r)
	if !ok {
		return
	}
	pw, err := s.agg.PlanningWindows(r.Context(), lat, lon)
	if err != nil {
		s.fail(w, r, http.StatusBadGateway, "forecast_failed")
		return
	}
	if pw.WeatherKitAttribution != nil {
		w.Header().Set("Cache-Control", "private, no-store")
	}
	writeJSON(w, http.StatusOK, pw)
}

// errForecastSource — внешние источники прогноза недоступны (502, не 500).
var errForecastSource = errors.New("forecast source unavailable")

// forecast — предсказание самочувствия пользователя на завтра.
func (s *Server) forecast(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	u, ok := s.authUser(w, r, id)
	if !ok {
		return
	}
	if !u.LocationSet {
		s.failUser(w, r, u, http.StatusBadRequest, "location_required")
		return
	}
	resp, err := s.forecastCoreWithRecord(r.Context(), u, true)
	if err != nil {
		if errors.Is(err, errForecastSource) {
			s.failUser(w, r, u, http.StatusBadGateway, "forecast_failed")
		} else {
			s.failUser(w, r, u, http.StatusInternalServerError, "internal")
		}
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, resp)
}

// forecastCore — сборка ответа прогноза (общее для пользовательского
// и админского маршрутов): обучающие пары → ridge → предсказание.
func (s *Server) forecastCore(ctx context.Context, u *model.User) (map[string]any, error) {
	return s.forecastCoreWithRecord(ctx, u, true)
}

func (s *Server) forecastCoreWithRecord(ctx context.Context, u *model.User, record bool) (map[string]any, error) {
	// обучающие пары: оценки + снимки за соответствующие местные даты
	raw, err := s.store.TrainingSamples(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	samples := make([]wellbeing.TrainSample, 0, len(raw))
	for _, smp := range raw {
		var c model.Conditions
		if json.Unmarshal(smp.Payload, &c) != nil {
			continue // битый снапшот — пропускаем
		}
		samples = append(samples, wellbeing.TrainSample{
			Day: smp.Day, Submitted: smp.Submitted,
			X: wellbeing.FeaturesFromConditions(&c),
			Y: float64(smp.Value),
		})
	}

	f, week, details, planning, err := s.agg.WeeklyForecastDetailsWithPlanning(ctx, u.Latitude, u.Longitude)
	if err != nil {
		return nil, errForecastSource
	}
	if f.DayIndex == nil {
		f.DayIndex = wellbeing.ForecastDayIndex(f, nil)
	}

	if f.DayIndex == nil {
		return nil, errForecastSource
	}
	tomorrowIndex := f.DayIndex.Score
	samples = wellbeing.SamplesBefore(samples, week[0].Date)
	pred, info := wellbeing.Predict(samples, wellbeing.FeaturesFromForecast(f), tomorrowIndex)

	info.Replay = wellbeing.Replay(samples)
	reasons := make([]string, 0, 3)
	if week[0].Stale {
		reasons = append(reasons, "stale_forecast")
	}
	if f.DayIndex.Coverage < 80 {
		reasons = append(reasons, "low_coverage")
	}
	if f.ModelSpread != nil && *f.ModelSpread >= 10 {
		reasons = append(reasons, "model_spread")
	}
	uncertain := len(reasons) > 0
	if uncertain {
		pred.ConfidenceReasons = append(pred.ConfidenceReasons, reasons...)
	}
	personalPrediction := s.applySensitivityWithContext(ctx, u, f, samples, &pred, uncertain)
	if personalPrediction.Applied && !uncertain {
		pred.ConfidenceReasons = append(pred.ConfidenceReasons, "personal_model")
	}
	// The uncertainty cap must be applied after personal model selection:
	// sensitivity_regression must not raise confidence on a stale or partial forecast.
	if uncertain {
		pred.Confidence = "very_low"
	}
	now := time.Now().UTC()
	ml := s.mlFor(ctx, u)
	personalBlock := s.forecastPersonal(ctx, u, f, tomorrowIndex, week[0].Stale)
	attachWeekPersonal(u, week, details, ml)
	previous := s.previousDays(ctx, u, ml)
	if record {
		s.recordForecast(ctx, u, f, week, pred, personalPrediction, personalBlock, now)
	}
	resp := map[string]any{
		"personal_prediction": personalPrediction,
		"user_id":             u.ID,
		"generated_at":        now,
		"prediction":          pred,
		"model":               info,
		"tomorrow":            f,
		"week":                week,
		"previous_days":       previous,
		"planning_windows":    planning,
	}
	if replay := s.issuedForecastReplay(ctx, u); replay != nil {
		resp["issued_replay"] = replay
	}

	// персональный прогноз на завтра: личная ML-поправка
	// к нормам (те же модели, что и в live personal-блоке).
	if personalBlock != nil {
		resp["personal"] = personalBlock
	}
	return resp, nil
}

// forecastPersonal — персональный блок для прогноза на завтра.
func (s *Server) forecastPersonal(ctx context.Context, u *model.User, f *model.ForecastDay, tomorrowIndex float64, stale bool) *model.Personal {
	var p *model.Personal
	if u.BirthDate != nil && f.Astro != nil {
		if ap, err := astro.PersonalFor(*u.BirthDate, tomorrowIndex, f.Astro); err == nil {
			p = ap
		}
	}
	ml := s.mlFor(ctx, u)
	if p == nil && (ml == nil || ml.N == 0) {
		return nil
	}
	if p == nil {
		p = &model.Personal{}
	}
	quality := f.DayIndex.Coverage / 100
	if stale {
		quality *= 0.5
	}
	if f.ModelSpread != nil && *f.ModelSpread >= 10 {
		quality *= 10 / (10 + *f.ModelSpread)
	}
	applyPersonalDay(p, tomorrowIndex, ml, wellbeing.AggFromForecastDay(f), f.ForecastWeather.Date, quality)
	return p
}
