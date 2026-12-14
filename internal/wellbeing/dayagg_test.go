package wellbeing

import (
	"math"
	"testing"

	"psp/internal/model"
)

func TestAggFromConditionsFull(t *testing.T) {
	c := &model.Conditions{
		Weather: &model.Weather{
			PressureMSL:     1000,
			PressureTrend3h: -3,
			Temperature:     -5,
			TempMin:         -8,
			TempMax:         -2,
			Humidity:        80,
			WindSpeed:       18,
			UVIndex:         1.5,
			Precipitation:    2,
		},
		AirQuality: &model.AirQuality{
			EuropeanAQI: 40,
			PM25:        22,
			Pollen:      map[string]float64{"alder": 12, "birch": 8},
		},
		SpaceWeather: &model.SpaceWeather{
			IPG:      &model.IPGStatus{Magnetic: model.IPGField{Kp: 3}},
			KpLatest: &model.KpIndex{Kp: 4.5},
		},
	}
	a := AggFromConditions(c)
	if a.PressureMSL != 1000 || a.PressureMin != 997 || a.PressureMax != 1003 {
		t.Fatalf("pressure: %+v", a)
	}
	if a.TempMean != -5 { // (−8 + −2)/2
		t.Fatalf("tempMean = %v", a.TempMean)
	}
	if a.Humidity != 80 || a.UV != 1.5 || a.Wind != 18 || a.Precip != 2 {
		t.Fatalf("weather fields: %+v", a)
	}
	if a.EAQI != 40 || a.PM25 != 22 || a.Pollen != 20 {
		t.Fatalf("air: %+v", a)
	}
	if a.Kp != 4.5 { // max(IPG 3, SWPC 4.5)
		t.Fatalf("kp = %v", a.Kp)
	}
}

func TestAggFromConditionsDayPressureRange(t *testing.T) {
	c := &model.Conditions{Weather: &model.Weather{
		PressureMSL: 1015, PressureMinMSL: 1011, PressureMaxMSL: 1020,
	}}
	a := AggFromConditions(c)
	if a.PressureMin != 1011 || a.PressureMax != 1020 {
		t.Fatalf("day range ignored: %+v", a)
	}
}

func TestAggFromConditionsNilSafety(t *testing.T) {
	a := AggFromConditions(nil)
	if a != (DayAgg{}) {
		t.Fatalf("nil must give zero agg: %+v", a)
	}
	a = AggFromConditions(&model.Conditions{})
	if a != (DayAgg{}) {
		t.Fatalf("empty must give zero agg: %+v", a)
	}
}

func TestAggFromForecastDay(t *testing.T) {
	f := &model.ForecastDay{
		ForecastWeather: &model.ForecastWeather{
			TempMax:        3,
			TempMin:        -1,
			PressureMaxMSL: 1018,
			PressureMinMSL: 1012,
			PrecipSum:      4,
			WindMax:        25,
			UVMax:          1,
		},
		AQForecast: &model.AQForecast{EAQI: 30, PM25: 18, PollenSum: 5},
		KpAssumed:  2,
	}
	a := AggFromForecastDay(f)
	if a.PressureMSL != 1015 || a.PressureMin != 1012 || a.PressureMax != 1018 {
		t.Fatalf("pressure: %+v", a)
	}
	if a.TempMean != 1 || a.UV != 1 || a.Wind != 25 || a.Precip != 4 {
		t.Fatalf("fields: %+v", a)
	}
	if a.EAQI != 30 || a.PM25 != 18 || a.Pollen != 5 || a.Kp != 2 {
		t.Fatalf("air/kp: %+v", a)
	}
	if a.Humidity != 50 {
		t.Fatalf("forecast humidity must be neutral 50: %v", a.Humidity)
	}
	if math.Abs(NormFeatures(a, NormSet{})[4]) > 1e-9 { // humidity_dev = 0
		t.Fatalf("humidity_dev must be 0 for forecast")
	}
}

func TestAggFromForecastDayNil(t *testing.T) {
	if a := AggFromForecastDay(nil); a != (DayAgg{}) {
		t.Fatalf("nil forecast: %+v", a)
	}
	if a := AggFromForecastDay(&model.ForecastDay{}); a.Humidity != 50 {
		t.Fatalf("humidity default: %+v", a)
	}
}
