package wellbeing

import (
	"math"
)

// minResidualSamples — минимум пар для ML-поправки; строже ridge-гейта
// predict.go (5 пар): персональная чувствительность — надстройка, и она
// обязана зарабатывать доверие дольше базовой регрессии.
const minResidualSamples = 8

// ResidualPair — обучающая пара остаточной модели: X = NormFeatures дня,
// Resid = оценка пользователя − day_index того же дня. Индекс уже объясняет
// «среднего человека»; остаток — персональная чувствительность сверх индекса.
type ResidualPair struct {
	X     []float64
	Resid float64
}

// ResidualModel — личная ridge-модель поверх z-нормированных фичей NormFeatures.
// W обучен на z-векторах; Adjust сам нормирует вход через Mean/Std.
type ResidualModel struct {
	Norms     NormSet
	Mean, Std []float64 // z-нормировка фичей по истории юзера (Std floor 1e-6)
	W         []float64 // ridge λ=2 (ridgeLambda из predict.go)
	N         int
	R2, MAE   float64 // hold-out на остатках: h=n/4, max 5
	Trust     float64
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
		if i >= len(x) {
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
		out[i] = (x[i] - m.Mean[i]) / sd
	}
	return out
}

// CalibrateResiduals — обучение остаточной модели.
// Порядок: z-нормировка фичей по Mean/Std ВСЕХ пар → честный hold-out по
// времени (h=n/4, max 5, при n≥8) → Trust → финальный ridge на всех парах
// (как в Predict: валидация на train-части, модель — на всей истории).
// Trust: 0 при n<8; при 8≤n<16 домножается на (n−7)/9; всегда × clamp(R2/0.2,
// 0, 1); R2≤0 → Trust=0. Пустые pairs → nil-безопасная модель с Trust=0.
func CalibrateResiduals(pairs []ResidualPair, norms NormSet) *ResidualModel {
	m := &ResidualModel{Norms: norms, N: len(pairs)}
	n := len(pairs)
	if n == 0 {
		return m
	}
	d := len(pairs[0].X)

	// z-нормировка по Mean/Std всех пар (популяционная σ, floor 1e-6)
	m.Mean = make([]float64, d)
	m.Std = make([]float64, d)
	for _, p := range pairs {
		for i := 0; i < d && i < len(p.X); i++ {
			m.Mean[i] += p.X[i]
		}
	}
	for i := range m.Mean {
		m.Mean[i] /= float64(n)
	}
	for _, p := range pairs {
		for i := 0; i < d && i < len(p.X); i++ {
			m.Std[i] += (p.X[i] - m.Mean[i]) * (p.X[i] - m.Mean[i])
		}
	}
	for i := range m.Std {
		m.Std[i] = math.Sqrt(m.Std[i] / float64(n))
		if m.Std[i] < 1e-6 {
			m.Std[i] = 1e-6
		}
	}

	// hold-out по времени: обучаемся на прошлом, проверяемся на свежих остатках
	if n >= minResidualSamples {
		h := n / 4
		if h > 5 {
			h = 5
		}
		train, test := pairs[:n-h], pairs[n-h:]

		trainS := make([]TrainSample, len(train))
		for i, p := range train {
			trainS[i] = TrainSample{X: m.zscale(p.X), Y: p.Resid}
		}
		wv := fitRidge(trainS, ridgeLambda)

		var sumAbs, ssRes, ssTot, testMean float64
		for _, p := range test {
			testMean += p.Resid
		}
		testMean /= float64(len(test))
		for _, p := range test {
			e := dot(wv, m.zscale(p.X))
			res := p.Resid - e
			sumAbs += math.Abs(res)
			ssRes += res * res
			dm := p.Resid - testMean
			ssTot += dm * dm
		}
		m.MAE = sumAbs / float64(len(test))
		if ssTot > 0 {
			if r2 := 1 - ssRes/ssTot; r2 > 0 {
				m.R2 = r2 // отрицательный R² приравниваем к 0 (как в predict.go)
			}
		}

		// доверие растёт только вместе с доказанной точностью
		size := 1.0
		if n < 16 {
			size = (float64(n) - 7) / 9
		}
		m.Trust = size * clamp01(m.R2/0.2) // R2 ≤ 0 → Trust = 0
	}

	// финальные веса — на всей истории
	all := make([]TrainSample, n)
	for i, p := range pairs {
		all[i] = TrainSample{X: m.zscale(p.X), Y: p.Resid}
	}
	m.W = fitRidge(all, ridgeLambda)
	return m
}

// Adjust — ML-поправка к индексу дня: mlDelta = clamp(Trust × dot(W, z(x)),
// −15, +10). x — сырой вектор NormFeatures (нормировка внутри).
// conf: n<8 или Trust==0 → "none"; R2≥0.4 → "high"; R2≥0.2 → "medium";
// иначе "low".
func (m *ResidualModel) Adjust(x []float64) (mlDelta float64, conf string) {
	if m == nil || m.N < minResidualSamples || m.Trust == 0 || len(m.W) == 0 {
		return 0, "none"
	}
	v := m.Trust * dot(m.W, m.zscale(x))
	if v > 10 {
		v = 10
	}
	if v < -15 {
		v = -15
	}
	conf = "low"
	if m.R2 >= 0.4 {
		conf = "high"
	} else if m.R2 >= 0.2 {
		conf = "medium"
	}
	return v, conf
}
