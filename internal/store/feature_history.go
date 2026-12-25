package store

import (
	"context"
	"encoding/json"

	"psp/internal/features"
	"psp/internal/model"
)

// FeatureHistory returns up to two years of local daily predictors including
// today. Read the latest snapshot per occupied hour, so frequent UI refreshes
// cannot overweight a single hour. Retain one row per day in process memory.
func (s *Store) FeatureHistory(ctx context.Context, userID int64, days int) ([]features.Day, error) {
	if days <= 0 {
		return []features.Day{}, nil
	}
	days = min(days, 730)
	rows, err := s.pool.Query(ctx, `
 WITH bounds AS (
  SELECT psp_observation_timezone(timezone) AS tz,
         (now() AT TIME ZONE psp_observation_timezone(timezone))::date - ($2::int-1) AS first_day
  FROM users WHERE id=$1
 ), hourly AS (
  SELECT DISTINCT ON (date_trunc('hour',o.observed_at AT TIME ZONE b.tz))
     (o.observed_at AT TIME ZONE b.tz)::date AS d,
     o.observed_at, o.payload
  FROM observations o CROSS JOIN bounds b
  WHERE o.user_id=$1 AND o.observed_at >= (b.first_day::timestamp AT TIME ZONE b.tz)
    AND o.observed_at <= now()
  ORDER BY date_trunc('hour',o.observed_at AT TIME ZONE b.tz), o.observed_at DESC, o.id DESC
 ), labels AS (
  SELECT DISTINCT ON (r.rated_for) r.rated_for, r.value, r.rated_on
  FROM ratings r CROSS JOIN bounds b
  WHERE r.user_id=$1 AND r.rated_for>=b.first_day AND r.rated_at<=now()
  ORDER BY r.rated_for,r.rated_at DESC,r.id DESC
 )
 SELECT to_char(h.d,'YYYY-MM-DD'),h.payload,r.value::float8,
    COALESCE(to_char(r.rated_on,'YYYY-MM-DD'),'')
 FROM hourly h LEFT JOIN labels r ON r.rated_for=h.d
 ORDER BY h.observed_at`, userID, days)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]features.Day, 0, days)
	var acc features.Accumulator
	var current features.Day
	for rows.Next() {
		var d features.Day
		var payload []byte
		if err := rows.Scan(&d.Date, &payload, &d.Rating, &d.Submitted); err != nil {
			return nil, err
		}
		if d.Date != current.Date {
			if len(current.Values) > 0 {
				out = append(out, current)
			}
			acc = features.Accumulator{}
			current = d
		}
		var c model.Conditions
		if json.Unmarshal(payload, &c) != nil {
			continue
		}
		acc.Add(&c)
		current.Values = acc.Values()
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(current.Values) > 0 {
		out = append(out, current)
	}
	return out, nil
}
