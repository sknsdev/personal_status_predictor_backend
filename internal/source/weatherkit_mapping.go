package source

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"psp/internal/model"
)

// weatherKitResponse is the subset of Apple's WeatherKit REST response used by
// PSP. Optional, region-dependent datasets stay raw so the API layer can pass
// them through without coupling the weather mapping to their full schemas.
type weatherKitResponse struct {
	CurrentWeather   *weatherKitCurrentWeather `json:"currentWeather,omitempty"`
	ForecastHourly   *weatherKitHourlyForecast `json:"forecastHourly,omitempty"`
	ForecastDaily    *weatherKitDailyForecast  `json:"forecastDaily,omitempty"`
	ForecastNextHour json.RawMessage           `json:"forecastNextHour,omitempty"`
	WeatherAlerts    json.RawMessage           `json:"weatherAlerts,omitempty"`
}

type weatherKitMetadata struct {
	Latitude       *float64  `json:"latitude,omitempty"`
	Longitude      *float64  `json:"longitude,omitempty"`
	Language       string    `json:"language,omitempty"`
	Timezone       string    `json:"timezone,omitempty"`
	ExpireTime     time.Time `json:"expireTime,omitempty"`
	ReadTime       time.Time `json:"readTime,omitempty"`
	SourceType     string    `json:"sourceType,omitempty"`
	AttributionURL string    `json:"attributionURL,omitempty"`
}

type weatherKitCurrentWeather struct {
	Metadata               weatherKitMetadata `json:"metadata"`
	AsOf                   time.Time          `json:"asOf"`
	CloudCover             *float64           `json:"cloudCover,omitempty"`
	ConditionCode          string             `json:"conditionCode,omitempty"`
	Daylight               *bool              `json:"daylight,omitempty"`
	Humidity               *float64           `json:"humidity,omitempty"`
	PrecipitationAmount    *float64           `json:"precipitationAmount,omitempty"`
	PrecipitationIntensity *float64           `json:"precipitationIntensity,omitempty"`
	Pressure               *float64           `json:"pressure,omitempty"`
	PressureTrend          *string            `json:"pressureTrend,omitempty"`
	Temperature            *float64           `json:"temperature,omitempty"`
	TemperatureApparent    *float64           `json:"temperatureApparent,omitempty"`
	TemperatureDewPoint    *float64           `json:"temperatureDewPoint,omitempty"`
	UVIndex                *float64           `json:"uvIndex,omitempty"`
	Visibility             *float64           `json:"visibility,omitempty"`
	WindDirection          *float64           `json:"windDirection,omitempty"`
	WindGust               *float64           `json:"windGust,omitempty"`
	WindSpeed              *float64           `json:"windSpeed,omitempty"`
}

type weatherKitHourlyForecast struct {
	Metadata weatherKitMetadata `json:"metadata"`
	Hours    []weatherKitHour   `json:"hours"`
}

type weatherKitHour struct {
	ForecastStart          time.Time `json:"forecastStart"`
	CloudCover             *float64  `json:"cloudCover,omitempty"`
	ConditionCode          string    `json:"conditionCode,omitempty"`
	Daylight               *bool     `json:"daylight,omitempty"`
	Humidity               *float64  `json:"humidity,omitempty"`
	PrecipitationAmount    *float64  `json:"precipitationAmount,omitempty"`
	PrecipitationChance    *float64  `json:"precipitationChance,omitempty"`
	PrecipitationIntensity *float64  `json:"precipitationIntensity,omitempty"`
	PrecipitationType      *string   `json:"precipitationType,omitempty"`
	Pressure               *float64  `json:"pressure,omitempty"`
	PressureTrend          *string   `json:"pressureTrend,omitempty"`
	SnowfallAmount         *float64  `json:"snowfallAmount,omitempty"`
	Temperature            *float64  `json:"temperature,omitempty"`
	TemperatureApparent    *float64  `json:"temperatureApparent,omitempty"`
	TemperatureDewPoint    *float64  `json:"temperatureDewPoint,omitempty"`
	UVIndex                *float64  `json:"uvIndex,omitempty"`
	Visibility             *float64  `json:"visibility,omitempty"`
	WindDirection          *float64  `json:"windDirection,omitempty"`
	WindGust               *float64  `json:"windGust,omitempty"`
	WindSpeed              *float64  `json:"windSpeed,omitempty"`
}

type weatherKitDailyForecast struct {
	Metadata weatherKitMetadata `json:"metadata"`
	Days     []weatherKitDay    `json:"days"`
}

type weatherKitDay struct {
	ForecastStart          time.Time  `json:"forecastStart"`
	ForecastEnd            time.Time  `json:"forecastEnd,omitempty"`
	ConditionCode          string     `json:"conditionCode,omitempty"`
	MaxUVIndex             *float64   `json:"maxUvIndex,omitempty"`
	UVIndexMax             *float64   `json:"uvIndexMax,omitempty"`
	Sunrise                *time.Time `json:"sunrise,omitempty"`
	Sunset                 *time.Time `json:"sunset,omitempty"`
	TemperatureMax         *float64   `json:"temperatureMax,omitempty"`
	TemperatureMin         *float64   `json:"temperatureMin,omitempty"`
	TemperatureApparentMax *float64   `json:"temperatureApparentMax,omitempty"`
	TemperatureApparentMin *float64   `json:"temperatureApparentMin,omitempty"`
	PrecipitationAmount    *float64   `json:"precipitationAmount,omitempty"`
	SnowfallAmount         *float64   `json:"snowfallAmount,omitempty"`
	PressureMax            *float64   `json:"pressureMax,omitempty"`
	PressureMin            *float64   `json:"pressureMin,omitempty"`
	HumidityAvg            *float64   `json:"humidityAvg,omitempty"`
	HumidityMax            *float64   `json:"humidityMax,omitempty"`
	HumidityMin            *float64   `json:"humidityMin,omitempty"`
	WindSpeedMax           *float64   `json:"windSpeedMax,omitempty"`
	WindGustSpeedMax       *float64   `json:"windGustSpeedMax,omitempty"`
	WindSpeedAvg           *float64   `json:"windSpeedAvg,omitempty"`
	WindDirection          *float64   `json:"windDirection,omitempty"`
	VisibilityMax          *float64   `json:"visibilityMax,omitempty"`
	VisibilityAvg          *float64   `json:"visibilityAvg,omitempty"`
	VisibilityMin          *float64   `json:"visibilityMin,omitempty"`
}

func (m weatherKitMetadata) expired(now time.Time) bool {
	return !m.ExpireTime.IsZero() && !now.Before(m.ExpireTime)
}

func weatherKitLocation(zone string) (*time.Location, error) {
	if strings.TrimSpace(zone) == "" {
		return nil, errors.New("weatherkit: timezone is required")
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return nil, fmt.Errorf("weatherkit: invalid timezone %q: %w", zone, err)
	}
	if loc == nil || loc.String() == "Local" {
		return nil, fmt.Errorf("weatherkit: invalid timezone %q", zone)
	}
	return loc, nil
}

type weatherKitParsedHour struct {
	start time.Time
	hour  weatherKitHour
}

func parseWeatherKitHours(fc *weatherKitHourlyForecast) []weatherKitParsedHour {
	if fc == nil || len(fc.Hours) == 0 {
		return nil
	}
	out := make([]weatherKitParsedHour, 0, len(fc.Hours))
	for _, h := range fc.Hours {
		if h.ForecastStart.IsZero() {
			continue
		}
		out = append(out, weatherKitParsedHour{start: h.ForecastStart, hour: h})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].start.Before(out[j].start) })
	return out
}

type weatherKitDayInfo struct {
	day        weatherKitDay
	sunrise    *time.Time
	sunset     *time.Time
	sunriseStr string
	sunsetStr  string
}

func parseWeatherKitDays(fc *weatherKitDailyForecast, loc *time.Location) map[string]weatherKitDayInfo {
	out := make(map[string]weatherKitDayInfo)
	if fc == nil {
		return out
	}
	const layout = "2006-01-02T15:04"
	for _, d := range fc.Days {
		if d.ForecastStart.IsZero() {
			continue
		}
		date := d.ForecastStart.In(loc).Format(time.DateOnly)
		info := weatherKitDayInfo{day: d}
		if d.Sunrise != nil && !d.Sunrise.IsZero() {
			t := *d.Sunrise
			info.sunrise = &t
			info.sunriseStr = t.In(loc).Format(layout)
		}
		if d.Sunset != nil && !d.Sunset.IsZero() {
			t := *d.Sunset
			info.sunset = &t
			info.sunsetStr = t.In(loc).Format(layout)
		}
		out[date] = info
	}
	return out
}

func weatherKitSunWindow(sunrise, sunset *time.Time) bool {
	return sunrise != nil && sunset != nil && !sunrise.IsZero() && !sunset.IsZero() && sunset.After(*sunrise)
}

func weatherKitDaylight(info *weatherKitDayInfo, date string, hours []weatherKitParsedHour, loc *time.Location) (sunrise, sunset string, known bool, seconds float64) {
	if info != nil {
		sunrise, sunset = info.sunriseStr, info.sunsetStr
		if weatherKitSunWindow(info.sunrise, info.sunset) {
			return sunrise, sunset, true, info.sunset.Sub(*info.sunrise).Seconds()
		}
	}
	dayStart, err := time.ParseInLocation(time.DateOnly, date, loc)
	if err != nil {
		return sunrise, sunset, false, 0
	}
	dayEnd := dayStart.AddDate(0, 0, 1)
	dayLen := dayEnd.Sub(dayStart)
	var covered, lit time.Duration
	for _, ph := range hours {
		if ph.start.In(loc).Format(time.DateOnly) != date || ph.hour.Daylight == nil {
			continue
		}
		start, end := ph.start, ph.start.Add(time.Hour)
		if start.Before(dayStart) {
			start = dayStart
		}
		if end.After(dayEnd) {
			end = dayEnd
		}
		if !end.After(start) {
			continue
		}
		covered += end.Sub(start)
		if *ph.hour.Daylight {
			lit += end.Sub(start)
		}
	}
	if covered > 0 && covered >= dayLen-time.Minute*30 {
		return sunrise, sunset, true, lit.Seconds()
	}
	return sunrise, sunset, false, 0
}

func weatherKitHourSun(ph weatherKitParsedHour, days map[string]weatherKitDayInfo, loc *time.Location) *float64 {
	date := ph.start.In(loc).Format(time.DateOnly)
	var daylight float64
	haveDaylight := false
	if info, ok := days[date]; ok && weatherKitSunWindow(info.sunrise, info.sunset) {
		start, end := ph.start, ph.start.Add(time.Hour)
		if start.Before(*info.sunrise) {
			start = *info.sunrise
		}
		if end.After(*info.sunset) {
			end = *info.sunset
		}
		if end.After(start) {
			daylight = end.Sub(start).Seconds()
		}
		haveDaylight = true
	} else if ph.hour.Daylight != nil {
		if *ph.hour.Daylight {
			daylight = 3600
		}
		haveDaylight = true
	}
	// Apple does not provide sunshine duration. Only derive it from both
	// documented daylight and cloud cover (clear-sky fraction); otherwise omit
	// so exposure keeps the cloud-cover fallback instead of inventing sun.
	if !haveDaylight || ph.hour.CloudCover == nil {
		return nil
	}
	cloud := *ph.hour.CloudCover
	if cloud < 0 {
		cloud = 0
	}
	if cloud > 1 {
		cloud = 1
	}
	sec := daylight * (1 - cloud)
	return &sec
}

var weatherKitConditionCodes = map[string]int{
	"clear":                  0,
	"mostlyclear":            0,
	"partlycloudy":           2,
	"mostlycloudy":           3,
	"cloudy":                 3,
	"foggy":                  45,
	"haze":                   5,
	"smoky":                  4,
	"drizzle":                51,
	"freezingdrizzle":        56,
	"rain":                   61,
	"heavyrain":              65,
	"freezingrain":           66,
	"heavyfreezingrain":      67,
	"sunshowers":             80,
	"snow":                   71,
	"heavysnow":              75,
	"flurries":               77,
	"blowingsnow":            75,
	"blizzard":               75,
	"sleet":                  66,
	"wintrymix":              66,
	"isolatedthunderstorms":  95,
	"scatteredthunderstorms": 95,
	"thunderstorms":          95,
	"strongthunderstorms":    99,
	"hail":                   96,
	"tropicalstorm":          99,
	"hurricane":              99,
}

func weatherKitWMO(code string) (int, bool) {
	if strings.TrimSpace(code) == "" {
		return 0, false
	}
	v, ok := weatherKitConditionCodes[strings.ToLower(strings.TrimSpace(code))]
	return v, ok
}

func weatherKitCopy(v *float64) *float64 {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func weatherKitPercent(v *float64) *float64 {
	if v == nil {
		return nil
	}
	c := *v * 100
	return &c
}

func weatherKitValue(v *float64) float64 {
	if v == nil {
		return 0
	}
	return *v
}

func weatherKitHourlyWeather(hours []weatherKitParsedHour, days map[string]weatherKitDayInfo, loc *time.Location) hourlyWeather {
	var h hourlyWeather
	const layout = "2006-01-02T15:04"
	for _, ph := range hours {
		h.Time = append(h.Time, ph.start.In(loc).Format(layout))
		h.Temp = append(h.Temp, weatherKitCopy(ph.hour.Temperature))
		h.Feels = append(h.Feels, weatherKitCopy(ph.hour.TemperatureApparent))
		h.Pressure = append(h.Pressure, weatherKitCopy(ph.hour.Pressure))
		h.Gust = append(h.Gust, weatherKitCopy(ph.hour.WindGust))
		h.Wind = append(h.Wind, weatherKitCopy(ph.hour.WindSpeed))
		h.Cloud = append(h.Cloud, weatherKitPercent(ph.hour.CloudCover))
		h.Rain = append(h.Rain, weatherKitCopy(ph.hour.PrecipitationAmount))
		h.PrecipProb = append(h.PrecipProb, weatherKitPercent(ph.hour.PrecipitationChance))
		h.Visibility = append(h.Visibility, weatherKitCopy(ph.hour.Visibility))
		h.Sun = append(h.Sun, weatherKitHourSun(ph, days, loc))
		if code, ok := weatherKitWMO(ph.hour.ConditionCode); ok {
			c := code
			h.Code = append(h.Code, &c)
		} else {
			h.Code = append(h.Code, nil)
		}
		if ph.hour.SnowfallAmount != nil {
			c := *ph.hour.SnowfallAmount / 10 // Apple mm -> Open-Meteo/PSP cm
			h.Snow = append(h.Snow, &c)
		} else {
			h.Snow = append(h.Snow, nil)
		}
		h.UV = append(h.UV, weatherKitCopy(ph.hour.UVIndex))
	}
	return h
}

func weatherKitPressureTrend3h(hours []weatherKitParsedHour, asOf time.Time) float64 {
	if len(hours) < 2 || asOf.IsZero() {
		return 0
	}
	idx := -1
	for i := range hours {
		if !hours[i].start.After(asOf) {
			idx = i
		}
	}
	if idx < 0 || hours[idx].hour.Pressure == nil {
		return 0
	}
	want := hours[idx].start.Add(-3 * time.Hour)
	for i := idx - 1; i >= 0; i-- {
		if hours[i].start.Equal(want) {
			if hours[i].hour.Pressure == nil {
				return 0
			}
			return *hours[idx].hour.Pressure - *hours[i].hour.Pressure
		}
		if hours[i].start.Before(want) {
			return 0
		}
	}
	return 0
}

func weatherKitHoursForDate(hours []weatherKitParsedHour, date string, loc *time.Location) []weatherKitParsedHour {
	var out []weatherKitParsedHour
	for _, ph := range hours {
		if ph.start.In(loc).Format(time.DateOnly) == date {
			out = append(out, ph)
		}
	}
	return out
}

func weatherKitPressureExtrema(info *weatherKitDayInfo, date string, hours []weatherKitParsedHour, loc *time.Location) (pmin, pmax float64) {
	if info != nil {
		if info.day.PressureMin != nil && info.day.PressureMax != nil && *info.day.PressureMax >= *info.day.PressureMin {
			return *info.day.PressureMin, *info.day.PressureMax
		}
	}
	var lo, hi float64
	have := false
	for _, ph := range weatherKitHoursForDate(hours, date, loc) {
		if ph.hour.Pressure == nil {
			continue
		}
		v := *ph.hour.Pressure
		if !have {
			lo, hi, have = v, v, true
			continue
		}
		if v < lo {
			lo = v
		}
		if v > hi {
			hi = v
		}
	}
	if have {
		return lo, hi
	}
	if info != nil {
		return weatherKitValue(info.day.PressureMin), weatherKitValue(info.day.PressureMax)
	}
	return 0, 0
}

func weatherKitTemperatureExtrema(info *weatherKitDayInfo, date string, hours []weatherKitParsedHour, loc *time.Location) (tmin, tmax float64) {
	if info != nil && info.day.TemperatureMin != nil && info.day.TemperatureMax != nil {
		return *info.day.TemperatureMin, *info.day.TemperatureMax
	}
	var lo, hi float64
	have := false
	for _, ph := range weatherKitHoursForDate(hours, date, loc) {
		if ph.hour.Temperature == nil {
			continue
		}
		v := *ph.hour.Temperature
		if !have {
			lo, hi, have = v, v, true
			continue
		}
		if v < lo {
			lo = v
		}
		if v > hi {
			hi = v
		}
	}
	if have {
		return lo, hi
	}
	if info != nil {
		return weatherKitValue(info.day.TemperatureMin), weatherKitValue(info.day.TemperatureMax)
	}
	return 0, 0
}

func weatherKitDailyPrecip(info *weatherKitDayInfo, date string, hours []weatherKitParsedHour, loc *time.Location) float64 {
	if info != nil && info.day.PrecipitationAmount != nil {
		return *info.day.PrecipitationAmount
	}
	var sum float64
	have := false
	for _, ph := range weatherKitHoursForDate(hours, date, loc) {
		if ph.hour.PrecipitationAmount == nil {
			continue
		}
		sum += *ph.hour.PrecipitationAmount
		have = true
	}
	if have {
		return sum
	}
	return 0
}

func weatherKitDailyWindMax(info *weatherKitDayInfo, date string, hours []weatherKitParsedHour, loc *time.Location) float64 {
	if info != nil && info.day.WindSpeedMax != nil {
		return *info.day.WindSpeedMax
	}
	var hi float64
	have := false
	for _, ph := range weatherKitHoursForDate(hours, date, loc) {
		if ph.hour.WindSpeed == nil {
			continue
		}
		v := *ph.hour.WindSpeed
		if !have || v > hi {
			hi, have = v, true
		}
	}
	return hi
}

func weatherKitDailyUVMax(info *weatherKitDayInfo, date string, hours []weatherKitParsedHour, loc *time.Location) float64 {
	if info != nil {
		if info.day.MaxUVIndex != nil {
			return *info.day.MaxUVIndex
		}
		if info.day.UVIndexMax != nil {
			return *info.day.UVIndexMax
		}
	}
	var hi float64
	have := false
	for _, ph := range weatherKitHoursForDate(hours, date, loc) {
		if ph.hour.UVIndex == nil {
			continue
		}
		v := *ph.hour.UVIndex
		if !have || v > hi {
			hi, have = v, true
		}
	}
	return hi
}

func weatherKitDailyHumidityMean(info *weatherKitDayInfo, date string, hours []weatherKitParsedHour, loc *time.Location) float64 {
	if info != nil && info.day.HumidityAvg != nil {
		return *info.day.HumidityAvg * 100
	}
	var sum float64
	var n int
	for _, ph := range weatherKitHoursForDate(hours, date, loc) {
		if ph.hour.Humidity == nil {
			continue
		}
		sum += *ph.hour.Humidity * 100
		n++
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}

// weather maps Apple's current dataset to model.Weather. Daily and hourly
// datasets are optional and expire independently: an expired hourly/daily
// dataset is treated as absent instead of invalidating valid current data.
func (r *weatherKitResponse) weather(now time.Time, timezone string) (*model.Weather, error) {
	if r == nil || r.CurrentWeather == nil {
		return nil, errors.New("weatherkit: missing current weather")
	}
	loc, err := weatherKitLocation(timezone)
	if err != nil {
		return nil, err
	}
	cur := r.CurrentWeather
	if cur.Metadata.expired(now) {
		return nil, errors.New("weatherkit: current weather expired")
	}
	if cur.AsOf.IsZero() {
		return nil, errors.New("weatherkit: missing current weather time")
	}
	if cur.Temperature == nil {
		return nil, errors.New("weatherkit: missing current temperature")
	}

	hours := []weatherKitParsedHour(nil)
	if r.ForecastHourly != nil && !r.ForecastHourly.Metadata.expired(now) {
		hours = parseWeatherKitHours(r.ForecastHourly)
	}
	days := make(map[string]weatherKitDayInfo)
	if r.ForecastDaily != nil && !r.ForecastDaily.Metadata.expired(now) {
		days = parseWeatherKitDays(r.ForecastDaily, loc)
	}
	today := now.In(loc).Format(time.DateOnly)
	dayInfo, hasDay := days[today]
	var infoPtr *weatherKitDayInfo
	if hasDay {
		infoPtr = &dayInfo
	}
	hw := weatherKitHourlyWeather(hours, days, loc)

	w := &model.Weather{
		WeatherModel:    weatherKitModel,
		Timezone:        timezone,
		Time:            cur.AsOf.In(loc).Format("2006-01-02T15:04"),
		Temperature:     *cur.Temperature,
		ApparentTemp:    weatherKitValue(cur.TemperatureApparent),
		Humidity:        weatherKitValue(weatherKitPercent(cur.Humidity)),
		PressureMSL:     weatherKitValue(cur.Pressure),
		WindSpeed:       weatherKitValue(cur.WindSpeed),
		WindGusts:       weatherKitValue(cur.WindGust),
		WindDirection:   weatherKitValue(cur.WindDirection),
		CloudCover:      weatherKitValue(weatherKitPercent(cur.CloudCover)),
		UVIndex:         weatherKitValue(cur.UVIndex),
		Exposure:        hw.day(today),
		PressureTrend3h: weatherKitPressureTrend3h(hours, cur.AsOf),
	}
	w.Precipitation = weatherKitValue(cur.PrecipitationAmount)
	if cur.PrecipitationAmount == nil {
		i := sort.Search(len(hours), func(i int) bool { return hours[i].start.After(cur.AsOf) }) - 1
		if i >= 0 && cur.AsOf.Sub(hours[i].start) < time.Hour {
			w.Precipitation = weatherKitValue(hours[i].hour.PrecipitationAmount)
		}
	}
	if code, ok := weatherKitWMO(cur.ConditionCode); ok {
		w.WeatherCode = code
	}
	localNow := now.In(loc)
	w.DayEndsAt = time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, 1)

	sunrise, sunset, daylightKnown, daylightSeconds := weatherKitDaylight(infoPtr, today, hours, loc)
	w.Sunrise, w.Sunset = sunrise, sunset
	w.DaylightKnown, w.DaylightSeconds = daylightKnown, daylightSeconds

	w.TempMin, w.TempMax = weatherKitTemperatureExtrema(infoPtr, today, hours, loc)
	w.PressureMinMSL, w.PressureMaxMSL = weatherKitPressureExtrema(infoPtr, today, hours, loc)
	w.PrecipSum = weatherKitDailyPrecip(infoPtr, today, hours, loc)
	w.WindMax = weatherKitDailyWindMax(infoPtr, today, hours, loc)
	w.UVMax = weatherKitDailyUVMax(infoPtr, today, hours, loc)
	w.HumidityMean = weatherKitDailyHumidityMean(infoPtr, today, hours, loc)
	return w, nil
}

// weatherSeries maps Apple's daily forecast into valid local dates. Rows with
// missing/invalid temperatures or timestamps are skipped. Hourly is optional
// and expires independently from daily.
func (r *weatherKitResponse) weatherSeries(now time.Time, timezone string) (weatherSeries, error) {
	if r == nil {
		return weatherSeries{}, errors.New("weatherkit: missing response")
	}
	loc, err := weatherKitLocation(timezone)
	if err != nil {
		return weatherSeries{}, err
	}
	if r.ForecastDaily == nil {
		return weatherSeries{}, errors.New("weatherkit: missing daily forecast")
	}
	if r.ForecastDaily.Metadata.expired(now) {
		return weatherSeries{}, errors.New("weatherkit: daily forecast expired")
	}
	hours := []weatherKitParsedHour(nil)
	hourlyUpdatedAt := time.Time{}
	if r.ForecastHourly != nil && !r.ForecastHourly.Metadata.expired(now) {
		hours = parseWeatherKitHours(r.ForecastHourly)
		hourlyUpdatedAt = r.ForecastHourly.Metadata.ReadTime
		if hourlyUpdatedAt.IsZero() {
			hourlyUpdatedAt = now.UTC()
		}
	}
	days := parseWeatherKitDays(r.ForecastDaily, loc)
	hw := weatherKitHourlyWeather(hours, days, loc)
	out := weatherSeries{
		location:        loc,
		timezone:        timezone,
		model:           weatherKitModel,
		hourly:          hw,
		hourlyUpdatedAt: hourlyUpdatedAt,
		days:            make(map[string]*model.ForecastWeather, len(days)),
	}
	for date, info := range days {
		d := info.day
		if d.TemperatureMin == nil || d.TemperatureMax == nil || *d.TemperatureMin > *d.TemperatureMax {
			continue
		}
		sunrise, sunset, daylightKnown, daylightSeconds := weatherKitDaylight(&info, date, hours, loc)
		pMin, pMax := weatherKitPressureExtrema(&info, date, hours, loc)
		out.days[date] = &model.ForecastWeather{
			Timezone:        timezone,
			WeatherModel:    weatherKitModel,
			Date:            date,
			TempMax:         *d.TemperatureMax,
			TempMin:         *d.TemperatureMin,
			PressureMaxMSL:  pMax,
			PressureMinMSL:  pMin,
			PrecipSum:       weatherKitDailyPrecip(&info, date, hours, loc),
			WindMax:         weatherKitDailyWindMax(&info, date, hours, loc),
			UVMax:           weatherKitDailyUVMax(&info, date, hours, loc),
			HumidityMean:    weatherKitDailyHumidityMean(&info, date, hours, loc),
			Sunrise:         sunrise,
			Sunset:          sunset,
			DaylightKnown:   daylightKnown,
			DaylightSeconds: daylightSeconds,
			Exposure:        hw.day(date),
		}
	}
	if len(out.days) == 0 {
		return weatherSeries{}, errors.New("weatherkit: no valid daily weather rows")
	}
	return out, nil
}

// planningHours converts absolute Apple hourly timestamps into planningHour
// values. Input timestamps are RFC3339 instants, so repeated DST hours remain
// distinct and offsets with half-hour zones are preserved.
func (r *weatherKitResponse) planningHours(timezone string) ([]planningHour, error) {
	if r == nil {
		return nil, errors.New("weatherkit: missing response")
	}
	loc, err := weatherKitLocation(timezone)
	if err != nil {
		return nil, err
	}
	if r.ForecastHourly == nil {
		return nil, errors.New("weatherkit: missing hourly forecast")
	}
	hours := parseWeatherKitHours(r.ForecastHourly)
	out := make([]planningHour, 0, len(hours))
	for _, ph := range hours {
		h := ph.hour
		entry := planningHour{
			Time:                 ph.start.In(loc),
			ApparentTempC:        weatherKitCopy(h.TemperatureApparent),
			WindSpeedKmh:         weatherKitCopy(h.WindSpeed),
			WindGustKmh:          weatherKitCopy(h.WindGust),
			CloudCoverPct:        weatherKitPercent(h.CloudCover),
			PrecipitationMm:      weatherKitCopy(h.PrecipitationAmount),
			PrecipProbabilityPct: weatherKitPercent(h.PrecipitationChance),
			UVIndex:              weatherKitCopy(h.UVIndex),
			VisibilityM:          weatherKitCopy(h.Visibility),
		}
		if code, ok := weatherKitWMO(h.ConditionCode); ok {
			c := code
			entry.WeatherCode = &c
		}
		if h.SnowfallAmount != nil {
			c := *h.SnowfallAmount / 10
			entry.SnowfallCm = &c
		}
		out = append(out, entry)
	}
	return out, nil
}
