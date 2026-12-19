package health

import (
	"fmt"
	"math"
	"strings"
)

type Insight struct {
	Confidence string `json:"confidence"`
	WorseWhen  string `json:"worse_when"`
	Outcome    string `json:"outcome"`
	Feature    string `json:"feature"`
	Lag        int    `json:"lag_days"`
	Message    string `json:"message"`
}
type Insights struct {
	Summary string    `json:"summary"`
	Items   []Insight `json:"items"`
	Note    string    `json:"note"`
}

func Explain(report Report, lang string) Insights {
	ru := lang == "ru"
	result := Insights{Items: []Insight{}}
	result.Summary = fmt.Sprintf("Rated days: %d. Checklists matched to observations: %d. Associations found: %d.", report.RatedDays, report.MatchedDays, len(report.Triggers))
	result.Note = "These patterns may reflect other conditions occurring at the same time. They cannot establish a cause or diagnose an allergy."
	if ru {
		result.Summary = fmt.Sprintf("Дней с оценкой — %d, с заполненным дневником и наблюдениями — %d. Найдено устойчивых связей — %d.", report.RatedDays, report.MatchedDays, len(report.Triggers))
		result.Note = "Другие условия могли меняться одновременно. Эти связи не доказывают причину и не позволяют диагностировать аллергию."
	}
	if report.MatchedDays < 36 {
		if ru {
			result.Summary += " Для анализа симптомов нужно хотя бы 36 дней с отметками и наблюдениями. Отмечайте и дни без симптомов."
		} else {
			result.Summary += " Symptom analysis needs at least 36 matched days. Include symptom-free days too."
		}
	} else if len(report.Triggers) == 0 {
		if ru {
			result.Summary += " Пока данных недостаточно для уверенного вывода. Это не исключает индивидуальной реакции."
		} else {
			result.Summary += " No association passed the checks yet. Individual reactions are still possible."
		}
	}
	for _, t := range report.Triggers {
		f := t.Factor
		name := featureName(f.Feature, lang)
		when := []string{"on the same day", "one day earlier", "two days earlier", "three days earlier"}[f.Lag]
		if ru {
			when = []string{"в тот же день", "за день до отметки", "за два дня до отметки", "за три дня до отметки"}[f.Lag]
		}
		threshold := fmt.Sprintf("%.4g", f.Threshold)
		if ru {
			threshold = strings.ReplaceAll(threshold, ".", ",")
		}
		var text string
		if t.Outcome == "wellbeing" {
			if ru {
				text = fmt.Sprintf("%s (%s). При значениях выше %s ваша средняя оценка составила %.1f из 100 за %d дн., при остальных значениях — %.1f за %d дн.", name, when, threshold, t.AboveMean, t.AboveDays, t.OtherMean, t.OtherDays)
			} else {
				text = fmt.Sprintf("%s (%s). Above %s your mean rating was %.1f/100 across %d days, compared with %.1f across %d days at or below it.", name, when, threshold, t.AboveMean, t.AboveDays, t.OtherMean, t.OtherDays)
			}
		} else {
			symptom := symptoms[t.Outcome].name(lang)
			a, b := int(math.Round(t.AboveMean*float64(t.AboveDays)/100)), int(math.Round(t.OtherMean*float64(t.OtherDays)/100))
			if ru {
				text = fmt.Sprintf("%s (%s). При значениях выше %s вы отмечали симптом «%s» в %d из %d дней, при остальных значениях — в %d из %d.", name, when, threshold, symptom, a, t.AboveDays, b, t.OtherDays)
			} else {
				text = fmt.Sprintf("%s (%s). Above %s you reported %s on %d of %d days, compared with %d of %d at or below it.", name, when, threshold, symptom, a, t.AboveDays, b, t.OtherDays)
			}
		}
		result.Items = append(result.Items, Insight{Confidence: f.Confidence, WorseWhen: t.WorseWhen, Outcome: t.Outcome, Feature: f.Feature, Lag: f.Lag, Message: text})
	}
	return result
}

func featureName(key, lang string) string {
	if strings.HasPrefix(key, "station_") {
		return "OpenAQ " + strings.ToUpper(strings.TrimPrefix(key, "station_"))
	}
	if l, ok := featureNames[key]; ok {
		return l.name(lang)
	}
	return strings.ToUpper(key)
}

var featureNames = map[string]label{
	"pollen_birch":        {"Пыльца берёзы, зёрен/м³", "Birch pollen, grains/m³"},
	"pollen_grass":        {"Пыльца злаков, зёрен/м³", "Grass pollen, grains/m³"},
	"pollen_alder":        {"Пыльца ольхи, зёрен/м³", "Alder pollen, grains/m³"},
	"pollen_ragweed":      {"Пыльца амброзии, зёрен/м³", "Ragweed pollen, grains/m³"},
	"pollen":              {"Суммарная пыльца, зёрен/м³", "Total pollen, grains/m³"},
	"temp_mean":           {"Средняя температура, °C", "Mean temperature, °C"},
	"temp_min":            {"Минимальная температура, °C", "Minimum temperature, °C"},
	"temp_max":            {"Максимальная температура, °C", "Maximum temperature, °C"},
	"observed_temp":       {"Температура по наблюдениям, °C", "Observed temperature, °C"},
	"apparent":            {"Ощущаемая температура, °C", "Apparent temperature, °C"},
	"apparent_peak":       {"Пиковая ощущаемая температура, °C", "Peak apparent temperature, °C"},
	"temperature_change":  {"Суточное изменение температуры, °C", "Day-to-day temperature change, °C"},
	"night_temp":          {"Ночная температура, °C", "Night temperature, °C"},
	"normal_temp":         {"Климатическая норма температуры, °C", "Normal temperature, °C"},
	"humidity":            {"Влажность, %", "Humidity, %"},
	"pressure_min":        {"Минимальное давление, гПа", "Minimum pressure, hPa"},
	"pressure_mean":       {"Среднее давление, гПа", "Mean pressure, hPa"},
	"pressure_max":        {"Максимальное давление, гПа", "Maximum pressure, hPa"},
	"pressure_range":      {"Размах давления, гПа", "Pressure range, hPa"},
	"surface_pressure":    {"Приземное давление, гПа", "Surface pressure, hPa"},
	"normal_pressure":     {"Климатическая норма давления, гПа", "Normal pressure, hPa"},
	"wind":                {"Скорость ветра, км/ч", "Wind speed, km/h"},
	"wind_north":          {"Северная составляющая ветра, км/ч", "North wind component, km/h"},
	"wind_east":           {"Восточная составляющая ветра, км/ч", "East wind component, km/h"},
	"gusts":               {"Порывы ветра, км/ч", "Gusts, km/h"},
	"daylight":            {"Световой день, ч", "Daylight, h"},
	"sunshine":            {"Солнечное сияние, ч", "Sunshine, h"},
	"rain_hours":          {"Длительность осадков, ч", "Precipitation duration, h"},
	"fog_hours":           {"Длительность тумана, ч", "Fog duration, h"},
	"precip":              {"Осадки, мм", "Precipitation, mm"},
	"thunderstorm":        {"Гроза (1 — была, 0 — нет)", "Thunderstorm (1 yes, 0 no)"},
	"prior_stress":        {"Предыдущие дни с тяжёлой погодой", "Prior severe weather days"},
	"cloud":               {"Облачность, %", "Cloud cover, %"},
	"uv":                  {"УФ-индекс", "UV index"},
	"eaqi":                {"Европейский индекс качества воздуха", "European air quality index"},
	"kp":                  {"Средний геомагнитный индекс Kp", "Mean geomagnetic index Kp"},
	"kp_max":              {"Максимальный Kp", "Peak Kp"},
	"geomagnetic_g":       {"Геомагнитная буря G", "Geomagnetic storm G"},
	"radiation_s":         {"Радиационная буря S", "Solar radiation storm S"},
	"radio_r":             {"Радиопомехи R", "Radio blackout R"},
	"ipg_kp":              {"Индекс Kp по ИПГ", "IPG Kp"},
	"ipg_xray":            {"Рентгеновская активность по ИПГ", "IPG X-ray activity"},
	"ipg_particles":       {"Поток частиц по ИПГ", "IPG particle activity"},
	"flare_count_24h":     {"Число вспышек за сутки", "Flare count in 24 hours"},
	"flare_peak_24h":      {"Мощность вспышки, Вт/м²", "Flare flux, W/m²"},
	"xray_flux":           {"Рентгеновский поток, Вт/м²", "X-ray flux, W/m²"},
	"xray_peak_24h":       {"Суточный пик рентгеновского потока, Вт/м²", "Peak X-ray flux, W/m²"},
	"proton_flux":         {"Поток протонов, pfu", "Proton flux, pfu"},
	"proton_peak_24h":     {"Суточный пик потока протонов, pfu", "Peak proton flux, pfu"},
	"fire_count":          {"Число очагов пожаров", "Fire count"},
	"fire_distance_km":    {"Расстояние до пожара, км", "Fire distance, km"},
	"fire_brightness":     {"Яркостная температура очага, K", "Fire brightness temperature, K"},
	"fire_frp":            {"Мощность пожара, МВт", "Fire radiative power, MW"},
	"quake_count":         {"Число землетрясений", "Earthquake count"},
	"quake_magnitude":     {"Магнитуда землетрясения", "Earthquake magnitude"},
	"quake_depth_km":      {"Глубина землетрясения, км", "Earthquake depth, km"},
	"quake_distance_km":   {"Расстояние до эпицентра, км", "Earthquake distance, km"},
	"moon_illumination":   {"Освещённая доля Луны", "Moon illumination fraction"},
	"pressure_change_3h":  {"Перепад давления за 3 ч, гПа", "Pressure change over 3 h, hPa"},
	"pressure_change_6h":  {"Перепад давления за 6 ч, гПа", "Pressure change over 6 h, hPa"},
	"pressure_change_12h": {"Перепад давления за 12 ч, гПа", "Pressure change over 12 h, hPa"},
	"pressure_change_24h": {"Перепад давления за 24 ч, гПа", "Pressure change over 24 h, hPa"},
	"pm25":                {"PM2.5, мкг/м³", "PM2.5, µg/m³"},
	"pm10":                {"PM10, мкг/м³", "PM10, µg/m³"},
	"co":                  {"CO, мкг/м³", "CO, µg/m³"},
	"no2":                 {"NO₂, мкг/м³", "NO₂, µg/m³"},
	"so2":                 {"SO₂, мкг/м³", "SO₂, µg/m³"},
	"dust":                {"Пыль, мкг/м³", "Dust, µg/m³"},
	"ozone":               {"Озон, мкг/м³", "Ozone, µg/m³"},
}
