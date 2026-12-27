package source

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"psp/internal/astro"
	"psp/internal/config"
	"psp/internal/model"
	"psp/internal/wellbeing"
)

func TestWeeklyForecastDatesAndAirCoverage(t *testing.T) {
	a := NewAggregator(config.Config{
		HTTPTimeout: time.Second, ForecastTTL: time.Hour, GridStep: 0.1,
	})
	const offset = 9 * 3600
	loc := time.FixedZone("fixture-local", offset)
	today := time.Now().In(loc)
	dates := make([]string, planningDays+1)
	var temps []float64
	for i := range dates {
		dates[i] = today.AddDate(0, 0, i).Format(time.DateOnly)
		temps = append(temps, 10)
	}
	a.client.http.Transport = weatherTransport(func(r *http.Request) (*http.Response, error) {
		var payload any
		switch {
		case r.URL.Host == "api.open-meteo.com" && r.URL.Path == "/v1/forecast":
			if r.URL.Query().Get("forecast_days") != "8" {
				t.Error("expected eight provider dates, including today")
			}
			payload = map[string]any{"timezone": loc.String(), "utc_offset_seconds": offset, "daily": map[string]any{
				"time": dates, "temperature_2m_max": temps, "temperature_2m_min": temps,
			}}
		case r.URL.Host == "air-quality-api.open-meteo.com":
			if r.URL.Query().Get("forecast_days") != "7" {
				t.Error("expected seven provider dates for air quality")
			}
			payload = map[string]any{"timezone": loc.String(), "utc_offset_seconds": offset, "hourly": map[string]any{
				"time":         []string{dates[1] + "T12:00", dates[2] + "T12:00"},
				"european_aqi": []any{40, nil},
			}}
		default:
			return nil, errors.New("source unavailable")
		}
		body, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
	})
	tomorrow, week, details, _, err := a.WeeklyForecastDetailsWithPlanning(t.Context(), 55.75, 37.62)
	if err != nil {
		t.Fatal(err)
	}
	if len(week) != planningDays || tomorrow.ForecastWeather.Date != dates[1] || tomorrow.AQForecast == nil || tomorrow.Astro == nil {
		t.Fatalf("unexpected tomorrow or week: %+v %+v", tomorrow, week)
	}
	if len(details) != planningDays || details[0] == nil || details[0].DayIndex != tomorrow.DayIndex ||
		details[1] == nil || details[1].ForecastWeather.Date != dates[2] {
		t.Fatalf("week details should align with week rows: %+v", details)
	}
	target := today.AddDate(0, 0, 1)
	noon := time.Date(target.Year(), target.Month(), target.Day(), 12, 0, 0, 0, loc)
	if expected := astro.Compute(noon.UTC()); tomorrow.Astro.MoonIllumination != expected.MoonIllumination {
		t.Fatal("tomorrow's ephemeris should use local noon")
	}
	for i, entry := range week {
		if entry.Date != dates[i+1] || entry.DayIndex == nil || entry.Plan == nil || entry.Stale {
			t.Fatalf("unexpected entry for day %d: %+v", i+1, entry)
		}
		if entry.Plan.DayIndex.Band != wellbeing.BandForScore(entry.Plan.DayIndex.Score) {
			t.Fatalf("plan band for day %d does not match normalized score: %+v", i+1, entry.Plan.DayIndex)
		}
	}
	if week[0].DayIndex != tomorrow.DayIndex || week[0].DayIndex.Coverage != week[1].DayIndex.Coverage+15 {
		t.Fatal("empty air-quality rows must not count towards coverage")
	}
	raw, err := json.Marshal(tomorrow)
	if err != nil || !strings.Contains(string(raw), `"date":"`+dates[1]+`"`) {
		t.Fatalf("tomorrow must serialize its target date with air data: %s (%v)", raw, err)
	}
}

func TestPlanningIndexKeepsItsLocalDateAndHandlesSourceLoss(t *testing.T) {
	loc := time.FixedZone("UTC+3", 3*3600)
	now := time.Date(2026, 12, 21, 19, 0, 0, 0, time.UTC)
	date := "2026-12-23"
	makeForecast := func(score, coverage float64) *model.ForecastDay {
		return &model.ForecastDay{
			ForecastWeather: &model.ForecastWeather{Date: date},
			DayIndex:        &model.DayIndex{Score: score, Coverage: coverage},
			ModelScores:     map[string]float64{"one": score, "two": score + 10},
		}
	}
	first := nextForecastEntry(date, now, loc, makeForecast(40, 100), forecastEntry{})
	update := nextForecastEntry(date, now.Add(time.Hour), loc, makeForecast(54, 100), first)
	if update.summary.Plan.DayIndex.Score != 40 || update.summary.DayIndex.Score != 54 ||
		update.summary.ModelRange.Max != 64 || update.summary.Plan.ModelRange.Max != 50 {
		t.Fatal("the latest index and model range should update independently of the plan")
	}
	lost := nextForecastEntry(date, now.Add(90*time.Minute), loc, makeForecast(70, 85), update)
	if !lost.summary.Stale || lost.summary.DayIndex.Score != 54 || !lost.summary.UpdatedAt.Equal(now.Add(time.Hour)) {
		t.Fatal("source loss should keep the last usable forecast and timestamp")
	}
	w := forecastWeek{location: loc, asOf: now.In(loc).Format(time.DateOnly)}
	midnight := now.Add(2 * time.Hour)
	if !w.valid(midnight.Add(-time.Second)) || w.valid(midnight) {
		t.Fatal("a forecast week must expire at local midnight")
	}
	rolled := nextForecastEntry(date, midnight, loc, makeForecast(59, 100), lost)
	if rolled.summary.Stale || rolled.summary.Plan.DayIndex.Score != 59 {
		t.Fatal("a new local day should publish a new plan")
	}
	expired := nextForecastEntry(date, midnight.Add(maxForecastAge), loc, nil, rolled)
	if expired.summary.DayIndex != nil || expired.summary.Plan == nil {
		t.Fatal("expired data can be shown only as the dated planning estimate")
	}
}
