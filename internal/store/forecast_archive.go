package store

import (
	"context"
	"time"
)

// ForecastArchiveRow is one forecast actually shown to a user for a target
// local date. The first response of a local issue day is retained per
// algorithm version so repeated refreshes do not overweight a date.
type ForecastArchiveRow struct {
	ID               int64
	UserID           int64
	TargetDate       string
	IssuedOn         string
	IssuedAt         time.Time
	HorizonDays      int
	AlgorithmVersion string
	Method           string
	Predicted        float64
	Confidence       string
	RangeLow         float64
	RangeHigh        float64
	DayIndex         float64
	Coverage         float64
	ModelSpread      *float64
	Stale            bool
	WeatherModel     string
	Payload          []byte
	PersonalMaxDrift *float64
}

// ArchiveForecast stores the first issued forecast for a local issue day.
// Refreshes update only the maximum deviation from that first personal index.
func (s *Store) ArchiveForecast(ctx context.Context, row ForecastArchiveRow) error {
	if len(row.Payload) == 0 {
		row.Payload = []byte("{}")
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO forecast_archive (
			user_id, target_date, issued_on, issued_at, horizon_days, algorithm_version,
			method, predicted, confidence, range_low, range_high, day_index, coverage,
			model_spread, stale, weather_model, payload
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)
		ON CONFLICT (user_id, target_date, issued_on, algorithm_version) DO UPDATE
		SET personal_max_drift = greatest(forecast_archive.personal_max_drift,
			abs((forecast_archive.payload #>> '{personal,personal_day_index}')::float8 -
			    (excluded.payload #>> '{personal,personal_day_index}')::float8))
		WHERE jsonb_typeof(forecast_archive.payload #> '{personal,personal_day_index}') = 'number'
		  AND jsonb_typeof(excluded.payload #> '{personal,personal_day_index}') = 'number'
		  AND excluded.issued_at > forecast_archive.issued_at`,
		row.UserID, row.TargetDate, row.IssuedOn, row.IssuedAt, row.HorizonDays, row.AlgorithmVersion,
		row.Method, row.Predicted, row.Confidence, row.RangeLow, row.RangeHigh, row.DayIndex, row.Coverage,
		row.ModelSpread, row.Stale, row.WeatherModel, row.Payload)
	return err
}

// ForecastArchive returns issued forecast rows for a user, newest target dates first.
func (s *Store) ForecastArchive(ctx context.Context, userID int64, limit int) ([]ForecastArchiveRow, error) {
	if limit <= 0 || limit > 5000 {
		limit = 2000
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, user_id, target_date::text, issued_on::text, issued_at, horizon_days,
		       algorithm_version, method, predicted, confidence, range_low, range_high,
		       day_index, coverage, model_spread, stale, weather_model, payload, personal_max_drift
		FROM forecast_archive
		WHERE user_id = $1
		ORDER BY target_date DESC, issued_on DESC, issued_at DESC
		LIMIT $2`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ForecastArchiveRow, 0, 32)
	for rows.Next() {
		var row ForecastArchiveRow
		if err := rows.Scan(&row.ID, &row.UserID, &row.TargetDate, &row.IssuedOn, &row.IssuedAt, &row.HorizonDays,
			&row.AlgorithmVersion, &row.Method, &row.Predicted, &row.Confidence, &row.RangeLow, &row.RangeHigh,
			&row.DayIndex, &row.Coverage, &row.ModelSpread, &row.Stale, &row.WeatherModel, &row.Payload, &row.PersonalMaxDrift); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}
