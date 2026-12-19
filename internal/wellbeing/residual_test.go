package wellbeing

import (
	"math"
	"math/rand"
	"testing"
)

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
