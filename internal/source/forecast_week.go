package source

import (
	"context"
	"errors"
	"math"
	"sync"
	"time"

	"psp/internal/astro"
	"psp/internal/metrics"
	"psp/internal/model"
	"psp/internal/wellbeing"
)

const (
	planningDays   = 7
	maxForecastAge = 6 * time.Hour
)

type forecastEntry struct {
	forecast *model.ForecastDay
	summary  model.WeeklyForecastDay
}

type forecastWeek struct {
	location        *time.Location
	timezone        string
	hourly          []planningHour
	hourlyUpdatedAt time.Time
	applePlanning   bool
	appleUntil      time.Time
	asOf            string
	days            [planningDays]forecastEntry
}

func (w *forecastWeek) valid(now time.Time) bool {
	if w.asOf != now.In(w.location).Format(time.DateOnly) {
		return false
	}
	if !w.appleUntil.IsZero() && !now.Before(w.appleUntil) {
		return false
	}
	for _, day := range w.days {
		if day.summary.Stale && now.Sub(*day.summary.UpdatedAt) >= maxForecastAge {
			return false
		}
	}
	return true
}

// Forecast returns tomorrow's detailed forecast.
func (a *Aggregator) Forecast(ctx context.Context, lat, lon float64) (*model.ForecastDay, error) {
	f, _, err := a.WeeklyForecast(ctx, lat, lon)
	return f, err
}

// WeeklyForecast returns the detailed tomorrow forecast and seven local dates
// starting tomorrow, all built from the same refresh.
func (a *Aggregator) WeeklyForecast(ctx context.Context, lat, lon float64) (*model.ForecastDay, []model.WeeklyForecastDay, error) {
	f, days, _, err := a.WeeklyForecastWithPlanning(ctx, lat, lon)
	return f, days, err
}

// WeeklyForecastWithPlanning returns tomorrow's forecast, the seven-day plan
// and the hourly planning windows built from the same cached forecast week.
func (a *Aggregator) WeeklyForecastWithPlanning(ctx context.Context, lat, lon float64) (*model.ForecastDay, []model.WeeklyForecastDay, *model.PlanningWindows, error) {
	tomorrow, days, _, planning, err := a.WeeklyForecastDetailsWithPlanning(ctx, lat, lon)
	return tomorrow, days, planning, err
}

// WeeklyForecastDetailsWithPlanning returns the seven-day plan together with
// the detailed forecast behind each weekly row (nil when that date has no
// current forecast). All values come from the same cached refresh.
func (a *Aggregator) WeeklyForecastDetailsWithPlanning(ctx context.Context, lat, lon float64) (*model.ForecastDay, []model.WeeklyForecastDay, []*model.ForecastDay, *model.PlanningWindows, error) {
	w, err := a.forecastWeekAt(ctx, lat, lon)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if w.days[0].forecast == nil {
		return nil, nil, nil, nil, errors.New("weather forecast unavailable for tomorrow")
	}
	days := make([]model.WeeklyForecastDay, len(w.days))
	details := make([]*model.ForecastDay, len(w.days))
	for i, day := range w.days {
		days[i] = day.summary
		if day.forecast == nil {
			continue
		}
		detail := *day.forecast
		details[i] = &detail
	}
	tomorrow := *w.days[0].forecast
	noon, err := time.ParseInLocation("2006-01-02T15:04", days[0].Date+"T12:00", w.location)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	tomorrow.Astro = astro.Compute(noon.UTC())
	details[0] = &tomorrow
	return &tomorrow, days, details, w.planning(time.Now()), nil
}

// PlanningWindows returns planning windows for the next 48h from the cached
// forecast week (same refresh as WeeklyForecast, no duplicate network calls).
func (a *Aggregator) PlanningWindows(ctx context.Context, lat, lon float64) (*model.PlanningWindows, error) {
	w, err := a.forecastWeekAt(ctx, lat, lon)
	if err != nil {
		return nil, err
	}
	return w.planning(time.Now()), nil
}

func (a *Aggregator) forecastWeekAt(ctx context.Context, lat, lon float64) (*forecastWeek, error) {
	key := a.gridKey(lat, lon)
	valid := func(w *forecastWeek) bool {
		return w.valid(time.Now())
	}
	refresh := func(ctx context.Context, previous *forecastWeek) (*forecastWeek, error) {
		return a.refreshForecastWeek(ctx, lat, lon, previous)
	}
	for {
		week, err := a.forecastCache.GetOrRefresh(ctx, key, valid, refresh)
		if err != nil {
			return nil, err
		}
		// A shared refresh started before midnight may complete after midnight.
		if week.valid(time.Now()) {
			return week, nil
		}
	}
}

func (w *forecastWeek) planning(now time.Time) *model.PlanningWindows {
	var updated *time.Time
	if !w.hourlyUpdatedAt.IsZero() {
		u := w.hourlyUpdatedAt
		updated = &u
	}
	planning := buildPlanningWindows(w.hourly, w.location, now, w.timezone, updated)
	if w.applePlanning {
		planning.Source = weatherKitModel
		planning.WeatherKitAttribution = appleAttribution()
	}
	return planning
}

func (a *Aggregator) refreshForecastWeek(ctx context.Context, lat, lon float64, previous *forecastWeek) (*forecastWeek, error) {
	var (
		wg     sync.WaitGroup
		series [len(weatherModels)]weatherSeries
		loc    *time.Location
		airLoc *time.Location
		errW   error
		air    map[string]*model.AQForecast
		kpRows []kpRow
		scales *model.NOAAScales
	)
	wg.Go(func() {
		series, loc, errW = a.client.weatherForecastSeries(ctx, lat, lon, planningDays+1)
	})
	wg.Go(func() {
		// CAMS serves at most seven dates including today.
		air, airLoc, _ = a.client.airForecastDays(ctx, lat, lon, planningDays)
	})
	wg.Go(func() {
		kpRows, _ = a.kpForecastCache.GetOrFetch(ctx, "kp_forecast", func(ctx context.Context) ([]kpRow, error) {
			rows, err := a.client.fetchKpRows(ctx)
			metrics.ObserveSource("kp_forecast", err)
			return rows, err
		})
	})
	if a.scales != nil {
		wg.Go(func() {
			scales, _ = a.scales.load(ctx, a, lat, lon)
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if loc == nil {
		if previous != nil {
			loc = previous.location
		} else if a.weatherKit != nil {
			loc = airLoc
			if loc == nil && a.weather != nil {
				if weather := a.weather.cache.LastValue(a.gridKey(lat, lon)); weather != nil && weather.Timezone != "" {
					loc, _ = time.LoadLocation(weather.Timezone)
				}
			}
		}
		if loc == nil {
			if errW == nil {
				errW = errors.New("weather forecast timezone unavailable")
			}
			return nil, errW
		}
	}

	now := time.Now().UTC()
	var apple weatherSeries
	bundle, _ := a.weatherKit.load(ctx, lat, lon, loc, false)
	if bundle != nil {
		now = time.Now().UTC()
		apple, _ = bundle.response.weatherSeries(now, loc.String())
	}
	local := now.In(loc)
	out := &forecastWeek{location: loc, asOf: local.Format(time.DateOnly)}
	normals := make(map[time.Month]*model.ClimateNormals)
	for i := range out.days {
		target := local.AddDate(0, 0, i+1)
		date := target.Format(time.DateOnly)
		old := previous.entry(date)
		if old.forecast != nil && old.forecast.ForecastWeather != nil && old.forecast.WeatherModel == weatherKitModel {
			// A prior Apple forecast may only contribute its derived plan.
			old.forecast = nil
		}
		w, alternatives := selectForecast(series, date)
		appleDay := apple.days[date]
		if appleDay != nil {
			if w == nil || (!comparableForecast(w) && comparableForecast(appleDay)) {
				w = appleDay
			} else {
				alternatives = append(alternatives, appleDay)
			}
		}
		var f *model.ForecastDay
		if w != nil {
			f = &model.ForecastDay{ForecastWeather: w, AQForecast: air[date]}
			from := time.Date(target.Year(), target.Month(), target.Day(), 0, 0, 0, 0, loc)
			if kp, err := kpWindow(kpRows, from, from.AddDate(0, 0, 1)); err == nil {
				f.KpAssumed = math.Round(kp.mean*100) / 100
				f.StormLevel = &kp.storm
				f.KpSource = "forecast"
			} else if i == 0 {
				a.persistKp(ctx, f)
			}
			if i == 0 {
				if scales != nil {
					f.SpaceForecast = scales.Outlook
				}
			}
			climate, ok := normals[target.Month()]
			if !ok {
				climate = a.climateFor(ctx, lat, lon, target.Month())
				normals[target.Month()] = climate
			}
			f.DayIndex = wellbeing.ForecastDayIndex(f, climate)
			compareModels(f, alternatives, climate)
			if _, used := f.ModelScores[weatherKitModel]; used {
				f.WeatherKitAttribution = appleAttribution()
				out.appleUntil = bundle.forecastUntil
			}
		}
		out.days[i] = nextForecastEntry(date, now, loc, f, old)
	}
	out.timezone = loc.String()
	var chosen *weatherSeries
	if w0 := out.days[0].forecast; w0 != nil && w0.ForecastWeather != nil {
		for i := range series {
			if series[i].model == w0.ForecastWeather.WeatherModel && len(series[i].hourly.Time) > 0 {
				chosen = &series[i]
				break
			}
		}
	}
	if chosen == nil {
		for i := range series {
			if len(series[i].hourly.Time) > 0 {
				chosen = &series[i]
				break
			}
		}
	}
	useAppleHours := chosen == nil
	if tomorrow := out.days[0].forecast; tomorrow != nil && tomorrow.WeatherModel == weatherKitModel {
		useAppleHours = true
	}
	if useAppleHours && bundle != nil {
		hours, _ := bundle.response.planningHours(loc.String())
		out.hourly = trimPlanningHours(hours, now, now.Add(planningHorizon))
		if len(out.hourly) > 0 {
			out.applePlanning = true
			out.appleUntil = bundle.forecastUntil
			out.hourlyUpdatedAt = bundle.fetched
		}
	}
	if !out.applePlanning && chosen != nil {
		if chosen.timezone != "" {
			out.timezone = chosen.timezone
		}
		out.hourlyUpdatedAt = chosen.hourlyUpdatedAt
		out.hourly = trimPlanningHours(planningHoursFromHourly(chosen.hourly, loc), now, now.Add(planningHorizon))
	} else if !out.applePlanning && previous != nil && !previous.applePlanning && len(previous.hourly) > 0 {
		out.timezone = previous.timezone
		out.hourlyUpdatedAt = previous.hourlyUpdatedAt
		out.hourly = previous.hourly
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (w *forecastWeek) entry(date string) forecastEntry {
	if w != nil {
		for _, day := range w.days {
			if day.summary.Date == date {
				return day
			}
		}
	}
	return forecastEntry{}
}

func (a *Aggregator) persistKp(ctx context.Context, f *model.ForecastDay) {
	kp, err := a.currentKp(ctx)
	if err == nil && kp != nil {
		f.KpAssumed = kp.Kp
	}
	f.KpSource = "persisted"
}

func nextForecastEntry(date string, now time.Time, loc *time.Location, f *model.ForecastDay, old forecastEntry) forecastEntry {
	if old.forecast != nil && now.Sub(*old.summary.UpdatedAt) < maxForecastAge {
		if f == nil || f.DayIndex.Coverage < old.forecast.DayIndex.Coverage ||
			(comparableForecast(old.forecast.ForecastWeather) && !comparableForecast(f.ForecastWeather)) ||
			lostAirInputs(old.forecast.AQForecast, f.AQForecast) ||
			(old.forecast.StormLevel != nil && f.StormLevel == nil) {
			old.summary.Stale = true
			return old
		}
	}
	result := forecastEntry{forecast: f, summary: model.WeeklyForecastDay{Date: date}}
	if f == nil {
		result.summary.Plan = old.summary.Plan
		if result.summary.Plan != nil {
			result.summary.WeatherKitAttribution = result.summary.Plan.WeatherKitAttribution
		}
		return result
	}
	result.summary.DayIndex = f.DayIndex
	result.summary.UpdatedAt = &now
	if len(f.ModelScores) > 1 {
		lo, hi := f.DayIndex.Score, f.DayIndex.Score
		for _, score := range f.ModelScores {
			lo, hi = min(lo, score), max(hi, score)
		}
		result.summary.ModelRange = &model.ForecastRange{Min: lo, Max: hi}
	}
	plan := old.summary.Plan
	if plan == nil || plan.UpdatedAt.In(loc).Format(time.DateOnly) != now.In(loc).Format(time.DateOnly) {
		plan = &model.PlanningIndex{DayIndex: f.DayIndex, ModelRange: result.summary.ModelRange, UpdatedAt: now, WeatherKitAttribution: f.WeatherKitAttribution}
	}
	result.summary.Plan = plan
	result.summary.WeatherKitAttribution = f.WeatherKitAttribution
	if result.summary.WeatherKitAttribution == nil {
		result.summary.WeatherKitAttribution = plan.WeatherKitAttribution
	}
	return result
}

func lostAirInputs(old, next *model.AQForecast) bool {
	if old == nil {
		return false
	}
	if next == nil {
		return true
	}
	for _, key := range []string{"eaqi", "pm25"} {
		_, had := old.AirMeans[key]
		_, has := next.AirMeans[key]
		if had && !has {
			return true
		}
	}
	return false
}
