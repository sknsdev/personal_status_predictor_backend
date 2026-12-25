package source

import (
	"math"
	"sort"
	"time"

	"psp/internal/model"
)

const (
	planningHorizon    = 48 * time.Hour
	planningMinScore   = 55.0
	planningMinHours   = 2
	planningMaxHours   = 4
	planningMaxWindows = 3
)

// planningHour — нормализованная точка почасового прогноза. Поля-указатели:
// nil означает пропуск у источника, а не ноль.
type planningHour struct {
	Time                 time.Time
	ApparentTempC        *float64
	WindSpeedKmh         *float64
	WindGustKmh          *float64
	CloudCoverPct        *float64
	PrecipitationMm      *float64
	PrecipProbabilityPct *float64
	UVIndex              *float64
	VisibilityM          *float64
	WeatherCode          *int
	SnowfallCm           *float64
}

type planningField struct {
	code string
	has  func(planningHour) bool
}

var planningFields = []planningField{
	{"hourly_apparent_temperature", func(h planningHour) bool { return h.ApparentTempC != nil }},
	{"hourly_wind_speed_10m", func(h planningHour) bool { return h.WindSpeedKmh != nil }},
	{"hourly_wind_gusts_10m", func(h planningHour) bool { return h.WindGustKmh != nil }},
	{"hourly_precipitation_probability", func(h planningHour) bool { return h.PrecipProbabilityPct != nil }},
	{"hourly_precipitation", func(h planningHour) bool { return h.PrecipitationMm != nil }},
	{"hourly_uv_index", func(h planningHour) bool { return h.UVIndex != nil }},
	{"hourly_cloud_cover", func(h planningHour) bool { return h.CloudCoverPct != nil }},
	{"hourly_weather_code", func(h planningHour) bool { return h.WeatherCode != nil }},
	{"hourly_snowfall", func(h planningHour) bool { return h.SnowfallCm != nil }},
	{"hourly_visibility", func(h planningHour) bool { return h.VisibilityM != nil }},
}

var planningReasonsOrder = []string{
	"comfortable_temperature", "calm_wind", "dry", "low_uv", "low_cloud", "good_visibility",
}

var planningCautionsOrder = []string{
	"hot", "cold", "windy", "gusty", "rain_likely", "high_uv", "snow",
}

type scoringHour struct {
	planningHour
	Score    float64
	Reasons  []string
	Cautions []string
	Missing  []string
}

func planningHoursFromHourly(h hourlyWeather, loc *time.Location) []planningHour {
	out := make([]planningHour, 0, len(h.Time))
	for i, ts := range h.Time {
		t, err := time.ParseInLocation("2006-01-02T15:04", ts, loc)
		if err != nil {
			continue
		}
		out = append(out, planningHour{
			Time:                 t,
			ApparentTempC:        atPtr(h.Feels, i),
			WindSpeedKmh:         atPtr(h.Wind, i),
			WindGustKmh:          atPtr(h.Gust, i),
			CloudCoverPct:        atPtr(h.Cloud, i),
			PrecipitationMm:      atPtr(h.Rain, i),
			PrecipProbabilityPct: atPtr(h.PrecipProb, i),
			UVIndex:              atPtr(h.UV, i),
			VisibilityM:          atPtr(h.Visibility, i),
			WeatherCode:          intPtr(h.Code, i),
			SnowfallCm:           atPtr(h.Snow, i),
		})
	}
	return out
}

// trimPlanningHours оставляет точки в окне [from, to] (с запасом на текущий час).
func trimPlanningHours(hours []planningHour, from, to time.Time) []planningHour {
	if len(hours) == 0 {
		return nil
	}
	start := from.Truncate(time.Hour)
	out := make([]planningHour, 0, len(hours))
	for _, h := range hours {
		if h.Time.Before(start) || h.Time.After(to) {
			continue
		}
		out = append(out, h)
	}
	return out
}

func buildPlanningWindows(hours []planningHour, loc *time.Location, now time.Time, timezone string, updatedAt *time.Time) *model.PlanningWindows {
	if loc == nil {
		loc = time.UTC
	}
	if timezone == "" {
		timezone = loc.String()
	}
	out := &model.PlanningWindows{
		GeneratedAt:             now.UTC(),
		Timezone:                timezone,
		Source:                  "open-meteo",
		HourlyForecastUpdatedAt: updatedAt,
		DataQuality:             model.PlanningDataQuality{Status: "complete", Missing: []string{}},
		Windows:                 []model.PlanningWindow{},
	}
	nowLocal := now.In(loc)
	horizonEnd := nowLocal.Add(planningHorizon)

	selected := make([]planningHour, 0, len(hours))
	for _, h := range hours {
		t := h.Time.In(loc)
		if t.Before(nowLocal) || t.After(horizonEnd) {
			continue
		}
		if t.Hour() < 7 || t.Hour() >= 22 {
			continue
		}
		h.Time = t
		selected = append(selected, h)
	}
	sort.SliceStable(selected, func(i, j int) bool { return selected[i].Time.Before(selected[j].Time) })

	if len(selected) == 0 {
		out.DataQuality.Status = "limited"
		for _, f := range planningFields {
			out.DataQuality.Missing = append(out.DataQuality.Missing, f.code)
		}
		return out
	}

	scored := make([]scoringHour, 0, len(selected))
	missingSet := make(map[string]bool)
	for _, h := range selected {
		sh := scorePlanningHour(h)
		scored = append(scored, sh)
		for _, code := range sh.Missing {
			missingSet[code] = true
		}
	}

	coreMissing := true
	for _, f := range planningFields {
		if f.code != "hourly_apparent_temperature" {
			continue
		}
		for _, h := range selected {
			if f.has(h) {
				coreMissing = false
				break
			}
		}
	}
	windMissing := true
	for _, h := range selected {
		if h.WindSpeedKmh != nil {
			windMissing = false
			break
		}
	}

	switch {
	case len(scored) < planningMinHours || coreMissing || windMissing:
		out.DataQuality.Status = "limited"
	case len(missingSet) > 0:
		out.DataQuality.Status = "partial"
	default:
		out.DataQuality.Status = "complete"
	}
	out.DataQuality.Missing = orderedPlanningCodes(missingSet)
	if out.DataQuality.Missing == nil {
		out.DataQuality.Missing = []string{}
	}

	var runs [][]scoringHour
	var current []scoringHour
	flush := func() {
		if len(current) >= planningMinHours {
			runs = append(runs, current)
		}
		current = nil
	}
	for _, sh := range scored {
		if sh.Score < planningMinScore {
			flush()
			continue
		}
		if len(current) > 0 && !sh.Time.Equal(current[len(current)-1].Time.Add(time.Hour)) {
			flush()
		}
		current = append(current, sh)
	}
	flush()

	var windows []model.PlanningWindow
	for _, run := range runs {
		if len(windows) >= planningMaxWindows {
			break
		}
		appendRunWindows(run, &windows)
	}
	sort.SliceStable(windows, func(i, j int) bool { return windows[i].Start.Before(windows[j].Start) })
	if len(windows) > planningMaxWindows {
		windows = windows[:planningMaxWindows]
	}
	if windows != nil {
		out.Windows = windows
	}
	return out
}

func appendRunWindows(run []scoringHour, out *[]model.PlanningWindow) {
	if len(*out) >= planningMaxWindows || len(run) < planningMinHours {
		return
	}
	if len(run) <= planningMaxHours {
		*out = append(*out, makePlanningWindow(run))
		return
	}
	bestStart, bestLen := 0, planningMaxHours
	bestAvg := -1.0
	for length := planningMinHours; length <= planningMaxHours && length <= len(run); length++ {
		for i := 0; i+length <= len(run); i++ {
			avg := windowScore(run[i : i+length])
			if avg > bestAvg+1e-9 || (math.Abs(avg-bestAvg) <= 1e-9 && length > bestLen) {
				bestStart, bestLen, bestAvg = i, length, avg
			}
		}
	}
	*out = append(*out, makePlanningWindow(run[bestStart:bestStart+bestLen]))
	if len(*out) >= planningMaxWindows {
		return
	}
	if bestStart >= planningMinHours {
		appendRunWindows(run[:bestStart], out)
	}
	if remaining := run[bestStart+bestLen:]; len(remaining) >= planningMinHours {
		appendRunWindows(remaining, out)
	}
}

func windowScore(run []scoringHour) float64 {
	if len(run) == 0 {
		return 0
	}
	var sum float64
	for _, h := range run {
		sum += h.Score
	}
	return sum / float64(len(run))
}

func makePlanningWindow(run []scoringHour) model.PlanningWindow {
	w := model.PlanningWindow{
		Start:    run[0].Time,
		End:      run[len(run)-1].Time.Add(time.Hour),
		Hours:    len(run),
		Score:    roundPlanning(runAverage(run)),
		Reasons:  []string{},
		Cautions: []string{},
		Missing:  []string{},
	}
	reasonSet, cautionSet, missingSet := make(map[string]bool), make(map[string]bool), make(map[string]bool)
	for _, h := range run {
		for _, r := range h.Reasons {
			reasonSet[r] = true
		}
		for _, c := range h.Cautions {
			cautionSet[c] = true
		}
		for _, m := range h.Missing {
			missingSet[m] = true
		}
	}
	w.Reasons = filterOrdered(reasonSet, planningReasonsOrder)
	w.Cautions = filterOrdered(cautionSet, planningCautionsOrder)
	w.Missing = orderedPlanningCodes(missingSet)

	w.Metrics = model.PlanningMetrics{
		ApparentTempC:        meanMetric(run, func(h scoringHour) *float64 { return h.ApparentTempC }),
		WindKmh:              meanMetric(run, func(h scoringHour) *float64 { return h.WindSpeedKmh }),
		GustKmh:              maxMetric(run, func(h scoringHour) *float64 { return h.WindGustKmh }),
		PrecipProbabilityPct: maxMetric(run, func(h scoringHour) *float64 { return h.PrecipProbabilityPct }),
		PrecipitationMm:      sumMetric(run, func(h scoringHour) *float64 { return h.PrecipitationMm }),
		UVIndex:              maxMetric(run, func(h scoringHour) *float64 { return h.UVIndex }),
	}
	return w
}

func runAverage(run []scoringHour) float64 { return windowScore(run) }

func meanMetric(run []scoringHour, get func(scoringHour) *float64) *float64 {
	var sum float64
	var n int
	for _, h := range run {
		if v := get(h); v != nil {
			sum += *v
			n++
		}
	}
	if n == 0 {
		return nil
	}
	v := roundPlanning(sum / float64(n))
	return &v
}

func maxMetric(run []scoringHour, get func(scoringHour) *float64) *float64 {
	var best float64
	var ok bool
	for _, h := range run {
		if v := get(h); v != nil && (!ok || *v > best) {
			best, ok = *v, true
		}
	}
	if !ok {
		return nil
	}
	v := roundPlanning(best)
	return &v
}

func sumMetric(run []scoringHour, get func(scoringHour) *float64) *float64 {
	var sum float64
	var ok bool
	for _, h := range run {
		if v := get(h); v != nil {
			sum += *v
			ok = true
		}
	}
	if !ok {
		return nil
	}
	v := roundPlanning(sum)
	return &v
}

func scorePlanningHour(h planningHour) scoringHour {
	score := 100.0
	reasons := make(map[string]bool)
	cautions := make(map[string]bool)
	missing := make([]string, 0, len(planningFields))
	for _, f := range planningFields {
		if !f.has(h) {
			missing = append(missing, f.code)
		}
	}

	if h.ApparentTempC != nil {
		t := *h.ApparentTempC
		switch {
		case t < 16:
			score -= math.Min(50, (16-t)*4)
			cautions["cold"] = true
		case t > 24:
			score -= math.Min(50, (t-24)*4)
			cautions["hot"] = true
		default:
			reasons["comfortable_temperature"] = true
		}
	}
	if h.WindSpeedKmh != nil {
		w := *h.WindSpeedKmh
		if w <= 15 {
			reasons["calm_wind"] = true
		}
		if w > 18 {
			score -= math.Min(30, (w-18)*1.2)
		}
		if w > 20 {
			cautions["windy"] = true
		}
	}
	if h.WindGustKmh != nil {
		g := *h.WindGustKmh
		if g > 30 {
			score -= math.Min(25, (g-30)*0.8)
		}
		if g > 35 {
			cautions["gusty"] = true
		}
	}
	rainLikely := false
	if h.PrecipProbabilityPct != nil {
		p := *h.PrecipProbabilityPct
		if p > 20 {
			score -= math.Min(35, (p-20)*0.5)
		}
		if p >= 50 {
			rainLikely = true
		}
	}
	if h.PrecipitationMm != nil {
		mm := *h.PrecipitationMm
		if mm > 0.1 {
			score -= math.Min(30, mm*6)
		}
		if mm >= 1 {
			rainLikely = true
		}
	}
	if h.UVIndex != nil {
		uv := *h.UVIndex
		if uv <= 3 {
			reasons["low_uv"] = true
		}
		if uv > 6 {
			score -= math.Min(25, (uv-6)*4)
		}
		if uv >= 6 {
			cautions["high_uv"] = true
		}
	}
	if h.CloudCoverPct != nil {
		c := *h.CloudCoverPct
		if c <= 40 {
			reasons["low_cloud"] = true
		}
		if c > 70 {
			score -= math.Min(15, (c-70)*0.3)
		}
	}
	if h.VisibilityM != nil && *h.VisibilityM < 4000 {
		score -= math.Min(15, (4000-*h.VisibilityM)/200)
	}
	snowPenalty := 0.0
	if h.SnowfallCm != nil && *h.SnowfallCm > 0 {
		snowPenalty = math.Max(snowPenalty, math.Min(30, *h.SnowfallCm*5))
	}
	if h.WeatherCode != nil {
		code := *h.WeatherCode
		if isSnowCode(code) {
			snowPenalty = math.Max(snowPenalty, 18)
		}
		if isRainCode(code) {
			rainLikely = true
			score -= 8
		}
	}
	if snowPenalty > 0 {
		score -= snowPenalty
		cautions["snow"] = true
	}
	if rainLikely {
		cautions["rain_likely"] = true
	} else if h.PrecipitationMm != nil && h.PrecipProbabilityPct != nil &&
		*h.PrecipitationMm < 0.1 && *h.PrecipProbabilityPct <= 20 && !cautions["snow"] {
		reasons["dry"] = true
	}
	if h.VisibilityM != nil && *h.VisibilityM >= 10000 && !rainLikely && !cautions["snow"] {
		reasons["good_visibility"] = true
	}

	score = roundPlanning(clamp(score, 0, 100))
	return scoringHour{
		planningHour: h,
		Score:        score,
		Reasons:      filterOrdered(reasons, planningReasonsOrder),
		Cautions:     filterOrdered(cautions, planningCautionsOrder),
		Missing:      missing,
	}
}

func isSnowCode(code int) bool {
	return (code >= 71 && code <= 77) || code == 85 || code == 86
}

func isRainCode(code int) bool {
	return (code >= 51 && code <= 67) || (code >= 80 && code <= 82) || (code >= 95 && code <= 99)
}

func roundPlanning(v float64) float64 {
	return math.Round(v*10) / 10
}

func filterOrdered(set map[string]bool, order []string) []string {
	out := make([]string, 0, len(set))
	for _, code := range order {
		if set[code] {
			out = append(out, code)
		}
	}
	return out
}

func orderedPlanningCodes(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for _, f := range planningFields {
		if set[f.code] {
			out = append(out, f.code)
		}
	}
	for code := range set {
		if code == "hourly_forecast" {
			out = append(out, code)
		}
	}
	if len(out) == 0 {
		return []string{}
	}
	return out
}
