package source

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

func TestHourlyAirMissingSamples(t *testing.T) {
	var h struct{ HourlyAir }
	if err := json.Unmarshal([]byte(`{"time":["2026-01-01T01:00","2026-01-01T02:00","2026-01-01T03:00","2026-01-02T00:00"],"european_aqi":[80,null,0,100],"pm2_5":[null,60],"ozone":[0,null,40],"alder_pollen":[null,0,null],"grass_pollen":[4,8],"birch_pollen":[6,1]}`), &h); err != nil {
		t.Fatal(err)
	}
	days, order := h.days()
	a := days["2026-01-01"]
	if n, ok := a.PollenPeaks["alder"]; !ok || n != 0 || len(a.PollenPeaks) != 3 || a.PollenPeaks["grass"] != 8 || a.PollenPeaks["birch"] != 6 || days["2026-01-02"].PollenPeaks != nil {
		t.Fatal(days)
	}
	if len(order) != 2 || order[0] != a.Date || a.EAQI != 40 || a.PM25 != 60 || a.AirMeans["ozone"] != 20 || len(a.AirMeans) != 3 || a.Pollen != 10 || days["2026-01-02"].EAQI != 100 {
		t.Fatal(days, order)
	}
}

func TestLiveFeatureAir(t *testing.T) {
	if os.Getenv("PSP_TEST_LIVE_AIR") != "1" {
		t.Skip("live HTTP")
	}
	c := NewClient(12 * time.Second)
	current, err := c.FetchAirQuality(t.Context(), 55.75, 37.62)
	if err != nil {
		t.Fatal(err)
	}
	forecast, err := c.FetchAQForecast(t.Context(), 55.75, 37.62)
	if err != nil {
		t.Fatal(err)
	}
	past, err := c.FetchPastAQDays(t.Context(), 55.75, 37.62, 2)
	if err != nil || len(past) == 0 {
		t.Fatal(past, err)
	}
	for _, data := range []map[string]float64{current.AirMeans, forecast.AirMeans, past[0].AirMeans} {
		if _, ok := data["ozone"]; !ok {
			t.Fatal(data)
		}
	}
	t.Log("pollutant means and pollen species", len(current.AirMeans), len(current.PollenPeaks), len(forecast.AirMeans), len(forecast.PollenPeaks), len(past[0].AirMeans), len(past[0].PollenPeaks))
}
