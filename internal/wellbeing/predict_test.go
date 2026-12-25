package wellbeing

import (
	"fmt"
	"math"
	"testing"

	"psp/internal/model"
)

func TestPredictNoSamples(t *testing.T) {
	x := scaleFeatures(80, 20, 1013, 0, 10, 3, 12, 30, 10, 0, 1, 0.5, 1, 15, 4)
	p, m := Predict(nil, x, 80)
	if p.Method != "index_only" {
		t.Fatalf("method = %s, want index_only", p.Method)
	}
	if p.Value != 80 {
		t.Fatalf("value = %v, want 80", p.Value)
	}
	if p.Confidence != "very_low" {
		t.Fatalf("confidence = %s", p.Confidence)
	}
	if m.Samples != 0 {
		t.Fatalf("samples = %d", m.Samples)
	}
}

func TestPredictIndexShift(t *testing.T) {
	// две оценки: средняя 57.5 при среднем индексе 65
	samples := []TrainSample{
		{X: scaleFeatures(70, 5, 1005, 0, 5, 1, 8, 40, 15, 0, 2, 0.3, 2, 17, 5), Y: 60},
		{X: scaleFeatures(60, 0, 1010, 1, 8, 1, 8, 55, 20, 0, 3, 0.8, 1, 15, 4), Y: 55},
	}
	// завтра индекс 80 → сдвиг +15 от среднего → 72.5
	x := scaleFeatures(80, 20, 1013, 0, 10, 3, 12, 25, 8, 0, 1, 0.5, 1, 15, 4)
	p, m := Predict(samples, x, 80)
	if p.Method != "index_shift" {
		t.Fatalf("method = %s, want index_shift", p.Method)
	}
	if math.Abs(p.Value-72.5) > 0.01 {
		t.Fatalf("value = %v, want 72.5", p.Value)
	}
	if m.MeanRating != 57.5 {
		t.Fatalf("mean_rating = %v, want 57.5", m.MeanRating)
	}
	if p.RangeLow < 0 || p.RangeHigh > 100 {
		t.Fatalf("range out of bounds: [%v, %v]", p.RangeLow, p.RangeHigh)
	}
}

func TestPredictRidgeLinear(t *testing.T) {
	// самочувствие линейно по индексу дня: y = 20 + 0.7*idx, прочее константа.
	// idx перемешан по времени ((i*13)%40 обходит все residues) — как в реальной
	// истории: hold-out по времени тогда проверяет интерполяцию, а не экстраполяцию.
	var samples []TrainSample
	for i := 0; i < 30; i++ {
		idx := 10.0 + float64((i*13)%40)*2 // 10..88, порядок перемешан
		y := 20 + idx*0.7
		samples = append(samples, TrainSample{
			X: scaleFeatures(idx, 15, 1013, 0, 10, 3, 12, 25, 8, 0, 1, 0.5, 1, 15, 4),
			Y: y,
		})
	}
	x := scaleFeatures(70, 15, 1013, 0, 10, 3, 12, 25, 8, 0, 1, 0.5, 1, 15, 4)
	p, m := Predict(samples, x, 70)
	if p.Method != "ridge_regression" {
		t.Fatalf("method = %s, want ridge_regression", p.Method)
	}
	want := 20 + 70*0.7 // 69
	if math.Abs(p.Value-want) > 1.5 {
		t.Fatalf("value = %v, want ~%v", p.Value, want)
	}
	// hold-out R²: ridge слегка шринкует наклон (λ=2), поэтому на идеальных
	// данных держим планку 0.8, а не 1.0
	if m.R2 < 0.8 {
		t.Fatalf("r2 = %v, want >= 0.8", m.R2)
	}
	if m.Holdout < 1 {
		t.Fatalf("holdout = %d, want > 0 (honest validation)", m.Holdout)
	}
	if p.Confidence != "high" {
		t.Fatalf("confidence = %s, want high (30 samples, r2>=0.2, mae<=12)", p.Confidence)
	}
	if m.Weights == nil || m.Weights["day_index"] <= 0 {
		t.Fatalf("weights[day_index] must be positive, got %v", m.Weights)
	}
}

func TestPredictHoldoutExcludesLateRatings(t *testing.T) {
	var samples []TrainSample
	for i := 1; i <= 12; i++ {
		day := fmt.Sprintf("2026-01-%02d", i)
		idx := float64((i%3)*40 + 10)
		samples = append(samples, TrainSample{Day: day, Submitted: day, X: []float64{1, idx / 20}, Y: idx})
	}
	x := []float64{1, 2}
	if pred, _ := Predict(samples, x, 40); pred.Method != "ridge_regression" {
		t.Fatalf("same-day submissions: %s", pred.Method)
	}
	for i := 4; i < 9; i++ {
		samples[i].Submitted = "2026-01-10"
	}
	if pred, _ := Predict(samples, x, 40); pred.Method != "index_shift" {
		t.Fatalf("only four ratings were available before validation: %s", pred.Method)
	}
	if got := SamplesBefore(samples, "2026-01-12"); len(got) != 11 {
		t.Fatalf("cutoff for the live forecast retained %d ratings, want 11", len(got))
	}
}

func TestForecastMLUsesOnlyPredictedKp(t *testing.T) {
	for _, tc := range []struct {
		source string
		input  float64
		want   float64
	}{
		{"forecast", 0, 0},
		{"forecast", 7, 7},
		{"persisted", 7, 2},
		{"", 0, 2},
	} {
		f := &model.ForecastDay{KpSource: tc.source, KpAssumed: tc.input}
		if got := FeaturesFromForecast(f)[11]; got != tc.want/5 {
			t.Errorf("%s Kp=%v: scaled feature = %v, want %v", tc.source, tc.input, got, tc.want/5)
		}
		if got := AggFromForecastDay(f).Kp; got != tc.want {
			t.Errorf("%s Kp=%v: daily feature = %v, want %v", tc.source, tc.input, got, tc.want)
		}
	}
	if got := NormFeatures(DayAgg{}, NormSet{})[4]; got != 0 {
		t.Errorf("missing humidity deviation = %v, want 0", got)
	}
}

func TestPredictSmallSampleFallsBackToIndexShift(t *testing.T) {
	// 6 оценок с антикорреляцией к индексу (шум малой выборки — жалоба №2:
	// ridge без валидации выдавал 27 при дне на 93). Теперь n < 12 честно
	// деградирует к index_shift, согласованным с индексом качества.
	var samples []TrainSample
	ids := []float64{80, 75, 70, 65, 60, 55}
	ys := []float64{20, 30, 40, 50, 60, 70}
	for i := range ids {
		samples = append(samples, TrainSample{
			X: scaleFeatures(ids[i], 15, 1013, 0, 10, 3, 12, 25, 8, 0, 1, 0.5, 1, 15, 4),
			Y: ys[i],
		})
	}
	x := scaleFeatures(80, 15, 1013, 0, 10, 3, 12, 25, 8, 0, 1, 0.5, 1, 15, 4)
	p, m := Predict(samples, x, 80)
	if p.Method != "index_shift" {
		t.Fatalf("method = %s, want index_shift (no unvalidated ridge)", p.Method)
	}
	// средняя оценка 45, средний индекс 67.5, завтра 80 → 45 + 12.5 = 57.5
	if math.Abs(p.Value-57.5) > 0.01 {
		t.Fatalf("value = %v, want 57.5", p.Value)
	}
	if p.Confidence != "low" {
		t.Fatalf("confidence = %s, want low", p.Confidence)
	}
	if m.Samples != 6 {
		t.Fatalf("samples = %d, want 6", m.Samples)
	}
}

func TestCoreIndexPerfectDay(t *testing.T) {
	// комфортный день без штрафов
	idx := coreIndex(coreVals{
		pressureMSL: 1013, tempMean: 20, humidity: 50, wind: 5,
		uv: 3, daylightH: 12, eaqi: 15, pm25: 5, hasWeather: true, hasDaylight: true, hasAir: true,
	})
	if idx.Score != 100 {
		t.Fatalf("score = %v, want 100 (factors: %+v)", idx.Score, idx.Factors)
	}
}

func TestCoreIndexPenalties(t *testing.T) {
	idx := coreIndex(coreVals{
		pressureMSL: 990, trendAbs: 6, tempMean: -15, humidity: 95,
		wind: 40, uv: 9, daylightH: 6, eaqi: 90, pm25: 60,
		pollen: 200, hasWeather: true, hasDaylight: true, hasAir: true, exposure: &model.Exposure{TempChange: 16},
	})
	if idx.Score >= 30 {
		t.Fatalf("score = %v, want very low", idx.Score)
	}
	if len(idx.Factors) == 0 {
		t.Fatal("factors must not be empty for a bad day")
	}
	for _, f := range idx.Factors {
		if f.Delta >= 0 {
			t.Fatalf("factor %s delta must be negative, got %v", f.Name, f.Delta)
		}
	}
}
