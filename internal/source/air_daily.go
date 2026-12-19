package source

// HourlyAir объединяет общие поля текущих условий, прогноза и архива.
type HourlyAir struct {
	Time          []string   `json:"time"`
	EuropeanAQI   []*float64 `json:"european_aqi"`
	PM25          []*float64 `json:"pm2_5"`
	AlderPollen   []float64  `json:"alder_pollen"`
	BirchPollen   []float64  `json:"birch_pollen"`
	GrassPollen   []float64  `json:"grass_pollen"`
	RagweedPollen []float64  `json:"ragweed_pollen"`
}

// У каждого ряда свой знаменатель. Ноль — измерение, null — пропуск.
func (h *HourlyAir) days() (map[string]DayAQ, []string) {
	type counts struct{ aq, pm int }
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
		}
		c := n[d]
		if present(h.EuropeanAQI, i) {
			a.EAQI += *h.EuropeanAQI[i]
			c.aq++
		}
		if present(h.PM25, i) {
			a.PM25 += *h.PM25[i]
			c.pm++
		}
		n[d] = c
		a.Pollen = max(a.Pollen, atOr(h.AlderPollen, i)+atOr(h.BirchPollen, i)+atOr(h.GrassPollen, i)+atOr(h.RagweedPollen, i))
		out[d] = a
	}
	for d, a := range out {
		if n[d].aq > 0 {
			a.EAQI /= float64(n[d].aq)
		}
		if n[d].pm > 0 {
			a.PM25 /= float64(n[d].pm)
		}
		out[d] = a
	}
	return out, order
}
