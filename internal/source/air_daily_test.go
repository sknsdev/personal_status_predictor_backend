package source

import (
	"encoding/json"
	"testing"
)

func TestHourlyAirMissingSamples(t *testing.T) {
	var h struct{ HourlyAir }
	if err := json.Unmarshal([]byte(`{"time":["2026-01-01T01:00","2026-01-01T02:00","2026-01-01T03:00","2026-01-02T00:00"],"european_aqi":[80,null,0,100],"pm2_5":[null,60],"grass_pollen":[4,8],"birch_pollen":[6,1]}`), &h); err != nil {
		t.Fatal(err)
	}
	days, order := h.days()
	a := days["2026-01-01"]
	if len(order) != 2 || order[0] != a.Date || a.EAQI != 40 || a.PM25 != 60 || a.Pollen != 10 || days["2026-01-02"].EAQI != 100 {
		t.Fatal(days, order)
	}
}
