// Package wellbeing — индекс качества дня и предсказание самочувствия.
//
// Индекс качества дня (0-100) — объяснимая эвристика над природными условиями:
// стартуем от 100 и вычитаем штрафы за каждый фактор, влияющий на
// самочувствие (перепады давления, жару/холод, AQI, пыльцу, тёплую ночь,
// короткий световой день и т.д.). Каждый штраф виден в Factors.
package wellbeing

import (
	"math"

	"psp/internal/model"
)

// coreVals — общий набор значений для расчёта индекса.
// Заполняется из текущих условий (Conditions) или из прогноза (ForecastDay).
// Температура и длительность дня могут быть равны нулю.
type coreVals struct {
	storm                   int
	exposure                *model.Exposure
	hasAir                  bool
	hasWeather, hasDaylight bool
	pressureMSL             float64 // среднее давление дня, гПа
	trendAbs                float64 // |перепад давления| за окно, гПа
	tempMean                float64 // средняя температура дня, °C
	humidity                float64 // %, 0 = неизвестно
	wind                    float64 // км/ч
	precip                  float64 // мм
	uv                      float64
	daylightH               float64 // длина светового дня, ч
	eaqi                    float64 // европейский AQI
	pm25                    float64 // мкг/м³
	pollen                  float64 // сумма зёрен/м³ по всем типам
	fireRisk                float64 // агрегированный риск дыма от пожаров, 0..1

	// сезонная норма точки (многолетние средние месяца). Есть — штрафуем
	// отклонения от нормы; нет — прежние абсолютные пороги.
	hasClimate     bool
	normalTemp     float64 // °C
	normalPressure float64 // гПа
}

// Каждая группа расходует свой вес в пунктах. Один экстремальный фактор
// может ограничить общий балл. Ограничение записываем отдельной дельтой.
func coreIndex(v coreVals) *model.DayIndex {
	out := &model.DayIndex{Factors: []model.IndexFactor{}, Components: map[string]float64{}}
	quality := &model.IndexDataQuality{Missing: []string{}}
	total := 1000
	var remaining int
	pen := func(name string, points float64) {
		if points <= 0 || math.IsNaN(points) || math.IsInf(points, 0) {
			return
		}
		n := int(math.Round(min(points*10, float64(remaining))))
		if n == 0 {
			return
		}
		remaining -= n
		total -= n
		out.Factors = append(out.Factors, model.IndexFactor{Name: name, Delta: -float64(n) / 10})
	}
	group := func(name string, weight int, known bool, score func()) {
		if !known {
			quality.Missing = append(quality.Missing, name)
			return
		}
		remaining = weight * 10
		score()
		out.Coverage += float64(weight)
		out.Components[name] = math.Round(float64(remaining)*100/float64(weight)) / 10
	}
	e := v.exposure
	if e == nil {
		e = &model.Exposure{}
	}
	t := v.tempMean
	if e.Apparent != nil {
		t = *e.Apparent
	}
	group("thermal", 25, v.hasWeather, func() {
		cold, heat := (16-t)*0.72, (t-24)*1.6
		if v.hasClimate {
			cold = max(cold, (v.normalTemp-v.tempMean-6)*0.9)
			heat = max(heat, (v.tempMean-v.normalTemp-6)*0.9)
		}
		pen("cold", cold)
		pen("heat", heat)
		if e.Night != nil {
			pen("warm_night", (*e.Night-20)*1.1)
		}
		if v.humidity > 0 {
			pen("dry_air", (30-v.humidity)*0.25)
			pen("humid_air", (v.humidity-70)*0.2)
		}
	})
	group("pressure", 20, v.pressureMSL > 0 || v.trendAbs > 0 || e.Pressure != [4]float64{}, func() {
		norm := 1013.0
		if v.hasClimate {
			norm = v.normalPressure
		}
		if v.pressureMSL > 0 {
			pen("pressure_deviation", (math.Abs(v.pressureMSL-norm)-8)*0.5)
		}
		// Перекрывающиеся окна не суммируем.
		change := min(12, (v.trendAbs-1.5)*4)
		if e.PressureKnown {
			change = 0
		}
		for i, threshold := range []float64{2, 4, 7, 10} {
			change = max(change, (e.Pressure[i]/threshold-1)*8)
		}
		pen("pressure_trend", change)
	})
	group("light", 15, v.hasDaylight || e.Cloud != nil || v.uv > 0, func() {
		if v.hasDaylight {
			pen("short_daylight", 8-v.daylightH)
		}
		if e.Sunshine != nil && v.daylightH > 0 {
			pen("low_sun", (0.55-*e.Sunshine/v.daylightH)*16)
		} else if e.Cloud != nil {
			pen("cloud_cover", (*e.Cloud-45)*0.15)
		}
		pen("uv", (v.uv-7)*2)
	})
	group("air", 15, v.hasAir || v.fireRisk > 0, func() {
		pen("air_quality", (v.eaqi-20)*0.25)
		pen("pm2_5", (v.pm25-35)*0.2)
		pen("pollen", (v.pollen-30)/8)
		pen("smoke", v.fireRisk*15)
	})
	group("weather", 15, v.hasWeather, func() {
		pen("wind", (v.wind-20)*0.3)
		pen("gusts", (e.Gust-max(40, v.wind))*0.16)
		pen("precipitation", min(8, v.precip*1.2))
		pen("rain_hours", e.RainHours*0.55)
		pen("fog", e.FogHours*0.45)
		if t < 8 && v.wind > 20 && v.humidity >= 80 {
			pen("damp_wind", (8-t)*0.4)
		}
	})
	group("stability", 10, e.ChangeKnown || e.TempChange > 0 || e.PriorStress > 0, func() {
		pen("temperature_change", (e.TempChange-4)*0.9)
		pen("persistent_load", float64(e.PriorStress)*2)
	})
	// Плавное ограничение, без скачка на границе диапазона.
	limit := max((t-31)*4, (-15-t)*2, (v.eaqi-65)*0.6, (v.pm25-40)*0.7, (e.Gust-65)*0.8, (v.precip-20)*0.8, (e.Pressure[0]-5)*7)
	if e.ApparentPeak != nil {
		limit = max(limit, (*e.ApparentPeak-35)*3, (-22-*e.ApparentPeak)*1.5)
	}
	remaining = total
	pen("extreme_load", min(100, limit)-float64(1000-total)/10)
	// Отдельная эвристическая поправка, не меняющая покрытие погоды.
	remaining = total
	if v.storm >= 1 && v.storm <= 5 {
		pen("geomagnetic_kp", float64(v.storm))
	}
	out.Score = float64(total) / 10
	out.Band = []string{"extreme", "extreme", "very_poor", "poor", "adverse", "fair", "normal", "good", "very_good", "excellent", "excellent"}[total/100]
	switch {
	case len(quality.Missing) == 0:
		quality.Status = "complete"
	case out.Coverage < 50:
		quality.Status = "limited"
	default:
		quality.Status = "partial"
	}
	out.DataQuality = quality
	return out
}

// DayQualityIndex — индекс качества дня из текущих условий.
// Независим от полноты ответа: отсутствующий блок просто не даёт штрафов.
//
// Индекс — про день, а не про текущий час: везде, где есть дневные агрегаты
// (средние/крайние значения за сутки), берём их — те же, по которым считает
// ForecastDayIndex и дневной rollup. Иначе прогноз на завтра (по дневным
// максимумам/суммам) и live-индекс при наступлении дня (по утреннему срезу)
// расходятся на десятки пунктов. Старые/неполные снапшоты без дневных полей
// деградируют к мгновенным значениям.
func DayQualityIndex(c *model.Conditions) *model.DayIndex {
	if c == nil || (c.Weather == nil && c.AirQuality == nil && c.Fires == nil) {
		return nil
	}
	v := coreVals{storm: ObservedStorm(c.SpaceWeather)}
	if c.Weather != nil {
		w := c.Weather
		v.pressureMSL = w.PressureMSL
		v.trendAbs = math.Abs(w.PressureTrend3h)
		if w.PressureMinMSL > 0 && w.PressureMaxMSL >= w.PressureMinMSL {
			v.pressureMSL = (w.PressureMinMSL + w.PressureMaxMSL) / 2
			v.trendAbs = (w.PressureMaxMSL - w.PressureMinMSL) * 0.5
		}
		v.tempMean = w.Temperature
		if w.TempMax != 0 || w.TempMin != 0 {
			v.tempMean = (w.TempMax + w.TempMin) / 2
		}
		v.humidity = w.Humidity
		if w.HumidityMean > 0 {
			v.humidity = w.HumidityMean
		}
		v.wind = w.WindSpeed
		if w.WindMax > 0 {
			v.wind = w.WindMax
		}
		v.precip = w.Precipitation
		if w.PrecipSum > 0 {
			v.precip = w.PrecipSum
		}
		v.uv = w.UVIndex
		if w.UVMax > 0 {
			v.uv = w.UVMax
		}
		v.hasWeather = true
		v.exposure = w.Exposure
		if v.exposure == nil && (w.ApparentTemp != 0 || w.WindGusts > 0 || w.CloudCover > 0) {
			e := &model.Exposure{Gust: w.WindGusts}
			if w.ApparentTemp != 0 && w.TempMax == 0 && w.TempMin == 0 {
				e.Apparent = &w.ApparentTemp
			}
			if w.CloudCover > 0 {
				e.Cloud = &w.CloudCover
			}
			v.exposure = e
		}
		v.hasDaylight = w.DaylightKnown || w.DaylightSeconds > 0
		v.daylightH = w.DaylightSeconds / 3600
	}
	if c.AirQuality != nil {
		v.hasAir = true
		v.eaqi = c.AirQuality.EuropeanAQI
		v.pm25 = c.AirQuality.PM25
		for _, p := range c.AirQuality.Pollen {
			v.pollen += p
		}
		if c.AirQuality.DayEAQI > 0 {
			v.eaqi = c.AirQuality.DayEAQI
		}
		if c.AirQuality.DayPM25 > 0 {
			v.pm25 = c.AirQuality.DayPM25
		}
		if c.AirQuality.DayPollenMax > 0 {
			v.pollen = c.AirQuality.DayPollenMax
		}
	}
	if c.Climate != nil && c.Climate.NormalPressure > 0 {
		v.hasClimate = true
		v.normalTemp = c.Climate.NormalTempC
		v.normalPressure = c.Climate.NormalPressure
	}
	v.fireRisk = fireRisk(c)
	if !v.hasWeather && !v.hasAir && v.fireRisk == 0 {
		return nil
	}
	return coreIndex(v)
}

// fireRisk — агрегированный риск дыма от пожаров (0..1).
// Ближние очаги дают больший вклад; очаг в направлении, ОТКУДА дует ветер
// (наветренный), тяжелее ×1.5 — его дым несёт к пользователю.
func fireRisk(c *model.Conditions) float64 {
	if c.Fires == nil || c.Location == nil || len(c.Fires.Fires) == 0 {
		return 0
	}
	const effectiveKm = 400.0 // дальше дыму добираться сложно (если не мегапожар)
	var sum float64
	for _, f := range c.Fires.Fires {
		if f.DistanceKm > effectiveKm {
			continue
		}
		base := 1 - f.DistanceKm/effectiveKm
		if base <= 0 {
			continue
		}
		if c.Weather != nil && c.Weather.WindSpeed > 5 {
			// ветер дует С направления WindDirection; очаг в той же стороне от нас?
			fireBearing := bearingDeg(c.Location.Latitude, c.Location.Longitude, f.Latitude, f.Longitude)
			if angDiffDeg(fireBearing, c.Weather.WindDirection) < 60 {
				base *= 1.5
			}
		}
		sum += base
	}
	if sum > 5 {
		sum = 5
	}
	return sum / 5
}

// bearingDeg — азимут из точки 1 в точку 2 (0 = север, по часовой).
func bearingDeg(lat1, lon1, lat2, lon2 float64) float64 {
	rad := math.Pi / 180
	φ1, λ1, φ2, λ2 := lat1*rad, lon1*rad, lat2*rad, lon2*rad
	y := math.Sin(λ2-λ1) * math.Cos(φ2)
	x := math.Cos(φ1)*math.Sin(φ2) - math.Sin(φ1)*math.Cos(φ2)*math.Cos(λ2-λ1)
	b := math.Atan2(y, x) / rad
	if b < 0 {
		b += 360
	}
	return b
}

// angDiffDeg — минимальная угловая разница двух азимутов, 0..180.
func angDiffDeg(a, b float64) float64 {
	d := math.Abs(a - b)
	for d > 360 {
		d -= 360
	}
	if d > 180 {
		d = 360 - d
	}
	return d
}

// ForecastDayIndex — индекс качества дня для завтрашнего прогноза.
// climate — сезонная норма точки (может быть nil → абсолютные пороги).
func ForecastDayIndex(f *model.ForecastDay, climate *model.ClimateNormals) *model.DayIndex {
	if f == nil || (f.ForecastWeather == nil && f.AQForecast == nil) {
		return nil
	}
	v := coreVals{}
	if f.StormLevel != nil {
		v.storm = *f.StormLevel
	} else if kp, known := f.ForecastKp(); known {
		v.storm = StormFromKp(kp)
	}
	if climate != nil && climate.NormalPressure > 0 {
		v.hasClimate = true
		v.normalTemp = climate.NormalTempC
		v.normalPressure = climate.NormalPressure
	}
	if f.ForecastWeather != nil {
		w := f.ForecastWeather
		if w.PressureMinMSL > 0 && w.PressureMaxMSL >= w.PressureMinMSL {
			v.pressureMSL = (w.PressureMaxMSL + w.PressureMinMSL) / 2
			v.trendAbs = (w.PressureMaxMSL - w.PressureMinMSL) * 0.5
		} // внутрисуточная изменчивость
		v.tempMean = (w.TempMax + w.TempMin) / 2
		v.humidity = w.HumidityMean
		v.precip = w.PrecipSum
		v.wind = w.WindMax
		v.uv = w.UVMax
		v.hasWeather = true
		v.exposure = w.Exposure
		v.hasDaylight = w.DaylightKnown || w.DaylightSeconds > 0
		v.daylightH = w.DaylightSeconds / 3600
	}
	if f.AQForecast != nil {
		v.hasAir = true
		v.eaqi = f.AQForecast.EAQI
		v.pm25 = f.AQForecast.PM25
		v.pollen = f.AQForecast.PollenSum
	}
	return coreIndex(v)
}

// StormFromKp is a conservative fallback when NOAA supplies no G level.
func StormFromKp(kp float64) int {
	if kp >= 5 && kp <= 9 {
		return int(kp) - 4
	}
	return 0
}

// ObservedStorm selects one observation, including an explicit quiet G0.
func ObservedStorm(sw *model.SpaceWeather) int {
	if sw == nil {
		return 0
	}
	if sw.Scales != nil && sw.Scales.Magnetic >= 0 && sw.Scales.Magnetic <= 5 {
		return sw.Scales.Magnetic
	}
	if sw.KpLatest != nil && sw.KpLatest.Kp >= 0 && sw.KpLatest.Kp <= 9 {
		return StormFromKp(sw.KpLatest.Kp)
	}
	if sw.IPG != nil {
		return StormFromKp(float64(sw.IPG.Magnetic.Kp))
	}
	return 0
}
