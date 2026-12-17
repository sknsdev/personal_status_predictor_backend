package wellbeing

import (
	"math"

	"psp/internal/model"
)

// AggFromConditions — дневной агрегат из мгновенного снапшота условий
// (live-вектор «сегодня» для личной остаточной модели). Извлечение полей
// зеркалит DayQualityIndex (index.go:108-157), чтобы train и serve видели
// одни и те же величины. Мин/макс давления — из дневных полей погоды,
// иначе грубая оценка p ± |тренд за 3 ч| (внутрисуточный ход).
func AggFromConditions(c *model.Conditions) DayAgg {
	var a DayAgg
	if c == nil {
		return a
	}
	if c.Weather != nil {
		w := c.Weather
		a.PressureMSL = w.PressureMSL
		if w.PressureMinMSL != 0 || w.PressureMaxMSL != 0 {
			a.PressureMin, a.PressureMax = w.PressureMinMSL, w.PressureMaxMSL
		} else {
			a.PressureMin = w.PressureMSL - math.Abs(w.PressureTrend3h)
			a.PressureMax = w.PressureMSL + math.Abs(w.PressureTrend3h)
		}
		a.TempMean = w.Temperature
		if w.TempMax != 0 || w.TempMin != 0 {
			a.TempMean = (w.TempMax + w.TempMin) / 2
		}
		a.Humidity = w.Humidity
		a.UV = w.UVIndex
		a.Wind = w.WindSpeed
		a.Precip = w.Precipitation
		// дневные агрегаты — те же, что в rollup и прогнозе (см. DayQualityIndex)
		if w.HumidityMean > 0 {
			a.Humidity = w.HumidityMean
		}
		if w.UVMax > 0 {
			a.UV = w.UVMax
		}
		if w.WindMax > 0 {
			a.Wind = w.WindMax
		}
		if w.PrecipSum > 0 {
			a.Precip = w.PrecipSum
		}
	}
	if c.AirQuality != nil {
		a.EAQI = c.AirQuality.EuropeanAQI
		a.PM25 = c.AirQuality.PM25
		for _, p := range c.AirQuality.Pollen {
			a.Pollen += p
		}
		if c.AirQuality.DayEAQI > 0 {
			a.EAQI = c.AirQuality.DayEAQI
		}
		if c.AirQuality.DayPM25 > 0 {
			a.PM25 = c.AirQuality.DayPM25
		}
		if c.AirQuality.DayPollenMax > 0 {
			a.Pollen = c.AirQuality.DayPollenMax
		}
	}
	if c.SpaceWeather != nil {
		kp := 0.0
		if c.SpaceWeather.IPG != nil {
			kp = float64(c.SpaceWeather.IPG.Magnetic.Kp)
		}
		if c.SpaceWeather.KpLatest != nil && c.SpaceWeather.KpLatest.Kp > kp {
			kp = c.SpaceWeather.KpLatest.Kp
		}
		a.Kp = kp
	}
	return a
}

// AggFromForecastDay — дневной агрегат из прогноза «завтра»
// (прогнозный вектор для ml_delta). Дневные min/max берутся напрямую.
// Влажность в дневном прогнозе недоступна — нейтральные 50%
// (humidity_dev = 0, фича не шумит).
func AggFromForecastDay(f *model.ForecastDay) DayAgg {
	var a DayAgg
	if f == nil {
		return a
	}
	if f.ForecastWeather != nil {
		w := f.ForecastWeather
		a.PressureMSL = (w.PressureMaxMSL + w.PressureMinMSL) / 2
		a.PressureMin, a.PressureMax = w.PressureMinMSL, w.PressureMaxMSL
		a.TempMean = (w.TempMax + w.TempMin) / 2
		a.UV = w.UVMax
		a.Wind = w.WindMax
		a.Precip = w.PrecipSum
		a.Humidity = w.HumidityMean
	}
	if f.AQForecast != nil {
		a.EAQI = f.AQForecast.EAQI
		a.PM25 = f.AQForecast.PM25
		a.Pollen = f.AQForecast.PollenSum
	}
	a.Kp = f.KpAssumed
	if a.Humidity == 0 {
		a.Humidity = 50 // влажность в прогнозе недоступна — нейтральные 50%
	}
	return a
}
