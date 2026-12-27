package store

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestReserveWeatherKitCallInputValidation(t *testing.T) {
	ctx := context.Background()
	var st Store
	now := time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC)

	if won, err := st.ReserveWeatherKitCall(ctx, "", now, 10); won || err == nil {
		t.Fatalf("empty scope = (%v, %v), want false and error", won, err)
	}
	if won, err := st.ReserveWeatherKitCall(ctx, "   ", now, 10); won || err == nil {
		t.Fatalf("blank scope = (%v, %v), want false and error", won, err)
	}
	if won, err := st.ReserveWeatherKitCall(ctx, "TEAM", time.Time{}, 10); won || err == nil {
		t.Fatalf("zero time = (%v, %v), want false and error", won, err)
	}
	for _, limit := range []int{0, -1} {
		if won, err := st.ReserveWeatherKitCall(ctx, "TEAM", now, limit); won || err != nil {
			t.Fatalf("limit %d = (%v, %v), want false and nil", limit, won, err)
		}
	}
	if won, err := st.ReserveWeatherKitCall(ctx, "TEAM", now, 10); won || err == nil {
		t.Fatalf("unavailable store = (%v, %v), want false and error", won, err)
	}
}

func reopenStore(t *testing.T, ctx context.Context, st *Store) *Store {
	t.Helper()
	cfg := st.pool.Config().Copy()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	reopened := &Store{pool: pool}
	t.Cleanup(reopened.Close)
	return reopened
}

func mustReserve(t *testing.T, st *Store, ctx context.Context, scope string, at time.Time, limit int) bool {
	t.Helper()
	won, err := st.ReserveWeatherKitCall(ctx, scope, at, limit)
	if err != nil {
		t.Fatalf("reserve %s at %s: %v", scope, at.Format(time.RFC3339), err)
	}
	return won
}

func TestWeatherKitQuotaPacingMonthAndRestartIntegration(t *testing.T) {
	st, ctx := isolatedRollupStore(t)
	base := time.Date(2026, 1, 15, 10, 25, 0, 0, time.UTC)

	// monthlyLimit 744 => one call per UTC hour.
	if !mustReserve(t, st, ctx, "TEAM-A", base, 744) {
		t.Fatal("first hourly call should reserve")
	}
	if mustReserve(t, st, ctx, "TEAM-A", base.Add(20*time.Minute), 744) {
		t.Fatal("second call in the same hour should be denied")
	}
	if !mustReserve(t, st, ctx, "TEAM-B", base.Add(20*time.Minute), 744) {
		t.Fatal("another team must have an independent bucket")
	}
	if !mustReserve(t, st, ctx, "TEAM-A", base.Add(1*time.Hour), 744) {
		t.Fatal("next hour should reserve")
	}

	// A restarted process sees committed reservations rather than fresh quota.
	restarted := reopenStore(t, ctx, st)
	if mustReserve(t, restarted, ctx, "TEAM-A", base.Add(1*time.Hour+5*time.Minute), 744) {
		t.Fatal("restart must not reset the hourly bucket")
	}
	if !mustReserve(t, restarted, ctx, "TEAM-A", base.Add(2*time.Hour), 744) {
		t.Fatal("next hour after restart should reserve")
	}

	// Monthly cap is independent of the hourly bucket and resets at UTC month.
	janEnd := time.Date(2026, 1, 31, 23, 10, 0, 0, time.UTC)
	if !mustReserve(t, st, ctx, "TEAM-C", janEnd, 1) {
		t.Fatal("first monthly reservation should succeed")
	}
	if mustReserve(t, st, ctx, "TEAM-C", janEnd.Add(20*time.Minute), 1) {
		t.Fatal("monthly limit should deny even within another hour")
	}
	if !mustReserve(t, st, ctx, "TEAM-C", time.Date(2026, 2, 1, 0, 5, 0, 0, time.UTC), 1) {
		t.Fatal("UTC month boundary should allow a new reservation")
	}

	// Hourly pacing also applies when the monthly cap spans multiple hours.
	// monthlyLimit 3 => floor(3/744) clamped to 1 per hour.
	for hour := 0; hour < 3; hour++ {
		at := time.Date(2026, 3, 1, hour, 0, 0, 0, time.UTC)
		if !mustReserve(t, st, ctx, "TEAM-D", at, 3) {
			t.Fatalf("monthly call %d should succeed", hour+1)
		}
		if mustReserve(t, st, ctx, "TEAM-D", at.Add(10*time.Minute), 3) {
			t.Fatalf("hourly pace should deny second call in hour %d", hour)
		}
	}
	if mustReserve(t, st, ctx, "TEAM-D", time.Date(2026, 3, 1, 3, 0, 0, 0, time.UTC), 3) {
		t.Fatal("exhausted monthly quota should deny a later hour")
	}
}

func TestWeatherKitQuotaConcurrentIntegration(t *testing.T) {
	st, ctx := isolatedRollupStore(t)
	at := time.Date(2026, 4, 10, 12, 0, 0, 0, time.UTC)
	// monthlyLimit 7440 => hourlyLimit 10.
	const workers = 32
	const wantWinners = 10

	start := make(chan struct{})
	results := make(chan bool, workers)
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			<-start
			won, err := st.ReserveWeatherKitCall(ctx, "TEAM-RACE", at, 7440)
			results <- won
			errs <- err
		})
	}
	close(start)
	wg.Wait()
	close(results)
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent reserve: %v", err)
		}
	}
	winners := 0
	for won := range results {
		if won {
			winners++
		}
	}
	if winners != wantWinners {
		t.Fatalf("winners = %d, want %d", winners, wantWinners)
	}
}

func TestWeatherKitQuotaRetentionIntegration(t *testing.T) {
	st, ctx := isolatedRollupStore(t)
	scope := "TEAM-RETENTION"
	t0 := time.Date(2025, 1, 15, 10, 0, 0, 0, time.UTC)
	if !mustReserve(t, st, ctx, scope, t0, 744) {
		t.Fatal("initial reservation failed")
	}
	t1 := time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC)
	if !mustReserve(t, st, ctx, scope, t1, 744) {
		t.Fatal("reservation after a year failed")
	}
	t2 := time.Date(2026, 2, 15, 10, 0, 0, 0, time.UTC)
	if !mustReserve(t, st, ctx, scope, t2, 744) {
		t.Fatal("reservation in next month failed")
	}

	var hourly int
	if err := st.pool.QueryRow(ctx,
		`SELECT count(*) FROM weatherkit_quota_hourly WHERE scope = $1`, scope).Scan(&hourly); err != nil {
		t.Fatal(err)
	}
	if hourly != 1 {
		t.Fatalf("hourly rows after retention = %d, want 1 (current hour only)", hourly)
	}

	var monthly int
	if err := st.pool.QueryRow(ctx,
		`SELECT count(*) FROM weatherkit_quota_monthly WHERE scope = $1`, scope).Scan(&monthly); err != nil {
		t.Fatal(err)
	}
	if monthly != 2 {
		t.Fatalf("monthly rows after retention = %d, want 2 (current and prior year current month)", monthly)
	}
	var oldMonthly int
	if err := st.pool.QueryRow(ctx, `
		SELECT count(*) FROM weatherkit_quota_monthly
		WHERE scope = $1 AND month_start = $2`,
		scope, time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)).Scan(&oldMonthly); err != nil {
		t.Fatal(err)
	}
	if oldMonthly != 0 {
		t.Fatal("monthly row older than retention was not removed")
	}
}
