package features

import (
	"testing"
	"time"

	"psp/internal/model"
)

func TestPollenSamples(t *testing.T) {
	var a Accumulator
	a.Add(&model.Conditions{AirQuality: &model.AirQuality{Pollen: map[string]float64{"daily_sum": 51}}})
	if len(a.Values()) != 3 || a.Values()["pollen"] != 51 {
		t.Fatal(a.Values())
	}
	a.Add(&model.Conditions{AirQuality: &model.AirQuality{Pollen: map[string]float64{"birch": 16}, PollenPeaks: map[string]float64{"grass": 0, "birch": 32}}})
	a.Add(&model.Conditions{AirQuality: &model.AirQuality{Pollen: map[string]float64{"birch": 8}}})
	v := a.Values()
	if v["pollen_birch"] != 32 || v["pollen"] != 51 {
		t.Fatal(v)
	}
	if _, ok := v["pollen_grass"]; !ok {
		t.Fatal("missing measured zero")
	}
	if _, ok := v["pollen_alder"]; ok {
		t.Fatal("imputed a missing species")
	}
	if _, ok := Forecast(&model.ForecastDay{AQForecast: &model.AQForecast{}})["pollen"]; ok {
		t.Fatal("imputed missing pollen")
	}
}

func TestSharedPredictors(t *testing.T) {
	var a Accumulator
	exposure := &model.Exposure{Pressure: [4]float64{1, 2, 3, 4}, PressureKnown: true, RainHours: 5}
	peaks := map[string]float64{"alder": 7, "ragweed": 0}
	idx := &model.DayIndex{Score: 75}
	a.Add(&model.Conditions{Weather: &model.Weather{TempMin: 0, TempMax: 12, PressureMinMSL: 1010, PressureMaxMSL: 1020, HumidityMean: 77, DaylightKnown: true, Exposure: exposure}, AirQuality: &model.AirQuality{PollenPeaks: peaks, DayPollenMax: 7}, DayIndex: idx})
	f := Forecast(&model.ForecastDay{ForecastWeather: &model.ForecastWeather{TempMin: 0, TempMax: 12, PressureMinMSL: 1010, PressureMaxMSL: 1020, HumidityMean: 77, DaylightKnown: true, Exposure: exposure}, AQForecast: &model.AQForecast{PollenPeaks: peaks, PollenSum: 7}, DayIndex: idx})
	if f["temp_mean"] != 6 || f["pressure_range"] != 10 || f["pressure_change_24h"] != 4 || f["pollen_alder"] != 7 {
		t.Fatal(f)
	}
	for k, x := range f {
		if y, ok := a.Values()[k]; !ok || x != y {
			t.Fatal(k, x, y)
		}
	}
}

func TestIndependentSourcesAndNoPersonalData(t *testing.T) {
	var a Accumulator
	for _, x := range []float64{4, 2} {
		a.Add(&model.Conditions{
			FetchedAt: time.Now(), AirQuality: &model.AirQuality{Ozone: x},
			SpaceWeather: &model.SpaceWeather{Xray: &model.SolarFlux{Flux: x}, Scales: &model.NOAAScales{Radiation: int(x)}, Flares: &model.SolarFlares{Count: 3}},
			StationAQ:    &model.StationAQ{Values: map[string]float64{"pm10": x, "user_id": 99}},
			Fires:        &model.Fires{MaxFRP: x}, Seismic: &model.Seismic{Events: []model.QuakeEvent{{DistanceKm: x}}},
			Personal: &model.Personal{PersonalDayIndex: 95, MlDelta: 12},
			Location: &model.Location{Latitude: 13, Longitude: 14},
		})
	}
	v := a.Values()
	for k, want := range map[string]float64{"ozone": 3, "xray_flux": 3, "radiation_s": 4, "flare_count_24h": 3, "station_pm10": 3, "fire_frp": 4, "quake_distance_km": 2} {
		if v[k] != want {
			t.Fatal(k, v)
		}
	}
	for _, k := range []string{"latitude", "longitude", "station_user_id", "personal_day_index", "ml_delta", "day_index", "pollen", "temp_mean"} {
		if _, ok := v[k]; ok {
			t.Fatal(k, v)
		}
	}
}
