package source

import (
	"context"
	"fmt"
	"sort"
	"time"

	"psp/internal/model"
)

const openaqBaseURL = "https://api.openaq.org/v3"

// stationFreshCutoff — замеры старше этого возраста не используются:
// в OpenAQ есть заброшенные фиды (например, Мосэкомониторинг со значениями 2017 года).
const stationFreshCutoff = 48 * time.Hour

// stationMaxCandidates — сколько ближайших станций проверяем на свежесть.
const stationMaxCandidates = 4

// stationParams — параметры, которые берём со станции (мкг/м³).
var stationParams = map[string]bool{
	"pm25": true, "pm10": true, "o3": true,
	"no2": true, "so2": true, "co": true,
}

// FetchStationAQ — ближайшая станция мониторинга со свежими (≤48 ч)
// инструментальными замерами качества воздуха (OpenAQ v3).
// Ключ не задан → источник выключен: (nil, nil).
// Свежих станций в радиусе нет → (nil, nil) без ошибки: честное «нет данных».
func (c *Client) FetchStationAQ(ctx context.Context, lat, lon float64, radiusM int) (*model.StationAQ, error) {
	if c.openaqKey == "" {
		return nil, nil
	}
	hdr := map[string]string{"X-API-Key": c.openaqKey}

	// 1) станции в радиусе, с раскладкой sensorId → имя параметра
	var locResp struct {
		Results []struct {
			ID          int64  `json:"id"`
			Name        string `json:"name"`
			Coordinates struct {
				Latitude  float64 `json:"latitude"`
				Longitude float64 `json:"longitude"`
			} `json:"coordinates"`
			Sensors []struct {
				ID        int `json:"id"`
				Parameter struct {
					Name string `json:"name"`
				} `json:"parameter"`
			} `json:"sensors"`
		} `json:"results"`
	}
	// /locations отдаёт результаты по возрастанию id, а не по расстоянию:
	// берём с запасом, чтобы дошли до свежих станций с большими id.
	locURL := fmt.Sprintf("%s/locations?coordinates=%s,%s&radius=%d&limit=100",
		openaqBaseURL, fnum(lat), fnum(lon), radiusM)
	if err := getJSONHdr(ctx, c.http, locURL, hdr, &locResp); err != nil {
		return nil, fmt.Errorf("openaq locations: %w", err)
	}
	if len(locResp.Results) == 0 {
		return nil, nil
	}

	type candidate struct {
		id      int64
		name    string
		distKm  float64
		sensors map[int]string // sensorId → параметр
	}
	cands := make([]candidate, 0, len(locResp.Results))
	for _, l := range locResp.Results {
		cd := candidate{
			id:      l.ID,
			name:    l.Name,
			distKm:  haversineKm(lat, lon, l.Coordinates.Latitude, l.Coordinates.Longitude),
			sensors: make(map[int]string, len(l.Sensors)),
		}
		for _, s := range l.Sensors {
			if stationParams[s.Parameter.Name] {
				cd.sensors[s.ID] = s.Parameter.Name
			}
		}
		if len(cd.sensors) > 0 {
			cands = append(cands, cd)
		}
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].distKm < cands[j].distKm })
	if len(cands) > stationMaxCandidates {
		cands = cands[:stationMaxCandidates]
	}

	// 2) первая станция со свежими замерами
	cutoff := time.Now().UTC().Add(-stationFreshCutoff)
	for _, cd := range cands {
		var latest struct {
			Results []struct {
				Datetime struct {
					UTC time.Time `json:"utc"`
				} `json:"datetime"`
				Value     float64 `json:"value"`
				SensorsID int     `json:"sensorsId"`
			} `json:"results"`
		}
		url := fmt.Sprintf("%s/locations/%d/latest", openaqBaseURL, cd.id)
		if err := getJSONHdr(ctx, c.http, url, hdr, &latest); err != nil {
			return nil, fmt.Errorf("openaq latest %d: %w", cd.id, err)
		}
		st := &model.StationAQ{
			StationID:  cd.id,
			Name:       cd.name,
			DistanceKm: round1(cd.distKm),
			Values:     map[string]float64{},
		}
		for _, m := range latest.Results {
			if m.Datetime.UTC.Before(cutoff) {
				continue // устаревший замер (заброшенный фид)
			}
			param, ok := cd.sensors[m.SensorsID]
			if !ok {
				continue
			}
			if _, dup := st.Values[param]; dup {
				continue // берём первый (последний) замер параметра
			}
			st.Values[param] = m.Value
			if m.Datetime.UTC.After(st.UpdatedAt) {
				st.UpdatedAt = m.Datetime.UTC
			}
		}
		if len(st.Values) == 0 {
			continue // станция есть, но данные несвежие
		}
		return st, nil
	}
	return nil, nil // в радиусе нет станций со свежими данными
}

func round1(v float64) float64 {
	return float64(int(v*10+0.5)) / 10
}
