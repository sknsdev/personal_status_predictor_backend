package api

import (
	"math"
	"testing"

	"psp/internal/model"
	"psp/internal/wellbeing"
)

func explainTestModel(w []float64, trust float64) *wellbeing.ResidualModel {
	mean := make([]float64, len(w))
	std := make([]float64, len(w))
	for i := range std {
		std[i] = 1
	}
	return &wellbeing.ResidualModel{
		Norms: wellbeing.NormSet{PressureMode: "personal"},
		Mean:  mean,
		Std:   std,
		W:     w,
		N:     20,
		Trust: trust,
		R2:    0.5,
	}
}

func explainTestX(values map[int]float64) []float64 {
	x := make([]float64, len(wellbeing.NormFeatureNames))
	for i, v := range values {
		x[i] = v
	}
	return x
}

func assertFactorsSum(t *testing.T, factors []model.IndexFactor, want float64) {
	t.Helper()
	var sum float64
	for _, f := range factors {
		if f.Name == "" {
			t.Fatalf("factor with empty name: %+v", factors)
		}
		if math.Abs(f.Delta*10-math.Round(f.Delta*10)) > 1e-9 {
			t.Fatalf("factor %q delta=%v is not rounded to 0.1", f.Name, f.Delta)
		}
		sum += f.Delta
	}
	if math.Abs(sum-want) > 1e-9 {
		t.Fatalf("factors sum=%v, want %v (factors=%+v)", sum, want, factors)
	}
}

func findFactor(factors []model.IndexFactor, name string) (model.IndexFactor, bool) {
	for _, f := range factors {
		if f.Name == name {
			return f, true
		}
	}
	return model.IndexFactor{}, false
}

func TestApplyMLFactorsFromWeightsAndNames(t *testing.T) {
	w := make([]float64, len(wellbeing.NormFeatureNames))
	w[1] = 2  // pressure_dev_user
	w[4] = -1 // humidity_dev
	m := explainTestModel(w, 0.5)
	x := explainTestX(map[int]float64{1: 3, 4: 1})

	p := &model.Personal{}
	applyML(p, 70, m, x)

	if p.Delta != 2.5 || p.MlDelta != 2.5 {
		t.Fatalf("delta=%v ml_delta=%v, want 2.5", p.Delta, p.MlDelta)
	}
	assertFactorsSum(t, p.MLFactors, p.Delta)
	if len(p.MLFactors) != 2 {
		t.Fatalf("ml_factors=%+v, want 2 factors", p.MLFactors)
	}
	f, ok := findFactor(p.MLFactors, wellbeing.NormFeatureNames[1])
	if !ok || f.Delta != 3 {
		t.Fatalf("pressure factor=%+v ok=%v, want delta 3", f, ok)
	}
	f, ok = findFactor(p.MLFactors, wellbeing.NormFeatureNames[4])
	if !ok || f.Delta != -0.5 {
		t.Fatalf("humidity factor=%+v ok=%v, want delta -0.5", f, ok)
	}

	// Пользовательские имена фичей приоритетнее каталога NormFeatureNames.
	m.FeatureNames = make([]string, len(wellbeing.NormFeatureNames))
	m.FeatureNames[1] = "custom_pressure"
	pCustom := &model.Personal{}
	applyML(pCustom, 70, m, x)
	if _, ok := findFactor(pCustom.MLFactors, "custom_pressure"); !ok {
		t.Fatalf("custom feature name not used: %+v", pCustom.MLFactors)
	}
	if _, ok := findFactor(pCustom.MLFactors, wellbeing.NormFeatureNames[1]); ok {
		t.Fatalf("fallback name should be replaced by custom: %+v", pCustom.MLFactors)
	}
}

func TestApplyMLFactorsReconcileRounding(t *testing.T) {
	// Три равных вклада по 0.05 дают ml_delta 0.2 после round1.
	w := make([]float64, len(wellbeing.NormFeatureNames))
	w[1], w[2], w[3] = 1, 1, 1
	m := explainTestModel(w, 1)
	x := explainTestX(map[int]float64{1: 0.05, 2: 0.05, 3: 0.05})

	p := &model.Personal{}
	applyML(p, 50, m, x)
	if p.MlDelta != 0.2 || p.Delta != 0.2 {
		t.Fatalf("delta=%v ml_delta=%v, want 0.2", p.Delta, p.MlDelta)
	}
	assertFactorsSum(t, p.MLFactors, p.Delta)
	for _, f := range p.MLFactors {
		if f.Delta == 0 {
			t.Fatalf("zero factor must be omitted: %+v", p.MLFactors)
		}
	}

	// Слишком малый вклад после округления исчезает вместе с объяснением.
	xSmall := explainTestX(map[int]float64{1: 0.04, 2: 0, 3: 0})
	pSmall := &model.Personal{}
	applyML(pSmall, 50, m, xSmall)
	if pSmall.Delta != 0 || len(pSmall.MLFactors) != 0 {
		t.Fatalf("small delta=%v factors=%+v, want zero and no factors", pSmall.Delta, pSmall.MLFactors)
	}
}

func TestApplyMLFactorsRespectClamp(t *testing.T) {
	// Два равных вклада по 5, но шкала дня ограничивает дельту до +2:
	// множители должны пропорционально сжаться и всё равно дать сумму 2.
	w := make([]float64, len(wellbeing.NormFeatureNames))
	w[1], w[2] = 5, 5
	m := explainTestModel(w, 1)
	x := explainTestX(map[int]float64{1: 1, 2: 1})

	p := &model.Personal{}
	applyML(p, 98, m, x)
	if p.MlDelta != 10 || p.Delta != 2 {
		t.Fatalf("ml_delta=%v delta=%v, want 10 and clamped 2", p.MlDelta, p.Delta)
	}
	assertFactorsSum(t, p.MLFactors, p.Delta)
	if len(p.MLFactors) != 2 {
		t.Fatalf("ml_factors=%+v, want 2 factors", p.MLFactors)
	}
	for _, f := range p.MLFactors {
		if f.Delta != 1 {
			t.Fatalf("clamped factor=%+v, want proportional 1", f)
		}
	}

	// Отрицательное ограничение снизу: -10 сжимается до -3.
	wNeg := make([]float64, len(wellbeing.NormFeatureNames))
	wNeg[1], wNeg[2] = -5, -5
	mNeg := explainTestModel(wNeg, 1)
	pNeg := &model.Personal{}
	applyML(pNeg, 3, mNeg, x)
	if pNeg.MlDelta != -10 || pNeg.Delta != -3 {
		t.Fatalf("ml_delta=%v delta=%v, want -10 and clamped -3", pNeg.MlDelta, pNeg.Delta)
	}
	assertFactorsSum(t, pNeg.MLFactors, pNeg.Delta)
	for _, f := range pNeg.MLFactors {
		if f.Delta != -1.5 {
			t.Fatalf("clamped negative factor=%+v, want proportional -1.5", f)
		}
	}

	// Внутренний clamp Adjust ±100 тоже reflected в итоговых вкладах.
	wBig := make([]float64, len(wellbeing.NormFeatureNames))
	wBig[1] = 150
	mBig := explainTestModel(wBig, 1)
	pBig := &model.Personal{}
	applyML(pBig, 0, mBig, explainTestX(map[int]float64{1: 1}))
	if pBig.MlDelta != 100 || pBig.Delta != 100 {
		t.Fatalf("ml_delta=%v delta=%v, want 100", pBig.MlDelta, pBig.Delta)
	}
	assertFactorsSum(t, pBig.MLFactors, pBig.Delta)
}

func TestApplyMLFactorsInactiveModel(t *testing.T) {
	x := explainTestX(map[int]float64{1: 5})

	p := &model.Personal{MLFactors: []model.IndexFactor{{Name: "stale", Delta: 1}}}
	applyML(p, 70, nil, x)
	if p.Delta != 0 || p.PersonalDayIndex != 70 || len(p.MLFactors) != 0 {
		t.Fatalf("nil model: delta=%v index=%v factors=%+v", p.Delta, p.PersonalDayIndex, p.MLFactors)
	}

	w := make([]float64, len(wellbeing.NormFeatureNames))
	w[1] = 10
	for _, m := range []*wellbeing.ResidualModel{
		explainTestModel(w, 0),
		func() *wellbeing.ResidualModel {
			m := explainTestModel(w, 1)
			m.N = 5
			return m
		}(),
	} {
		p := &model.Personal{}
		applyML(p, 70, m, x)
		if p.Delta != 0 || len(p.MLFactors) != 0 {
			t.Fatalf("inactive model: delta=%v factors=%+v", p.Delta, p.MLFactors)
		}
	}

	// OffsetOnly: единственный вклад — bias со своим стандартным именем.
	wOffset := make([]float64, len(wellbeing.NormFeatureNames))
	wOffset[0] = 4
	mOffset := explainTestModel(wOffset, 0.5)
	mOffset.OffsetOnly = true
	pOffset := &model.Personal{}
	applyML(pOffset, 70, mOffset, explainTestX(map[int]float64{0: 1}))
	if pOffset.Delta != 2 {
		t.Fatalf("offset delta=%v, want 2", pOffset.Delta)
	}
	assertFactorsSum(t, pOffset.MLFactors, 2)
	if len(pOffset.MLFactors) != 1 || pOffset.MLFactors[0].Name != "bias" || pOffset.MLFactors[0].Delta != 2 {
		t.Fatalf("offset factors=%+v, want single bias factor 2", pOffset.MLFactors)
	}
}
