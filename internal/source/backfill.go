package source

import (
	"context"
	"fmt"
	"time"

	"psp/internal/model"
)

// backfill.go — восстановление истории прошедших дней через past_days
// Open-Meteo (до 92 дней; данные модельные/ERA5, не наблюдения, но для
// обучающих пар «условия дня → оценка самочувствия» этого достаточно).

// DayWeather — один прошедший день: локальная дата + сводка погоды.
type DayWeather struct {
	Date    string         `json:"date"` // YYYY-MM-DD в локальной таймзоне
	Weather *model.Weather `json:"weather"`
}

// DayAQ — один прошедший день: агрегат качества воздуха по часам.
type DayAQ struct {
	Date   string  `json:"date"`
	EAQI   float64 `json:"european_aqi"`
	PM25   float64 `json:"pm2_5"`
	Pollen float64 `json:"pollen_sum"`
}

// FetchPastDays — прошедшие дни погоды (сегодня и завтра исключены).
func (c *Client) FetchPastDays(ctx context.Context, lat, lon float64, days int) ([]DayWeather, error) {
	u := fmt.Sprintf(
		"%s?latitude=%s&longitude=%s&past_days=%d"+
			"&daily=weather_code,temperature_2m_max,temperature_2m_min,pressure_msl_max,pressure_msl_min,"+
			"precipitation_sum,wind_speed_10m_max,uv_index_max,relative_humidity_2m_mean,"+
			"sunrise,sunset,daylight_duration"+
			"&timezone=auto",
		omForecastURL, fnum(lat), fnum(lon), days)

	var r struct {
		Timezone         string `json:"timezone"`
		UTCOffsetSeconds int    `json:"utc_offset_seconds"`
		Daily            struct {
			Time             []string  `json:"time"`
			Sunrise          []string  `json:"sunrise"`
			Sunset           []string  `json:"sunset"`
			DaylightDuration []float64 `json:"daylight_duration"`
			WeatherCode      []int     `json:"weather_code"`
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

	today := time.Now().UTC().
		Add(time.Duration(r.UTCOffsetSeconds) * time.Second).
		Format("2006-01-02")

	out := make([]DayWeather, 0, days)
	for i, d := range r.Daily.Time {
		if d >= today {
			continue // только прошедшие дни
		}
		f := func(s []float64) float64 { return atOr(s, i) }
		str := func(s []string) string {
			if i < len(s) {
				return s[i]
			}
			return ""
		}
		tempMax, tempMin := f(r.Daily.TempMax), f(r.Daily.TempMin)
		pMax, pMin := f(r.Daily.PressureMax), f(r.Daily.PressureMin)
		code := 0
		if i < len(r.Daily.WeatherCode) {
			code = r.Daily.WeatherCode[i]
		}
		windMax, uvMax := f(r.Daily.WindMax), f(r.Daily.UVMax)
		precipSum, humMean := f(r.Daily.PrecipSum), f(r.Daily.HumidityMean)
		w := &model.Weather{
			Timezone:        r.Timezone,
			Time:            d + "T12:00",
			Temperature:     (tempMax + tempMin) / 2,
			ApparentTemp:    (tempMax + tempMin) / 2,
			SurfacePressure: (pMax + pMin) / 2,
			PressureMSL:     (pMax + pMin) / 2,
			WindSpeed:       windMax,
			Precipitation:   precipSum,
			WeatherCode:     code,
			UVIndex:         uvMax,
			Sunrise:         str(r.Daily.Sunrise),
			Sunset:          str(r.Daily.Sunset),
			DaylightSeconds: f(r.Daily.DaylightDuration),
			TempMin:         tempMin,
			TempMax:         tempMax,
			PressureMinMSL:  pMin,
			PressureMaxMSL:  pMax,
			WindMax:         windMax,
			UVMax:           uvMax,
			PrecipSum:       precipSum,
			HumidityMean:    humMean,
			Humidity:        humMean,
		}
		out = append(out, DayWeather{Date: d, Weather: w})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("backfill: no past days returned")
	}
	return out, nil
}

// FetchPastAQDays — прошедшие дни качества воздуха: средние EAQI и PM2.5,
// максимум суммы пыльцы за час, агрегированные по дням.
func (c *Client) FetchPastAQDays(ctx context.Context, lat, lon float64, days int) ([]DayAQ, error) {
	u := fmt.Sprintf(
		"%s?latitude=%s&longitude=%s&past_days=%d&forecast_days=0"+
			"&hourly=european_aqi,pm2_5,alder_pollen,birch_pollen,grass_pollen,ragweed_pollen"+
			"&timezone=auto",
		omAQURL, fnum(lat), fnum(lon), days)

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

	type acc struct {
		eaqiSum, pm25Sum, pollenMax float64
		n                           int
	}
	byDay := make(map[string]*acc)
	var order []string
	for i, ts := range r.Hourly.Time {
		if len(ts) < 10 {
			continue
		}
		d := ts[:10]
		a := byDay[d]
		if a == nil {
			a = &acc{}
			byDay[d] = a
			order = append(order, d)
		}
		a.n++
		a.eaqiSum += atOr(r.Hourly.EuropeanAQI, i)
		a.pm25Sum += atOr(r.Hourly.PM25, i)
		pollen := atOr(r.Hourly.AlderPollen, i) + atOr(r.Hourly.BirchPollen, i) +
			atOr(r.Hourly.GrassPollen, i) + atOr(r.Hourly.RagweedPollen, i)
		if pollen > a.pollenMax {
			a.pollenMax = pollen
		}
	}

	out := make([]DayAQ, 0, len(order))
	for _, d := range order {
		a := byDay[d]
		if a.n == 0 {
			continue
		}
		out = append(out, DayAQ{
			Date:   d,
			EAQI:   a.eaqiSum / float64(a.n),
			PM25:   a.pm25Sum / float64(a.n),
			Pollen: a.pollenMax,
		})
	}
	return out, nil
}
