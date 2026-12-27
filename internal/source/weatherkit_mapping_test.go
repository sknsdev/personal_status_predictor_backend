package source

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func wkFloat(v float64) *float64 { return &v }
func wkBool(v bool) *bool        { return &v }
func wkTimePtr(v time.Time) *time.Time {
	return &v
}

func wkLocalMidnightUTC(loc *time.Location, year int, month time.Month, day int) time.Time {
	return time.Date(year, month, day, 0, 0, 0, 0, loc).UTC()
}

func TestWeatherKitMappingUnmarshalAndExpiry(t *testing.T) {
	raw := `{
		"currentWeather": {
			"metadata": {"latitude": 55.75, "longitude": 37.62, "timezone": "Europe/Moscow", "expireTime": "2026-06-15T12:00:00Z", "readTime": "2026-06-15T10:00:00Z"},
			"asOf": "2026-06-15T10:00:00Z",
			"temperature": 20.5,
			"cloudCover": 0,
			"conditionCode": "Clear"
		},
		"forecastHourly": {
			"metadata": {"expireTime": "2026-06-15T13:00:00Z"},
			"hours": [{"forecastStart": "2026-06-15T10:00:00Z", "temperature": 20.5, "precipitationAmount": 0}]
		},
		"forecastDaily": {
			"metadata": {"expireTime": "2026-06-15T14:00:00Z"},
			"days": [{"forecastStart": "2026-06-14T21:00:00Z", "temperatureMin": 12, "temperatureMax": 24, "maxUvIndex": 6}]
		},
		"forecastNextHour": {"metadata": {"expireTime": "2026-06-15T11:00:00Z"}, "minutes": []},
		"weatherAlerts": {"metadata": {"expireTime": "2026-06-15T15:00:00Z"}, "alerts": []}
	}`
	var r weatherKitResponse
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		t.Fatal(err)
	}
	if r.CurrentWeather == nil || r.CurrentWeather.Temperature == nil || *r.CurrentWeather.Temperature != 20.5 {
		t.Fatalf("current not decoded: %+v", r.CurrentWeather)
	}
	if r.CurrentWeather.CloudCover == nil || *r.CurrentWeather.CloudCover != 0 {
		t.Fatalf("valid zero cloudCover must stay present: %+v", r.CurrentWeather.CloudCover)
	}
	if r.CurrentWeather.Humidity != nil {
		t.Fatalf("missing humidity must stay nil: %+v", r.CurrentWeather.Humidity)
	}
	if r.CurrentWeather.Metadata.Latitude == nil || *r.CurrentWeather.Metadata.Latitude != 55.75 ||
		r.CurrentWeather.Metadata.ExpireTime.Format(time.RFC3339) != "2026-06-15T12:00:00Z" {
		t.Fatalf("metadata not decoded: %+v", r.CurrentWeather.Metadata)
	}
	if r.ForecastHourly == nil || len(r.ForecastHourly.Hours) != 1 ||
		r.ForecastHourly.Hours[0].PrecipitationAmount == nil || *r.ForecastHourly.Hours[0].PrecipitationAmount != 0 {
		t.Fatalf("hourly valid zero lost: %+v", r.ForecastHourly)
	}
	if r.ForecastDaily == nil || len(r.ForecastDaily.Days) != 1 || r.ForecastDaily.Days[0].MaxUVIndex == nil {
		t.Fatalf("daily not decoded: %+v", r.ForecastDaily)
	}
	if len(r.ForecastNextHour) == 0 || !strings.Contains(string(r.ForecastNextHour), "minutes") ||
		len(r.WeatherAlerts) == 0 || !strings.Contains(string(r.WeatherAlerts), "alerts") {
		t.Fatalf("optional raw datasets lost: next=%s alerts=%s", r.ForecastNextHour, r.WeatherAlerts)
	}
	before := time.Date(2026, 6, 15, 11, 59, 0, 0, time.UTC)
	at := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	if r.CurrentWeather.Metadata.expired(before) || !r.CurrentWeather.Metadata.expired(at) {
		t.Fatal("metadata.expired mismatch")
	}
	if r.ForecastHourly.Metadata.expired(at) {
		t.Fatal("hourly metadata must expire independently")
	}
	if (weatherKitMetadata{}).expired(before) {
		t.Fatal("unknown expiry should not invalidate")
	}
}

func TestWeatherKitMappingLiveWeatherAndExposure(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 6, 15, 10, 30, 0, 0, loc)
	asOf := now.UTC()
	start := time.Date(2026, 6, 15, 0, 0, 0, 0, loc).UTC()

	hours := make([]weatherKitHour, 0, 24)
	for i := 0; i < 24; i++ {
		ts := start.Add(time.Duration(i) * time.Hour)
		temp := 15 + float64(i)*0.5
		feels := temp
		pressure := 1010 + float64(i)
		cloud := 0.4
		precip := 0.0
		if i == 14 || i == 15 {
			precip = 0.5
		}
		gust := 25.0
		if i == 18 {
			gust = 50
		}
		vis := 5000.0
		if i == 5 {
			vis = 500
		}
		hours = append(hours, weatherKitHour{
			ForecastStart:       ts,
			Temperature:         wkFloat(temp),
			TemperatureApparent: wkFloat(feels),
			Pressure:            wkFloat(pressure),
			CloudCover:          wkFloat(cloud),
			PrecipitationAmount: wkFloat(precip),
			PrecipitationChance: wkFloat(0.1),
			WindSpeed:           wkFloat(10),
			WindGust:            wkFloat(gust),
			Visibility:          wkFloat(vis),
			UVIndex:             wkFloat(2),
			ConditionCode:       "Cloudy",
		})
	}
	dayStart := start
	sunrise := time.Date(2026, 6, 15, 4, 30, 0, 0, loc).UTC()
	sunset := time.Date(2026, 6, 15, 21, 0, 0, 0, loc).UTC()
	r := &weatherKitResponse{
		CurrentWeather: &weatherKitCurrentWeather{
			Metadata:               weatherKitMetadata{ExpireTime: now.Add(time.Hour)},
			AsOf:                   asOf,
			Temperature:            wkFloat(21.5),
			TemperatureApparent:    wkFloat(20),
			Humidity:               wkFloat(0.5),
			CloudCover:             wkFloat(0.25),
			Pressure:               wkFloat(1012),
			PrecipitationIntensity: wkFloat(0.2),
			WindSpeed:              wkFloat(12),
			WindGust:               wkFloat(25),
			WindDirection:          wkFloat(180),
			UVIndex:                wkFloat(4),
			ConditionCode:          "Rain",
		},
		ForecastHourly: &weatherKitHourlyForecast{
			Metadata: weatherKitMetadata{ExpireTime: now.Add(2 * time.Hour)},
			Hours:    hours,
		},
		ForecastDaily: &weatherKitDailyForecast{
			Metadata: weatherKitMetadata{ExpireTime: now.Add(3 * time.Hour)},
			Days: []weatherKitDay{{
				ForecastStart:       dayStart,
				TemperatureMin:      wkFloat(15),
				TemperatureMax:      wkFloat(27),
				PressureMin:         wkFloat(1010),
				PressureMax:         wkFloat(1033),
				PrecipitationAmount: wkFloat(1),
				WindSpeedMax:        wkFloat(30),
				MaxUVIndex:          wkFloat(7),
				HumidityAvg:         wkFloat(0.6),
				Sunrise:             wkTimePtr(sunrise),
				Sunset:              wkTimePtr(sunset),
			}},
		},
	}
	w, err := r.weather(now, "Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	if w.WeatherModel != "apple_weatherkit" || w.Timezone != "Europe/Moscow" ||
		w.Time != "2026-06-15T10:30" {
		t.Fatalf("identity: %+v", w)
	}
	if w.Temperature != 21.5 || w.ApparentTemp != 20 || w.Humidity != 50 ||
		w.CloudCover != 25 || w.SurfacePressure != 0 || w.PressureMSL != 1012 ||
		w.PressureTrend3h != 3 || w.WindSpeed != 12 || w.WindGusts != 25 ||
		w.WindDirection != 180 || w.Precipitation != 0 || w.UVIndex != 4 || w.WeatherCode != 61 {
		t.Fatalf("live fields: %+v", w)
	}
	if w.Sunrise != "2026-06-15T04:30" || w.Sunset != "2026-06-15T21:00" ||
		!w.DaylightKnown || w.DaylightSeconds != 16.5*3600 {
		t.Fatalf("daylight: sunrise=%q sunset=%q known=%v sec=%v", w.Sunrise, w.Sunset, w.DaylightKnown, w.DaylightSeconds)
	}
	if w.TempMin != 15 || w.TempMax != 27 || w.PressureMinMSL != 1010 || w.PressureMaxMSL != 1033 ||
		w.PrecipSum != 1 || w.WindMax != 30 || w.UVMax != 7 || w.HumidityMean != 60 {
		t.Fatalf("daily aggregates: %+v", w)
	}
	wantEnd := time.Date(2026, 6, 16, 0, 0, 0, 0, loc)
	if !w.DayEndsAt.Equal(wantEnd) {
		t.Fatalf("DayEndsAt = %v, want %v", w.DayEndsAt, wantEnd)
	}
	if w.Exposure == nil {
		t.Fatal("missing exposure")
	}
	e := w.Exposure
	if e.Apparent == nil || *e.Apparent != 20.75 || e.Night == nil || *e.Night != 16.25 {
		t.Fatalf("exposure temps: %+v", e)
	}
	// Sunshine = sum over hours of daylight overlap * clear-sky (1-cloud) = 16.5h*0.6.
	if e.Sunshine == nil || *e.Sunshine < 9.899 || *e.Sunshine > 9.901 {
		t.Fatalf("exposure sunshine: %+v", e.Sunshine)
	}
	if e.Cloud == nil || *e.Cloud != 40 || e.RainHours != 2 || e.FogHours != 1 || e.Gust != 50 {
		t.Fatalf("exposure weather: %+v", e)
	}
	if !e.PressureKnown || e.Pressure != [4]float64{3, 6, 12, 0} {
		t.Fatalf("exposure pressure: %+v", e)
	}
	if e.ChangeKnown || e.TempChange != 0 || e.PriorStress != 0 {
		t.Fatalf("no fabricated prior-day change: %+v", e)
	}
}

func TestWeatherKitMappingMissingVsValidZero(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	start := time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)
	makeHours := func(set bool) []weatherKitHour {
		out := make([]weatherKitHour, 0, 24)
		for i := 0; i < 24; i++ {
			h := weatherKitHour{ForecastStart: start.Add(time.Duration(i) * time.Hour)}
			if set {
				h.Temperature = wkFloat(0)
				h.TemperatureApparent = wkFloat(0)
				h.CloudCover = wkFloat(0)
				h.PrecipitationAmount = wkFloat(0)
				h.PrecipitationChance = wkFloat(0)
				h.UVIndex = wkFloat(0)
				h.Visibility = wkFloat(20000)
				h.WindSpeed = wkFloat(0)
				h.WindGust = wkFloat(0)
				h.Pressure = wkFloat(1000)
				h.ConditionCode = "Clear"
				h.Daylight = wkBool(false)
				h.SnowfallAmount = wkFloat(0)
			}
			out = append(out, h)
		}
		return out
	}
	makeResponse := func(set bool) *weatherKitResponse {
		return &weatherKitResponse{
			CurrentWeather: &weatherKitCurrentWeather{
				AsOf:        now,
				Temperature: wkFloat(0),
				Humidity: func() *float64 {
					if set {
						return wkFloat(0)
					}
					return nil
				}(),
				CloudCover: func() *float64 {
					if set {
						return wkFloat(0)
					}
					return nil
				}(),
				PrecipitationIntensity: func() *float64 {
					if set {
						return wkFloat(0)
					}
					return nil
				}(),
				UVIndex: func() *float64 {
					if set {
						return wkFloat(0)
					}
					return nil
				}(),
				Pressure: func() *float64 {
					if set {
						return wkFloat(0)
					}
					return nil
				}(),
				ConditionCode: func() string {
					if set {
						return "Clear"
					}
					return ""
				}(),
			},
			ForecastHourly: &weatherKitHourlyForecast{Hours: makeHours(set)},
			ForecastDaily: &weatherKitDailyForecast{Days: []weatherKitDay{{
				ForecastStart:  start,
				TemperatureMin: wkFloat(0),
				TemperatureMax: wkFloat(0),
			}}},
		}
	}

	missing := makeResponse(false)
	wMissing, err := missing.weather(now, "UTC")
	if err != nil {
		t.Fatal(err)
	}
	if wMissing.Temperature != 0 || wMissing.DaylightKnown || wMissing.DaylightSeconds != 0 {
		t.Fatalf("missing live values invented: %+v", wMissing)
	}
	if wMissing.Exposure == nil || wMissing.Exposure.Cloud != nil || wMissing.Exposure.Sunshine != nil ||
		wMissing.Exposure.Apparent != nil {
		t.Fatalf("missing exposure fields must stay nil: %+v", wMissing.Exposure)
	}
	planMissing, err := missing.planningHours("UTC")
	if err != nil {
		t.Fatal(err)
	}
	if len(planMissing) != 24 {
		t.Fatalf("planning hours len = %d", len(planMissing))
	}
	pm := planMissing[0]
	if pm.ApparentTempC != nil || pm.CloudCoverPct != nil || pm.PrecipitationMm != nil ||
		pm.PrecipProbabilityPct != nil || pm.UVIndex != nil || pm.WeatherCode != nil || pm.SnowfallCm != nil {
		t.Fatalf("missing planning pointers must stay nil: %+v", pm)
	}

	zero := makeResponse(true)
	wZero, err := zero.weather(now, "UTC")
	if err != nil {
		t.Fatal(err)
	}
	if !wZero.DaylightKnown || wZero.DaylightSeconds != 0 {
		t.Fatalf("polar-night fallback not recognized: known=%v sec=%v", wZero.DaylightKnown, wZero.DaylightSeconds)
	}
	if wZero.Exposure == nil || wZero.Exposure.Cloud == nil || *wZero.Exposure.Cloud != 0 ||
		wZero.Exposure.Sunshine == nil || *wZero.Exposure.Sunshine != 0 {
		t.Fatalf("valid zero exposure must be present: %+v", wZero.Exposure)
	}
	if wZero.Exposure.Apparent == nil || *wZero.Exposure.Apparent != 0 {
		t.Fatalf("valid zero apparent must be present: %+v", wZero.Exposure.Apparent)
	}
	planZero, err := zero.planningHours("UTC")
	if err != nil {
		t.Fatal(err)
	}
	pz := planZero[0]
	if pz.ApparentTempC == nil || *pz.ApparentTempC != 0 || pz.CloudCoverPct == nil || *pz.CloudCoverPct != 0 ||
		pz.PrecipitationMm == nil || *pz.PrecipitationMm != 0 || pz.PrecipProbabilityPct == nil || *pz.PrecipProbabilityPct != 0 ||
		pz.UVIndex == nil || *pz.UVIndex != 0 || pz.WeatherCode == nil || *pz.WeatherCode != 0 ||
		pz.SnowfallCm == nil || *pz.SnowfallCm != 0 {
		t.Fatalf("valid zero planning fields lost: %+v", pz)
	}
}

func TestWeatherKitMappingPolarDaylightLimitations(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	start := time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)
	makeResponse := func(daylight *bool, sunrise, sunset *time.Time) *weatherKitResponse {
		hours := make([]weatherKitHour, 0, 24)
		for i := 0; i < 24; i++ {
			hours = append(hours, weatherKitHour{
				ForecastStart: start.Add(time.Duration(i) * time.Hour),
				Temperature:   wkFloat(5),
				CloudCover:    wkFloat(0),
				Daylight:      daylight,
			})
		}
		return &weatherKitResponse{
			CurrentWeather: &weatherKitCurrentWeather{
				AsOf:        now,
				Temperature: wkFloat(5),
				Pressure:    wkFloat(1013),
			},
			ForecastHourly: &weatherKitHourlyForecast{Hours: hours},
			ForecastDaily: &weatherKitDailyForecast{Days: []weatherKitDay{{
				ForecastStart:  start,
				TemperatureMin: wkFloat(0),
				TemperatureMax: wkFloat(8),
				Sunrise:        sunrise,
				Sunset:         sunset,
			}}},
		}
	}

	polarDay := makeResponse(wkBool(true), nil, nil)
	w, err := polarDay.weather(now, "UTC")
	if err != nil {
		t.Fatal(err)
	}
	if !w.DaylightKnown || w.DaylightSeconds != 24*3600 || w.Exposure == nil ||
		w.Exposure.Sunshine == nil || *w.Exposure.Sunshine != 24 {
		t.Fatalf("polar day: known=%v sec=%v exp=%+v", w.DaylightKnown, w.DaylightSeconds, w.Exposure)
	}

	polarNight := makeResponse(wkBool(false), nil, nil)
	w, err = polarNight.weather(now, "UTC")
	if err != nil {
		t.Fatal(err)
	}
	if !w.DaylightKnown || w.DaylightSeconds != 0 || w.Exposure == nil ||
		w.Exposure.Sunshine == nil || *w.Exposure.Sunshine != 0 {
		t.Fatalf("polar night: known=%v sec=%v exp=%+v", w.DaylightKnown, w.DaylightSeconds, w.Exposure)
	}

	unknown := makeResponse(nil, nil, nil)
	w, err = unknown.weather(now, "UTC")
	if err != nil {
		t.Fatal(err)
	}
	if w.DaylightKnown || w.DaylightSeconds != 0 || w.Exposure == nil || w.Exposure.Sunshine != nil {
		t.Fatalf("unknown polar daylight: known=%v sec=%v exp=%+v", w.DaylightKnown, w.DaylightSeconds, w.Exposure)
	}

	badWindow := makeResponse(nil, wkTimePtr(start.Add(18*time.Hour)), wkTimePtr(start.Add(6*time.Hour)))
	w, err = badWindow.weather(now, "UTC")
	if err != nil {
		t.Fatal(err)
	}
	if w.DaylightKnown || w.DaylightSeconds != 0 {
		t.Fatalf("invalid reversed sunrise/sunset must not fabricate negative daylight: %+v", w)
	}
}

func TestWeatherKitMappingSeriesAndForecastCompatibility(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, loc)
	startToday := time.Date(2026, 6, 15, 0, 0, 0, 0, loc).UTC()
	startTomorrow := time.Date(2026, 6, 16, 0, 0, 0, 0, loc).UTC()
	readTime := now.Add(-5 * time.Minute).UTC()

	hours := make([]weatherKitHour, 0, 48)
	for i := 0; i < 48; i++ {
		ts := startToday.Add(time.Duration(i) * time.Hour)
		pressure := 995.0 + float64(i)
		feels := 16.0
		if i >= 24 {
			feels = 18
		}
		hours = append(hours, weatherKitHour{
			ForecastStart:       ts,
			Temperature:         wkFloat(15),
			TemperatureApparent: wkFloat(feels),
			Pressure:            wkFloat(pressure),
			CloudCover:          wkFloat(0.2),
			PrecipitationAmount: wkFloat(0),
			WindSpeed:           wkFloat(10),
			WindGust:            wkFloat(15),
			Humidity:            wkFloat(0.4),
			Visibility:          wkFloat(20000),
			UVIndex:             wkFloat(3),
			ConditionCode:       "PartlyCloudy",
		})
	}
	sunrise := time.Date(2026, 6, 15, 4, 30, 0, 0, loc).UTC()
	sunset := time.Date(2026, 6, 15, 21, 0, 0, 0, loc).UTC()
	nextSunrise := sunrise.Add(24 * time.Hour)
	nextSunset := sunset.Add(24 * time.Hour)
	r := &weatherKitResponse{
		ForecastHourly: &weatherKitHourlyForecast{
			Metadata: weatherKitMetadata{ExpireTime: now.Add(2 * time.Hour), ReadTime: readTime},
			Hours:    hours,
		},
		ForecastDaily: &weatherKitDailyForecast{
			Metadata: weatherKitMetadata{ExpireTime: now.Add(3 * time.Hour)},
			Days: []weatherKitDay{
				{
					ForecastStart:       startToday,
					TemperatureMin:      wkFloat(10),
					TemperatureMax:      wkFloat(20),
					PressureMin:         wkFloat(1000),
					PressureMax:         wkFloat(1020),
					PrecipitationAmount: wkFloat(2),
					WindSpeedMax:        wkFloat(25),
					MaxUVIndex:          wkFloat(6),
					HumidityAvg:         wkFloat(0.5),
					Sunrise:             wkTimePtr(sunrise),
					Sunset:              wkTimePtr(sunset),
				},
				{
					ForecastStart:  startTomorrow,
					TemperatureMin: wkFloat(12),
					TemperatureMax: wkFloat(22),
					UVIndexMax:     wkFloat(8), // alias accepted
					Sunrise:        wkTimePtr(nextSunrise),
					Sunset:         wkTimePtr(nextSunset),
				},
				{
					ForecastStart:  startTomorrow.AddDate(0, 0, 1),
					TemperatureMax: wkFloat(20),
				},
				{
					ForecastStart:  startTomorrow.AddDate(0, 0, 2),
					TemperatureMin: wkFloat(25),
					TemperatureMax: wkFloat(20),
				},
				{
					ForecastStart:  startTomorrow.AddDate(0, 0, 3),
					TemperatureMin: wkFloat(0),
					TemperatureMax: wkFloat(5),
				},
			},
		},
	}
	series, err := r.weatherSeries(now, "Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	if series.location == nil || series.location.String() != loc.String() ||
		series.timezone != "Europe/Moscow" || series.model != "apple_weatherkit" {
		t.Fatalf("series identity: loc=%v timezone=%q model=%q", series.location, series.timezone, series.model)
	}
	if !series.hourlyUpdatedAt.Equal(readTime) {
		t.Fatalf("hourlyUpdatedAt = %v", series.hourlyUpdatedAt)
	}
	if len(series.days) != 3 {
		t.Fatalf("expected 3 valid dates, got %d: %v", len(series.days), series.days)
	}
	if _, ok := series.days["2026-06-17"]; ok {
		t.Fatal("invalid missing-min row must be skipped")
	}
	if _, ok := series.days["2026-06-18"]; ok {
		t.Fatal("inverted min/max row must be skipped")
	}
	if series.days["2026-06-15"] == nil || series.days["2026-06-16"] == nil || series.days["2026-06-19"] == nil {
		t.Fatalf("valid dates missing: %v", series.days)
	}
	if series.days["2026-06-19"].TempMin != 0 || series.days["2026-06-19"].TempMax != 5 {
		t.Fatalf("valid zero min lost: %+v", series.days["2026-06-19"])
	}
	today := series.days["2026-06-15"]
	if today.Date != "2026-06-15" || today.Timezone != "Europe/Moscow" || today.WeatherModel != "apple_weatherkit" ||
		today.TempMin != 10 || today.TempMax != 20 || today.PressureMinMSL != 1000 || today.PressureMaxMSL != 1020 ||
		today.PrecipSum != 2 || today.WindMax != 25 || today.UVMax != 6 || today.HumidityMean != 50 ||
		!today.DaylightKnown || today.DaylightSeconds != 16.5*3600 || today.Exposure == nil {
		t.Fatalf("today forecast: %+v", today)
	}
	tomorrow := series.days["2026-06-16"]
	if tomorrow.PressureMinMSL != 1019 || tomorrow.PressureMaxMSL != 1042 ||
		tomorrow.UVMax != 8 || tomorrow.HumidityMean != 40 ||
		tomorrow.PrecipSum != 0 || tomorrow.WindMax != 10 || !tomorrow.DaylightKnown ||
		tomorrow.DaylightSeconds != 16.5*3600 || tomorrow.Exposure == nil {
		t.Fatalf("tomorrow forecast with hourly fallbacks: %+v", tomorrow)
	}
	if tomorrow.Exposure.Apparent == nil || *tomorrow.Exposure.Apparent != 18 ||
		!tomorrow.Exposure.PressureKnown || tomorrow.Exposure.Pressure != [4]float64{3, 6, 12, 24} {
		t.Fatalf("tomorrow exposure: %+v", tomorrow.Exposure)
	}
	if !comparableForecast(tomorrow) {
		t.Fatalf("ForecastWeather is not compatible with comparableForecast: %+v", tomorrow)
	}
	// Verify the series can be consumed by the existing planning converter.
	planning := planningHoursFromHourly(series.hourly, loc)
	if len(planning) != 48 || planning[0].Time.Location() != loc {
		t.Fatalf("planning compatibility: len=%d loc=%v", len(planning), planning[0].Time.Location())
	}
}

func TestWeatherKitMappingPlanningAbsoluteTimestampsAndMissingFields(t *testing.T) {
	hour := func(ts string, temp float64) weatherKitHour {
		parsed, err := time.Parse(time.RFC3339, ts)
		if err != nil {
			panic(err)
		}
		return weatherKitHour{
			ForecastStart:       parsed,
			Temperature:         wkFloat(temp),
			TemperatureApparent: wkFloat(temp),
			CloudCover:          wkFloat(0),
			WindSpeed:           wkFloat(5),
			WindGust:            wkFloat(8),
			PrecipitationAmount: wkFloat(0),
			PrecipitationChance: wkFloat(0),
			UVIndex:             wkFloat(0),
			Visibility:          wkFloat(16000),
			ConditionCode:       "Clear",
			SnowfallAmount:      wkFloat(0),
		}
	}
	dst := &weatherKitResponse{ForecastHourly: &weatherKitHourlyForecast{Hours: []weatherKitHour{
		hour("2026-11-01T06:00:00Z", 11), // 01:00 EST (second local occurrence)
		hour("2026-11-01T05:00:00Z", 10), // 01:00 EDT (first local occurrence)
		hour("2026-11-01T07:00:00Z", 12),
	}}}
	hours, err := dst.planningHours("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	if len(hours) != 3 {
		t.Fatalf("dst hours len = %d", len(hours))
	}
	if !hours[0].Time.Equal(time.Date(2026, 11, 1, 5, 0, 0, 0, time.UTC)) ||
		!hours[1].Time.Equal(time.Date(2026, 11, 1, 6, 0, 0, 0, time.UTC)) {
		t.Fatalf("absolute DST order lost: %v %v", hours[0].Time, hours[1].Time)
	}
	if hours[0].Time.In(time.UTC).Hour() != 5 || hours[1].Time.In(time.UTC).Hour() != 6 ||
		hours[0].Time.Equal(hours[1].Time) || hours[0].Time.Hour() != 1 || hours[1].Time.Hour() != 1 {
		t.Fatalf("repeated local hour not preserved absolutely: %v %v", hours[0].Time, hours[1].Time)
	}
	_, off0 := hours[0].Time.Zone()
	_, off1 := hours[1].Time.Zone()
	if off0 == off1 {
		t.Fatalf("expected different offsets across DST fold: %d %d", off0, off1)
	}
	if hours[0].Time.Format(time.RFC3339) != "2026-11-01T01:00:00-04:00" ||
		hours[1].Time.Format(time.RFC3339) != "2026-11-01T01:00:00-05:00" {
		t.Fatalf("DST RFC3339: %s %s", hours[0].Time.Format(time.RFC3339), hours[1].Time.Format(time.RFC3339))
	}
	if hours[0].CloudCoverPct == nil || *hours[0].CloudCoverPct != 0 ||
		hours[0].WeatherCode == nil || *hours[0].WeatherCode != 0 ||
		hours[0].PrecipitationMm == nil || *hours[0].PrecipitationMm != 0 {
		t.Fatalf("valid zero planning values lost: %+v", hours[0])
	}

	half := &weatherKitResponse{ForecastHourly: &weatherKitHourlyForecast{Hours: []weatherKitHour{
		{ForecastStart: time.Date(2026, 6, 15, 8, 30, 0, 0, time.UTC), TemperatureApparent: wkFloat(20)},
	}}}
	halfHours, err := half.planningHours("Asia/Kolkata")
	if err != nil {
		t.Fatal(err)
	}
	if len(halfHours) != 1 || halfHours[0].Time.Format(time.RFC3339) != "2026-06-15T14:00:00+05:30" {
		t.Fatalf("half-hour timezone broken: %+v", halfHours)
	}
	if halfHours[0].CloudCoverPct != nil || halfHours[0].WeatherCode != nil || halfHours[0].PrecipitationMm != nil {
		t.Fatalf("missing optional planning fields invented: %+v", halfHours[0])
	}
	if _, err := half.planningHours("Not/AZone"); err == nil {
		t.Fatal("invalid IANA zone must fail")
	}
}

func TestWeatherKitMappingIndependentDatasetExpiry(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	start := time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)
	makeResponse := func(currentExp, hourlyExp, dailyExp time.Time) *weatherKitResponse {
		hours := make([]weatherKitHour, 0, 24)
		for i := 0; i < 24; i++ {
			hours = append(hours, weatherKitHour{
				ForecastStart:       start.Add(time.Duration(i) * time.Hour),
				Temperature:         wkFloat(10),
				TemperatureApparent: wkFloat(10),
				Pressure:            wkFloat(1010),
				CloudCover:          wkFloat(0.3),
				WindSpeed:           wkFloat(5),
				Daylight:            wkBool(true),
			})
		}
		return &weatherKitResponse{
			CurrentWeather: &weatherKitCurrentWeather{
				Metadata:    weatherKitMetadata{ExpireTime: currentExp},
				AsOf:        now,
				Temperature: wkFloat(10),
				Pressure:    wkFloat(1010),
			},
			ForecastHourly: &weatherKitHourlyForecast{
				Metadata: weatherKitMetadata{ExpireTime: hourlyExp},
				Hours:    hours,
			},
			ForecastDaily: &weatherKitDailyForecast{
				Metadata: weatherKitMetadata{ExpireTime: dailyExp},
				Days: []weatherKitDay{{
					ForecastStart:  start,
					TemperatureMin: wkFloat(5),
					TemperatureMax: wkFloat(15),
					PressureMin:    wkFloat(1000),
					PressureMax:    wkFloat(1020),
					Sunrise:        wkTimePtr(start.Add(5 * time.Hour)),
					Sunset:         wkTimePtr(start.Add(19 * time.Hour)),
				}},
			},
		}
	}

	if _, err := makeResponse(now.Add(-time.Minute), now.Add(time.Hour), now.Add(2*time.Hour)).weather(now, "UTC"); err == nil {
		t.Fatal("expired current must fail live mapping")
	}
	if _, err := makeResponse(now.Add(-time.Minute), now.Add(time.Hour), now.Add(2*time.Hour)).weatherSeries(now, "UTC"); err != nil {
		t.Fatalf("expired current must not break daily series: %v", err)
	}

	hourlyExpired := makeResponse(now.Add(time.Hour), now.Add(-time.Minute), now.Add(2*time.Hour))
	w, err := hourlyExpired.weather(now, "UTC")
	if err != nil {
		t.Fatal(err)
	}
	if w.Exposure != nil || w.PressureTrend3h != 0 || !w.DaylightKnown || w.DaylightSeconds != 14*3600 ||
		w.PressureMinMSL != 1000 || w.PressureMaxMSL != 1020 {
		t.Fatalf("expired hourly should be ignored independently: %+v", w)
	}
	series, err := hourlyExpired.weatherSeries(now, "UTC")
	if err != nil {
		t.Fatal(err)
	}
	day := series.days["2026-06-15"]
	if day == nil || day.Exposure != nil || !day.DaylightKnown || day.DaylightSeconds != 14*3600 ||
		day.PressureMinMSL != 1000 || day.PressureMaxMSL != 1020 || !series.hourlyUpdatedAt.IsZero() {
		t.Fatalf("expired hourly in series: %+v", day)
	}

	dailyExpired := makeResponse(now.Add(time.Hour), now.Add(2*time.Hour), now.Add(-time.Minute))
	w, err = dailyExpired.weather(now, "UTC")
	if err != nil {
		t.Fatal(err)
	}
	if w.Exposure == nil || w.PressureMinMSL != 1010 || w.PressureMaxMSL != 1010 ||
		w.TempMin != 10 || w.TempMax != 10 || !w.DaylightKnown || w.DaylightSeconds != 24*3600 {
		t.Fatalf("expired daily should be ignored independently: %+v", w)
	}
	if _, err := dailyExpired.weatherSeries(now, "UTC"); err == nil {
		t.Fatal("expired daily must fail series mapping")
	}
}

func TestWeatherKitMappingConditionCodes(t *testing.T) {
	cases := []struct {
		code string
		want int
		ok   bool
	}{
		{"Clear", 0, true},
		{"MostlyClear", 0, true},
		{"PartlyCloudy", 2, true},
		{"Cloudy", 3, true},
		{"Foggy", 45, true},
		{"Haze", 5, true},
		{"Smoky", 4, true},
		{"Breezy", 0, false},
		{"Windy", 0, false},
		{"Rain", 61, true},
		{"HeavyRain", 65, true},
		{"Snow", 71, true},
		{"HeavySnow", 75, true},
		{"Thunderstorms", 95, true},
		{"StrongThunderstorms", 99, true},
		{"", 0, false},
		{"NotACode", 0, false},
	}
	for _, tc := range cases {
		got, ok := weatherKitWMO(tc.code)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Errorf("weatherKitWMO(%q) = (%d,%v), want (%d,%v)", tc.code, got, ok, tc.want, tc.ok)
		}
		if ok && (tc.code == "Haze" || tc.code == "Smoky") && got == 45 {
			t.Errorf("%s must not map to fog code 45", tc.code)
		}
	}
}
