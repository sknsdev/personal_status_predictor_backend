package source

import (
	"math"
	"psp/internal/model"
	"time"
)

const hourlyExposure = "&hourly=temperature_2m,apparent_temperature,pressure_msl,wind_gusts_10m,cloud_cover,precipitation,visibility,sunshine_duration" +
	",wind_speed_10m,precipitation_probability,weather_code,snowfall,uv_index"

type hourlyWeather struct {
	Time       []string   `json:"time"`
	Temp       []*float64 `json:"temperature_2m"`
	Feels      []*float64 `json:"apparent_temperature"`
	Pressure   []*float64 `json:"pressure_msl"`
	Gust       []*float64 `json:"wind_gusts_10m"`
	Wind       []*float64 `json:"wind_speed_10m"`
	Cloud      []*float64 `json:"cloud_cover"`
	Rain       []*float64 `json:"precipitation"`
	PrecipProb []*float64 `json:"precipitation_probability"`
	Visibility []*float64 `json:"visibility"`
	Sun        []*float64 `json:"sunshine_duration"`
	Code       []*int     `json:"weather_code"`
	Snow       []*float64 `json:"snowfall"`
	UV         []*float64 `json:"uv_index"`
}

func atPtr(values []*float64, i int) *float64 {
	if present(values, i) {
		v := *values[i]
		return &v
	}
	return nil
}

func intPtr(values []*int, i int) *int {
	if i >= 0 && i < len(values) && values[i] != nil {
		v := *values[i]
		return &v
	}
	return nil
}

type readings struct {
	sum float64
	n   int
}

func (r *readings) add(values []*float64, i int) {
	if present(values, i) {
		r.sum += *values[i]
		r.n++
	}
}
func (r readings) mean(minimum int) *float64 {
	if r.n < minimum {
		return nil
	}
	v := r.sum / float64(r.n)
	return &v
}

// Считаем по местным датам. Для перепадов берём реально прошедшие часы,
// включая предшествующий вечер. Не заполняем отсутствующие измерения нулями.
func (h hourlyWeather) day(date string) *model.Exposure {
	start, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return nil
	}
	prev := start.AddDate(0, 0, -1).Format(time.DateOnly)
	older := start.AddDate(0, 0, -2).Format(time.DateOnly)
	var temp, yesterday, feels, night, cloud, sun readings
	var hours, pressurePairs int
	var stress [2]int
	e := new(model.Exposure)
	for i, ts := range h.Time {
		if len(ts) < 13 {
			continue
		}
		d, hr := ts[:10], ts[11:13]
		if d == prev || d == older {
			if d == prev {
				yesterday.add(h.Temp, i)
				if hr >= "22" {
					night.add(h.Temp, i)
				}
			}
			if present(h.Feels, i) && (*h.Feels[i] < -10 || *h.Feels[i] > 30) || sample(h.Rain, i) >= 1 || sample(h.Gust, i) >= 60 {
				if d == prev {
					stress[0]++
				} else {
					stress[1]++
				}
			}
		}
		if d != date {
			continue
		}
		hours++
		if present(h.Feels, i) && (e.ApparentPeak == nil || math.Abs(*h.Feels[i]-12) > math.Abs(*e.ApparentPeak-12)) {
			e.ApparentPeak = h.Feels[i]
		}
		temp.add(h.Temp, i)
		feels.add(h.Feels, i)
		sun.add(h.Sun, i)
		if hr < "06" {
			night.add(h.Temp, i)
		}
		if hr >= "08" && hr < "20" {
			cloud.add(h.Cloud, i)
		}
		if sample(h.Rain, i) >= 0.1 {
			e.RainHours++
		}
		if present(h.Visibility, i) && *h.Visibility[i] < 1000 {
			e.FogHours++
		}
		e.Gust = max(e.Gust, sample(h.Gust, i))
		for j, lag := range []int{3, 6, 12, 24} {
			if sample(h.Pressure, i) > 0 && sample(h.Pressure, i-lag) > 0 {
				if j == 0 {
					pressurePairs++
				}
				e.Pressure[j] = max(e.Pressure[j], math.Abs(*h.Pressure[i]-*h.Pressure[i-lag]))
			}
		}
	}
	if hours == 0 {
		return nil
	}
	e.PressureKnown = pressurePairs >= 18
	e.Apparent = feels.mean(18)
	e.Night = night.mean(6)
	e.Cloud = cloud.mean(9)
	if sun.n >= 23 {
		v := sun.sum / 3600
		e.Sunshine = &v
	}
	if a, b := temp.mean(18), yesterday.mean(18); a != nil && b != nil {
		e.ChangeKnown = true
		e.TempChange = math.Abs(*a - *b)
	}
	for _, n := range stress {
		if n < 6 {
			break
		}
		e.PriorStress++
	}
	return e
}
