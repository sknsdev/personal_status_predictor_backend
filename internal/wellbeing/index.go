// Package wellbeing — индекс качества дня и предсказание самочувствия.
//
// Индекс качества дня (0-100) — объяснимая эвристика над природными условиями:
// стартуем от 100 и вычитаем штрафы за каждый фактор, влияющий на
// самочувствие (перепады давления, жару/холод, AQI, пыльцу, геомагнитику,
// короткий световой день и т.д.). Каждый штраф виден в Factors.
package wellbeing

import (
	"math"

	"psp/internal/model"
)

// coreVals — общий набор значений для расчёта индекса.
// Заполняется из текущих условий (Conditions) или из прогноза (ForecastDay).
// Нулевое значение поля означает «неизвестно» — вклад фактора просто 0.
type coreVals struct {
	pressureMSL float64 // среднее давление дня, гПа
	trendAbs    float64 // |перепад давления| за окно, гПа
	tempMean    float64 // средняя температура дня, °C
	humidity    float64 // %, 0 = неизвестно
	wind        float64 // км/ч
	precip      float64 // мм
	uv          float64
	daylightH   float64 // длина светового дня, ч
	eaqi        float64 // европейский AQI
	pm25        float64 // мкг/м³
	pollen      float64 // сумма зёрен/м³ по всем типам
	kp          float64 // эффективный планетарный Kp
	xrayBall    int     // балл рентгена Солнца по ИПГ (1-5)
	quakes      int     // землетрясения с M ≥ 4 рядом с точкой
	fireRisk    float64 // агрегированный риск дыма от пожаров, 0..1

	// сезонная норма точки (многолетние средние месяца). Есть — штрафуем
	// отклонения от нормы; нет — прежние абсолютные пороги.
	hasClimate     bool
	normalTemp     float64 // °C
	normalPressure float64 // гПа
}

// coreIndex — единый алгоритм скоринга: 100 минус штрафы, каждый с потолком.
func coreIndex(v coreVals) *model.DayIndex {
	score := 100.0
	var factors []model.IndexFactor
	pen := func(name string, p, cap float64) {
		if p <= 0 {
			return
		}
		if p > cap {
			p = cap
		}
		score -= p
		// нано-штрафы (< 0.05 пункта) в списке факторов — только шум
		if r := math.Round(p*10) / 10; r > 0 {
			factors = append(factors, model.IndexFactor{Name: name, Delta: -r})
		}
	}

	if v.hasClimate {
		// холоднее/теплее сезонной нормы: организм заметил аномалию,
		// а не просто «декабрь как обычно»
		pen("cold", (v.normalTemp-v.tempMean-8)*0.8, 20)
		pen("heat", (v.tempMean-v.normalTemp-8)*0.8, 20)
		pen("pressure_deviation", (math.Abs(v.pressureMSL-v.normalPressure)-8)*0.5, 15)
	} else {
		dev := math.Abs(v.pressureMSL - 1013)
		pen("pressure_deviation", (dev-8)*0.5, 15) // заметное отклонение от нормы
		pen("cold", (-5-v.tempMean)*0.8, 20)       // сильный мороз
		pen("heat", (v.tempMean-30)*0.8, 20)       // сильная жара
	}
	pen("pressure_trend", (v.trendAbs-1.5)*4, 12) // резкий перепад за часы (метеопатический триггер)
	if v.humidity > 0 {
		if v.humidity < 30 {
			pen("dry_air", (30-v.humidity)*0.25, 5)
		} else if v.humidity > 70 {
			pen("humid_air", (v.humidity-70)*0.25, 5)
		}
	}
	pen("wind", (v.wind-25)*0.25, 10)
	pen("uv", (v.uv-7)*2, 8)
	pen("short_daylight", 8-v.daylightH, 10) // сезонная нехватка света
	pen("precipitation", v.precip*1.2, 6)
	pen("air_quality", (v.eaqi-20)*0.25, 20)
	pen("pm2_5", (v.pm25-35)*0.2, 10)
	pen("pollen", (v.pollen-30)/8, 15)
	pen("geomagnetic_kp", (v.kp-3)*3, 12) // геомагнитная буря
	if v.xrayBall >= 4 {
		pen("solar_xray", 4, 4) // вспышка высокого класса
	}
	pen("seismic", float64(v.quakes)*3, 9)
	pen("smoke", v.fireRisk*15, 15) // дым от пожаров: близко и/или с наветренной стороны

	if score < 0 {
		score = 0
	}
	if score > 100 {
		score = 100
	}
	if factors == nil {
		factors = []model.IndexFactor{}
	}
	return &model.DayIndex{Score: math.Round(score*10) / 10, Factors: factors}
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
	if c == nil {
		return nil
	}
	v := coreVals{}
	if c.Weather != nil {
		w := c.Weather
		v.pressureMSL = w.PressureMSL
		v.trendAbs = math.Abs(w.PressureTrend3h)
		if w.PressureMinMSL != 0 && w.PressureMaxMSL != 0 {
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
		v.daylightH = w.DaylightSeconds / 3600
	}
	if c.AirQuality != nil {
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
	if c.SpaceWeather != nil {
		if c.SpaceWeather.IPG != nil {
			v.kp = float64(c.SpaceWeather.IPG.Magnetic.Kp)
			v.xrayBall = c.SpaceWeather.IPG.Xray.Ball
		}
		if c.SpaceWeather.KpLatest != nil && c.SpaceWeather.KpLatest.Kp > v.kp {
			v.kp = c.SpaceWeather.KpLatest.Kp
		}
	}
	if c.Seismic != nil {
		for _, e := range c.Seismic.Events {
			if e.Magnitude >= 4 {
				v.quakes++
			}
		}
	}
	if c.Climate != nil && c.Climate.NormalPressure > 0 {
		v.hasClimate = true
		v.normalTemp = c.Climate.NormalTempC
		v.normalPressure = c.Climate.NormalPressure
	}
	v.fireRisk = fireRisk(c)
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
// Прогноз не знает влажность/облачность/рентген — их вклад 0.
// climate — сезонная норма точки (может быть nil → абсолютные пороги).
func ForecastDayIndex(f *model.ForecastDay, climate *model.ClimateNormals) *model.DayIndex {
	if f == nil {
		return nil
	}
	v := coreVals{kp: f.KpAssumed}
	if climate != nil && climate.NormalPressure > 0 {
		v.hasClimate = true
		v.normalTemp = climate.NormalTempC
		v.normalPressure = climate.NormalPressure
	}
	if f.ForecastWeather != nil {
		w := f.ForecastWeather
		v.pressureMSL = (w.PressureMaxMSL + w.PressureMinMSL) / 2
		v.trendAbs = (w.PressureMaxMSL - w.PressureMinMSL) * 0.5 // внутрисуточная изменчивость
		v.tempMean = (w.TempMax + w.TempMin) / 2
		v.humidity = w.HumidityMean
		v.precip = w.PrecipSum
		v.wind = w.WindMax
		v.uv = w.UVMax
		v.daylightH = w.DaylightSeconds / 3600
	}
	if f.AQForecast != nil {
		v.eaqi = f.AQForecast.EAQI
		v.pm25 = f.AQForecast.PM25
		v.pollen = f.AQForecast.PollenSum
	}
	return coreIndex(v)
}
