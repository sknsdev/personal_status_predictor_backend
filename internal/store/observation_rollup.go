package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

type PendingRollupDay struct {
	UserID   int64
	LocalDay time.Time
}

func (s *Store) PendingRollupDays(ctx context.Context) ([]PendingRollupDay, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT user_id, local_day FROM observation_rollup_pending
		ORDER BY user_id, local_day`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[PendingRollupDay])
}

// RollupPendingDay commits the aggregate and acknowledges the queue entry in one transaction.
func (s *Store) RollupPendingDay(ctx context.Context, day PendingRollupDay, aggregate func([]Observation) DayRollup) (written bool, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tz, err := lockObservationUser(ctx, tx, day.UserID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}

		tag, err := tx.Exec(ctx, `
			DELETE FROM observation_rollup_pending WHERE user_id = $1 AND local_day = $2`,
			day.UserID, day.LocalDay)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}

		rows, err := tx.Query(ctx, `
			SELECT id, observed_at, latitude, longitude, payload FROM observations
			WHERE user_id = $1
			  AND observed_at >= ($2::date - 1)::timestamp AT TIME ZONE 'UTC'
			  AND observed_at < ($2::date + 2)::timestamp AT TIME ZONE 'UTC'
			  AND (observed_at AT TIME ZONE $3)::date = $2
			ORDER BY observed_at, id`, day.UserID, day.LocalDay, tz)
		if err != nil {
			return err
		}
		obs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Observation])
		if err != nil || len(obs) == 0 {
			return err
		}
		written, err = upsertDayRollup(ctx, tx, aggregate(obs))
		return err
	})
	return written && err == nil, err
}

// ObservationDays lists every local date covered by raw history, without a row limit.
func (s *Store) ObservationDays(ctx context.Context, userID int64, from time.Time) (map[string]bool, error) {
	rows, err := s.pool.Query(ctx, `
		WITH zone AS MATERIALIZED (SELECT psp_observation_timezone(timezone) AS tz FROM users WHERE id = $1)
		SELECT DISTINCT (o.observed_at AT TIME ZONE zone.tz)::date
		FROM observations o CROSS JOIN zone
		WHERE o.user_id = $1 AND o.observed_at >= $2 AND o.observed_at <= now()`, userID, from)
	if err != nil {
		return nil, err
	}
	dates, err := pgx.CollectRows(rows, pgx.RowTo[time.Time])
	if err != nil {
		return nil, err
	}
	covered := make(map[string]bool, len(dates))
	for _, day := range dates {
		covered[day.Format(time.DateOnly)] = true
	}
	return covered, nil
}

func (s *Store) InsertMissingObservationAt(ctx context.Context, userID int64, lat, lon float64, observedAt time.Time, payload []byte) (inserted bool, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tz, err := lockObservationUser(ctx, tx, userID)
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `
			WITH target AS (SELECT ($5::timestamptz AT TIME ZONE $6)::date AS local_day)
			INSERT INTO observations (user_id, latitude, longitude, payload, observed_at)
			SELECT $1, $2, $3, $4::jsonb, $5 FROM target
			WHERE NOT EXISTS (
			    SELECT 1 FROM observations
			    WHERE user_id = $1
			      AND observed_at >= (target.local_day - 1)::timestamp AT TIME ZONE 'UTC'
			      AND observed_at < (target.local_day + 2)::timestamp AT TIME ZONE 'UTC'
			      AND (observed_at AT TIME ZONE $6)::date = target.local_day
			)`, userID, lat, lon, payload, observedAt, tz)
		inserted = tag.RowsAffected() > 0
		return err
	})
	return inserted && err == nil, err
}

func lockObservationUser(ctx context.Context, tx pgx.Tx, userID int64) (tz string, err error) {
	err = tx.QueryRow(ctx, `SELECT psp_observation_timezone(timezone) FROM users WHERE id = $1 FOR NO KEY UPDATE`, userID).Scan(&tz)
	return tz, err
}
