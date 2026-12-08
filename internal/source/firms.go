package source

import (
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"psp/internal/model"
)

const firmsBaseURL = "https://firms.modaps.eosdis.nasa.gov/api/area/csv"

// firmsSources — VIIRS-сенсоры почти в реальном времени.
// Запрашиваем оба и объединяем: покрытия перекрываются, дубли снимаем по координате+времени.
var firmsSources = []string{"VIIRS_NOAA20_NRT", "VIIRS_SNPP"}

// FetchFires — активные очаги пожаров в радиусе radiusKm вокруг точки
// за последние сутки (NASA FIRMS, спутники VIIRS).
// Ключ не задан → источник выключен: (nil, nil).
func (c *Client) FetchFires(ctx context.Context, lat, lon, radiusKm float64, limit int) (*model.Fires, error) {
	if c.firmsKey == "" {
		return nil, nil
	}

	// bbox по радиусу (грубая оценка в градусах, точки всё равно
	// фильтруются точным haversine-расстоянием)
	rad := math.Pi / 180
	dLat := radiusKm / 111.0
	cosLat := math.Cos(lat * rad)
	if cosLat < 0.01 {
		cosLat = 0.01
	}
	dLon := radiusKm / (111.0 * cosLat)
	south, north := clamp(lat-dLat, -90, 90), clamp(lat+dLat, -90, 90)
	west, east := clamp(lon-dLon, -180, 180), clamp(lon+dLon, -180, 180)
	area := fmt.Sprintf("%s,%s,%s,%s", fnum(west), fnum(south), fnum(east), fnum(north))

	// очаги от двух сенсоров; дубли по округлённой координате + времени прохода
	type fireKey struct {
		lat, lon float64
		date, tm string
	}
	seen := make(map[fireKey]bool)
	var all []model.Fire
	for _, sat := range firmsSources {
		url := fmt.Sprintf("%s/%s/%s/%s/1", firmsBaseURL, c.firmsKey, sat, area)
		rows, err := fetchFirmsCSV(ctx, c, url)
		if err != nil {
			return nil, fmt.Errorf("firms %s: %w", sat, err)
		}
		for _, f := range rows {
			k := fireKey{
				lat:  math.Round(f.Latitude*1000) / 1000,
				lon:  math.Round(f.Longitude*1000) / 1000,
				date: f.AcquiredAt[:10],
				tm:   f.AcquiredAt[11:16],
			}
			if seen[k] {
				continue
			}
			seen[k] = true
			f.DistanceKm = haversineKm(lat, lon, f.Latitude, f.Longitude)
			all = append(all, f)
		}
	}

	sort.Slice(all, func(i, j int) bool { return all[i].DistanceKm < all[j].DistanceKm })

	res := &model.Fires{
		FetchedAt: time.Now().UTC(),
		RadiusKm:  radiusKm,
		Fires:     make([]model.Fire, 0), // [] вместо null в JSON
	}
	for _, f := range all {
		if f.DistanceKm > radiusKm {
			continue // отсортировано — дальше только дальше
		}
		res.Count++
		if res.NearestKm == 0 {
			res.NearestKm = math.Round(f.DistanceKm*10) / 10
		}
		if f.FRP > res.MaxFRP {
			res.MaxFRP = f.FRP
		}
		if len(res.Fires) < limit {
			fc := f
			fc.DistanceKm = math.Round(f.DistanceKm*10) / 10
			res.Fires = append(res.Fires, fc)
		}
	}
	if res.MaxFRP > 0 {
		res.MaxFRP = math.Round(res.MaxFRP*10) / 10
	}
	return res, nil
}

// fetchFirmsCSV — CSV-ответ FIRMS (заголовок + строки очагов).
func fetchFirmsCSV(ctx context.Context, c *Client, url string) ([]model.Fire, error) {
	body, err := doGet(ctx, c.http, url, nil)
	if err != nil {
		return nil, err
	}
	r := csv.NewReader(strings.NewReader(string(body)))
	r.FieldsPerRecord = -1 // FIRMS иногда дополняет колонки
	header, err := r.Read()
	if err != nil {
		return nil, fmt.Errorf("firms csv header: %w", err)
	}
	col := map[string]int{}
	for i, h := range header {
		col[strings.TrimSpace(strings.ToLower(h))] = i
	}
	idx := func(name string) int { return col[name] } // 0 = отсутствует (ндекс 0 валиден)

	var out []model.Fire
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("firms csv row: %w", err)
		}
		get := func(name string) string {
			i := idx(name)
			if i < 0 || i >= len(rec) {
				return ""
			}
			return rec[i]
		}
		lat, _ := strconv.ParseFloat(get("latitude"), 64)
		lon, _ := strconv.ParseFloat(get("longitude"), 64)
		if lat == 0 && lon == 0 {
			continue
		}
		bright, _ := strconv.ParseFloat(get("bright_ti4"), 64)
		frp, _ := strconv.ParseFloat(get("frp"), 64)

		// acq_date YYYY-MM-DD + acq_time HHMM (UTC)
		acq := get("acq_date") + "T" + acqTime(get("acq_time")) + ":00Z"
		if t, perr := time.Parse(time.RFC3339, acq); perr == nil {
			acq = t.UTC().Format(time.RFC3339)
		}

		out = append(out, model.Fire{
			Latitude:   lat,
			Longitude:  lon,
			BrightTi4:  bright,
			FRP:        frp,
			Confidence: get("confidence"),
			Satellite:  get("satellite"),
			AcquiredAt: acq,
		})
	}
	return out, nil
}

// acqTime — FIRMS пишет время как HHMM без ведущего нуля (например, 421 = 04:21).
func acqTime(s string) string {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 0 {
		return "00:00"
	}
	h, m := n/100, n%100
	if h > 23 {
		h = 23
	}
	if m > 59 {
		m = 59
	}
	return fmt.Sprintf("%02d:%02d", h, m)
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
