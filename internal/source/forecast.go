package source

import (
	"context"
	"fmt"
	"time"

	"psp/internal/model"
)

func (c *Client) forecastModel(ctx context.Context, lat, lon float64, name string) (*model.ForecastWeather, error) {
	u := fmt.Sprintf(
		"%s?latitude=%s&longitude=%s"+
			hourlyExposure+"&daily=temperature_2m_max,temperature_2m_min,pressure_msl_max,pressure_msl_min,"+
			"precipitation_sum,wind_speed_10m_max,uv_index_max,relative_humidity_2m_mean,"+
			"sunrise,sunset,daylight_duration"+
			"&past_days=1&forecast_days=2&timezone=auto",
		omForecastURL, fnum(lat), fnum(lon))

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
		return nil, err
	}

	tomorrow := time.Now().UTC().
		Add(time.Duration(r.UTCOffsetSeconds)*time.Second).
		AddDate(0, 0, 1).Format("2006-01-02")

	for i, d := range r.Daily.Time {
		if d != tomorrow {
			continue
		}
		if !present(r.Daily.TempMin, i) || !present(r.Daily.TempMax, i) || *r.Daily.TempMin[i] > *r.Daily.TempMax[i] {
			return nil, fmt.Errorf("%s: missing or invalid daily temperature", name)
		}
		at := func(s []*float64) float64 { return sample(s, i) }
		str := func(s []string) string {
			if i < len(s) {
				return s[i]
			}
			return ""
		}
		return &model.ForecastWeather{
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
		}, nil
	}
	return nil, fmt.Errorf("weather forecast: no row for %s", tomorrow)
}

// FetchAQForecast — завтрашнее качество воздуха: средние за день EAQI и PM2.5,
// максимум суммы пыльцы по часам.
func (c *Client) FetchAQForecast(ctx context.Context, lat, lon float64) (*model.AQForecast, error) {
	u := fmt.Sprintf(
		"%s?latitude=%s&longitude=%s"+
			"&hourly=european_aqi,pm2_5,alder_pollen,birch_pollen,grass_pollen,ragweed_pollen"+
			"&forecast_days=2&timezone=auto",
		omAQURL, fnum(lat), fnum(lon))

	var r struct {
		UTCOffsetSeconds int       `json:"utc_offset_seconds"`
		Hourly           HourlyAir `json:"hourly"`
	}
	if err := getJSON(ctx, c.http, u, &r); err != nil {
		return nil, err
	}

	tomorrow := time.Now().UTC().
		Add(time.Duration(r.UTCOffsetSeconds)*time.Second).
		AddDate(0, 0, 1).Format("2006-01-02")

	days, _ := r.Hourly.days()
	a, ok := days[tomorrow]
	if !ok {
		return nil, fmt.Errorf("air quality forecast: no hourly rows for %s", tomorrow)
	}
	return &model.AQForecast{Date: tomorrow, EAQI: a.EAQI, PM25: a.PM25, PollenSum: a.Pollen}, nil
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
