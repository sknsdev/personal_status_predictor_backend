// Тесты индекса качества дня: фактор дыма от пожаров.
package wellbeing

import (
	"testing"

	"psp/internal/model"
)

func mkConditions() *model.Conditions {
	return &model.Conditions{
		Location: &model.Location{Latitude: 55.75, Longitude: 37.62},
	}
}

func factor(di *model.DayIndex, name string) float64 {
	if di == nil {
		return 0
	}
	for _, f := range di.Factors {
		if f.Name == name {
			return -f.Delta
		}
	}
	return 0
}

func TestSmokeFactorUpwindClose(t *testing.T) {
	c := mkConditions()
	// очаг в 50 км к северу, ветер с севера 20 км/ч — дым несёт прямо к нам
	c.Weather = &model.Weather{WindSpeed: 20, WindDirection: 0}
	c.Fires = &model.Fires{
		RadiusKm: 500,
		Count:    1,
		Fires: []model.Fire{{
			Latitude: 56.2, Longitude: 37.62, // ~50 км севернее
			DistanceKm: 50,
		}},
	}
	di := DayQualityIndex(c)
	got := factor(di, "smoke")
	// (1 − 50/400) × 1.5 / 5 × 15 ≈ 3.9 пункта — заметный, но не подавляющий штраф
	if got < 3.5 || got > 15 {
		t.Fatalf("smoke = %v, want 3.5..15 (близкий наветренный очаг)", got)
	}
}

func TestSmokeFactorFarNegligible(t *testing.T) {
	c := mkConditions()
	c.Fires = &model.Fires{
		RadiusKm: 1000,
		Count:    1,
		Fires: []model.Fire{{
			Latitude: 60.0, Longitude: 37.62, // ~470 км, за effectiveKm=400
			DistanceKm: 470,
		}},
	}
	di := DayQualityIndex(c)
	if got := factor(di, "smoke"); got != 0 {
		t.Fatalf("smoke = %v, want 0 (очаг за пределами зоны влияния)", got)
	}
}

func TestSmokeFactorDownwindHalved(t *testing.T) {
	up := mkConditions()
	up.Weather = &model.Weather{WindSpeed: 20, WindDirection: 0} // ветер с севера
	up.Fires = &model.Fires{Count: 1, Fires: []model.Fire{{
		Latitude: 56.2, Longitude: 37.62, DistanceKm: 50, // очаг к северу = наветренный
	}}}

	down := mkConditions()
	down.Weather = &model.Weather{WindSpeed: 20, WindDirection: 180} // ветер с юга
	down.Fires = &model.Fires{Count: 1, Fires: []model.Fire{{
		Latitude: 56.2, Longitude: 37.62, DistanceKm: 50, // тот же очаг, но теперь подветренный
	}}}

	gotUp := factor(DayQualityIndex(up), "smoke")
	gotDown := factor(DayQualityIndex(down), "smoke")
	if gotDown >= gotUp {
		t.Fatalf("downwind smoke = %v should be < upwind = %v", gotDown, gotUp)
	}
}

func TestNoFiresNoSmoke(t *testing.T) {
	c := mkConditions()
	di := DayQualityIndex(c)
	if got := factor(di, "smoke"); got != 0 {
		t.Fatalf("smoke = %v, want 0 без блока пожаров", got)
	}
}

// TestForecastAndLiveIndexAgreeOnDailyAggregates — индекс на завтра и live-индекс
// в день наступления считаются по одним и тем же дневным агрегатам: спокойный
// утренний срез не должен поднимать оценку относительно вчерашнего прогноза.
func TestForecastAndLiveIndexAgreeOnDailyAggregates(t *testing.T) {
	climate := &model.ClimateNormals{Month: 6, NormalTempC: 22, NormalPressure: 1012}
	f := &model.ForecastDay{
		ForecastWeather: &model.ForecastWeather{
			TempMax: 30, TempMin: 16,
			PressureMaxMSL: 1018, PressureMinMSL: 1008,
			PrecipSum: 6, WindMax: 38, UVMax: 8,
			HumidityMean: 78, DaylightSeconds: 15 * 3600,
		},
		AQForecast: &model.AQForecast{EAQI: 75, PM25: 45, PollenSum: 210},
		KpAssumed:  4.5,
	}
	fi := ForecastDayIndex(f, climate)

	live := &model.Conditions{
		Climate: climate,
		Weather: &model.Weather{
			// мгновенный утренний срез спокойный, но день тот же
			Temperature: 17, Humidity: 60, PressureMSL: 1011,
			PressureTrend3h: 0.2, WindSpeed: 4, Precipitation: 0, UVIndex: 0.5,
			TempMin: 16, TempMax: 30,
			PressureMinMSL: 1008, PressureMaxMSL: 1018,
			WindMax: 38, UVMax: 8, PrecipSum: 6, HumidityMean: 78,
			DaylightSeconds: 15 * 3600,
		},
		AirQuality: &model.AirQuality{
			EuropeanAQI: 30, PM25: 12, Pollen: map[string]float64{"grass": 20},
			DayEAQI: 75, DayPM25: 45, DayPollenMax: 210,
		},
		SpaceWeather: &model.SpaceWeather{KpLatest: &model.KpIndex{Kp: 4.5}},
	}
	li := DayQualityIndex(live)

	if fi.Score != li.Score {
		t.Fatalf("forecast score %v != live score %v (factors forecast=%v live=%v)",
			fi.Score, li.Score, fi.Factors, li.Factors)
	}
	if len(fi.Factors) == 0 {
		t.Fatal("test day must produce penalties in both indices")
	}
}

// TestLiveIndexFallsBackToInstantValues — старые снапшоты без дневных полей
// продолжают считаться по мгновенному срезу.
func TestLiveIndexFallsBackToInstantValues(t *testing.T) {
	c := mkConditions()
	c.Weather = &model.Weather{
		Temperature: 20, PressureMSL: 1013, PressureTrend3h: 0.5,
		Humidity: 55, WindSpeed: 5, UVIndex: 1, DaylightSeconds: 12 * 3600,
	}
	di := DayQualityIndex(c)
	if di.Score != 100 || len(di.Factors) != 0 {
		t.Fatalf("calm instant snapshot must score 100 without penalties, got %v %v", di.Score, di.Factors)
	}
	// дневные агрегаты делают день хуже — штрафы появляются
	c.Weather.WindMax = 40
	c.Weather.UVMax = 9
	c.Weather.PrecipSum = 4
	if got := DayQualityIndex(c).Score; got >= 100 {
		t.Fatalf("daily aggregates must lower the score, got %v", got)
	}
}

func TestBearingAndAngDiff(t *testing.T) {
	if b := bearingDeg(55.75, 37.62, 56.75, 37.62); b < 359 && b > 1 {
		t.Fatalf("bearing north = %v, want ~0", b)
	}
	if d := angDiffDeg(10, 350); d != 20 {
		t.Fatalf("angDiff(10,350) = %v, want 20", d)
	}
}

func TestMissingWeatherPenalties(t *testing.T) {
	if DayQualityIndex(&model.Conditions{}) != nil {
		t.Fatal("empty snapshot must not get a score")
	}
	climate := &model.ClimateNormals{NormalTempC: 28, NormalPressure: 1013}
	if ForecastDayIndex(&model.ForecastDay{KpAssumed: 5}, climate) != nil {
		t.Fatal("Kp alone cannot determine physical condition")
	}
	for name, di := range map[string]*model.DayIndex{
		"only AQ": DayQualityIndex(&model.Conditions{Climate: climate, AirQuality: &model.AirQuality{EuropeanAQI: 60}}),

		"partial pressure": ForecastDayIndex(&model.ForecastDay{ForecastWeather: &model.ForecastWeather{TempMin: 15, TempMax: 25, PressureMaxMSL: 1018}}, nil),
	} {
		want := map[string]float64{"only AQ": 90, "partial pressure": 100}[name]
		if di.Score != want {
			t.Errorf("%s got %v want %v", name, di, want)
		}
	}
}

func TestFactorAccounting(t *testing.T) {
	for i := 0; i <= 2000; i++ {
		x := float64(i) / 100
		di := coreIndex(coreVals{wind: 25 + x, precip: x, uv: 7 + x, humidity: 70 + x, hasAir: true, hasWeather: true, tempMean: 20, eaqi: 20 + x*5, pm25: 35 + x, pollen: 30 + x*10, fireRisk: x / 20})
		sum := 1000
		for _, f := range di.Factors {
			sum += int(f.Delta * 10)
		}
		if di.Score != float64(max(0, sum))/10 {
			t.Fatalf("step %d: inconsistent %v", i, di)
		}
	}
}

func TestDaylightAndPressureBounds(t *testing.T) {
	for hours := 0; hours <= 24; hours++ {
		w := &model.Weather{Temperature: 20, DaylightKnown: true, DaylightSeconds: float64(hours * 3600)}
		if got := DayQualityIndex(&model.Conditions{Weather: w}).Score; got != 100-float64(max(0, 8-hours)) {
			t.Fatalf("%dh: %v", hours, got)
		}
	}
	for span := 0; span <= 80; span++ {
		d := float64(span) / 2
		w := &model.ForecastWeather{TempMin: 15, TempMax: 25, PressureMinMSL: 1013 - d, PressureMaxMSL: 1013 + d}
		got := ForecastDayIndex(&model.ForecastDay{ForecastWeather: w}, nil)
		if got.Score != 100-min(12, max(0, 2*float64(span)-6)) {
			t.Fatalf("span %d: %v", span, got)
		}
	}
}

func TestGeomagneticAdjustment(t *testing.T) {
	for g := 0; g <= 5; g++ {
		sw := &model.SpaceWeather{Scales: &model.NOAAScales{Magnetic: g, Radiation: 5, Radio: 5}, KpLatest: &model.KpIndex{Kp: 9}, Flares: &model.SolarFlares{Count: 5}}
		live := DayQualityIndex(&model.Conditions{Weather: &model.Weather{Temperature: 20}, SpaceWeather: sw})
		f := &model.ForecastDay{ForecastWeather: &model.ForecastWeather{TempMin: 20, TempMax: 20}, StormLevel: &g, KpAssumed: 2, KpSource: "forecast"}
		forecast := ForecastDayIndex(f, nil)
		if live.Score != 100-float64(g) || live.Score != forecast.Score || live.Coverage != 40 || factor(live, "geomagnetic_kp") != float64(g) {
			t.Fatal(g, live, forecast)
		}
	}
	if ObservedStorm(&model.SpaceWeather{KpLatest: &model.KpIndex{Kp: 7}}) != 3 || ObservedStorm(&model.SpaceWeather{IPG: &model.IPGStatus{Magnetic: model.IPGField{Kp: 5}}}) != 1 {
		t.Fatal("Kp fallback")
	}
	f := &model.ForecastDay{ForecastWeather: &model.ForecastWeather{TempMin: 20, TempMax: 20}, KpSource: "persisted", KpAssumed: 9}
	if ForecastDayIndex(f, nil).Score != 100 {
		t.Fatal("current storm must not be copied to tomorrow")
	}
}
