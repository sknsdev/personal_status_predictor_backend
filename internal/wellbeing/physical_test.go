package wellbeing

import (
	"psp/internal/model"
	"reflect"
	"testing"
	"time"
)

func TestColdWetDay(t *testing.T) {
	feels, sun := -5., 0.
	c := &model.Conditions{Weather: &model.Weather{Temperature: 2, Humidity: 94, WindSpeed: 29, PrecipSum: 5, PressureMSL: 1013, DaylightSeconds: 36000, Exposure: &model.Exposure{Apparent: &feels, Sunshine: &sun, RainHours: 12}}}
	di := DayQualityIndex(c)
	t.Logf("cold wet day: %.1f %+v", di.Score, di.Factors)
	if di.Score != 56.3 || di.Band != "good" || di.Band != BandForScore(di.Score) {
		t.Fatal(di)
	}
	before := FeaturesFromConditions(c)
	c.Astro = &model.Astro{RetroCount: 5, StressAspects: 12}
	if !reflect.DeepEqual(before, FeaturesFromConditions(c)) {
		t.Fatal("astrology changed physical prediction")
	}
}

func TestPhysicalScenarios(t *testing.T) {
	// 5 температур × 4 варианта осадков × 4 порыва × 2 состояния воздуха.
	for _, temp := range []float64{-30, -5, 20, 32, 45} {
		for _, rain := range []float64{0, 2, 10, 50} {
			for _, aq := range []float64{10, 130} {
				last := 100.
				for _, gust := range []float64{10, 45, 75, 120} {
					e := &model.Exposure{Apparent: &temp, Gust: gust, RainHours: min(rain, 18), ChangeKnown: true}
					live := DayQualityIndex(&model.Conditions{Weather: &model.Weather{Temperature: temp, PressureMSL: 1013, DaylightSeconds: 43200, PrecipSum: rain, Exposure: e}, AirQuality: &model.AirQuality{EuropeanAQI: aq}})
					forecast := ForecastDayIndex(&model.ForecastDay{ForecastWeather: &model.ForecastWeather{TempMin: temp, TempMax: temp, PressureMinMSL: 1013, PressureMaxMSL: 1013, DaylightSeconds: 43200, PrecipSum: rain, Exposure: e}, AQForecast: &model.AQForecast{EAQI: aq}}, nil)
					if !reflect.DeepEqual(live, forecast) || live.Coverage != 100 || len(live.Components) != 6 || live.Score > last || live.Score < 0 {
						t.Fatal(live, forecast)
					}
					if (temp == 45 || aq == 130 || gust == 120) && live.Score > 61 {
						t.Fatal("extreme condition hidden", live)
					}
					last = live.Score
				}
			}
		}
	}
}
func TestPersistentPhysicalOffset(t *testing.T) {
	var pairs []ResidualPair
	for i := 0; i < 20; i++ {
		pairs = append(pairs, ResidualPair{X: []float64{1}, Resid: -48})
	}
	m := CalibrateResiduals(pairs, NormSet{})
	if d, conf := m.Adjust([]float64{1}); d > -47 || conf != "low" {
		t.Fatal(d, conf)
	}
}
func TestReplayNoFutureRatings(t *testing.T) {
	var samples []TrainSample
	for i := 0; i < 8; i++ {
		d := time.Date(2026, 1, 1+i, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
		samples = append(samples, TrainSample{Day: d, Submitted: d, X: []float64{1, 4}, Y: 80})
	}
	samples[5].Y = 20
	samples[5].Submitted = "2026-01-10"
	m := Replay(samples)
	if m.Days != 3 || m.BadDays != 1 || *m.Recall != 0 || *m.Miss != 1 || m.MAE != 20 || m.Bias != 20 || m.Baseline != 20 || m.Changes != 1 || *m.Direction != 0 || *m.Gain != 0 {
		t.Fatalf("%+v", m)
	}
	if Replay(samples[:5]) != nil {
		t.Fatal("insufficient data")
	}
}
