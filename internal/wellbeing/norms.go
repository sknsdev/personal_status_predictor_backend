package wellbeing

import (
	"math"
	"slices"
	"time"

	"psp/internal/model"
)

var PersonalFeatureNames = append(slices.Clone(NormFeatureNames),
	"pressure_change_1d", "kp_1d", "pm25_3d", "temperature_change_3d",
	"stress_1d", "fatigue_1d", "physical_activity_1d", "mood_1d")

func PersonalFeatures(day DayAgg, norms NormSet, date string, history map[string]DayAgg, diary map[string]model.DiaryDay) []float64 {
	x := NormFeatures(day, norms)
	if day.PressureMSL <= 0 {
		x[1], x[2] = math.NaN(), math.NaN()
	}
	extra := make([]float64, 8)
	for i := range extra {
		extra[i] = math.NaN()
	}
	target, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return append(x, extra...)
	}
	yesterday := target.AddDate(0, 0, -1).Format(time.DateOnly)
	if prev, ok := history[yesterday]; ok {
		if day.PressureMSL > 0 && prev.PressureMSL > 0 {
			extra[0] = day.PressureMSL - prev.PressureMSL
		}
		extra[1] = prev.Kp
	}
	var sum float64
	var count int
	for lag := 1; lag <= 3; lag++ {
		past, ok := history[target.AddDate(0, 0, -lag).Format(time.DateOnly)]
		if !ok {
			continue
		}
		if past.PM25 > 0 {
			sum += past.PM25
			count++
		}
		if lag == 3 && past.PressureMSL > 0 && day.PressureMSL > 0 {
			extra[3] = day.TempMean - past.TempMean
		}
	}
	if count == 3 {
		extra[2] = sum / 3
	}
	if entry, ok := diary[yesterday]; ok && entry.Submitted < date {
		for i, v := range []*int{entry.Stress, entry.Fatigue, entry.PhysicalActivity, entry.Mood} {
			if v != nil {
				extra[4+i] = float64(*v)
			}
		}
	}
	return append(x, extra...)
}

// DayAgg — дневной агрегат условий (источник: мгновенный снапшот Conditions
// или дневной rollup; для мгновенного pmin/pmax = p ± |trend|).
// Нулевые поля означают «данных нет»; BuildNorms их не фильтрует —
// агрегаты должна заполнять вызывающая сторона.
type DayAgg struct {
	PressureMSL, PressureMin, PressureMax, TempMean, Humidity, UV, Wind, Precip, PM25, EAQI, Pollen, Kp float64
}

// NormSet — нормы для масштабирования фичей NormFeatures: персональные там,
// где истории юзера достаточно, климатические или константы — где нет.
type NormSet struct {
	Pressure, Temp, Pm25, Pollen float64
	PressureMode                 string // "personal" | "blended" | "climate" | "default"
	Days                         int    // сколько дней легло в персональную норму давления
}

// defaultPressure — норма давления, когда нет ни истории, ни климата.
const defaultPressure = 1013.25

// BuildNorms — персональные скользящие нормы из дневных агрегатов истории
// юзера с деградацией при малом n и fallback на климатические нормы, затем
// константы. Окно — последние 30 дней истории.
//
// Давление (главный метеопатический триггер) — медиана PressureMSL за окно:
// n≥14 → "personal"; 8–13 → блендинг norm = climate*(1−w) + personal*w,
// w=(n−7)/7, mode="blended"; n<8 → климат (или 1013.25 "default" без климата).
// pm25: медиана окна, ≥10 дней → личный фон, иначе WHO 15. pollen так же,
// иначе 30. Температура — ТОЛЬКО климатическая норма (личная = климат);
// без климата 20°C.
func BuildNorms(days []DayAgg, climate *model.ClimateNormals) NormSet {
	// окно — последние 30 дней истории
	if len(days) > 30 {
		days = days[len(days)-30:]
	}
	n := len(days)

	ns := NormSet{}

	// температурная норма — только климатическая
	if climate != nil {
		ns.Temp = climate.NormalTempC
	} else {
		ns.Temp = 20
	}

	// климатическая норма давления считается валидной только при
	// NormalPressure > 0 (как в index.go); иначе подменяем константой
	climateP, hasClimateP := defaultPressure, false
	if climate != nil && climate.NormalPressure > 0 {
		climateP, hasClimateP = climate.NormalPressure, true
	}

	personalP := medianOf(days, func(d DayAgg) float64 { return d.PressureMSL })
	switch {
	case n >= 14:
		ns.Pressure = personalP
		ns.PressureMode = "personal"
		ns.Days = n
	case n >= 8:
		// блендинг личной медианы с климатической нормой; без климата
		// смешиваем с константой 1013.25 — деградация остаётся плавной
		w := float64(n-7) / 7
		ns.Pressure = climateP*(1-w) + personalP*w
		ns.PressureMode = "blended"
		ns.Days = n
	default:
		if hasClimateP {
			ns.Pressure = climateP
			ns.PressureMode = "climate"
		} else {
			ns.Pressure = defaultPressure
			ns.PressureMode = "default"
		}
	}

	// pm25: ≥10 дней — личный фон, иначе WHO 15
	if n >= 10 {
		ns.Pm25 = medianOf(days, func(d DayAgg) float64 { return d.PM25 })
	} else {
		ns.Pm25 = 15
	}
	// pollen: так же, иначе 30
	if n >= 10 {
		ns.Pollen = medianOf(days, func(d DayAgg) float64 { return d.Pollen })
	} else {
		ns.Pollen = 30
	}
	return ns
}

// medianOf — медиана поля по дням (поле задаёт get).
func medianOf(days []DayAgg, get func(DayAgg) float64) float64 {
	if len(days) == 0 {
		return 0
	}
	vals := make([]float64, len(days))
	for i, d := range days {
		vals[i] = get(d)
	}
	slices.Sort(vals)
	n := len(vals)
	if n%2 == 1 {
		return vals[n/2]
	}
	return (vals[n/2-1] + vals[n/2]) / 2
}

// NormFeatureNames — имена 12 фичей NormFeatures по порядку.
// day_index НЕ входит — он уже вычтен из целевой переменной (остаток).
var NormFeatureNames = []string{
	"bias",
	"pressure_dev_user",
	"pressure_trend",
	"temp_dev_climate",
	"humidity_dev",
	"uv",
	"wind",
	"precip",
	"pm25_dev",
	"eaqi_dev",
	"pollen_dev",
	"kp_dev",
}

const neutralHumidity = 50.0

// NormFeatures — 12 фичей, z-масштаб ~O(1): отклонения от персональных норм
// (давление, pm25, пыльца) и от климатических/абсолютных центров (температура,
// влажность, EAQI, Kp). Fallback Temp=20 при нулевой норме (NormSet без климата).
func NormFeatures(d DayAgg, ns NormSet) []float64 {
	temp := ns.Temp
	if temp == 0 {
		temp = 20
	}
	humidity := d.Humidity
	if humidity <= 0 {
		humidity = neutralHumidity
	}
	return []float64{
		1, // bias
		(d.PressureMSL - ns.Pressure) / 10,
		(d.PressureMax - d.PressureMin) / 10,
		(d.TempMean - temp) / 8,
		(humidity - neutralHumidity) / 25,
		d.UV / 5,
		d.Wind / 20,
		d.Precip / 2,
		(d.PM25 - ns.Pm25) / 15,
		(d.EAQI - 20) / 50,
		(d.Pollen - ns.Pollen) / 100,
		(d.Kp - neutralKp) / 3,
	}
}
