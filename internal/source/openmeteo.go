package source

import (
	"context"
	"fmt"
	"time"

	"psp/internal/model"
)

const omForecastURL = "https://api.open-meteo.com/v1/forecast"

func (c *Client) openmeteoModel(ctx context.Context, lat, lon float64, name string) (*model.Weather, error) {
	u := fmt.Sprintf(
		"%s?latitude=%s&longitude=%s"+
			"&current=temperature_2m,relative_humidity_2m,apparent_temperature,surface_pressure,pressure_msl,"+
			"wind_speed_10m,wind_gusts_10m,wind_direction_10m,cloud_cover,precipitation,weather_code,uv_index"+
			hourlyExposure+",surface_pressure"+
			"&daily=sunrise,sunset,daylight_duration,temperature_2m_max,temperature_2m_min,"+
			"pressure_msl_max,pressure_msl_min,precipitation_sum,wind_speed_10m_max,uv_index_max,relative_humidity_2m_mean"+
			"&past_days=2&forecast_days=2&timezone=auto",
		omForecastURL, fnum(lat), fnum(lon))

	if name != bestMatch {
		u += "&models=" + name
	}
	var r struct {
		Timezone         string `json:"timezone"`
		UTCOffsetSeconds int    `json:"utc_offset_seconds"`
		Current          struct {
			Time             string   `json:"time"`
			Temperature2M    *float64 `json:"temperature_2m"`
			RelativeHumidity float64  `json:"relative_humidity_2m"`
			ApparentTemp     float64  `json:"apparent_temperature"`
			SurfacePressure  float64  `json:"surface_pressure"`
			PressureMSL      float64  `json:"pressure_msl"`
			WindSpeed10M     float64  `json:"wind_speed_10m"`
			WindGusts10M     float64  `json:"wind_gusts_10m"`
			WindDirection10M float64  `json:"wind_direction_10m"`
			CloudCover       float64  `json:"cloud_cover"`
			Precipitation    float64  `json:"precipitation"`
			WeatherCode      int      `json:"weather_code"`
			UVIndex          float64  `json:"uv_index"`
		} `json:"current"`
		Hourly struct {
			hourlyWeather
			SurfacePressure []float64 `json:"surface_pressure"`
		} `json:"hourly"`
		Daily struct {
			Time             []string   `json:"time"`
			Sunrise          []string   `json:"sunrise"`
			Sunset           []string   `json:"sunset"`
			DaylightDuration []*float64 `json:"daylight_duration"`
			TempMax          []*float64 `json:"temperature_2m_max"`
			TempMin          []*float64 `json:"temperature_2m_min"`
			PressureMax      []float64  `json:"pressure_msl_max"`
			PressureMin      []float64  `json:"pressure_msl_min"`
			PrecipSum        []float64  `json:"precipitation_sum"`
			WindMax          []float64  `json:"wind_speed_10m_max"`
			UVMax            []float64  `json:"uv_index_max"`
			HumidityMean     []float64  `json:"relative_humidity_2m_mean"`
		} `json:"daily"`
	}
	if err := getJSON(ctx, c.http, u, &r); err != nil {
		return nil, err
	}

	// наивное «сейчас» в таймзоне ответа — для поиска индексов в массивах
	nowN := time.Now().UTC().Add(time.Duration(r.UTCOffsetSeconds) * time.Second)
	const hmLayout = "2006-01-02T15:04"
	const dayLayout = "2006-01-02"

	if r.Current.Temperature2M == nil || r.Current.Time == "" {
		return nil, fmt.Errorf("%s: missing current weather", name)
	}
	w := &model.Weather{
		WeatherModel:    name,
		Timezone:        r.Timezone,
		Time:            r.Current.Time,
		Temperature:     *r.Current.Temperature2M,
		ApparentTemp:    r.Current.ApparentTemp,
		Humidity:        r.Current.RelativeHumidity,
		SurfacePressure: r.Current.SurfacePressure,
		PressureMSL:     r.Current.PressureMSL,
		WindSpeed:       r.Current.WindSpeed10M,
		WindGusts:       r.Current.WindGusts10M,
		WindDirection:   r.Current.WindDirection10M,
		CloudCover:      r.Current.CloudCover,
		Precipitation:   r.Current.Precipitation,
		WeatherCode:     r.Current.WeatherCode,
		UVIndex:         r.Current.UVIndex,
	}

	// тренд давления за 3 часа
	if idx := nearestIdx(r.Hourly.Time, nowN, hmLayout); idx >= 3 && idx < len(r.Hourly.SurfacePressure) {
		w.PressureTrend3h = r.Hourly.SurfacePressure[idx] - r.Hourly.SurfacePressure[idx-3]
	}

	// сегодняшние дневные значения
	today := nowN.Format(dayLayout)
	loc := forecastLocation(r.Timezone, r.UTCOffsetSeconds)
	if dayStart, err := time.ParseInLocation(time.DateOnly, today, loc); err == nil {
		w.DayEndsAt = dayStart.AddDate(0, 0, 1)
	}
	w.Exposure = r.Hourly.day(today)
	for i, d := range r.Daily.Time {
		if d == today {
			if i < len(r.Daily.Sunrise) {
				w.Sunrise = r.Daily.Sunrise[i]
			}
			if i < len(r.Daily.Sunset) {
				w.Sunset = r.Daily.Sunset[i]
			}
			if i < len(r.Daily.DaylightDuration) && r.Daily.DaylightDuration[i] != nil {
				w.DaylightKnown = true
				w.DaylightSeconds = *r.Daily.DaylightDuration[i]
			}
			if present(r.Daily.TempMax, i) && present(r.Daily.TempMin, i) {
				w.TempMax = *r.Daily.TempMax[i]
				w.TempMin = *r.Daily.TempMin[i]
			}
			if i < len(r.Daily.PressureMax) && i < len(r.Daily.PressureMin) {
				w.PressureMaxMSL = r.Daily.PressureMax[i]
				w.PressureMinMSL = r.Daily.PressureMin[i]
			}
			if i < len(r.Daily.PrecipSum) {
				w.PrecipSum = r.Daily.PrecipSum[i]
			}
			if i < len(r.Daily.WindMax) {
				w.WindMax = r.Daily.WindMax[i]
			}
			if i < len(r.Daily.UVMax) {
				w.UVMax = r.Daily.UVMax[i]
			}
			if i < len(r.Daily.HumidityMean) {
				w.HumidityMean = r.Daily.HumidityMean[i]
			}
			break
		}
	}
	return w, nil
}
