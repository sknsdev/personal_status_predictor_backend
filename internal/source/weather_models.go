package source

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"psp/internal/metrics"
	"psp/internal/model"
	"psp/internal/wellbeing"
)

const bestMatch = "best_match"

var weatherModels = [...]string{bestMatch, "ecmwf_ifs", "icon_global"}

// FetchWeather не увеличивает число запросов при исправном основном источнике.
func (c *Client) FetchWeather(ctx context.Context, lat, lon float64) (*model.Weather, error) {
	if c.http.Timeout > 0 {
		limited, cancel := context.WithTimeout(ctx, c.http.Timeout)
		defer cancel()
		ctx = limited
	}
	var first error
	for _, name := range weatherModels {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		w, err := c.openmeteoModel(ctx, lat, lon, name)
		metrics.ObserveSource("current_"+name, err)
		if err == nil {
			return w, nil
		}
		if first == nil {
			first = err
		}
	}
	return nil, first
}

// FetchWeatherForecast возвращает основной или первый доступный резервный прогноз.
func (c *Client) FetchWeatherForecast(ctx context.Context, lat, lon float64) (*model.ForecastWeather, error) {
	w, _, err := c.weatherForecasts(ctx, lat, lon)
	return w, err
}

func (c *Client) weatherForecasts(ctx context.Context, lat, lon float64) (*model.ForecastWeather, []*model.ForecastWeather, error) {
	series, loc, err := c.weatherForecastSeries(ctx, lat, lon, 2)
	if err != nil {
		return nil, nil, err
	}
	date := time.Now().In(loc).AddDate(0, 0, 1).Format(time.DateOnly)
	w, others := selectForecast(series, date)
	if w == nil {
		return nil, nil, fmt.Errorf("weather forecast: no row for %s", date)
	}
	return w, others, nil
}

func (c *Client) weatherForecastSeries(ctx context.Context, lat, lon float64, days int) ([len(weatherModels)]weatherSeries, *time.Location, error) {
	var results [len(weatherModels)]weatherSeries
	var errs [len(weatherModels)]error
	var wg sync.WaitGroup
	for i, name := range weatherModels {
		wg.Go(func() {
			request := ctx
			if i != 0 {
				limited, cancel := context.WithTimeout(ctx, 4*time.Second)
				defer cancel()
				request = limited
			}
			results[i], errs[i] = c.forecastModel(request, lat, lon, name, days)
			metrics.ObserveSource("forecast_"+name, errs[i])
		})
	}
	wg.Wait()
	for _, s := range results {
		if s.location != nil {
			return results, s.location, nil
		}
	}
	return results, nil, errs[0]
}

func selectForecast(series [len(weatherModels)]weatherSeries, date string) (*model.ForecastWeather, []*model.ForecastWeather) {
	var results [len(weatherModels)]*model.ForecastWeather
	for i, s := range series {
		results[i] = s.days[date]
	}
	for i, w := range results {
		if comparableForecast(w) {
			return w, results[i+1:]
		}
	}
	for i, w := range results {
		if w != nil {
			return w, results[i+1:]
		}
	}
	return nil, nil
}

func comparableForecast(w *model.ForecastWeather) bool {
	return w != nil && w.Exposure != nil && w.Exposure.Apparent != nil && w.Exposure.PressureKnown && w.DaylightKnown && w.PressureMinMSL > 0 && w.PressureMaxMSL >= w.PressureMinMSL
}

// Меняем только погодную модель. УФ и видимость доступны не у всех
// поставщиков, поэтому оставляем их одинаковыми во всех сценариях.
func compareModels(f *model.ForecastDay, alternatives []*model.ForecastWeather, climate *model.ClimateNormals) {
	base := f.ForecastWeather
	lo, hi := f.DayIndex.Score, f.DayIndex.Score
	f.ModelScores = map[string]float64{base.WeatherModel: lo}
	for _, candidate := range alternatives {
		if !comparableForecast(candidate) || !comparableForecast(base) || candidate.Date != base.Date {
			continue
		}
		w, e := *candidate, *candidate.Exposure
		w.UVMax = base.UVMax
		e.FogHours = base.Exposure.FogHours
		w.Exposure = &e
		di := wellbeing.ForecastDayIndex(&model.ForecastDay{ForecastWeather: &w, AQForecast: f.AQForecast, StormLevel: f.StormLevel, KpAssumed: f.KpAssumed, KpSource: f.KpSource}, climate)
		if di.Coverage != f.DayIndex.Coverage {
			continue
		}
		f.ModelScores[w.WeatherModel] = di.Score
		lo, hi = min(lo, di.Score), max(hi, di.Score)
	}
	f.ModelSpread = nil
	if len(f.ModelScores) > 1 {
		spread := math.Round((hi-lo)*10) / 10
		f.ModelSpread = &spread
	}
}
