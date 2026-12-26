package wellbeing

import (
	"fmt"
	"math"
	"sort"

	"psp/internal/model"
)

// ExplainResidual раскладывает ML-поправку ResidualModel по вкладам
// признаков: contribution_i = Trust * W[i] * z_i(x). Вклады масштабируются
// к фактически применённой дельте finalDelta (с учётом ограничения Adjust
// и clamp шкалой дня в applyML) и округляются до 0.1 методом наибольших
// остатков так, чтобы сумма Factors точно равнялась finalDelta.
// Неактивная модель (Adjust вернул бы 0) объяснений не даёт.
func (m *ResidualModel) ExplainResidual(x []float64, finalDelta float64) []model.IndexFactor {
	if m == nil || m.N < minResidualSamples || m.Trust == 0 || len(m.W) == 0 {
		return nil
	}
	if math.IsNaN(finalDelta) || math.IsInf(finalDelta, 0) {
		return nil
	}
	targetTenths := int64(math.Round(finalDelta * 10))
	if targetTenths == 0 {
		return nil
	}

	z := m.zscale(x)
	n := len(m.W)
	rawContrib := make([]float64, n)
	var rawTotal float64
	for i := 0; i < n; i++ {
		if i >= len(z) {
			break
		}
		c := m.Trust * m.W[i] * z[i]
		if math.IsNaN(c) || math.IsInf(c, 0) {
			c = 0
		}
		rawContrib[i] = c
		rawTotal += c
	}
	if rawTotal == 0 || math.IsNaN(rawTotal) || math.IsInf(rawTotal, 0) {
		return nil
	}

	scale := finalDelta / rawTotal
	units := make([]int64, n)
	frac := make([]float64, n)
	var assigned int64
	for i, c := range rawContrib {
		v := c * scale * 10
		fl := math.Floor(v)
		units[i] = int64(fl)
		frac[i] = v - fl
		assigned += units[i]
	}

	extra := targetTenths - assigned
	order := make([]int, n)
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		if frac[order[a]] == frac[order[b]] {
			return order[a] < order[b]
		}
		return frac[order[a]] > frac[order[b]]
	})
	if extra > 0 {
		for k := int64(0); k < extra; k++ {
			units[order[int(k%int64(n))]]++
		}
	} else if extra < 0 {
		for k := int64(0); k < -extra; k++ {
			units[order[n-1-int(k%int64(n))]]--
		}
	}

	out := make([]model.IndexFactor, 0, n)
	for i, u := range units {
		if u == 0 {
			continue
		}
		out = append(out, model.IndexFactor{
			Name:  residualFeatureName(m, i),
			Delta: float64(u) / 10,
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func residualFeatureName(m *ResidualModel, i int) string {
	if m != nil && i >= 0 && i < len(m.FeatureNames) && m.FeatureNames[i] != "" {
		return m.FeatureNames[i]
	}
	if i >= 0 && i < len(NormFeatureNames) && NormFeatureNames[i] != "" {
		return NormFeatureNames[i]
	}
	return fmt.Sprintf("feature_%d", i)
}
