package personalpredict

import (
	"math"
	"math/rand"
	"testing"
	"time"

	"psp/internal/features"
)

var epoch = time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

func date(i int) string { return epoch.AddDate(0, 0, i).Format(time.DateOnly) }
func series(n, lag int) []features.Day {
	rng := rand.New(rand.NewSource(42))
	ds := make([]features.Day, n)
	for i := range ds {
		x := rng.Float64() * 100
		y := 70.
		ds[i] = features.Day{Date: date(i), Submitted: date(i), Values: map[string]float64{"day_index": 80, "pollen_birch": x}, Rating: &y}
		if i >= lag {
			y = 90 - 0.60*ds[i-lag].Values["pollen_birch"]
		}
	}
	return ds
}

func TestPredictionWithReliableFactor(t *testing.T) {
	ds := series(240, 0)
	target := date(len(ds))
	v := map[string]float64{"day_index": 80, "pollen_birch": 90}
	got := Predict(ds, target, v, 61)
	if !got.Applied || math.Abs(got.Value-36) > 5 || got.MAE >= got.BaselineMAE || len(got.Factors) != 1 || got.Factors[0].Lag != 0 || got.TrainDays != 180 || got.ValidationDays != 60 {
		t.Fatalf("%+v", got)
	}
	delete(v, "pollen_birch")
	got = Predict(ds, target, v, 61)
	if got.Applied || got.Value != 61 {
		t.Fatalf("missing forecast should preserve base: %+v", got)
	}
}

func TestPredictionUsesCalendarLag(t *testing.T) {
	ds := series(240, 2)
	target := date(len(ds))
	v := map[string]float64{"day_index": 80}
	got := Predict(ds, target, v, 61)
	if !got.Applied || got.Factors[0].Lag != 2 || math.Abs(got.Value-(90-.6*ds[238].Values["pollen_birch"])) > 5 {
		t.Fatalf("%+v", got)
	}
	// A calendar gap must not silently shift the lag to another day.
	ds = append(ds[:238], ds[239])
	got = Predict(ds, target, v, 61)
	if got.Applied || got.Value != 61 {
		t.Fatalf("missing lag should preserve base: %+v", got)
	}
}

func TestValidationRejectsUnstableRelationship(t *testing.T) {
	ds := series(240, 0)
	for i := 180; i < len(ds); i++ {
		*ds[i].Rating = 55
	}
	got := Predict(ds, date(len(ds)), map[string]float64{"day_index": 80, "pollen_birch": 90}, 61)
	if got.Applied || got.Reason != "no_validation_gain" || got.Value != 61 {
		t.Fatalf("%+v", got)
	}
}

func TestNoFutureRatings(t *testing.T) {
	ds := series(240, 0)
	v := map[string]float64{"day_index": 80, "pollen_birch": 90}
	for i := 0; i < 180; i++ {
		ds[i].Submitted = date(180)
	}
	got := Predict(ds, date(240), v, 61)
	if got.Applied || got.Value != 61 {
		t.Fatalf("training used late submissions: %+v", got)
	}
	got = Predict(ds, date(47), v, 61)
	if got.Reason != "insufficient_history" || got.Applied || got.Value != 61 {
		t.Fatalf("%+v", got)
	}
	got = Predict(ds, date(240), nil, 61)
	if got.Reason != "missing_target" || got.Applied || got.Value != 61 {
		t.Fatalf("%+v", got)
	}
}

func TestSameDayAndDuplicatesDoNotCount(t *testing.T) {
	days := series(48, 0)
	days[47].Submitted = date(48)
	got := Predict(append(days, days...), date(48), map[string]float64{"day_index": 80, "pollen_birch": 8}, 64)
	if got.Applied || got.Reason != "insufficient_history" {
		t.Fatal(got)
	}
}

func TestNoGainWhenDayIndexAlreadyExplainsRatings(t *testing.T) {
	ds := series(240, 0)
	for _, d := range ds {
		d.Values["day_index"] = *d.Rating
	}
	got := Predict(ds, date(240), map[string]float64{"day_index": 36, "pollen_birch": 90}, 36)
	if got.Applied || got.Reason != "no_validation_gain" || got.Value != 36 || got.BaselineMAE > 1e-8 {
		t.Fatalf("%+v", got)
	}
}

func TestLegacyBaseline(t *testing.T) {
	ds := series(240, 0)
	v := map[string]float64{"day_index": 80, "pollen_birch": 90}
	baseline := func(split string, dates []string) map[string]float64 {
		if split != date(180) || len(dates) != 60 || dates[0] != split || dates[59] != date(239) {
			t.Fatal(split, dates)
		}
		m := map[string]float64{}
		for i, d := range dates {
			m[d] = *ds[180+i].Rating
		}
		return m
	}
	got := PredictWithBaseline(ds, date(240), v, 61, baseline)
	if got.Applied || got.LegacyMAE == nil || *got.LegacyMAE != 0 || got.BaselineMAE != 0 || got.Value != 61 {
		t.Fatalf("%+v", got)
	}
	got = PredictWithBaseline(ds, date(240), v, 61, func(split string, dates []string) map[string]float64 {
		m := baseline(split, dates)
		delete(m, split)
		return m
	})
	if !got.Applied || got.LegacyMAE != nil {
		t.Fatalf("%+v", got)
	}
}
