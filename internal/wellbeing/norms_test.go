package wellbeing

import (
	"math"
	"testing"

	"psp/internal/model"
)

// pressureDays — n дней с чередующимся давлением low/high
// (медиана при чётном n = (low+high)/2).
func pressureDays(n int, low, high float64) []DayAgg {
	days := make([]DayAgg, n)
	for i := range days {
		if i%2 == 0 {
			days[i].PressureMSL = low
		} else {
			days[i].PressureMSL = high
		}
	}
	return days
}

func TestPressureNormDegradation(t *testing.T) {
	climate := &model.ClimateNormals{Month: 12, NormalPressure: 1000, NormalTempC: -5}
	const low, high = 1010, 1020
	const personal = (low + high) / 2 // медиана чередующихся дней = 1015

	// < 8 дней → климатическая норма
	ns := BuildNorms(pressureDays(7, low, high), climate)
	if ns.PressureMode != "climate" || ns.Pressure != 1000 {
		t.Fatalf("7 days: mode=%s pressure=%v, want climate/1000", ns.PressureMode, ns.Pressure)
	}
	if ns.Days != 0 {
		t.Fatalf("7 days: Days=%d, want 0 (personal data not used)", ns.Days)
	}

	// ровно 8 → blended w=1/7, значение между климатом и личной медианой
	ns = BuildNorms(pressureDays(8, low, high), climate)
	if ns.PressureMode != "blended" {
		t.Fatalf("8 days: mode=%s, want blended", ns.PressureMode)
	}
	want := 1000*(6.0/7.0) + personal*(1.0/7.0)
	if math.Abs(ns.Pressure-want) > 1e-9 {
		t.Fatalf("8 days: pressure=%v, want %v (climate*(6/7)+personal*(1/7))", ns.Pressure, want)
	}
	if ns.Pressure <= 1000 || ns.Pressure >= personal {
		t.Fatalf("8 days: pressure=%v must be strictly between climate (1000) and personal (%v)", ns.Pressure, personal)
	}
	if ns.Days != 8 {
		t.Fatalf("8 days: Days=%d, want 8", ns.Days)
	}

	// ≥ 14 → personal, Days = N
	ns = BuildNorms(pressureDays(14, low, high), climate)
	if ns.PressureMode != "personal" || ns.Pressure != personal {
		t.Fatalf("14 days: mode=%s pressure=%v, want personal/%v", ns.PressureMode, ns.Pressure, personal)
	}
	if ns.Days != 14 {
		t.Fatalf("14 days: Days=%d, want 14", ns.Days)
	}

	// нет климата → константа 1013.25, "default"
	ns = BuildNorms(pressureDays(7, low, high), nil)
	if ns.PressureMode != "default" || ns.Pressure != 1013.25 {
		t.Fatalf("nil climate: mode=%s pressure=%v, want default/1013.25", ns.PressureMode, ns.Pressure)
	}
	ns = BuildNorms(nil, nil)
	if ns.PressureMode != "default" || ns.Pressure != 1013.25 || ns.Temp != 20 {
		t.Fatalf("no history, nil climate: %+v, want default/1013.25 and Temp=20", ns)
	}

	// окно — последние 30 дней: старые дни не сдвигают медиану
	long := append(pressureDays(10, 1020, 1020), pressureDays(30, low, high)...)
	ns = BuildNorms(long, climate)
	if ns.PressureMode != "personal" || ns.Pressure != personal || ns.Days != 30 {
		t.Fatalf("40 days: mode=%s pressure=%v days=%d, want personal/%v/30", ns.PressureMode, ns.Pressure, ns.Days, personal)
	}

	// pm25/pollen: мало дней → константы, ≥10 → личные медианы
	few := pressureDays(7, low, high)
	ns = BuildNorms(few, climate)
	if ns.Pm25 != 15 || ns.Pollen != 30 {
		t.Fatalf("7 days: Pm25=%v Pollen=%v, want WHO 15 / 30", ns.Pm25, ns.Pollen)
	}
	ten := pressureDays(10, low, high)
	for i := range ten {
		ten[i].PM25 = float64(20 + (i%2)*10)   // чередование 20/30 → медиана 25
		ten[i].Pollen = float64(40 + (i%2)*20) // чередование 40/60 → медиана 50
	}
	ns = BuildNorms(ten, climate)
	if ns.Pm25 != 25 || ns.Pollen != 50 {
		t.Fatalf("10 days: Pm25=%v Pollen=%v, want 25/50", ns.Pm25, ns.Pollen)
	}

	// температура — только климатическая норма
	ns = BuildNorms(ten, climate)
	if ns.Temp != -5 {
		t.Fatalf("Temp=%v, want climate normal -5", ns.Temp)
	}
}

func TestNormFeaturesShape(t *testing.T) {
	wantNames := []string{
		"bias", "pressure_dev_user", "pressure_trend", "temp_dev_climate",
		"humidity_dev", "uv", "wind", "precip", "pm25_dev", "eaqi_dev",
		"pollen_dev", "kp_dev",
	}
	if len(NormFeatureNames) != len(wantNames) {
		t.Fatalf("NormFeatureNames len=%d, want %d", len(NormFeatureNames), len(wantNames))
	}
	for i, wn := range wantNames {
		if NormFeatureNames[i] != wn {
			t.Fatalf("NormFeatureNames[%d]=%q, want %q", i, NormFeatureNames[i], wn)
		}
	}

	ns := NormSet{Pressure: 1013.25, Temp: 20, Pm25: 15, Pollen: 30}
	d := DayAgg{
		PressureMSL: 1023.25, PressureMin: 1010, PressureMax: 1030, TempMean: 28,
		Humidity: 75, UV: 10, Wind: 40, Precip: 4, PM25: 30, EAQI: 70, Pollen: 230, Kp: 5,
	}
	f := NormFeatures(d, ns)
	if len(f) != 12 {
		t.Fatalf("len(features)=%d, want 12", len(f))
	}
	// ручной подсчёт по формуле
	want := []float64{
		1,
		(1023.25 - 1013.25) / 10, // pressure_dev_user = 1
		(1030 - 1010) / 10,       // pressure_trend = 2
		(28 - 20) / 8,            // temp_dev_climate = 1
		(75 - 50) / 25,           // humidity_dev = 1
		10.0 / 5,                 // uv = 2
		40.0 / 20,                // wind = 2
		4.0 / 2,                  // precip = 2
		(30 - 15) / 15,           // pm25_dev = 1
		(70 - 20) / 50,           // eaqi_dev = 1
		(230 - 30) / 100,         // pollen_dev = 2
		(5 - 2) / 3,              // kp_dev = 1
	}
	for i, wv := range want {
		if math.Abs(f[i]-wv) > 1e-9 {
			t.Fatalf("feature[%d] (%s) = %v, want %v", i, NormFeatureNames[i], f[i], wv)
		}
	}

	// Temp=0 в NormSet → fallback 20°C
	f = NormFeatures(d, NormSet{Pm25: 15, Pollen: 30})
	if math.Abs(f[3]-(28.0-20)/8) > 1e-9 {
		t.Fatalf("temp fallback: f[3]=%v, want %v", f[3], (28.0-20)/8)
	}
}
