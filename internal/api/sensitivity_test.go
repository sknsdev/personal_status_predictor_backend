package api

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"psp/internal/config"
	"psp/internal/features"
	"psp/internal/model"
	"psp/internal/sensitivity"
	"psp/internal/wellbeing"
)

func TestSensitivityRoutesAndPrediction(t *testing.T) {
	auth := newFakeAuthStore()
	u := auth.addUser(model.User{ID: 91, Timezone: "UTC"})
	s := &Server{auth: auth, cfg: config.Config{RateRPS: 100, RateBurst: 100}}
	handler := s.Routes()
	today := time.Now().UTC()
	ready := make(chan struct{})
	close(ready)
	e := &historyEntry{zone: u.Timezone, date: today.Format(time.DateOnly), loaded: today, ready: ready, days: maxFeatureDays}
	s.featureCache.entries = map[int64]*historyEntry{u.ID: e}
	var samples []wellbeing.TrainSample
	rng := rand.New(rand.NewSource(42))
	// Total pollen stays fixed. Only birch tracks the synthetic rating.
	for i := 240; i > 0; i-- {
		date := today.AddDate(0, 0, -i).Format(time.DateOnly)
		birch := 100 * rng.Float64()
		rating := 90 - .6*birch
		c := &model.Conditions{Weather: &model.Weather{TempMin: 19, TempMax: 21}, AirQuality: &model.AirQuality{DayPollenMax: 100, PollenPeaks: map[string]float64{"birch": birch}}}
		c.DayIndex = wellbeing.DayQualityIndex(c)
		var acc features.Accumulator
		acc.Add(c)
		e.data = append(e.data, features.Day{Date: date, Submitted: date, Values: acc.Values(), Rating: &rating})
		samples = append(samples, wellbeing.TrainSample{Day: date, Submitted: date, X: wellbeing.FeaturesFromConditions(c), Y: rating})
	}
	get := func(id int64, endpoint, token string, want int) []byte {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/users/%d/%s", id, endpoint), nil)
		if token != "" {
			r.Header.Set("X-API-Key", token)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("%d: %s", w.Code, w.Body)
		}
		return w.Body.Bytes()
	}
	for _, path := range []string{"feature-history", "sensitivity-profile"} {
		get(u.ID, path, "", 401)
		get(u.ID+1, path, u.ApiToken, 403)
		get(u.ID, path+"?days=731", u.ApiToken, 400)
	}
	var h struct{ Days []features.Day }
	if json.Unmarshal(get(u.ID, "feature-history", u.ApiToken, 200), &h) != nil || len(h.Days) != 240 {
		t.Fatal("history")
	}
	var profile sensitivity.Profile
	if json.Unmarshal(get(u.ID, "sensitivity-profile", u.ApiToken, 200), &profile) != nil || profile.RatedDays != 240 || len(profile.Factors) == 0 || !profile.Factors[0].Reliable || profile.Factors[0].Feature != "pollen_birch" {
		t.Fatal(profile)
	}
	f := &model.ForecastDay{ForecastWeather: &model.ForecastWeather{Date: today.AddDate(0, 0, 1).Format(time.DateOnly)}, AQForecast: &model.AQForecast{PollenPeaks: map[string]float64{"birch": 90}, PollenSum: 100}, DayIndex: &model.DayIndex{Score: e.data[0].Values["day_index"], Coverage: 100}}
	p := wellbeing.Prediction{Value: 60, Method: "index_shift"}
	result := s.applySensitivity(t.Context(), u, f, samples, &p)
	if !result.Applied || p.Method != "sensitivity_regression" || result.LegacyMAE == nil || p.Value != result.Value || p.Value > 42 || p.Value < 30 || p.RangeLow > p.Value || p.RangeHigh < p.Value {
		t.Fatal(result, p)
	}
	t.Logf("synthetic birch signal: prediction %.1f, MAE %.2f (old %.2f)", p.Value, result.MAE, *result.LegacyMAE)
	f.DayIndex.Coverage = 15
	if r := s.applySensitivity(t.Context(), u, f, samples, &p); r.Applied || r.Reason != "uncertain_forecast" {
		t.Fatal(r)
	}
	f.DayIndex.Coverage = 100
	p = wellbeing.Prediction{Value: 60, Method: "index_shift", Confidence: "very_low"}
	if r := s.applySensitivityWithContext(t.Context(), u, f, samples, &p, true); r.Applied || r.Reason != "uncertain_forecast" || p.Confidence != "very_low" {
		t.Fatalf("stale forecast must not be replaced by personal model: %+v %+v", r, p)
	}
	s.featureCache.invalidate(u.ID)
	if s.featureCache.entries[u.ID] != nil {
		t.Fatal("stale history")
	}
}
