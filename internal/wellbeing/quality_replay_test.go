package wellbeing

import (
	"math"
	"testing"
	"time"

	"psp/internal/model"
)

func TestDataQualityPartialAndLimited(t *testing.T) {
	airOnly := DayQualityIndex(&model.Conditions{AirQuality: &model.AirQuality{EuropeanAQI: 12, PM25: 8}})
	if airOnly == nil || airOnly.DataQuality == nil {
		t.Fatal("missing data quality")
	}
	if airOnly.DataQuality.Status != "limited" || airOnly.Coverage != 15 {
		t.Fatalf("air-only: status=%q coverage=%v", airOnly.DataQuality.Status, airOnly.Coverage)
	}
	if len(airOnly.DataQuality.Missing) != 5 {
		t.Fatalf("missing = %v, want 5 groups", airOnly.DataQuality.Missing)
	}

	full := DayQualityIndex(&model.Conditions{
		Weather: &model.Weather{
			Temperature: 20, PressureMSL: 1013, Humidity: 55,
			DaylightSeconds: 12 * 3600,
			Exposure:        &model.Exposure{ChangeKnown: true},
		},
		AirQuality: &model.AirQuality{EuropeanAQI: 20, PM25: 10},
	})
	if full == nil || full.DataQuality == nil {
		t.Fatal("missing data quality")
	}
	if full.DataQuality.Status != "complete" || len(full.DataQuality.Missing) != 0 || full.Coverage != 100 {
		t.Fatalf("full: %+v coverage=%v", full.DataQuality, full.Coverage)
	}

	partial := DayQualityIndex(&model.Conditions{Weather: &model.Weather{Temperature: 20, PressureMSL: 1013, DaylightSeconds: 12 * 3600}})
	if partial == nil || partial.DataQuality.Status != "partial" || partial.Coverage != 75 || len(partial.DataQuality.Missing) != 2 {
		t.Fatalf("partial: %+v coverage=%v", partial.DataQuality, partial.Coverage)
	}
}

func TestIssuedReplay(t *testing.T) {
	day1 := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	issue2 := day1.AddDate(0, 0, 2).Add(18 * time.Hour)
	day3 := day1.AddDate(0, 0, 3)
	forecasts := []IssuedForecast{
		{TargetDate: "2026-12-20", IssuedOn: "2026-12-19", IssuedAt: day1.AddDate(0, 0, -1).Add(18 * time.Hour), HorizonDays: 1, Predicted: 70, RangeLow: 55, RangeHigh: 85},
		{TargetDate: "2026-12-21", IssuedOn: "2026-12-20", IssuedAt: day1.Add(18 * time.Hour), HorizonDays: 1, Predicted: 60, RangeLow: 45, RangeHigh: 75},
		{TargetDate: "2026-12-21", IssuedOn: "2026-12-19", IssuedAt: day1.AddDate(0, 0, -1).Add(12 * time.Hour), HorizonDays: 2, Predicted: 10, RangeLow: 0, RangeHigh: 20},
		{TargetDate: "2026-12-21", IssuedOn: "2026-12-21", IssuedAt: day1.AddDate(0, 0, 1).Add(9 * time.Hour), HorizonDays: 0, Predicted: 99, RangeLow: 80, RangeHigh: 100},
		{TargetDate: "2026-12-22", IssuedOn: "2026-12-21", IssuedAt: day1.AddDate(0, 0, 1).Add(18 * time.Hour), HorizonDays: 1, Predicted: 80, RangeLow: 65, RangeHigh: 95},
		{TargetDate: "2026-12-23", IssuedOn: "2026-12-22", IssuedAt: issue2, HorizonDays: 1, Predicted: 40, RangeLow: 25, RangeHigh: 45},
	}
	ratings := []IssuedRating{
		{RatedFor: "2026-12-19", Value: 50, FirstReceivedAt: day1.Add(-12 * time.Hour)},
		{RatedFor: "2026-12-20", Value: 62, FirstReceivedAt: day1.Add(10 * time.Hour)},
		{RatedFor: "2026-12-21", Value: 48, FirstReceivedAt: day1.AddDate(0, 0, 1).Add(10 * time.Hour)},
		{RatedFor: "2026-12-22", Value: 90, FirstReceivedAt: day3.Add(10 * time.Hour)},
		{RatedFor: "2026-12-23", Value: 50, FirstReceivedAt: day1.AddDate(0, 0, 3).Add(10 * time.Hour)},
		// Late submission for an earlier target must not enter baselines before its receipt.
		{RatedFor: "2026-12-18", Value: 10, FirstReceivedAt: issue2.Add(time.Hour)},
	}
	base, personal, drift := 82.0, 72.0, 4.0
	forecasts[0].DayIndex = &base
	forecasts[0].PersonalDayIndex = &personal
	forecasts[0].PersonalMaxDrift = &drift
	got := IssuedReplay(forecasts, ratings)
	if got == nil {
		t.Fatal("nil replay")
	}
	a := got.PersonalAudit
	if a == nil || a.ComparableCount != 1 || a.PersonalGain == nil || *a.PersonalGain != 0.5 ||
		a.RefreshedDays != 1 || a.MeanMaxDrift == nil || *a.MeanMaxDrift != drift {
		t.Fatalf("unexpected personal audit: %+v", a)
	}
	if got.Count != 4 || got.HorizonDays != 1 {
		t.Fatalf("count/horizon = %d/%d", got.Count, got.HorizonDays)
	}
	wantMAE := (math.Abs(70-62) + math.Abs(60-48) + math.Abs(80-90) + math.Abs(40-50)) / 4
	if math.Abs(got.MAE-wantMAE) > 1e-9 {
		t.Fatalf("mae = %v, want %v", got.MAE, wantMAE)
	}
	if got.IntervalHitRate == nil || *got.IntervalHitRate != 0.75 {
		t.Fatalf("hit rate = %v, want .75", got.IntervalHitRate)
	}
	if got.MeanBaselineMAE == nil || got.LastBaselineMAE == nil {
		t.Fatalf("missing baselines: %+v", got)
	}
	if got.LowDayRecall != nil {
		t.Fatalf("low recall = %v, want nil without low days", *got.LowDayRecall)
	}
	if IssuedReplay(nil, ratings) != nil {
		t.Fatal("nil forecasts must return nil")
	}
}

func TestIssuedReplayLowDay(t *testing.T) {
	forecasts := []IssuedForecast{
		{TargetDate: "2026-12-20", IssuedOn: "2026-12-19", IssuedAt: time.Date(2026, 12, 19, 18, 0, 0, 0, time.UTC), HorizonDays: 1, Predicted: 35, RangeLow: 20, RangeHigh: 50},
	}
	ratings := []IssuedRating{
		{RatedFor: "2026-12-20", Value: 30, FirstReceivedAt: time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)},
	}
	got := IssuedReplay(forecasts, ratings)
	if got == nil || got.LowDayRecall == nil || *got.LowDayRecall != 1 {
		t.Fatalf("low day recall = %+v", got)
	}
}
