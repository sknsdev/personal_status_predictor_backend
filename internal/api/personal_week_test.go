package api

import (
	"encoding/json"
	"testing"
	"time"
	_ "time/tzdata"

	"psp/internal/model"
	"psp/internal/store"
	"psp/internal/wellbeing"
)

func levelOnlyPersonalModel() *wellbeing.ResidualModel {
	return &wellbeing.ResidualModel{
		N:         10,
		Trust:     1,
		LevelOnly: true,
		LevelHistory: []wellbeing.ResidualPair{{
			Day: "2026-01-05", Submitted: "2026-01-05", Index: 60, Resid: 10,
		}},
	}
}

func forecastDetail(date string) *model.ForecastDay {
	return &model.ForecastDay{
		ForecastWeather: &model.ForecastWeather{
			Date: date, TempMin: 10, TempMax: 20,
			PressureMinMSL: 1000, PressureMaxMSL: 1020,
			HumidityMean: 55, UVMax: 2, WindMax: 12, PrecipSum: 1,
		},
		AQForecast: &model.AQForecast{Date: date, EAQI: 30, PM25: 12, PollenSum: 5},
		KpAssumed:  2, KpSource: "forecast",
	}
}

func TestAttachWeekPersonalUsesDisplayedIndex(t *testing.T) {
	u := &model.User{ID: 1, Timezone: "UTC"}
	ml := levelOnlyPersonalModel()
	week := []model.WeeklyForecastDay{
		{Date: "2026-01-10", DayIndex: &model.DayIndex{Score: 60, Coverage: 100}},
		{
			Date:     "2026-01-11",
			DayIndex: &model.DayIndex{Score: 80, Coverage: 100},
			Plan:     &model.PlanningIndex{DayIndex: &model.DayIndex{Score: 50, Coverage: 100}},
		},
		{Date: "2026-01-12", DayIndex: &model.DayIndex{Score: 70, Coverage: 100}},
		{Date: "2026-01-13", DayIndex: &model.DayIndex{Score: 65, Coverage: 100}},
	}
	details := []*model.ForecastDay{
		forecastDetail("2026-01-10"),
		forecastDetail("2026-01-11"),
		nil,
		forecastDetail("2026-01-13"),
	}
	attachWeekPersonal(u, week, details, ml)

	for _, i := range []int{0, 1, 3} {
		if week[i].PersonalDayIndex == nil {
			t.Fatalf("week[%d] has no personal index", i)
		}
		if *week[i].PersonalDayIndex != 70 {
			t.Errorf("week[%d].personal = %v, want 70", i, *week[i].PersonalDayIndex)
		}
	}
	if week[2].PersonalDayIndex != nil {
		t.Errorf("week without detailed forecast must omit personal index: %v", *week[2].PersonalDayIndex)
	}

	// Without birth date or residual history there is nothing personal to add.
	noweek := []model.WeeklyForecastDay{{Date: "2026-01-10", DayIndex: &model.DayIndex{Score: 60, Coverage: 100}}}
	attachWeekPersonal(&model.User{ID: 2}, noweek, details[:1], &wellbeing.ResidualModel{})
	if noweek[0].PersonalDayIndex != nil {
		t.Fatalf("personal index without personal data = %v", *noweek[0].PersonalDayIndex)
	}
}

func TestBuildPreviousDaysSnapshotRollupAndFallback(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	dates := []string{"2026-01-09", "2026-01-10"}
	obs := func(at time.Time, c *model.Conditions) store.Observation {
		b, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		return store.Observation{ObservedAt: at, Payload: b}
	}
	weather := &model.Weather{Temperature: 10, TempMax: 15, TempMin: 5, PressureMSL: 1010, Humidity: 60}
	score := func(v float64, band string) *model.DayIndex {
		return &model.DayIndex{Score: v, Band: band, Coverage: 100, Factors: []model.IndexFactor{}}
	}
	day9 := time.Date(2026, 1, 9, 12, 0, 0, 0, loc)
	rows := []store.Observation{
		obs(day9, &model.Conditions{Weather: weather, DayIndex: score(55, "fair")}),
		obs(day9.Add(8*time.Hour), &model.Conditions{Weather: weather, DayIndex: score(61, "normal")}),
		obs(day9.Add(10*time.Hour), &model.Conditions{Weather: weather, Personal: &model.Personal{PersonalDayIndex: 44}}),
	}
	rollupIndex := 65
	rollups := []store.DayRollup{{
		LocalDay: "2026-01-10", DayIndex: &rollupIndex,
		TempMean: 12, PressureMean: 1012, PressureMin: 1008, PressureMax: 1016,
		HumidityMean: 55, UVMax: 2, WindMax: 10, PrecipSum: 1, EAQIMean: 25, PM25Mean: 10, PollenMax: 5, KpMax: 2,
	}}

	u := &model.User{ID: 1, Timezone: "Europe/Moscow"}
	got := buildPreviousDays(u, levelOnlyPersonalModel(), loc, dates, rows, rollups)
	if len(got) != 2 || got[0].Date != dates[0] || got[1].Date != dates[1] {
		t.Fatalf("dates = %+v", got)
	}
	// The last snapshot with a day index wins; a later snapshot lacking the
	// index does not replace it.
	if got[0].DayIndex == nil || got[0].DayIndex.Score != 61 || got[0].DayIndex.Band != "good" {
		t.Fatalf("previous day index = %+v, want score 61 / band good", got[0].DayIndex)
	}
	if got[0].PersonalDayIndex == nil || *got[0].PersonalDayIndex != 70 {
		t.Fatalf("previous personal = %v, want 70", got[0].PersonalDayIndex)
	}
	// The day before yesterday falls back to the daily rollup when no usable
	// snapshot exists.
	if got[1].DayIndex == nil || got[1].DayIndex.Score != 65 || got[1].DayIndex.Band != "good" {
		t.Fatalf("rollup day index = %+v", got[1].DayIndex)
	}
	if got[1].PersonalDayIndex == nil || *got[1].PersonalDayIndex != 70 {
		t.Fatalf("rollup personal = %v, want 70", got[1].PersonalDayIndex)
	}

	// Stored personal value remains a fallback when no current personal data
	// exists, and missing days still return their date entries.
	stored := buildPreviousDays(&model.User{ID: 2, Timezone: "Europe/Moscow"}, nil, loc, dates, rows, nil)
	if len(stored) != 2 || stored[0].DayIndex == nil || stored[0].PersonalDayIndex == nil || *stored[0].PersonalDayIndex != 44 {
		t.Fatalf("stored fallback = %+v", stored)
	}
	if stored[1].Date != dates[1] || stored[1].DayIndex != nil || stored[1].PersonalDayIndex != nil {
		t.Fatalf("empty previous day = %+v", stored[1])
	}
}

func TestBuildPreviousDaysReclassifiesOnlyValidNumericScore(t *testing.T) {
	loc := time.UTC
	dates := []string{"2026-01-09", "2026-01-10"}
	obs := []store.Observation{
		{ObservedAt: time.Date(2026, 1, 9, 12, 0, 0, 0, loc), Payload: []byte(`{"day_index":{"score":null,"band":"fair","coverage":85}}`)},
		{ObservedAt: time.Date(2026, 1, 10, 12, 0, 0, 0, loc), Payload: []byte(`{"day_index":{"score":0,"band":"fair","coverage":85}}`)},
	}
	got := buildPreviousDays(&model.User{ID: 1, Timezone: "UTC"}, nil, loc, dates, obs, nil)
	if len(got) != 2 || got[0].DayIndex == nil || got[0].DayIndex.Band != "fair" {
		t.Fatalf("null score snapshot must preserve band: %+v", got)
	}
	if got[1].DayIndex == nil || got[1].DayIndex.Band != "extreme" {
		t.Fatalf("real zero score must be reclassified: %+v", got[1].DayIndex)
	}
}

func TestBandForScore(t *testing.T) {
	cases := map[float64]string{
		0: "extreme", 9.9: "extreme", 10: "very_poor", 19.9: "very_poor",
		20: "poor", 29.9: "poor", 30: "adverse", 39.9: "adverse",
		40: "fair", 44.9: "fair", 45: "normal", 50: "normal", 54.9: "normal",
		55: "good", 69.9: "good", 70: "very_good", 84.9: "very_good",
		85: "excellent", 95: "excellent",
	}
	for score, want := range cases {
		if got := wellbeing.BandForScore(score); got != want {
			t.Errorf("BandForScore(%v) = %q, want %q", score, got, want)
		}
	}
}
