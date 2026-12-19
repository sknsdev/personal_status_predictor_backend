package api

import (
	"encoding/json"
	"testing"
	"time"

	"psp/internal/model"
	"psp/internal/store"
)

// rollup_test.go — юнит-тесты чистой логики дневного rollup:
// агрегация снапшотов, группировка по локальным дням, сравнение rollup'ов
// и валидация rated_for. Без БД — только детерминированные вычисления.

// obsAt — снапшот наблюдения с заданным Conditions в payload.
func obsAt(t time.Time, c *model.Conditions) store.Observation {
	b, err := json.Marshal(c)
	if err != nil {
		panic(err)
	}
	return store.Observation{ObservedAt: t, Payload: b}
}

// TestAggregateDay — 3 снапшота одного дня, все числа посчитаны руками:
//
//	температуры 10/12/14 → mean 12; дневные крайности из снапшотов
//	(TempMin 9, TempMax 15) расширяют точки; давление 1010/1015/1020 →
//	mean 1015, min 1009 (PressureMinMSL), max 1020 (точки, PressureMaxMSL
//	1012 их не расширяет); влажность 60/65/70 → 65; EAQI 20/30/40 → 30;
//	PM2.5 10/20/30 → 20; осадки: 0.4 в 10:00, 1.2 в 10:20 (тот же час —
//	дедупликация), 0.6 в 11:10 → сумма 1.0; UV/ветер — максимумы;
//	пыльца — максимум сумм снапшотов; Kp — максимум ИПГ/SWPC;
//	daylight — константа дня из снапшота.
//
// Штрафы за прохладу 2.9, перепад 12, осадки 1.2 и воздух 5 дают 78.9.
func TestAggregateDay(t *testing.T) {
	base := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	obs := []store.Observation{
		obsAt(base, &model.Conditions{
			Weather: &model.Weather{
				Temperature: 10, Humidity: 60, PressureMSL: 1010,
				TempMax: 15, PressureMaxMSL: 1012,
				UVIndex: 4, WindSpeed: 10, Precipitation: 0.4,
				DaylightSeconds: 28800,
			},
			AirQuality:   &model.AirQuality{EuropeanAQI: 20, PM25: 10, Pollen: map[string]float64{"birch": 30}},
			SpaceWeather: &model.SpaceWeather{KpLatest: &model.KpIndex{Kp: 2}},
		}),
		obsAt(base.Add(20*time.Minute), &model.Conditions{
			Weather: &model.Weather{
				Temperature: 12, Humidity: 65, PressureMSL: 1015,
				UVIndex: 6, WindSpeed: 20, Precipitation: 1.2,
			},
			AirQuality:   &model.AirQuality{EuropeanAQI: 30, PM25: 20, Pollen: map[string]float64{"grass": 50}},
			SpaceWeather: &model.SpaceWeather{IPG: &model.IPGStatus{Magnetic: model.IPGField{Kp: 4}}},
		}),
		obsAt(base.Add(70*time.Minute), &model.Conditions{
			Weather: &model.Weather{
				Temperature: 14, Humidity: 70, PressureMSL: 1020,
				TempMin: 9, PressureMinMSL: 1009,
				UVIndex: 2, WindSpeed: 15, Precipitation: 0.6,
			},
			AirQuality: &model.AirQuality{EuropeanAQI: 40, PM25: 30},
		}),
	}

	r := aggregateDay(7, "2026-12-08", obs)

	if r.UserID != 7 || r.LocalDay != "2026-12-08" || r.NObs != 3 {
		t.Fatalf("keys: got user=%d day=%s n=%d", r.UserID, r.LocalDay, r.NObs)
	}
	checks := map[string][2]float64{
		"temp_mean":     {r.TempMean, 12},
		"temp_min":      {r.TempMin, 9},
		"temp_max":      {r.TempMax, 15},
		"pressure_mean": {r.PressureMean, 1015},
		"pressure_min":  {r.PressureMin, 1009},
		"pressure_max":  {r.PressureMax, 1020},
		"humidity_mean": {r.HumidityMean, 65},
		"uv_max":        {r.UVMax, 6},
		"wind_max":      {r.WindMax, 20},
		"precip_sum":    {r.PrecipSum, 1.0}, // 1.2 в тот же час не считалась
		"eaqi_mean":     {r.EAQIMean, 30},
		"pm25_mean":     {r.PM25Mean, 20},
		"pollen_max":    {r.PollenMax, 50},
		"kp_max":        {r.KpMax, 4},
		"daylight_h":    {r.DaylightH, 8},
	}
	for name, c := range checks {
		if c[0] != c[1] {
			t.Errorf("%s: got %v, want %v", name, c[0], c[1])
		}
	}
	if r.DayIndex == nil || *r.DayIndex != 79 {
		t.Errorf("day_index: got %v, want *79", r.DayIndex)
	}
}

// TestAggregateDayEmpty — день без снапшотов: нули и никакого индекса.
func TestAggregateDayEmpty(t *testing.T) {
	r := aggregateDay(7, "2026-12-08", nil)
	if r.NObs != 0 || r.DayIndex != nil || r.TempMean != 0 {
		t.Fatalf("empty day: n=%d idx=%v temp=%v", r.NObs, r.DayIndex, r.TempMean)
	}
}

// TestAggregateDayCorruptPayload — битый JSON не рушит агрегат и не
// порождает индекс: строка учтена в n_obs, но ни один блок не прочитан.
func TestAggregateDayCorruptPayload(t *testing.T) {
	obs := []store.Observation{{
		ObservedAt: time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC),
		Payload:    []byte(`{"weather":`),
	}}
	r := aggregateDay(7, "2026-12-08", obs)
	if r.NObs != 1 {
		t.Fatalf("n_obs: got %d, want 1 (строка учтена)", r.NObs)
	}
	if r.DayIndex != nil {
		t.Fatalf("day_index: got %v, want nil (ни один блок не разобран)", *r.DayIndex)
	}
}

// TestAggregateDayNoWeather — день только с качеством воздуха: агрегаты
// по воздуху есть, но day_index нет — без погодного блока индекс насчитал
// бы выдуманные штрафы за «нулевое» давление и мороз.
func TestAggregateDayNoWeather(t *testing.T) {
	obs := []store.Observation{obsAt(
		time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC),
		&model.Conditions{AirQuality: &model.AirQuality{EuropeanAQI: 40, PM25: 10}},
	)}
	r := aggregateDay(7, "2026-12-08", obs)
	if r.EAQIMean != 40 || r.PM25Mean != 10 {
		t.Fatalf("air aggregates: eaqi=%v pm25=%v", r.EAQIMean, r.PM25Mean)
	}
	if r.DayIndex != nil {
		t.Fatalf("day_index: got %v, want nil (нет погодного блока)", *r.DayIndex)
	}
}

// TestGroupByLocalDay — снапшоты делятся по календарным дням в таймзоне
// пользователя, а не по UTC: 21:30Z — ещё вчерашний вечер в Риге,
// 23:30Z — уже завтра.
func TestGroupByLocalDay(t *testing.T) {
	loc := userLocation("Europe/Riga") // декабрь: UTC+2
	obs := []store.Observation{
		obsAt(time.Date(2026, 12, 8, 21, 30, 0, 0, time.UTC), &model.Conditions{}),
		obsAt(time.Date(2026, 12, 8, 23, 30, 0, 0, time.UTC), &model.Conditions{}),
	}

	byDay := groupByLocalDay(obs, loc)
	if len(byDay) != 2 || len(byDay["2026-12-08"]) != 1 || len(byDay["2026-12-09"]) != 1 {
		t.Fatalf("Riga days: %s", dayKeys(byDay))
	}

	byDayUTC := groupByLocalDay(obs, time.UTC)
	if len(byDayUTC) != 1 || len(byDayUTC["2026-12-08"]) != 2 {
		t.Fatalf("UTC days: %s", dayKeys(byDayUTC))
	}
}

func dayKeys(m map[string][]store.Observation) string {
	keys := ""
	for k, v := range m {
		keys += k + ":" + string(rune('0'+len(v))) + " "
	}
	return keys
}

// TestRollupEqual — пропуск неизменённых дней: равенство по всем полям.
func TestRollupEqual(t *testing.T) {
	idx := 79
	a := store.DayRollup{
		UserID: 7, LocalDay: "2026-12-08", NObs: 72,
		TempMean: 12, TempMin: 9, TempMax: 15,
		PressureMean: 1015, PressureMin: 1009, PressureMax: 1020,
		HumidityMean: 65, UVMax: 6, WindMax: 20, PrecipSum: 1,
		EAQIMean: 30, PM25Mean: 20, PollenMax: 50, KpMax: 4, DaylightH: 8,
		DayIndex: &idx,
	}
	b := a
	if !rollupEqual(a, b) {
		t.Fatal("identical rollups must be equal")
	}

	mut := func(f func(*store.DayRollup)) {
		c := a
		f(&c)
		if rollupEqual(a, c) {
			t.Fatal("mutated rollup must not be equal")
		}
	}
	mut(func(c *store.DayRollup) { c.NObs = 71 })
	mut(func(c *store.DayRollup) { c.TempMin = 9.5 })
	mut(func(c *store.DayRollup) { c.PrecipSum = 1.1 })
	mut(func(c *store.DayRollup) { c.DayIndex = nil })
	mut(func(c *store.DayRollup) { other := 81; c.DayIndex = &other })
}

func TestRollupDailyInputs(t *testing.T) {
	c := &model.Conditions{Weather: &model.Weather{Temperature: 16, PressureMSL: 1013, DaylightSeconds: 36000, Humidity: 55, HumidityMean: 80, WindMax: 45, UVMax: 9, PrecipSum: 5}, AirQuality: &model.AirQuality{DayEAQI: 60, DayPM25: 45, DayPollenMax: 70}}
	now := time.Now()
	r := aggregateDay(1, "2026-12-01", []store.Observation{obsAt(now, c), obsAt(now.Add(time.Hour), c)})
	// 100 - 2 - 7.5 - 4 - 6 - 15 = 65.5
	if r.DayIndex == nil || *r.DayIndex != 66 || r.PrecipSum != 5 {
		t.Fatalf("got %v, want 66, rollup %+v", dayIndexFromRollup(&r, nil, false, nil, 0), r)
	}
}

func TestRollupExposure(t *testing.T) {
	feels, sun := -5., 0.
	c := &model.Conditions{Weather: &model.Weather{Temperature: 2, Humidity: 94, WindSpeed: 29, PrecipSum: 5, PressureMSL: 1013, DaylightSeconds: 36000, Exposure: &model.Exposure{Apparent: &feels, Sunshine: &sun, RainHours: 12}}}
	r := aggregateDay(1, "2026-12-01", []store.Observation{obsAt(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), c)})
	if r.DayIndex == nil || *r.DayIndex != 56 {
		t.Fatalf("expected 56 after history rounding: %+v", r)
	}
}

func TestStormDailyMaximum(t *testing.T) {
	day := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	var obs []store.Observation
	for i, g := range []int{0, 3, 3, 1} {
		obs = append(obs, obsAt(day.Add(time.Duration(i)*time.Hour), &model.Conditions{Weather: &model.Weather{Temperature: 20}, SpaceWeather: &model.SpaceWeather{Scales: &model.NOAAScales{Magnetic: g}}}))
	}
	r := aggregateDay(7, "2026-12-08", obs)
	if r.DayIndex == nil || *r.DayIndex != 97 {
		t.Fatal(r.DayIndex)
	}
}
