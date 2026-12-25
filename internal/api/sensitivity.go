package api

import (
	"context"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"psp/internal/features"
	"psp/internal/model"
	"psp/internal/personalpredict"
	"psp/internal/sensitivity"
	"psp/internal/wellbeing"
)

const maxFeatureDays = 730

// Bound memory independently of user count. Entries contain immutable daily
// values only. A write invalidates in-flight loads as well as completed ones.
type historyCache struct {
	mu      sync.Mutex
	entries map[int64]*historyEntry
}
type historyEntry struct {
	date, zone string
	days       int
	ready      chan struct{}
	loaded     time.Time
	data       []features.Day
	err        error
}

func (c *historyCache) invalidate(id int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, id)
}

func (s *Server) loadFeatures(ctx context.Context, u *model.User, days int) ([]features.Day, error) {
	c := &s.featureCache
	today := time.Now().In(userLocation(u.Timezone)).Format(time.DateOnly)
	c.mu.Lock()
	if e := c.entries[u.ID]; e != nil && e.days == days && e.zone == u.Timezone && e.date == today && time.Since(e.loaded) < 5*time.Minute {
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-e.ready:
			return e.data, e.err
		}
	}
	if c.entries == nil {
		c.entries = make(map[int64]*historyEntry)
	}
	if len(c.entries) >= 8 {
		var oldest int64
		var at time.Time
		for id, e := range c.entries {
			if at.IsZero() || e.loaded.Before(at) {
				oldest, at = id, e.loaded
			}
		}
		delete(c.entries, oldest)
	}
	e := &historyEntry{date: today, zone: u.Timezone, days: days, loaded: time.Now(), ready: make(chan struct{})}
	c.entries[u.ID] = e
	c.mu.Unlock()
	defer close(e.ready)
	e.data, e.err = s.store.FeatureHistory(ctx, u.ID, days)
	if e.err != nil {
		c.mu.Lock()
		if c.entries[u.ID] == e {
			delete(c.entries, u.ID)
		}
		c.mu.Unlock()
	}
	return e.data, e.err
}

func (s *Server) featureHistory(w http.ResponseWriter, r *http.Request) { s.featureReport(w, r, false) }
func (s *Server) sensitivityProfile(w http.ResponseWriter, r *http.Request) {
	s.featureReport(w, r, true)
}

func (s *Server) featureReport(w http.ResponseWriter, r *http.Request, profile bool) {
	w.Header().Set("Cache-Control", "private, no-store")
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	u, ok := s.authUser(w, r, id)
	if !ok {
		return
	}
	days := maxFeatureDays
	if raw := r.URL.Query().Get("days"); raw != "" {
		days, err = strconv.Atoi(raw)
		if err != nil || days < 1 || days > maxFeatureDays {
			s.failUser(w, r, u, http.StatusBadRequest, "history_days_range")
			return
		}
	}
	data, err := s.loadFeatures(r.Context(), u, days)
	if err != nil {
		s.failUser(w, r, u, http.StatusInternalServerError, "internal")
		return
	}
	if data == nil {
		data = []features.Day{}
	}
	if profile {
		writeJSON(w, http.StatusOK, sensitivity.Analyze(data))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"days": data, "user_id": u.ID})
}

// Evaluate the existing forecast method with the same cutoff as the candidate.
// Only submissions strictly earlier than the cutoff may train either model.
func replayBaseline(samples []wellbeing.TrainSample) func(string, []string) map[string]float64 {
	return func(split string, dates []string) map[string]float64 {
		train := wellbeing.SamplesBefore(samples, split)
		inputs := map[string][]float64{}
		for _, s := range samples {
			if s.Day >= split {
				inputs[s.Day] = s.X
			}
		}
		out := make(map[string]float64, len(dates))
		for _, date := range dates {
			if x := inputs[date]; len(x) > 1 {
				p, _ := wellbeing.Predict(train, x, x[1]*20)
				out[date] = p.Value
			}
		}
		return out
	}
}

func (s *Server) applySensitivity(ctx context.Context, u *model.User, f *model.ForecastDay, samples []wellbeing.TrainSample, p *wellbeing.Prediction) personalpredict.Result {
	return s.applySensitivityWithContext(ctx, u, f, samples, p, false)
}

func (s *Server) applySensitivityWithContext(ctx context.Context, u *model.User, f *model.ForecastDay, samples []wellbeing.TrainSample, p *wellbeing.Prediction, uncertain bool) personalpredict.Result {
	fallback := personalpredict.Result{Base: p.Value, Value: p.Value}
	if uncertain || f.ForecastWeather == nil || f.DayIndex.Coverage < 80 || (f.ModelSpread != nil && *f.ModelSpread >= 10) {
		fallback.Reason = "uncertain_forecast"
		return fallback
	}
	if len(samples) < 48 {
		fallback.Reason = "insufficient_history"
		return fallback
	}
	days, err := s.loadFeatures(ctx, u, maxFeatureDays)
	if err != nil {
		fallback.Reason = "history_unavailable"
		return fallback
	}
	result := personalpredict.PredictWithBaseline(days, f.ForecastWeather.Date, features.Forecast(f), p.Value, replayBaseline(samples))
	if !result.Applied {
		return result
	}
	if result.LegacyMAE == nil {
		fallback.TrainDays, fallback.ValidationDays = result.TrainDays, result.ValidationDays
		fallback.MAE, fallback.BaselineMAE = result.MAE, result.BaselineMAE
		fallback.Reason = "incomplete_baseline"
		return fallback
	}
	p.Method = "sensitivity_regression"
	p.Value = result.Value
	p.Confidence = "low"
	// Indicative range, not a calibrated prediction interval.
	width := max(15., math.Ceil(1.5*result.MAE))
	p.RangeLow, p.RangeHigh = max(0, p.Value-width), min(100, p.Value+width)
	return result
}
