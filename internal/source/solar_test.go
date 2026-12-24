package source

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"psp/internal/model"
	"strings"
	"testing"
	"time"
)

func TestFluxUsesSecondaryForMissingPrimarySamples(t *testing.T) {
	c := NewClient(time.Second)
	var requested []string
	c.http.Transport = weatherTransport(func(r *http.Request) (*http.Response, error) {
		requested = append(requested, r.URL.Path)
		body := "[]"
		if strings.Contains(r.URL.Path, "/secondary/") {
			body = fmt.Sprintf(`[{"time_tag":%q,"energy":"0.1-0.8nm","flux":0.001}]`,
				time.Now().UTC().Add(-time.Minute).Format(time.RFC3339))
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	flux, err := c.fetchFlux(t.Context(), "xrays-1-day", "0.1-0.8nm")
	if err != nil || flux == nil || flux.Flux != 0.001 || len(requested) != 2 ||
		!strings.Contains(requested[0], "/primary/") || !strings.Contains(requested[1], "/secondary/") {
		t.Fatal(flux, err, requested)
	}
}

func TestSolarFlux(t *testing.T) {
	now := time.Now().UTC()
	zero, high := 0., 20.
	rows := []goesReading{
		{Time: now, Energy: "other", Flux: &high},
		{Time: now, Energy: "x", Flux: nil},
		{Time: now, Energy: "x", Flux: &zero},
		{Time: now.Add(-time.Hour), Energy: "x", Flux: &high},
		{Time: now.Add(-24 * time.Hour), Energy: "x", Flux: &high},
		{Time: now, Energy: "x", Flux: &high, Contaminated: true},
	}
	v, err := summarizeFlux(rows, "x", now)
	if err != nil || v.Samples != 2 || v.Flux != 0 || v.Peak != 20 {
		t.Fatal(v, err)
	}
	if _, err := summarizeFlux(rows, "x", now.Add(time.Hour)); err == nil {
		t.Fatal("stale series")
	}
}
func TestSolarFlares(t *testing.T) {
	now := time.Now().UTC()
	flare := func(age time.Duration, flux float64) model.SolarFlare {
		return model.SolarFlare{Begin: now.Add(-age - time.Minute), Peak: now.Add(-age), Class: "C1", Flux: flux}
	}
	f := summarizeFlares([]model.SolarFlare{flare(time.Hour, 1), flare(3*time.Hour, 2), flare(25*time.Hour, 3)}, now)
	if f.Count != 2 || f.Latest.Flux != 1 || f.Strongest.Flux != 2 {
		t.Fatal(f)
	}
}
func TestSolarScales(t *testing.T) {
	var rows map[string]scaleRow
	err := json.Unmarshal([]byte(`{"0":{"DateStamp":"2026-12-19","TimeStamp":"10:00:00","R":{"Scale":"0"},"S":{"Scale":"1"},"G":{"Scale":"3"}},"2":{"DateStamp":"2026-12-20","R":{"MinorProb":"5","MajorProb":"0"},"S":{"Prob":"10"},"G":{"Scale":"1"}}}`), &rows)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 19, 10, 5, 0, 0, time.UTC)
	v, err := parseScales(rows, now)
	if err != nil || v.Radiation != 1 || v.Magnetic != 3 || len(v.Outlook) != 1 || v.Outlook[0].Radiation != 10 {
		t.Fatal(v, err)
	}
	if _, err := parseScales(rows, now.Add(time.Hour)); err == nil {
		t.Fatal("stale scales")
	}
}
func TestLiveSolar(t *testing.T) {
	if os.Getenv("PSP_TEST_LIVE_SOLAR") != "1" {
		t.Skip("live HTTP")
	}
	a := &Aggregator{client: NewClient(10 * time.Second), sources: []runtimeSource{fluxSource(time.Minute, true), fluxSource(time.Minute, false), flareSource(time.Minute), scalesSource(time.Minute)}}
	m := a.Conditions(t.Context(), 0, 0)
	b, _ := json.Marshal(m.SpaceWeather)
	t.Log(string(b))
	v := m.SpaceWeather
	if len(m.Errors) > 0 || v == nil || v.Scales == nil || len(v.Scales.Outlook) != 3 || v.Protons == nil || v.Xray == nil || v.Flares == nil || m.DayIndex != nil {
		t.Fatalf("%v", m.Errors)
	}
}

func TestSolarPartialFailure(t *testing.T) {
	c := NewClient(time.Second)
	c.http.Transport = weatherTransport(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "xray-flares-7-day.json") {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("[]"))}, nil
		}
		return nil, io.ErrUnexpectedEOF
	})
	a := &Aggregator{client: c, sources: []runtimeSource{fluxSource(time.Minute, true), flareSource(time.Minute)}}
	m := a.Conditions(t.Context(), 0, 0)
	if m.Errors["goes_xray"] == "" || m.SpaceWeather == nil || m.SpaceWeather.Flares == nil || m.SpaceWeather.Xray != nil {
		t.Fatal(m)
	}
}

func TestKpLocalWindow(t *testing.T) {
	start := time.Date(2026, 12, 20, 0, 0, 0, 0, time.FixedZone("MSK", 3*3600))
	var rows []kpRow
	if err := json.Unmarshal([]byte(`[
 {"time_tag":"2026-12-19T21:00:00","observed":"predicted","kp":4.67,"noaa_scale":"G1"},
 {"time_tag":"2026-12-20T00:00:00Z","observed":"predicted","kp":1.33},
 {"time_tag":"2026-12-20T03:00:00","observed":"observed","kp":9},
 {"time_tag":"2026-12-20T21:00:00","observed":"predicted","kp":8}
 ]`), &rows); err != nil {
		t.Fatal(err)
	}
	v, err := kpWindow(rows, start, start.Add(24*time.Hour))
	if err != nil || v.mean != 3 || v.storm != 1 {
		t.Fatal(v, err)
	}
	if _, err := kpWindow(rows, start.Add(-24*time.Hour), start); err == nil {
		t.Fatal("out of window")
	}
}

func TestLiveStorm(t *testing.T) {
	if os.Getenv("PSP_TEST_LIVE_SOLAR") != "1" {
		t.Skip("live HTTP")
	}
	c := NewClient(10 * time.Second)
	loc, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().In(loc)
	start := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, loc)
	v, err := c.fetchKpWindow(t.Context(), start, start.AddDate(0, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	kp, err := c.FetchKp(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Log(start, v, kp)
}
