package source

import (
	"context"
	"math"
	"time"

	"psp/internal/model"
)

const usgsFeedURL = "https://earthquake.usgs.gov/earthquakes/feed/v1.0/summary/all_day.geojson"

// Quake — сырьевое событие из глобального фида USGS (до фильтрации по радиусу).
type Quake struct {
	Magnitude float64
	Place     string
	TimeMs    int64
	Lat, Lon  float64
	DepthKm   float64
}

// FetchQuakes — землетрясения за последние сутки, глобально.
// Кэшируется один раз для всех пользователей, фильтрация по радиусу — в агрегаторе.
func (c *Client) FetchQuakes(ctx context.Context) ([]Quake, error) {
	var r struct {
		Features []struct {
			Properties struct {
				Mag   float64 `json:"mag"`
				Place string  `json:"place"`
				Time  int64   `json:"time"`
			} `json:"properties"`
			Geometry struct {
				Coordinates []float64 `json:"coordinates"` // [lon, lat, depth_km]
			} `json:"geometry"`
		} `json:"features"`
	}
	if err := getJSON(ctx, c.http, usgsFeedURL, &r); err != nil {
		return nil, err
	}
	quakes := make([]Quake, 0, len(r.Features))
	for _, f := range r.Features {
		if len(f.Geometry.Coordinates) < 2 {
			continue
		}
		q := Quake{
			Magnitude: f.Properties.Mag,
			Place:     f.Properties.Place,
			TimeMs:    f.Properties.Time,
			Lon:       f.Geometry.Coordinates[0],
			Lat:       f.Geometry.Coordinates[1],
		}
		if len(f.Geometry.Coordinates) >= 3 {
			q.DepthKm = f.Geometry.Coordinates[2]
		}
		quakes = append(quakes, q)
	}
	return quakes, nil
}

// haversineKm — расстояние между точками по большой окружности.
func haversineKm(lat1, lon1, lat2, lon2 float64) float64 {
	const r = 6371.0
	rad := math.Pi / 180
	dLat := (lat2 - lat1) * rad
	dLon := (lon2 - lon1) * rad
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1*rad)*math.Cos(lat2*rad)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * r * math.Asin(math.Sqrt(a))
}

// filterQuakes — события в радиусе radiusKm от точки, свежие первыми, максимум limit.
func filterQuakes(quakes []Quake, lat, lon, radiusKm float64, limit int) []model.QuakeEvent {
	out := make([]model.QuakeEvent, 0) // пустой срез, чтобы в JSON было [], а не null
	for _, q := range quakes {
		d := haversineKm(lat, lon, q.Lat, q.Lon)
		if d > radiusKm {
			continue
		}
		out = append(out, model.QuakeEvent{
			Magnitude:  q.Magnitude,
			Place:      q.Place,
			Time:       time.UnixMilli(q.TimeMs).UTC().Format(time.RFC3339),
			DistanceKm: math.Round(d*10) / 10,
			DepthKm:    q.DepthKm,
		})
		if len(out) >= limit {
			break
		}
	}
	return out
}
