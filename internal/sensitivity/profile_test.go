package sensitivity

import (
	"math"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"
	"time"

	"psp/internal/features"
)

func series(n int) []features.Day {
	rng := rand.New(rand.NewPCG(120, 12))
	d := make([]features.Day, n)
	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range d {
		y := 85.
		if i >= 2 && d[i-2].Values["birch"] > 0 {
			y = 55
		}
		date := start.AddDate(0, 0, i).Format(time.DateOnly)
		d[i] = features.Day{Date: date, Submitted: date, Rating: &y, Values: map[string]float64{
			"birch": float64(rng.IntN(2)) * 100, "day_index": y, "constant": 0, "missing": math.NaN(), "noise": rng.Float64(),
		}}
	}
	return d
}

func TestAnalyzeDelayedAssociation(t *testing.T) {
	days := series(180)
	p := Analyze(days)
	if p.RatedDays != 180 || len(p.Factors) != 4 {
		t.Fatal(p)
	}
	f := p.Factors[0]
	if f.ValidationInterval == nil || *f.ValidationInterval != [2]float64{-30, -30} || f.Feature != "birch" || f.Lag != 2 || f.Threshold != 0 || f.EffectSize != -30 || f.Correlation != -1 || !f.Reliable || f.Direction != "negative" || f.Confidence != "high" || f.PredictionGain < 10 {
		t.Fatal(f)
	}
	for _, other := range p.Factors[1:] {
		if other.Reliable || other.Feature == "day_index" {
			t.Fatal(other)
		}
	}
	slices.Reverse(days)
	if !reflect.DeepEqual(p, Analyze(days)) {
		t.Fatal("order affected result")
	}
}

func TestHeldOutReversal(t *testing.T) {
	days := series(180)
	for i := 126; i < len(days); i++ {
		*days[i].Rating = 140 - *days[i].Rating
	}
	for _, f := range Analyze(days).Factors {
		if f.Reliable || (f.Feature == "birch" && (f.EffectSize != -30 || f.Stable || f.PredictionGain >= 0 || f.Lag != 2)) {
			t.Fatal(f)
		}
	}
}

func TestCalendarLagAndLateRatings(t *testing.T) {
	days := series(180)
	var sparse []features.Day
	for i, d := range days {
		if i%2 == 0 {
			sparse = append(sparse, d)
		}
	}
	if f := Analyze(sparse).Factors[0]; f.Feature != "birch" || f.Lag != 2 || !f.Reliable {
		t.Fatal(f)
	}
	for i := range days {
		days[i].Submitted = days[len(days)-1].Date
	}
	for _, f := range Analyze(days).Factors {
		if f.Reliable || f.Samples != 0 || f.Confidence != "insufficient" {
			t.Fatal(f)
		}
	}
}

func TestInsufficientData(t *testing.T) {
	if p := Analyze(nil); p.RatedDays != 0 || p.Factors == nil {
		t.Fatal(p)
	}
	for _, f := range Analyze(series(35)).Factors {
		if f.Reliable || f.Confidence != "insufficient" {
			t.Fatal(f)
		}
	}
	if signTest(3, 1) != .625 || signTest(0, 4) != .125 {
		t.Fatal("wrong exact sign test")
	}
}

func TestTimeTrendDoesNotEstablishSensitivity(t *testing.T) {
	days := series(180)
	for i := range days {
		x := float64(i / 28)
		days[i].Values = map[string]float64{"seasonal": x}
		*days[i].Rating = 80 - 5*x
	}
	if f := Analyze(days).Factors[0]; f.Reliable || f.AdjustedP < .05 {
		t.Fatal(f)
	}
}
