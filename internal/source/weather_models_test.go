package source

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"psp/internal/model"
	"psp/internal/wellbeing"
)

type weatherTransport func(*http.Request) (*http.Response, error)

func (fn weatherTransport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestWeatherModelFallback(t *testing.T) {
	c := NewClient(time.Second)
	date := time.Now().UTC().AddDate(0, 0, 1).Format(time.DateOnly)
	c.http.Transport = weatherTransport(func(r *http.Request) (*http.Response, error) {
		temp := "null"
		switch r.URL.Query().Get("models") {
		case "ecmwf_ifs":
			temp = "0"
		case "icon_global":
			return nil, fmt.Errorf("offline")
		}
		body := fmt.Sprintf(`{"current":{"time":"2026-01-01T10:00","temperature_2m":%s},"daily":{"time":["%s"],"temperature_2m_min":[%s],"temperature_2m_max":[0]}}`, temp, date, temp)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	w, err := c.FetchWeather(t.Context(), 0, 0)
	if err != nil || w.WeatherModel != "ecmwf_ifs" || w.Temperature != 0 {
		t.Fatal(w, err)
	}
	f, err := c.FetchWeatherForecast(t.Context(), 0, 0)
	if err != nil || f.WeatherModel != "ecmwf_ifs" || f.TempMin != 0 {
		t.Fatal(f, err)
	}
}

func TestModelScores(t *testing.T) {
	temp := 20.
	base := &model.ForecastWeather{Date: "2026-12-20", WeatherModel: bestMatch, TempMin: 18, TempMax: 22, DaylightKnown: true, DaylightSeconds: 43200, PressureMinMSL: 1013, PressureMaxMSL: 1013, UVMax: 10, Exposure: &model.Exposure{Apparent: &temp, PressureKnown: true, FogHours: 4}}
	f := &model.ForecastDay{ForecastWeather: base}
	f.DayIndex = wellbeing.ForecastDayIndex(f, nil)
	other := *base
	other.WeatherModel = "icon_global"
	other.UVMax = 0
	other.Exposure = &model.Exposure{Apparent: &temp, PressureKnown: true}
	wrong := other
	wrong.Date = "2026-12-19"
	wrong.WeatherModel = "ecmwf_ifs"
	compareModels(f, []*model.ForecastWeather{nil, &other, &wrong}, nil)
	if len(f.ModelScores) != 2 || f.ModelSpread == nil || *f.ModelSpread != 0 || other.Exposure.FogHours != 0 {
		t.Fatal(f.ModelScores)
	}
	hot := 40.
	other.Exposure.Apparent = &hot
	compareModels(f, []*model.ForecastWeather{&other}, nil)
	if f.ModelSpread == nil || *f.ModelSpread < 10 || f.DayIndex.Score != f.ModelScores[bestMatch] {
		t.Fatal(f.ModelScores)
	}
}

func TestLiveModels(t *testing.T) {
	if os.Getenv("PSP_TEST_LIVE_MODELS") != "1" {
		t.Skip("live HTTP")
	}
	c := NewClient(10 * time.Second)
	ctx := context.Background()
	for _, name := range weatherModels {
		w, err := c.openmeteoModel(ctx, 55.75, 37.62, name)
		if err != nil {
			t.Error(err)
			continue
		}
		t.Log(name, w.Time, w.Temperature)
	}
	w, others, err := c.weatherForecasts(ctx, 55.75, 37.62)
	if err != nil {
		t.Fatal(err)
	}
	f := &model.ForecastDay{ForecastWeather: w}
	f.DayIndex = wellbeing.ForecastDayIndex(f, nil)
	compareModels(f, others, nil)
	t.Log(w.Date, f.ModelScores)
	if len(f.ModelScores) != 3 {
		t.Fatal("incomplete model comparison")
	}
}
