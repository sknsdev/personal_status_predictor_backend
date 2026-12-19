package source

import (
	"math"
	"testing"
	"time"
)

func TestLocalExposure(t *testing.T) {
	var h hourlyWeather
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 72; i++ {
		h.Time = append(h.Time, start.Add(time.Duration(i)*time.Hour).Format("2006-01-02T15:04"))
		temp, feels, rain, gust, sun, vis, pressure := 10., -12., 0., 20., 0., 5000., 1000.+float64(i)/2
		if i >= 48 {
			temp = 2
			feels = -5
			if i < 60 {
				rain = 0.5
			}
			if i == 50 {
				gust = 80
				vis = 400
			}
			if i >= 58 && i < 61 {
				sun = 3600
			}
		}
		h.Temp = append(h.Temp, &temp)
		h.Feels = append(h.Feels, &feels)
		h.Rain = append(h.Rain, &rain)
		h.Gust = append(h.Gust, &gust)
		h.Visibility = append(h.Visibility, &vis)
		h.Sun = append(h.Sun, &sun)
		h.Pressure = append(h.Pressure, &pressure)
	}
	e := h.day("2026-01-03")
	if e == nil || *e.Night != 4 || *e.Apparent != -5 || e.TempChange != 8 || !e.ChangeKnown || e.PriorStress != 2 || e.Gust != 80 || e.RainHours != 12 || e.FogHours != 1 || *e.Sunshine != 3 || !e.PressureKnown || e.Pressure != [4]float64{1.5, 3, 6, 12} {
		t.Fatalf("%+v", e)
	}
	h.Sun[50] = nil
	h.Sun[51] = nil
	if h.day("2026-01-03").Sunshine != nil || h.day("2026-01-04") != nil {
		t.Fatal("missing data")
	}
	if math.Abs(*h.day("2026-01-02").Night-10) > 1e-8 {
		t.Fatal("night")
	}
}
