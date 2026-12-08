package source

import (
	"context"
	"fmt"

	"psp/internal/cache"
	"psp/internal/model"
)

const ipgURL = "http://ipg.geospace.ru/services/current-space-weather.json"
const swpcKpURL = "https://services.swpc.noaa.gov/json/planetary_k_index_1m.json"

// FetchIPG — оперативная геомагнитная и солнечная сводка ФГБУ «ИПГ» Росгидромета.
// Не зависит от координат: кэшируется глобально.
func (c *Client) FetchIPG(ctx context.Context) (*model.IPGStatus, error) {
	var r struct {
		Xray struct {
			Time        string `json:"time"`
			Ball        int    `json:"ball"`
			Description string `json:"description"`
		} `json:"xray"`
		Magnit struct {
			Time        string `json:"time"`
			Kp          int    `json:"kp"`
			Description string `json:"description"`
		} `json:"magnit"`
		Particles struct {
			Time        string `json:"time"`
			Ball        int    `json:"ball"`
			Description string `json:"description"`
		} `json:"particles"`
	}
	if err := getJSON(ctx, c.http, ipgURL, &r); err != nil {
		return nil, err
	}
	return &model.IPGStatus{
		Xray:      model.IPGField{Time: r.Xray.Time, Ball: r.Xray.Ball, Description: r.Xray.Description},
		Magnetic:  model.IPGField{Time: r.Magnit.Time, Kp: r.Magnit.Kp, Description: r.Magnit.Description},
		Particles: model.IPGField{Time: r.Particles.Time, Ball: r.Particles.Ball, Description: r.Particles.Description},
	}, nil
}

// FetchKp — планетарный Kp-индекс (NOAA SWPC), минутная серия, берём последний элемент.
func (c *Client) FetchKp(ctx context.Context) (*model.KpIndex, error) {
	var r []struct {
		TimeTag     string  `json:"time_tag"`
		KpIndex     int     `json:"kp_index"`
		EstimatedKp float64 `json:"estimated_kp"`
	}
	if err := getJSON(ctx, c.http, swpcKpURL, &r); err != nil {
		return nil, err
	}
	if len(r) == 0 {
		return nil, fmt.Errorf("swpc: empty kp series")
	}
	last := r[len(r)-1]
	return &model.KpIndex{Time: last.TimeTag, Kp: last.EstimatedKp}, nil
}

// spaceWeatherSource — составной источник «космическая погода»:
// сводка ИПГ (Росгидромет) + планетарный Kp (SWPC). Отказ одного
// из двух не рушит блок — в Conditions уходит то, что доступно;
// ошибка ставится только при отказе обоих.
type spaceWeatherSource struct {
	ipgCache *cache.TTL[*model.IPGStatus]
	kpCache  *cache.TTL[*model.KpIndex] // общий кэш агрегатора
}

func (s *spaceWeatherSource) name() string { return "space_weather" }

func (s *spaceWeatherSource) run(ctx context.Context, a *Aggregator, _, _ float64) (func(*model.Conditions), error) {
	ipg, errIPG := s.ipgCache.GetOrFetch(ctx, "ipg", a.client.FetchIPG)
	kp, errKp := s.kpCache.GetOrFetch(ctx, "kp", a.client.FetchKp)
	if errIPG != nil && errKp != nil {
		return nil, errKp
	}
	return func(m *model.Conditions) {
		m.SpaceWeather = &model.SpaceWeather{IPG: ipg, KpLatest: kp}
	}, nil
}

func (s *spaceWeatherSource) warm(ctx context.Context, a *Aggregator) {
	_, _ = s.ipgCache.GetOrFetch(ctx, "ipg", a.client.FetchIPG)
	_, _ = s.kpCache.GetOrFetch(ctx, "kp", a.client.FetchKp)
}
