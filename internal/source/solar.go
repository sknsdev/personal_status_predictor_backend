package source

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"psp/internal/model"
)

const goesURL = "https://services.swpc.noaa.gov/json/goes/"
const scalesURL = "https://services.swpc.noaa.gov/products/noaa-scales.json"

// Source applications are serialized, but may arrive in any order.
func spaceBlock(m *model.Conditions) *model.SpaceWeather {
	if m.SpaceWeather == nil {
		m.SpaceWeather = &model.SpaceWeather{}
	}
	return m.SpaceWeather
}

type goesReading struct {
	Time         time.Time `json:"time_tag"`
	Energy       string    `json:"energy"`
	Flux         *float64  `json:"flux"`
	Contaminated bool      `json:"electron_contaminaton"` // spelling in the GOES feed
	CorrectedKey bool      `json:"electron_contamination"`
}

func summarizeFlux(rows []goesReading, energy string, now time.Time) (*model.SolarFlux, error) {
	out := new(model.SolarFlux)
	for _, r := range rows {
		if r.Energy != energy || r.Flux == nil || *r.Flux < 0 || r.Contaminated || r.CorrectedKey || r.Time.After(now) || !r.Time.After(now.Add(-24*time.Hour)) {
			continue
		}
		if r.Time.After(out.Time) {
			out.Time, out.Flux = r.Time, *r.Flux
		}
		if out.Samples == 0 || *r.Flux > out.Peak {
			out.PeakTime, out.Peak = r.Time, *r.Flux
		}
		out.Samples++
	}
	if now.Sub(out.Time) > 30*time.Minute {
		return nil, fmt.Errorf("GOES %s: no recent samples", energy)
	}
	return out, nil
}

func fluxSource(ttl time.Duration, xray bool) runtimeSource {
	name, file, energy := "goes_protons", "integral-protons-1-day", ">=10 MeV"
	if xray {
		name, file, energy = "goes_xray", "xrays-1-day", "0.1-0.8nm"
	}
	s := newGlobalSource(name, ttl, func(ctx context.Context, c *Client, _, _ float64) (*model.SolarFlux, error) {
		return c.fetchFlux(ctx, file, energy)
	}, func(m *model.Conditions, v *model.SolarFlux, _, _ float64) {
		if xray {
			spaceBlock(m).Xray = v
		} else {
			spaceBlock(m).Protons = v
		}
	})
	s.valid = func(v *model.SolarFlux) bool {
		return v != nil && time.Since(v.Time) <= 30*time.Minute
	}
	return s
}

func (c *Client) fetchFlux(ctx context.Context, file, energy string) (*model.SolarFlux, error) {
	primary := ctx
	cancelPrimary := func() {}
	if c.http.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.http.Timeout)
		defer cancel()
		primary, cancelPrimary = context.WithTimeout(ctx, c.http.Timeout/2)
	}
	load := func(ctx context.Context, feed string) (*model.SolarFlux, error) {
		var rows []goesReading
		if err := getJSON(ctx, c.http, goesURL+feed+"/"+file+".json", &rows); err != nil {
			return nil, err
		}
		return summarizeFlux(rows, energy, time.Now().UTC())
	}
	v, err := load(primary, "primary")
	cancelPrimary()
	if err == nil || ctx.Err() != nil {
		return v, err
	}
	v, secondaryErr := load(ctx, "secondary")
	if secondaryErr != nil {
		return nil, errors.Join(err, secondaryErr)
	}
	return v, nil
}

func summarizeFlares(rows []model.SolarFlare, now time.Time) *model.SolarFlares {
	out := &model.SolarFlares{AsOf: now}
	for _, r := range rows {
		if r.Begin.IsZero() || r.Peak.Before(r.Begin) || r.Peak.After(now) || !r.Peak.After(now.Add(-7*24*time.Hour)) || r.Class == "" || r.Flux <= 0 {
			continue
		}
		if out.Latest == nil || r.Peak.After(out.Latest.Peak) {
			out.Latest = &r
		}
		if !r.Peak.After(now.Add(-24 * time.Hour)) {
			continue
		}
		out.Count++
		if out.Strongest == nil || r.Flux > out.Strongest.Flux {
			out.Strongest = &r
		}
	}
	return out
}

func flareSource(ttl time.Duration) runtimeSource {
	return newGlobalSource("goes_flares", ttl, func(ctx context.Context, c *Client, _, _ float64) (*model.SolarFlares, error) {
		var rows []model.SolarFlare
		if err := getJSON(ctx, c.http, goesURL+"primary/xray-flares-7-day.json", &rows); err != nil {
			return nil, err
		}
		if rows == nil {
			return nil, fmt.Errorf("GOES: missing flare catalog")
		}
		return summarizeFlares(rows, time.Now().UTC()), nil
	}, func(m *model.Conditions, v *model.SolarFlares, _, _ float64) { spaceBlock(m).Flares = v })
}

type scaleRow struct {
	DateStamp, TimeStamp string
	R, S, G              struct{ Scale, MinorProb, MajorProb, Prob string }
}

func boundedValue(s string, limit int) (int, bool) {
	n, err := strconv.Atoi(s)
	return n, err == nil && n >= 0 && n <= limit
}

func parseScales(rows map[string]scaleRow, now time.Time) (*model.NOAAScales, error) {
	cur := rows["0"]
	t, err := time.Parse(time.DateTime, cur.DateStamp+" "+cur.TimeStamp)
	r, okR := boundedValue(cur.R.Scale, 5)
	s, okS := boundedValue(cur.S.Scale, 5)
	g, okG := boundedValue(cur.G.Scale, 5)
	if err != nil || now.Sub(t) > time.Hour || t.After(now.Add(5*time.Minute)) || !okR || !okS || !okG {
		return nil, fmt.Errorf("SWPC: invalid or stale NOAA scales")
	}
	out := &model.NOAAScales{Time: t, Radio: r, Radiation: s, Magnetic: g}
	for i := 1; i <= 3; i++ {
		row := rows[strconv.Itoa(i)]
		a, okA := boundedValue(row.R.MinorProb, 100)
		b, okB := boundedValue(row.R.MajorProb, 100)
		p, okP := boundedValue(row.S.Prob, 100)
		level, okL := boundedValue(row.G.Scale, 5)
		if okA && okB && okP && okL && row.DateStamp == t.AddDate(0, 0, i-1).Format(time.DateOnly) {
			out.Outlook = append(out.Outlook, model.SpaceOutlook{Date: row.DateStamp, RadioMinor: a, RadioMajor: b, Radiation: p, Magnetic: level})
		}
	}
	return out, nil
}

func scalesSource(ttl time.Duration) *globalSource[*model.NOAAScales] {
	s := newGlobalSource("noaa_scales", ttl, func(ctx context.Context, c *Client, _, _ float64) (*model.NOAAScales, error) {
		var rows map[string]scaleRow
		if err := getJSON(ctx, c.http, scalesURL, &rows); err != nil {
			return nil, err
		}
		return parseScales(rows, time.Now().UTC())
	}, func(m *model.Conditions, v *model.NOAAScales, _, _ float64) { spaceBlock(m).Scales = v })
	s.allowFallback = func(v *model.NOAAScales) bool {
		return v != nil && time.Since(v.Time) <= time.Hour
	}
	s.valid = s.allowFallback
	return s
}
