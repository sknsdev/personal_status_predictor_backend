package source

const airQuery = "&hourly=pm10,pm2_5,carbon_monoxide,nitrogen_dioxide,sulphur_dioxide,ozone,dust,european_aqi," +
	"alder_pollen,birch_pollen,grass_pollen,ragweed_pollen,mugwort_pollen,olive_pollen"

// HourlyAir объединяет общие поля текущих условий, прогноза и архива.
type HourlyAir struct {
	PM10          []*float64 `json:"pm10"`
	CO            []*float64 `json:"carbon_monoxide"`
	NO2           []*float64 `json:"nitrogen_dioxide"`
	SO2           []*float64 `json:"sulphur_dioxide"`
	Ozone         []*float64 `json:"ozone"`
	Dust          []*float64 `json:"dust"`
	Time          []string   `json:"time"`
	EuropeanAQI   []*float64 `json:"european_aqi"`
	PM25          []*float64 `json:"pm2_5"`
	AlderPollen   []*float64 `json:"alder_pollen"`
	BirchPollen   []*float64 `json:"birch_pollen"`
	GrassPollen   []*float64 `json:"grass_pollen"`
	RagweedPollen []*float64 `json:"ragweed_pollen"`
	MugwortPollen []*float64 `json:"mugwort_pollen"`
	OlivePollen   []*float64 `json:"olive_pollen"`
}

// У каждого ряда свой знаменатель. Ноль — измерение, null — пропуск.
func (h *HourlyAir) days() (map[string]DayAQ, []string) {
	pollutants := map[string][]*float64{"eaqi": h.EuropeanAQI, "pm25": h.PM25, "pm10": h.PM10, "ozone": h.Ozone, "so2": h.SO2, "no2": h.NO2, "co": h.CO, "dust": h.Dust}
	type counts map[string]int
	n := map[string]counts{}
	out := map[string]DayAQ{}
	var order []string
	for i, ts := range h.Time {
		if len(ts) < 10 {
			continue
		}
		d := ts[:10]
		a, ok := out[d]
		if !ok {
			a.Date = d
			order = append(order, d)
			n[d] = counts{}
			a.AirMeans = map[string]float64{}
		}
		for key, series := range pollutants {
			if present(series, i) && *series[i] >= 0 {
				a.AirMeans[key] += *series[i]
				n[d][key]++
			}
		}
		// A zero is an observed absence. A missing species must stay unknown.
		sum := 0.
		for _, species := range []struct {
			name   string
			values []*float64
		}{
			{"alder", h.AlderPollen}, {"birch", h.BirchPollen}, {"grass", h.GrassPollen},
			{"ragweed", h.RagweedPollen}, {"mugwort", h.MugwortPollen}, {"olive", h.OlivePollen},
		} {
			if !present(species.values, i) {
				continue
			}
			n := *species.values[i]
			if n < 0 {
				continue
			}
			if a.PollenPeaks == nil {
				a.PollenPeaks = make(map[string]float64, 4)
			}
			a.PollenPeaks[species.name] = max(a.PollenPeaks[species.name], n)
			sum += n
		}
		// Максимум одновременной суммы отличается от суммы максимумов.
		a.Pollen = max(a.Pollen, sum)
		out[d] = a
	}
	for d, a := range out {
		for key, count := range n[d] {
			a.AirMeans[key] /= float64(count)
		}
		a.EAQI, a.PM25 = a.AirMeans["eaqi"], a.AirMeans["pm25"]
		out[d] = a
	}
	return out, order
}
