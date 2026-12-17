package source

import (
	"context"
	"fmt"
	"time"

	"psp/internal/model"
)

// FetchWeatherForecast — завтрашняя строка daily-прогноза Open-Meteo.
func (c *Client) FetchWeatherForecast(ctx context.Context, lat, lon float64) (*model.ForecastWeather, error) {
	u := fmt.Sprintf(
		"%s?latitude=%s&longitude=%s"+
			"&daily=temperature_2m_max,temperature_2m_min,pressure_msl_max,pressure_msl_min,"+
			"precipitation_sum,wind_speed_10m_max,uv_index_max,relative_humidity_2m_mean,"+
			"sunrise,sunset,daylight_duration"+
			"&forecast_days=2&timezone=auto",
		omForecastURL, fnum(lat), fnum(lon))

	var r struct {
		UTCOffsetSeconds int `json:"utc_offset_seconds"`
		Daily            struct {
			Time             []string  `json:"time"`
			Sunrise          []string  `json:"sunrise"`
			Sunset           []string  `json:"sunset"`
			DaylightDuration []float64 `json:"daylight_duration"`
			TempMax          []float64 `json:"temperature_2m_max"`
			TempMin          []float64 `json:"temperature_2m_min"`
			PressureMax      []float64 `json:"pressure_msl_max"`
			PressureMin      []float64 `json:"pressure_msl_min"`
			PrecipSum        []float64 `json:"precipitation_sum"`
			WindMax          []float64 `json:"wind_speed_10m_max"`
			UVMax            []float64 `json:"uv_index_max"`
			HumidityMean     []float64 `json:"relative_humidity_2m_mean"`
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
		at := func(s []float64) float64 {
			if i < len(s) {
				return s[i]
			}
			return 0
		}
		str := func(s []string) string {
			if i < len(s) {
				return s[i]
			}
			return ""
		}
		return &model.ForecastWeather{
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
			DaylightSeconds: at(r.Daily.DaylightDuration),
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
		UTCOffsetSeconds int `json:"utc_offset_seconds"`
		Hourly           struct {
			Time          []string  `json:"time"`
			EuropeanAQI   []float64 `json:"european_aqi"`
			PM25          []float64 `json:"pm2_5"`
			AlderPollen   []float64 `json:"alder_pollen"`
			BirchPollen   []float64 `json:"birch_pollen"`
			GrassPollen   []float64 `json:"grass_pollen"`
			RagweedPollen []float64 `json:"ragweed_pollen"`
		} `json:"hourly"`
	}
	if err := getJSON(ctx, c.http, u, &r); err != nil {
		return nil, err
	}

	tomorrow := time.Now().UTC().
		Add(time.Duration(r.UTCOffsetSeconds)*time.Second).
		AddDate(0, 0, 1).Format("2006-01-02")

	var eaqiSum, pm25Sum, pollenMax float64
	var n int
	for i, ts := range r.Hourly.Time {
		if len(ts) < 10 || ts[:10] != tomorrow {
			continue
		}
		n++
		eaqiSum += atOr(r.Hourly.EuropeanAQI, i)
		pm25Sum += atOr(r.Hourly.PM25, i)
		pollen := atOr(r.Hourly.AlderPollen, i) + atOr(r.Hourly.BirchPollen, i) +
			atOr(r.Hourly.GrassPollen, i) + atOr(r.Hourly.RagweedPollen, i)
		if pollen > pollenMax {
			pollenMax = pollen
		}
	}
	if n == 0 {
		return nil, fmt.Errorf("air quality forecast: no hourly rows for %s", tomorrow)
	}
	return &model.AQForecast{
		Date:      tomorrow,
		EAQI:      eaqiSum / float64(n),
		PM25:      pm25Sum / float64(n),
		PollenSum: pollenMax,
	}, nil
}

func atOr(s []float64, i int) float64 {
	if i < len(s) {
		return s[i]
	}
	return 0
}
