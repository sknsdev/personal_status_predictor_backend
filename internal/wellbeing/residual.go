package wellbeing

import (
	"math"
	"psp/internal/model"
	"time"
)

// minResidualSamples — минимум пар для ML-поправки; строже ridge-гейта
// predict.go (5 пар): персональная чувствительность — надстройка, и она
// обязана зарабатывать доверие дольше базовой регрессии.
const minResidualSamples = 8

// ResidualPair — обучающая пара остаточной модели: X = NormFeatures дня,
// Resid = оценка пользователя − day_index того же дня. Индекс уже объясняет
// «среднего человека»; остаток — персональная чувствительность сверх индекса.
type ResidualPair struct {
	Index          float64
	Day, Submitted string
	X              []float64
	Resid          float64
}

// ResidualModel — личная ridge-модель поверх z-нормированных фичей NormFeatures.
// W обучен на z-векторах; Adjust сам нормирует вход через Mean/Std.
type ResidualModel struct {
	FeatureNames []string
	History      map[string]DayAgg
	Diary        map[string]model.DiaryDay
	LevelOnly    bool
	LevelHistory []ResidualPair
	Norms        NormSet
	Mean, Std    []float64 // z-нормировка фичей по истории юзера (Std floor 1e-6)
	W            []float64 // ridge λ=2 (ridgeLambda из predict.go)
	N            int
	R2, MAE      float64 // последовательная проверка на остатках
	Trust        float64
	OffsetOnly   bool
}

// clamp01 — обрезка в [0, 1].
func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// zscale — z-нормировка вектора фичей по Mean/Std модели. bias (i=0)
// не нормируем: константа занулялась бы, а свободный член нужен регрессии.
func (m *ResidualModel) zscale(x []float64) []float64 {
	out := make([]float64, len(m.Mean))
	for i := range m.Mean {
		if i >= len(x) || math.IsNaN(x[i]) {
			continue // недостающие фичи дают 0
		}
		if i == 0 {
			out[0] = x[0]
			continue
		}
		sd := m.Std[i]
		if sd <= 0 {
			sd = 1
		}
		if sd > 1e-6 {
			out[i] = max(-4, min(4, (x[i]-m.Mean[i])/sd))
		}
	}
	return out
}

// CalibrateResiduals — обучение остаточной модели.
// Проверяем на последних датах с нормировкой по обучающей части.
// Сравниваем с отсутствием поправки и личным средним остатком.
// После проверки пересчитываем нормировку и веса по всей истории.
func CalibrateResiduals(pairs []ResidualPair, norms NormSet) *ResidualModel {
	m := &ResidualModel{Norms: norms, N: len(pairs)}
	n := len(pairs)
	if n == 0 {
		return m
	}
	d := len(pairs[0].X)

	normalize := func(pairs []ResidualPair) {

		counts := make([]int, d)
		m.Mean = make([]float64, d)
		m.Std = make([]float64, d)
		for _, p := range pairs {
			for i := 0; i < d && i < len(p.X); i++ {
				if !math.IsNaN(p.X[i]) {
					counts[i]++
					m.Mean[i] += p.X[i]
				}
			}
		}
		for i := range m.Mean {
			m.Mean[i] /= float64(max(1, counts[i]))
		}
		for _, p := range pairs {
			for i := 0; i < d && i < len(p.X); i++ {
				if !math.IsNaN(p.X[i]) {
					m.Std[i] += (p.X[i] - m.Mean[i]) * (p.X[i] - m.Mean[i])
				}
			}
		}
		for i := range m.Std {
			m.Std[i] = math.Sqrt(m.Std[i] / float64(max(1, counts[i])))
			if counts[i] < 6 {
				m.Std[i] = 0
			}
			if m.Std[i] < 1e-6 {
				m.Std[i] = 1e-6
			}
		}

	}
	fit := func(train []ResidualPair) []float64 {
		normalize(train)
		samples := make([]TrainSample, len(train))
		for i, p := range train {
			samples[i] = TrainSample{X: m.zscale(p.X), Y: p.Resid}
		}
		return fitRidge(samples, ridgeLambda)
	}
	if n >= minResidualSamples {
		var baseError, offsetError, ridgeError, ssRes, ssTot, offset float64
		var tested int
		var levelError float64
		train := make([]ResidualPair, 0, n)
		for i := max(6, n-20); i < n; i++ {
			target := pairs[i]
			train = train[:0]
			for _, past := range pairs[:i] {
				if target.Day == "" || (past.Day < target.Day && past.Submitted < target.Day) {
					train = append(train, past)
				}
			}
			if len(train) < 6 {
				continue
			}
			offset = 0
			for _, p := range train {
				offset += p.Resid
			}
			offset /= float64(len(train))
			w := fit(train)
			err := target.Resid - dot(w, m.zscale(target.X))
			baseline := target.Resid - offset
			ridgeError += math.Abs(err)
			baseError += math.Abs(target.Resid)
			offsetError += math.Abs(baseline)
			level, slope := personalLevel(train, target.Day)
			levelError += math.Abs(target.Resid + target.Index - level - slope*target.Index)
			ssRes += err * err
			ssTot += baseline * baseline
			tested++
		}
		size := clamp01(float64(n-7) / 9)
		if tested >= 6 && ssTot > 0 {
			m.R2 = max(0, 1-ssRes/ssTot)
			m.MAE = ridgeError / float64(tested)
			best := min(baseError, offsetError)
			if best > 1e-8 && ridgeError < 0.9*best {
				m.Trust = size * clamp01(m.R2/0.2) * clamp01(float64(tested)/10)
			}
		}
		if tested >= 2 && m.Trust == 0 && math.Abs(offset) >= 3 && offsetError < 0.85*baseError {
			m.OffsetOnly = true
			m.Trust = min(size, float64(tested)/9)
			m.MAE = offsetError / float64(tested)
		}
		if tested >= 4 && pairs[0].Day != "" && levelError < 0.85*min(baseError, offsetError) &&
			(m.Trust == 0 || m.OffsetOnly || levelError < ridgeError) {
			m.LevelOnly = true
			m.LevelHistory = pairs
			m.OffsetOnly = false
			m.Trust = min(1, float64(tested)/8)
			m.MAE = levelError / float64(tested)
			m.R2 = 0
		}
	}
	m.W = fit(pairs)
	if m.OffsetOnly && d > 0 {
		m.W = make([]float64, d)
		for _, p := range pairs {
			m.W[0] += p.Resid / float64(n)
		}
	}
	return m
}

// personalLevel blends calendar windows. Sparse windows get less weight.
func personalLevel(pairs []ResidualPair, date string) (float64, float64) {
	target, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return 0, 1
	}
	var weight, index, rating, cross, square float64
	for _, p := range pairs {
		day, err := time.Parse(time.DateOnly, p.Day)
		if err != nil || !day.Before(target) {
			continue
		}
		age := target.Sub(day).Hours() / 24
		w := 1.0
		switch {
		case age <= 7:
			w = 3
		case age <= 30:
			w = 2
		case age > 90:
			continue
		}
		y := p.Resid + p.Index
		weight += w
		index += w * p.Index
		rating += w * y
		cross += w * y * p.Index
		square += w * p.Index * p.Index
	}
	if weight == 0 {
		return 0, 1
	}
	slope := (cross - index*rating/weight) / (max(0, square-index*index/weight) + 400)
	slope = min(1.5, max(0, slope))
	return (rating - slope*index) / weight, slope
}

func (m *ResidualModel) ForDay(date string, quality float64) *ResidualModel {
	if m == nil {
		return nil
	}
	out := *m
	if m.LevelOnly {
		level, slope := personalLevel(m.LevelHistory, date)
		out.W = []float64{level, (slope - 1) * 100}
		out.Mean = []float64{0, 0}
		out.Std = []float64{1, 100}
		out.FeatureNames = []string{"personal_level", "index_sensitivity"}
	} else if !m.OffsetOnly {
		out.Trust *= clamp01(quality)
		if quality < 1 {
			out.R2 = 0
		}
	}
	return &out
}

// Adjust — ML-поправка к индексу дня: mlDelta = clamp(Trust × dot(W, z(x)),
// −100, +100). x — сырой вектор NormFeatures (нормировка внутри).
// Для постоянного сдвига доверие ограничено уровнем low.
func (m *ResidualModel) Adjust(x []float64) (mlDelta float64, conf string) {
	if m == nil || m.N < minResidualSamples || m.Trust == 0 || len(m.W) == 0 {
		return 0, "none"
	}
	v := m.Trust * dot(m.W, m.zscale(x))
	v = max(-100, min(100, v))
	conf = "low"
	if !m.LevelOnly && !m.OffsetOnly && m.N >= 16 && m.MAE <= 12 && m.R2 >= 0.4 {
		conf = "high"
	} else if !m.OffsetOnly && m.R2 >= 0.2 {
		conf = "medium"
	}
	return v, conf
}
