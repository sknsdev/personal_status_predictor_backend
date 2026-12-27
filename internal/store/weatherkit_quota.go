package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	weatherkitHourlyRetention        = 72 * time.Hour
	weatherkitMonthlyRetentionMonths = 12
)

// ReserveWeatherKitCall atomically reserves one Apple WeatherKit request for
// the Apple Team ID scope. It enforces both the UTC calendar-month quota and
// a conservative fixed UTC-hour pacing bucket. Reservations are committed
// before any HTTP call; false with a nil error means the quota is exhausted.
func (s *Store) ReserveWeatherKitCall(ctx context.Context, scope string, now time.Time, monthlyLimit int) (bool, error) {
	scope = strings.TrimSpace(scope)
	if scope == "" {
		return false, fmt.Errorf("weatherkit quota: scope is required")
	}
	if len(scope) > 256 {
		return false, fmt.Errorf("weatherkit quota: scope is too long")
	}
	if now.IsZero() {
		return false, fmt.Errorf("weatherkit quota: time is required")
	}
	if monthlyLimit <= 0 {
		return false, nil
	}
	if s == nil || s.pool == nil {
		return false, fmt.Errorf("weatherkit quota: store unavailable")
	}

	utcNow := now.UTC()
	monthStart := time.Date(utcNow.Year(), utcNow.Month(), 1, 0, 0, 0, 0, time.UTC)
	hourStart := utcNow.Truncate(time.Hour)
	hourlyLimit := monthlyLimit / (31 * 24)
	if hourlyLimit < 1 {
		hourlyLimit = 1
	}
	monthlyCutoff := monthStart.AddDate(0, -weatherkitMonthlyRetentionMonths, 0)
	hourlyCutoff := hourStart.Add(-weatherkitHourlyRetention)

	// A transaction-scoped advisory lock serializes reservations for the same
	// scope across connections and processes without blocking other teams.
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return false, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))

	if _, err := tx.Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended($1, 1697693241))`, scope); err != nil {
		return false, err
	}

	var monthlyReserved int64
	err = tx.QueryRow(ctx, `
		INSERT INTO weatherkit_quota_monthly (scope, month_start, reservations, updated_at)
		VALUES ($1, $2, 1, $4)
		ON CONFLICT (scope, month_start) DO UPDATE
		SET reservations = weatherkit_quota_monthly.reservations + 1,
		    updated_at = $4
		WHERE weatherkit_quota_monthly.reservations < $3
		RETURNING reservations`,
		scope, monthStart, int64(monthlyLimit), utcNow).Scan(&monthlyReserved)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	var hourlyReserved int64
	err = tx.QueryRow(ctx, `
		INSERT INTO weatherkit_quota_hourly (scope, hour_start, reservations, updated_at)
		VALUES ($1, $2, 1, $4)
		ON CONFLICT (scope, hour_start) DO UPDATE
		SET reservations = weatherkit_quota_hourly.reservations + 1,
		    updated_at = $4
		WHERE weatherkit_quota_hourly.reservations < $3
		RETURNING reservations`,
		scope, hourStart, int64(hourlyLimit), utcNow).Scan(&hourlyReserved)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	if _, err := tx.Exec(ctx,
		`DELETE FROM weatherkit_quota_hourly WHERE hour_start < $1`, hourlyCutoff); err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx,
		`DELETE FROM weatherkit_quota_monthly WHERE month_start < $1`, monthlyCutoff); err != nil {
		return false, err
	}

	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}
