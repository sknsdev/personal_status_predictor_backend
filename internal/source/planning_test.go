package source

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"psp/internal/config"
)

var errTestOffline = errors.New("offline fixture")

func testForecastConfig() config.Config {
	return config.Config{
		HTTPTimeout: time.Second,
		GridStep:    0.1,
		ForecastTTL: time.Hour,
		GlobalTTL:   time.Minute,
		ClimateTTL:  time.Hour,
	}
}

func jsonResponse(payload any) (*http.Response, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
}

func pf(v float64) *float64 { return &v }
func pi(v int) *int         { return &v }

func planningHourAt(t time.Time, temp, wind, gust, cloud, precip, prob, uv, vis float64, code int, snow float64) planningHour {
	return planningHour{
		Time:                 t,
		ApparentTempC:        pf(temp),
		WindSpeedKmh:         pf(wind),
		WindGustKmh:          pf(gust),
		CloudCoverPct:        pf(cloud),
		PrecipitationMm:      pf(precip),
		PrecipProbabilityPct: pf(prob),
		UVIndex:              pf(uv),
		VisibilityM:          pf(vis),
		WeatherCode:          pi(code),
		SnowfallCm:           pf(snow),
	}
}

func comfortableHour(t time.Time) planningHour {
	return planningHourAt(t, 20, 8, 15, 20, 0, 5, 2, 20000, 0, 0)
}

func TestPlanningWindowsGroupsDaytimeHours(t *testing.T) {
	loc := time.FixedZone("UTC+3", 3*3600)
	now := time.Date(2026, 6, 15, 7, 0, 0, 0, loc)
	var hours []planningHour
	hours = append(hours, comfortableHour(now.Add(-2*time.Hour))) // до 07:00 — не окно
	hours = append(hours, comfortableHour(now))                   // 07
	hours = append(hours, comfortableHour(now.Add(time.Hour)))    // 08
	hours = append(hours, comfortableHour(now.Add(2*time.Hour)))  // 09
	hours = append(hours, planningHourAt(now.Add(3*time.Hour), 36, 8, 15, 20, 0, 5, 2, 20000, 0, 0))
	hours = append(hours, comfortableHour(now.Add(4*time.Hour))) // 11
	hours = append(hours, comfortableHour(now.Add(5*time.Hour))) // 12
	// 22:00 и позже не рассматриваем.
	hours = append(hours, comfortableHour(time.Date(2026, 6, 15, 22, 0, 0, 0, loc)))
	updated := now.UTC().Add(-10 * time.Minute)
	pw := buildPlanningWindows(hours, loc, now, "UTC+3", &updated)
	if pw.Source != "open-meteo" || pw.Timezone != "UTC+3" || !pw.GeneratedAt.Equal(now.UTC()) {
		t.Fatalf("unexpected envelope: %+v", pw)
	}
	if pw.HourlyForecastUpdatedAt == nil || !pw.HourlyForecastUpdatedAt.Equal(updated) {
		t.Fatalf("updated_at: %v", pw.HourlyForecastUpdatedAt)
	}
	if pw.DataQuality.Status != "complete" || len(pw.DataQuality.Missing) != 0 {
		t.Fatalf("quality: %+v", pw.DataQuality)
	}
	if len(pw.Windows) != 2 {
		t.Fatalf("expected two windows, got %d: %+v", len(pw.Windows), pw.Windows)
	}
	first, second := pw.Windows[0], pw.Windows[1]
	if first.Start.Hour() != 7 || first.End.Hour() != 10 || first.Hours != 3 {
		t.Fatalf("first window: %+v", first)
	}
	if !strings.Contains(first.Start.Format(time.RFC3339), "+03:00") || !strings.Contains(first.End.Format(time.RFC3339), "+03:00") {
		t.Fatalf("window timestamps must carry local offset: %v %v", first.Start, first.End)
	}
	if first.Score < 90 || len(first.Reasons) == 0 || len(first.Cautions) != 0 {
		t.Fatalf("first window quality: %+v", first)
	}
	for _, reason := range []string{"comfortable_temperature", "calm_wind", "dry", "low_uv", "low_cloud", "good_visibility"} {
		if !containsString(first.Reasons, reason) {
			t.Errorf("missing reason %s in %v", reason, first.Reasons)
		}
	}
	if first.Metrics.ApparentTempC == nil || *first.Metrics.ApparentTempC != 20 ||
		first.Metrics.WindKmh == nil || *first.Metrics.WindKmh != 8 ||
		first.Metrics.GustKmh == nil || *first.Metrics.GustKmh != 15 ||
		first.Metrics.PrecipProbabilityPct == nil || *first.Metrics.PrecipProbabilityPct != 5 ||
		first.Metrics.PrecipitationMm == nil || *first.Metrics.PrecipitationMm != 0 ||
		first.Metrics.UVIndex == nil || *first.Metrics.UVIndex != 2 {
		t.Fatalf("metrics: %+v", first.Metrics)
	}
	if second.Start.Hour() != 11 || second.Hours != 2 {
		t.Fatalf("second window: %+v", second)
	}
	if first.Start.After(second.Start) || !first.End.Before(second.Start) && !first.End.Equal(second.Start) {
		t.Fatalf("windows must be chronological and non-overlapping: %+v %+v", first, second)
	}
	raw, err := json.Marshal(pw)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"generated_at"`, `"data_quality"`, `"windows"`, `"reasons"`, `"metrics"`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("json missing %s: %s", want, raw)
		}
	}
	if strings.Contains(string(raw), `"missing":null`) || strings.Contains(string(raw), `"windows":null`) {
		t.Fatalf("arrays must not be null: %s", raw)
	}
}

func containsString(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func TestPlanningWindowsLongRunPrefersWarmWindowsUpToFourHours(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 6, 15, 7, 0, 0, 0, loc)
	var hours []planningHour
	// 07 — ветрено, 08..11 — идеально, 12..13 — умеренный ветер.
	hours = append(hours, planningHourAt(now, 20, 25, 15, 20, 0, 5, 2, 20000, 0, 0))
	for i := 1; i <= 4; i++ {
		hours = append(hours, comfortableHour(now.Add(time.Duration(i)*time.Hour)))
	}
	for i := 5; i <= 6; i++ {
		hours = append(hours, planningHourAt(now.Add(time.Duration(i)*time.Hour), 20, 22, 15, 20, 0, 5, 2, 20000, 0, 0))
	}
	pw := buildPlanningWindows(hours, loc, now, "UTC", nil)
	if len(pw.Windows) < 2 {
		t.Fatalf("expected best subwindow plus leftover, got %+v", pw.Windows)
	}
	best := pw.Windows[0]
	if best.Start.Hour() != 8 || best.Hours != 4 || best.Score != 100 {
		t.Fatalf("best 4h subwindow: %+v", best)
	}
	if best.End.Sub(best.Start) != 4*time.Hour {
		t.Fatalf("end-start mismatch: %+v", best)
	}
	next := pw.Windows[1]
	if next.Start.Hour() != 12 || next.Hours != 2 || next.Score >= 100 || next.Score < 55 {
		t.Fatalf("leftover window: %+v", next)
	}
}

func TestPlanningWindowsMissingFieldsAreNotZero(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 6, 15, 7, 0, 0, 0, loc)
	withRain := comfortableHour(now)
	withRain.PrecipProbabilityPct = pf(100)

	missingProb := comfortableHour(now)
	missingProb.PrecipProbabilityPct = nil
	missingProb.CloudCoverPct = nil

	pwMissing := buildPlanningWindows([]planningHour{missingProb, func() planningHour {
		h := comfortableHour(now.Add(time.Hour))
		h.PrecipProbabilityPct = nil
		h.CloudCoverPct = nil
		return h
	}()}, loc, now, "UTC", nil)
	if pwMissing.DataQuality.Status != "partial" {
		t.Fatalf("expected partial quality, got %+v", pwMissing.DataQuality)
	}
	for _, code := range []string{"hourly_precipitation_probability", "hourly_cloud_cover"} {
		if !containsString(pwMissing.DataQuality.Missing, code) {
			t.Errorf("data_quality.missing lacks %s: %v", code, pwMissing.DataQuality.Missing)
		}
	}
	if len(pwMissing.Windows) != 1 {
		t.Fatalf("expected one window, got %+v", pwMissing.Windows)
	}
	w := pwMissing.Windows[0]
	for _, code := range []string{"hourly_precipitation_probability", "hourly_cloud_cover"} {
		if !containsString(w.Missing, code) {
			t.Errorf("window.missing lacks %s: %v", code, w.Missing)
		}
	}
	if w.Metrics.PrecipProbabilityPct != nil {
		t.Fatalf("missing probability must not be reported as zero: %+v", w.Metrics.PrecipProbabilityPct)
	}
	if containsString(w.Reasons, "dry") {
		t.Fatalf("dry must not be claimed without precipitation probability: %v", w.Reasons)
	}
	raw, _ := json.Marshal(w)
	if strings.Contains(string(raw), "precip_probability_pct") {
		t.Fatalf("missing metric key should be omitted: %s", raw)
	}
	// 100% вероятность дождя должна штрафоваться, а пропуск — нет.
	scoreMissing := scorePlanningHour(missingProb).Score
	scoreRain := scorePlanningHour(withRain).Score
	if !(scoreMissing > scoreRain) {
		t.Fatalf("missing precipitation probability was penalized: missing=%v rain=%v", scoreMissing, scoreRain)
	}
}

func TestPlanningWindowsLimitedWithoutCoreFieldsOrForecast(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 6, 15, 7, 0, 0, 0, loc)
	h := comfortableHour(now)
	h.ApparentTempC = nil
	second := comfortableHour(now.Add(time.Hour))
	second.ApparentTempC = nil
	noTemp := buildPlanningWindows([]planningHour{h, second}, loc, now, "UTC", nil)
	if noTemp.DataQuality.Status != "limited" || !containsString(noTemp.DataQuality.Missing, "hourly_apparent_temperature") {
		t.Fatalf("expected limited without apparent temperature: %+v", noTemp.DataQuality)
	}
	empty := buildPlanningWindows(nil, loc, now, "UTC", nil)
	if empty.DataQuality.Status != "limited" || len(empty.Windows) != 0 || empty.Windows == nil {
		t.Fatalf("empty forecast: %+v", empty)
	}
	if len(empty.DataQuality.Missing) == 0 || !containsString(empty.DataQuality.Missing, "hourly_apparent_temperature") {
		t.Fatalf("empty forecast must list missing hourly fields: %+v", empty.DataQuality)
	}
	raw, _ := json.Marshal(empty)
	if !strings.Contains(string(raw), `"windows":[]`) || !strings.Contains(string(raw), `"missing":[`) {
		t.Fatalf("empty arrays must serialize as []: %s", raw)
	}
}

func TestPlanningWindowsCautionsAndHorizon(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, loc)
	hot := planningHourAt(now.Add(time.Hour), 35, 30, 45, 85, 2, 70, 9, 2500, 71, 1)
	sc := scorePlanningHour(hot)
	for _, caution := range []string{"hot", "windy", "gusty", "rain_likely", "high_uv", "snow"} {
		if !containsString(sc.Cautions, caution) {
			t.Errorf("missing caution %s: %v", caution, sc.Cautions)
		}
	}
	if sc.Score >= 55 {
		t.Fatalf("severe hour must be unsuitable: %v", sc.Score)
	}
	cold := comfortableHour(now.Add(time.Hour))
	cold.ApparentTempC = pf(-5)
	if s := scorePlanningHour(cold); !containsString(s.Cautions, "cold") || s.Score != 50 {
		t.Fatalf("cold scoring: %+v", s)
	}
	// Просроченный или выходящий за +48ч час не попадает в окна.
	past := comfortableHour(now.Add(-time.Hour))
	future := comfortableHour(now.Add(49 * time.Hour))
	pw := buildPlanningWindows([]planningHour{past, future, comfortableHour(now.Add(time.Hour)), comfortableHour(now.Add(2 * time.Hour))}, loc, now, "UTC", nil)
	if len(pw.Windows) != 1 || pw.Windows[0].Start.Hour() != 13 || pw.Windows[0].Hours != 2 {
		t.Fatalf("horizon filtering: %+v", pw.Windows)
	}
}

func TestPlanningWindowsMaxThreeChronological(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 6, 15, 7, 0, 0, 0, loc)
	var hours []planningHour
	// Четыре раздельных подходящих отрезка по 2 часа (разрывы плохими часами).
	for run := 0; run < 4; run++ {
		start := now.Add(time.Duration(run*4) * time.Hour)
		hours = append(hours, comfortableHour(start), comfortableHour(start.Add(time.Hour)))
		if run < 3 {
			hours = append(hours, planningHourAt(start.Add(2*time.Hour), 40, 8, 15, 80, 2, 80, 9, 1000, 65, 0))
			hours = append(hours, planningHourAt(start.Add(3*time.Hour), 40, 8, 15, 80, 2, 80, 9, 1000, 65, 0))
		}
	}
	pw := buildPlanningWindows(hours, loc, now, "UTC", nil)
	if len(pw.Windows) != 3 {
		t.Fatalf("expected at most 3 windows, got %d: %+v", len(pw.Windows), pw.Windows)
	}
	for i := 1; i < len(pw.Windows); i++ {
		if !pw.Windows[i-1].Start.Before(pw.Windows[i].Start) {
			t.Fatalf("windows not chronological: %+v", pw.Windows)
		}
	}
	if pw.Windows[0].Start.Hour() != 7 || pw.Windows[1].Start.Hour() != 11 || pw.Windows[2].Start.Hour() != 15 {
		t.Fatalf("expected earliest chronological windows: %+v", pw.Windows)
	}
	if math.IsNaN(pw.Windows[0].Score) {
		t.Fatal("nan score")
	}
}

func TestPlanningWindowsFromCachedForecastRefresh(t *testing.T) {
	const offset = 3 * 3600
	loc := time.FixedZone("Test/Zone", offset)
	nowLocal := time.Now().In(loc)
	dateToday := nowLocal.Format(time.DateOnly)
	dates := make([]string, planningDays+1)
	for i := range dates {
		dates[i] = nowLocal.AddDate(0, 0, i).Format(time.DateOnly)
	}

	start := nowLocal.Truncate(time.Hour)
	n := 60
	times := make([]string, 0, n)
	temps := make([]float64, 0, n)
	feels := make([]float64, 0, n)
	press := make([]float64, 0, n)
	gusts := make([]float64, 0, n)
	clouds := make([]float64, 0, n)
	rains := make([]float64, 0, n)
	vis := make([]float64, 0, n)
	sun := make([]float64, 0, n)
	winds := make([]float64, 0, n)
	probs := make([]float64, 0, n)
	codes := make([]int, 0, n)
	snows := make([]float64, 0, n)
	uvs := make([]float64, 0, n)
	for i := 0; i < n; i++ {
		ts := start.Add(time.Duration(i) * time.Hour)
		times = append(times, ts.Format("2006-01-02T15:04"))
		temps = append(temps, 20)
		feels = append(feels, 20)
		press = append(press, 1013)
		gusts = append(gusts, 15)
		clouds = append(clouds, 20)
		rains = append(rains, 0)
		vis = append(vis, 20000)
		sun = append(sun, 3600)
		winds = append(winds, 8)
		probs = append(probs, 5)
		codes = append(codes, 0)
		snows = append(snows, 0)
		uvs = append(uvs, 2)
	}
	var forecastRequests atomic.Int32
	a := NewAggregator(testForecastConfig())
	a.client.http.Transport = weatherTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "api.open-meteo.com":
			forecastRequests.Add(1)
			payload := map[string]any{
				"timezone": "Test/Zone", "utc_offset_seconds": offset,
				"hourly": map[string]any{
					"time": times, "temperature_2m": temps, "apparent_temperature": feels,
					"pressure_msl": press, "wind_gusts_10m": gusts, "cloud_cover": clouds,
					"precipitation": rains, "visibility": vis, "sunshine_duration": sun,
					"wind_speed_10m": winds, "precipitation_probability": probs,
					"weather_code": codes, "snowfall": snows, "uv_index": uvs,
				},
				"daily": map[string]any{
					"time": dates, "temperature_2m_max": fillFloats(len(dates), 25),
					"temperature_2m_min": fillFloats(len(dates), 15),
				},
			}
			return jsonResponse(payload)
		default:
			return nil, errTestOffline
		}
	})
	f, week, pw, err := a.WeeklyForecastWithPlanning(t.Context(), 55.75, 37.62)
	if err != nil {
		t.Fatal(err)
	}
	if f == nil || len(week) != planningDays || pw == nil {
		t.Fatalf("unexpected forecast: f=%v week=%d pw=%v", f, len(week), pw)
	}
	if pw.Source != "open-meteo" || pw.Timezone != "Test/Zone" {
		t.Fatalf("planning envelope: %+v", pw)
	}
	if len(pw.Windows) == 0 || len(pw.Windows) > planningMaxWindows {
		t.Fatalf("expected 1..3 windows, got %+v", pw.Windows)
	}
	for _, w := range pw.Windows {
		if w.Hours < 2 || w.Hours > 4 || int(w.End.Sub(w.Start)/time.Hour) != w.Hours {
			t.Fatalf("window duration: %+v", w)
		}
		localStart := w.Start.In(loc)
		if localStart.Hour() < 7 || localStart.Hour() >= 22 {
			t.Fatalf("window starts outside daytime: %+v", w)
		}
	}
	if got := forecastRequests.Load(); got != 3 {
		t.Fatalf("expected one set of model requests (3), got %d", got)
	}
	// Повторный вызов (и /planning-windows, и /forecast) использует кэш.
	again, err := a.PlanningWindows(t.Context(), 55.75, 37.62)
	if err != nil || again == nil || len(again.Windows) == 0 {
		t.Fatalf("cached planning windows: %v %v", again, err)
	}
	if _, _, err := a.WeeklyForecast(t.Context(), 55.75, 37.62); err != nil {
		t.Fatal(err)
	}
	if got := forecastRequests.Load(); got != 3 {
		t.Fatalf("planning windows must reuse the cached forecast week, requests=%d", got)
	}
	if dateToday == "" {
		t.Fatal("sanity")
	}
}

func fillFloats(n int, v float64) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = v
	}
	return out
}

// TestPlanningWindowsJSONShape фиксирует имена полей контракта.
func TestPlanningWindowsJSONShape(t *testing.T) {
	loc := time.FixedZone("Europe/Moscow", 3*3600)
	now := time.Date(2026, 12, 25, 8, 0, 0, 0, loc)
	pw := buildPlanningWindows([]planningHour{comfortableHour(now), comfortableHour(now.Add(time.Hour))}, loc, now, "Europe/Moscow", nil)
	raw, err := json.Marshal(pw)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["generated_at"] == nil || decoded["timezone"] != "Europe/Moscow" || decoded["source"] != "open-meteo" {
		t.Fatalf("envelope keys: %s", raw)
	}
	dq := decoded["data_quality"].(map[string]any)
	if dq["status"] != "complete" || dq["missing"] == nil {
		t.Fatalf("data_quality shape: %s", raw)
	}
	windows := decoded["windows"].([]any)
	if len(windows) != 1 {
		t.Fatalf("windows: %s", raw)
	}
	w := windows[0].(map[string]any)
	for _, key := range []string{"start", "end", "hours", "score", "reasons", "cautions", "missing", "metrics"} {
		if _, ok := w[key]; !ok {
			t.Errorf("window missing key %s: %s", key, raw)
		}
	}
	metrics := w["metrics"].(map[string]any)
	for _, key := range []string{"apparent_temp_c", "wind_kmh", "gust_kmh", "precip_probability_pct", "precipitation_mm", "uv_index"} {
		if _, ok := metrics[key]; !ok {
			t.Errorf("metrics missing key %s: %s", key, raw)
		}
	}
	if !strings.Contains(string(raw), `"start":"2026-12-25T08:00:00+03:00"`) {
		t.Fatalf("start must be local RFC3339 with offset: %s", raw)
	}
}
