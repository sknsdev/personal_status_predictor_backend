package source

import (
	"context"
	"fmt"
	"time"

	"psp/internal/model"
)

type weatherSeries struct {
	location        *time.Location
	timezone        string
	model           string
	hourly          hourlyWeather
	hourlyUpdatedAt time.Time
	days            map[string]*model.ForecastWeather
}

func forecastLocation(zone string, offset int) *time.Location {
	if zone != "" {
		if loc, err := time.LoadLocation(zone); err == nil {
			return loc
		}
	}
	return time.FixedZone(zone, offset)
}

func (c *Client) forecastModel(ctx context.Context, lat, lon float64, name string, days int) (weatherSeries, error) {
	u := fmt.Sprintf(
		"%s?latitude=%s&longitude=%s"+
			hourlyExposure+"&daily=temperature_2m_max,temperature_2m_min,pressure_msl_max,pressure_msl_min,"+
			"precipitation_sum,wind_speed_10m_max,uv_index_max,relative_humidity_2m_mean,"+
			"sunrise,sunset,daylight_duration"+
			"&past_days=1&forecast_days=%d&timezone=auto",
		omForecastURL, fnum(lat), fnum(lon), days)

	if name != bestMatch {
		u += "&models=" + name
	}
	var r struct {
		Timezone         string        `json:"timezone"`
		UTCOffsetSeconds int           `json:"utc_offset_seconds"`
		Hourly           hourlyWeather `json:"hourly"`
		Daily            struct {
			Time             []string   `json:"time"`
			Sunrise          []string   `json:"sunrise"`
			Sunset           []string   `json:"sunset"`
			DaylightDuration []*float64 `json:"daylight_duration"`
			TempMax          []*float64 `json:"temperature_2m_max"`
			TempMin          []*float64 `json:"temperature_2m_min"`
			PressureMax      []*float64 `json:"pressure_msl_max"`
			PressureMin      []*float64 `json:"pressure_msl_min"`
			PrecipSum        []*float64 `json:"precipitation_sum"`
			WindMax          []*float64 `json:"wind_speed_10m_max"`
			UVMax            []*float64 `json:"uv_index_max"`
			HumidityMean     []*float64 `json:"relative_humidity_2m_mean"`
		} `json:"daily"`
	}
	if err := getJSON(ctx, c.http, u, &r); err != nil {
		return weatherSeries{}, err
	}

	timezone := r.Timezone
	if timezone == "" {
		timezone = forecastLocation(r.Timezone, r.UTCOffsetSeconds).String()
	}
	out := weatherSeries{
		location:        forecastLocation(r.Timezone, r.UTCOffsetSeconds),
		timezone:        timezone,
		model:           name,
		hourly:          r.Hourly,
		hourlyUpdatedAt: time.Now().UTC(),
		days:            make(map[string]*model.ForecastWeather, len(r.Daily.Time)),
	}
	for i, d := range r.Daily.Time {
		if !present(r.Daily.TempMin, i) || !present(r.Daily.TempMax, i) || *r.Daily.TempMin[i] > *r.Daily.TempMax[i] {
			continue
		}
		at := func(s []*float64) float64 { return sample(s, i) }
		str := func(s []string) string {
			if i < len(s) {
				return s[i]
			}
			return ""
		}
		out.days[d] = &model.ForecastWeather{
			Timezone:        r.Timezone,
			WeatherModel:    name,
			Date:            d,
			TempMax:         at(r.Daily.TempMax),
			TempMin:         at(r.Daily.TempMin),
			PressureMaxMSL:  at(r.Daily.PressureMax),
			PressureMinMSL:  at(r.Daily.PressureMin),
			PrecipSum:       at(r.Daily.PrecipSum),
			WindMax:         at(r.Daily.WindMax),
			UVMax:           at(r.Daily.UVMax),
			HumidityMean:    at(r.Daily.HumidityMean),
			Sunrise:         str(r.Daily.Sunrise),
			Sunset:          str(r.Daily.Sunset),
			DaylightSeconds: sample(r.Daily.DaylightDuration, i),
			Exposure:        r.Hourly.day(d),
			DaylightKnown:   present(r.Daily.DaylightDuration, i),
		}
	}
	if len(out.days) == 0 {
		return weatherSeries{}, fmt.Errorf("%s: no valid daily weather rows", name)
	}
	return out, nil
}

// FetchAQForecast — завтрашнее качество воздуха: средние за день EAQI и PM2.5,
// максимум суммы пыльцы по часам.
func (c *Client) FetchAQForecast(ctx context.Context, lat, lon float64) (*model.AQForecast, error) {
	days, loc, err := c.airForecastDays(ctx, lat, lon, 2)
	if err != nil {
		return nil, err
	}
	tomorrow := time.Now().In(loc).AddDate(0, 0, 1).Format(time.DateOnly)
	if a := days[tomorrow]; a != nil {
		return a, nil
	}
	return nil, fmt.Errorf("air quality forecast: no data for %s", tomorrow)
}

func (c *Client) airForecastDays(ctx context.Context, lat, lon float64, count int) (map[string]*model.AQForecast, *time.Location, error) {
	u := fmt.Sprintf(
		"%s?latitude=%s&longitude=%s"+
			airQuery+
			"&forecast_days=%d&timezone=auto",
		omAQURL, fnum(lat), fnum(lon), count)

	var r struct {
		Timezone         string    `json:"timezone"`
		UTCOffsetSeconds int       `json:"utc_offset_seconds"`
		Hourly           HourlyAir `json:"hourly"`
	}
	if err := getJSON(ctx, c.http, u, &r); err != nil {
		return nil, nil, err
	}

	days, _ := r.Hourly.days()
	out := make(map[string]*model.AQForecast, len(days))
	for date, a := range days {
		_, hasEAQI := a.AirMeans["eaqi"]
		_, hasPM25 := a.AirMeans["pm25"]
		if hasEAQI || hasPM25 || len(a.PollenPeaks) > 0 {
			out[date] = &model.AQForecast{Date: date, EAQI: a.EAQI, PM25: a.PM25, PollenSum: a.Pollen, PollenPeaks: a.PollenPeaks, AirMeans: a.AirMeans}
		}
	}
	return out, forecastLocation(r.Timezone, r.UTCOffsetSeconds), nil
}

func atOr(s []float64, i int) float64 {
	if i < len(s) {
		return s[i]
	}
	return 0
}

func present(s []*float64, i int) bool { return i >= 0 && i < len(s) && s[i] != nil }
func sample(s []*float64, i int) float64 {
	if present(s, i) {
		return *s[i]
	}
	return 0
}
