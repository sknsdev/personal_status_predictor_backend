package source

import (
	"context"
	"fmt"
	"sync"
	"time"

	"psp/internal/cache"
	"psp/internal/metrics"
	"psp/internal/model"
	"psp/internal/wellbeing"
)

const ipgURL = "http://ipg.geospace.ru/services/current-space-weather.json"
const swpcKpURL = "https://services.swpc.noaa.gov/json/planetary_k_index_1m.json"
const swpcKpForecastURL = "https://services.swpc.noaa.gov/products/noaa-planetary-k-index-forecast.json"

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

// FetchKp — последнее пригодное измерение планетарного Kp (NOAA SWPC).
func (c *Client) FetchKp(ctx context.Context) (*model.KpIndex, error) {
	var r []struct {
		TimeTag     string   `json:"time_tag"`
		KpIndex     int      `json:"kp_index"`
		EstimatedKp *float64 `json:"estimated_kp"`
	}
	if err := getJSON(ctx, c.http, swpcKpURL, &r); err != nil {
		return nil, err
	}
	now := time.Now()
	var latest time.Time
	var index *model.KpIndex
	for _, row := range r {
		t, err := swpcTime(row.TimeTag)
		if err == nil && now.Sub(t) <= time.Hour && t.Sub(now) <= 5*time.Minute &&
			t.After(latest) && row.EstimatedKp != nil && *row.EstimatedKp >= 0 && *row.EstimatedKp <= 9 {
			latest = t
			index = &model.KpIndex{Time: row.TimeTag, Kp: *row.EstimatedKp}
		}
	}
	if index == nil {
		return nil, fmt.Errorf("swpc: no recent valid kp")
	}
	return index, nil
}

type kpForecast struct {
	mean  float64
	storm int
}
type kpRow struct {
	TimeTag  string   `json:"time_tag"`
	Kp       *float64 `json:"kp"`
	Observed string   `json:"observed"`
	Scale    string   `json:"noaa_scale"`
}

func swpcTime(raw string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t, nil
	}
	return time.Parse("2006-01-02T15:04:05", raw)
}

// NOAA publishes three-hour UTC intervals. Keep the mean for regression
// and the highest predicted storm level for the day index.
func kpWindow(rows []kpRow, from, to time.Time) (kpForecast, error) {
	var out kpForecast
	var hours float64
	for _, row := range rows {
		if row.Observed != "predicted" || row.Kp == nil || *row.Kp < 0 || *row.Kp > 9 {
			continue
		}
		t, err := swpcTime(row.TimeTag)
		if err != nil {
			continue
		}
		end := t.Add(3 * time.Hour)
		if end.After(to) {
			end = to
		}
		if t.Before(from) {
			t = from
		}
		h := end.Sub(t).Hours()
		if h <= 0 {
			continue
		}
		out.mean += h * *row.Kp
		hours += h
		level := wellbeing.StormFromKp(*row.Kp)
		if len(row.Scale) == 2 && row.Scale[0] == 'G' && row.Scale[1] >= '0' && row.Scale[1] <= '5' {
			level = int(row.Scale[1] - '0')
		}
		out.storm = max(out.storm, level)
	}
	if hours == 0 {
		return kpForecast{}, fmt.Errorf("swpc: no predicted kp in window")
	}
	out.mean /= hours
	return out, nil
}

func (c *Client) fetchKpRows(ctx context.Context) ([]kpRow, error) {
	var rows []kpRow
	if err := getJSON(ctx, c.http, swpcKpForecastURL, &rows); err != nil {
		return nil, err
	}
	return rows, nil
}

func (c *Client) fetchKpWindow(ctx context.Context, from, to time.Time) (kpForecast, error) {
	rows, err := c.fetchKpRows(ctx)
	if err != nil {
		return kpForecast{}, err
	}
	return kpWindow(rows, from, to)
}

func (c *Client) FetchKpForecast(ctx context.Context, from, to time.Time) (float64, error) {
	v, err := c.fetchKpWindow(ctx, from, to)
	return v.mean, err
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
	var (
		wg            sync.WaitGroup
		ipg           *model.IPGStatus
		kp            *model.KpIndex
		errIPG, errKp error
	)
	wg.Go(func() {
		ipg, errIPG = s.ipgCache.GetOrFetch(ctx, "ipg", func(ctx context.Context) (*model.IPGStatus, error) {
			v, err := a.client.FetchIPG(ctx)
			metrics.ObserveSource("ipg", err)
			return v, err
		})
	})
	wg.Go(func() { kp, errKp = a.currentKp(ctx) })
	wg.Wait()
	if errIPG != nil && errKp != nil {
		return nil, errKp
	}
	return func(m *model.Conditions) {
		sw := spaceBlock(m)
		sw.IPG, sw.KpLatest = ipg, kp
	}, nil
}

func (s *spaceWeatherSource) warm(ctx context.Context, a *Aggregator) {
	_, _ = s.run(ctx, a, 0, 0)
}

func (a *Aggregator) currentKp(ctx context.Context) (*model.KpIndex, error) {
	return a.kpCache.GetOrFetch(ctx, "kp", func(ctx context.Context) (*model.KpIndex, error) {
		v, err := a.client.FetchKp(ctx)
		metrics.ObserveSource("kp", err)
		return v, err
	})
}
