package api

import (
	"testing"

	"psp/internal/model"
	"psp/internal/wellbeing"
)

// TestApplyMLIndividualSensitivity — суть личной регрессии: ml_delta
// отражает ИНДИВИДУАЛЬНУЮ чувствительность к отклонениям давления от
// персональной нормы (метеозависимость), а не транзиты и не day_index.
func TestApplyMLIndividualSensitivity(t *testing.T) {
	// личная норма давления 1000 гПа (не климатическая 1013)
	norms := wellbeing.NormSet{Pressure: 1000, Pm25: 15, Pollen: 30,
		PressureMode: "personal", Days: 30}

	// пользователь А: чувствительность к давлению (−3 балла за каждые
	// +10 гПа выше личной нормы) и к сухости (+4 за каждые −25% влажности
	// от 50). 16 дней наблюдений — достаточно для calibrации Trust.
	var pairsA []wellbeing.ResidualPair
	pressures := []float64{975, 980, 985, 990, 992, 995, 998, 1000, 1002, 1005, 1008, 1010, 1015, 1020, 1030, 1040}
	humidities := []float64{72, 70, 68, 65, 62, 60, 58, 55, 52, 50, 47, 44, 40, 36, 32, 28}
	for i, p := range pressures {
		agg := wellbeing.DayAgg{PressureMSL: p, Humidity: humidities[i]}
		x := wellbeing.NormFeatures(agg, norms)
		resid := -3*(p-1000)/10 + 4*(humidities[i]-50)/25
		pairsA = append(pairsA, wellbeing.ResidualPair{X: x, Resid: resid})
	}
	mA := wellbeing.CalibrateResiduals(pairsA, norms)
	if mA.N != 16 || mA.Trust == 0 {
		t.Fatalf("model not calibrated: n=%d trust=%v", mA.N, mA.Trust)
	}

	// день с давлением 1020 (отклонение +20 от личной нормы) и влажностью 30
	xHigh := wellbeing.NormFeatures(wellbeing.DayAgg{PressureMSL: 1020, Humidity: 30}, norms)

	pA := &model.Personal{Delta: 2} // астро уже дало +2
	applyML(pA, 70, mA, xHigh)
	if pA.MlDelta >= -0.5 {
		t.Fatalf("ml_delta=%v: метеозависимый пользователь должен получать заметный минус за давление выше личной нормы", pA.MlDelta)
	}
	if pA.Delta >= 2 {
		t.Fatalf("delta=%v: ml-поправка не вошла в итоговую дельту", pA.Delta)
	}
	if pA.PersonalDayIndex >= 70 {
		t.Fatalf("personal_day_index=%v < day_index=70 ожидается", pA.PersonalDayIndex)
	}
	if pA.NormMode != "personal" || pA.MlSamples != 16 {
		t.Fatalf("norm_mode=%q ml_samples=%d", pA.NormMode, pA.MlSamples)
	}

	// транзит-независимость: тот же день, другой day_index → ml_delta тот же
	pA2 := &model.Personal{Delta: 5}
	applyML(pA2, 40, mA, xHigh)
	if pA2.MlDelta != pA.MlDelta {
		t.Fatalf("ml_delta не должен зависеть от day_index (транзитов): %v vs %v",
			pA2.MlDelta, pA.MlDelta)
	}

	// пользователь Б с ПРОТИВОПОЛОЖНОЙ чувствительностью на тех же днях:
	// высокое давление ему комфортнее — ml_delta должен быть положительным
	var pairsB []wellbeing.ResidualPair
	for i, p := range pressures {
		agg := wellbeing.DayAgg{PressureMSL: p, Humidity: humidities[i]}
		x := wellbeing.NormFeatures(agg, norms)
		resid := 3*(p-1000)/10 - 4*(humidities[i]-50)/25
		pairsB = append(pairsB, wellbeing.ResidualPair{X: x, Resid: resid})
	}
	mB := wellbeing.CalibrateResiduals(pairsB, norms)
	pB := &model.Personal{}
	applyML(pB, 70, mB, xHigh)
	if pB.MlDelta <= 0 {
		t.Fatalf("ml_delta=%v: обратная чувствительность должна давать плюс", pB.MlDelta)
	}

	// nil-модель — безопасный ноль, блок не ломается
	pNil := &model.Personal{Delta: 2, PersonalDayIndex: 72}
	applyML(pNil, 70, nil, xHigh)
	if pNil.MlDelta != 0 || pNil.Delta != 0 || pNil.PersonalDayIndex != 70 {
		t.Fatalf("астрология не должна менять физический индекс: %+v", pNil)
	}
}
