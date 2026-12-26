package wellbeing

import (
	"fmt"
	"math"
	"math/rand"
	"psp/internal/model"
	"testing"
)

func TestPersonalLevelAndDelayedContext(t *testing.T) {
	var pairs []ResidualPair
	for i := 1; i <= 16; i++ {
		day := fmt.Sprintf("2026-01-%02d", i)
		idx := float64(30 + 40*(i%2))
		pairs = append(pairs, ResidualPair{Day: day, Submitted: day, Index: idx, Resid: 75 - idx, X: []float64{1}})
	}
	m := CalibrateResiduals(pairs, NormSet{}).ForDay("2026-01-17", 1)
	delta, conf := m.Adjust([]float64{1, 35})
	if !m.LevelOnly || math.Abs(delta-40) > 0.1 || conf != "low" {
		t.Fatal(m, delta, conf)
	}
	zero := 0
	diary := map[string]model.DiaryDay{"2026-01-16": {Submitted: "2026-01-16", Stress: &zero}}
	x := PersonalFeatures(DayAgg{}, NormSet{}, "2026-01-17", nil, diary)
	if len(x) != len(PersonalFeatureNames) || x[len(x)-4] != 0 || !math.IsNaN(x[len(x)-1]) {
		t.Fatal(x)
	}
	diary["2026-01-16"] = model.DiaryDay{Submitted: "2026-01-18", Stress: &zero}
	x = PersonalFeatures(DayAgg{}, NormSet{}, "2026-01-17", nil, diary)
	if !math.IsNaN(x[len(x)-4]) {
		t.Fatal("late diary entry leaked")
	}
}

func TestResidualDelayedRatings(t *testing.T) {
	pairs, norms := synthPairs(20, 10, 0, 42)
	for i := range pairs {
		pairs[i].Day = fmt.Sprintf("2026-01-%02d", i+1)
		pairs[i].Submitted = "2026-02-01"
	}
	if m := CalibrateResiduals(pairs, norms); m.Trust != 0 {
		t.Fatal("late ratings leaked into validation", m.Trust)
	}
}

func TestResidualOutOfSample(t *testing.T) {
	for _, signal := range []float64{0, 5} {
		var base, adjusted float64
		for seed := range int64(100) {
			pairs, norms := synthPairs(31, signal, 3, seed)
			noise := rand.New(rand.NewSource(seed + 1000))
			for i := range pairs {
				for j := 2; j < len(pairs[i].X); j++ {
					pairs[i].X[j] = noise.NormFloat64()
				}
			}
			m := CalibrateResiduals(pairs[:30], norms)
			delta, _ := m.Adjust(pairs[30].X)
			base += math.Abs(pairs[30].Resid)
			adjusted += math.Abs(pairs[30].Resid - delta)
		}
		t.Logf("signal %.0f: raw MAE %.3f, personal MAE %.3f", signal, base/100, adjusted/100)
		if adjusted > base*1.05 || (signal > 0 && adjusted > base*0.6) {
			t.Fatal("unexpected out-of-sample error")
		}
	}
}

// synthPairs — синтетическая история: варьируется только давление
// (pressure_dev_user ∈ [−3, +3] с полным разбросом), resid = signal*dev + U(−noise, +noise).
func synthPairs(n int, signal, noise float64, seed int64) ([]ResidualPair, NormSet) {
	norms := NormSet{Pressure: 1013, Temp: 15, Pm25: 15, Pollen: 30}
	r := rand.New(rand.NewSource(seed))
	pairs := make([]ResidualPair, n)
	for i := 0; i < n; i++ {
		devHpa := float64((i*3)%11-5) * 6 // −30..+30 гПа; 3 взаимно просто с 11 → полный цикл
		x := NormFeatures(DayAgg{PressureMSL: norms.Pressure + devHpa}, norms)
		pairs[i] = ResidualPair{X: x, Resid: signal*x[1] + (r.Float64()*2-1)*noise}
	}
	return pairs, norms
}

func TestResidualCalibrationLearnsSensitivity(t *testing.T) {
	// юзер с resid = 0.6*pressure_dev_user + шум ±0.5, n=30
	pairs, norms := synthPairs(30, 0.6, 0.5, 42)
	m := CalibrateResiduals(pairs, norms)
	if m == nil || m.N != 30 {
		t.Fatalf("model nil or N=%v, want 30", m)
	}

	// восстановленный вес при pressure_dev_user в сыром масштабе ≈ 0.6
	const idx = 1 // pressure_dev_user
	rawW := m.W[idx] / m.Std[idx]
	if math.Abs(rawW-0.6) > 0.2 {
		t.Fatalf("raw weight = %v, want 0.6±0.2", rawW)
	}

	// день с отклонением давления +15 гПа → dev +1.5 → mlDelta ≈ 0.6*1.5 = 0.9
	x := NormFeatures(DayAgg{PressureMSL: norms.Pressure + 15}, norms)
	delta, conf := m.Adjust(x)
	if math.Abs(delta-0.9) > 0.4 {
		t.Fatalf("mlDelta = %v, want 0.9±0.4", delta)
	}
	if conf != "medium" && conf != "high" {
		t.Fatalf("conf = %s, want medium or high", conf)
	}
}

func TestResidualGateSmallN(t *testing.T) {
	// явный сигнал на 5 парах — но гейт 8 строже сегодняшнего ridge-гейта 5
	pairs, norms := synthPairs(5, 1.0, 0, 1)
	m := CalibrateResiduals(pairs, norms)
	if m.Trust != 0 {
		t.Fatalf("Trust = %v, want 0 at n=5", m.Trust)
	}
	delta, conf := m.Adjust(pairs[0].X)
	if delta != 0 || conf != "none" {
		t.Fatalf("Adjust = (%v, %s), want (0, none)", delta, conf)
	}
}

func TestResidualGateNoSignal(t *testing.T) {
	// resid — чистый шум ±2 с фиксированным seed: с большой вероятностью
	// R2≈0 → Trust≈0 → mlDelta≈0
	pairs, norms := synthPairs(30, 0, 2, 7)
	m := CalibrateResiduals(pairs, norms)
	x := NormFeatures(DayAgg{PressureMSL: norms.Pressure + 30}, norms)
	delta, conf := m.Adjust(x)
	if m.Trust > 0.3 {
		t.Fatalf("Trust = %v, want ~0 on pure noise (R2=%v)", m.Trust, m.R2)
	}
	if math.Abs(delta) > 0.5 {
		t.Fatalf("mlDelta = %v, want ~0 on pure noise", delta)
	}
	if conf != "none" && conf != "low" {
		t.Fatalf("conf = %s, want none or low", conf)
	}
}

func TestAdjustClamps(t *testing.T) {
	m := &ResidualModel{
		Mean: []float64{0, 0}, Std: []float64{1, 1},
		W: []float64{0, 100}, N: 30, R2: 0.5, Trust: 1,
	}
	if d, _ := m.Adjust([]float64{1, 5}); d != 100 {
		t.Fatalf("mlDelta = %v, want clamp to +100", d)
	}
	m.W = []float64{0, -100}
	if d, _ := m.Adjust([]float64{1, 5}); d != -100 {
		t.Fatalf("mlDelta = %v, want clamp to -100", d)
	}
}

func TestResidualNilSafety(t *testing.T) {
	cases := map[string]*ResidualModel{
		"nil pairs":   CalibrateResiduals(nil, NormSet{Pressure: 1013}),
		"empty pairs": CalibrateResiduals([]ResidualPair{}, NormSet{Pressure: 1013}),
	}
	for name, m := range cases {
		if m == nil {
			t.Fatalf("%s: model must be non-nil", name)
		}
		if m.Trust != 0 {
			t.Fatalf("%s: Trust=%v, want 0", name, m.Trust)
		}
		delta, conf := m.Adjust(NormFeatures(DayAgg{PressureMSL: 1020}, NormSet{}))
		if delta != 0 || conf != "none" {
			t.Fatalf("%s: Adjust = (%v, %s), want (0, none)", name, delta, conf)
		}
	}

	// nil-приёмник тоже безопасен
	var m *ResidualModel
	if d, c := m.Adjust([]float64{1, 2}); d != 0 || c != "none" {
		t.Fatalf("nil receiver: Adjust = (%v, %s), want (0, none)", d, c)
	}
}
