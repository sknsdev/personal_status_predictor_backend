package store

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func isolatedRollupStore(t *testing.T) (*Store, context.Context) {
	t.Helper()
	url := os.Getenv("PSP_TEST_DB_URL")
	if url == "" {
		t.Skip("PSP_TEST_DB_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	config, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)

	name := fmt.Sprintf("rollup_test_%d", time.Now().UnixNano())
	schema := pgx.Identifier{name}.Sanitize()
	if _, err := admin.pool.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := admin.pool.Exec(cleanup, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	config.ConnConfig.RuntimeParams["search_path"] = name
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	st := &Store{pool: pool}
	t.Cleanup(st.Close)
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	return st, ctx
}

func drainRollup(t *testing.T, st *Store, ctx context.Context) int {
	t.Helper()
	pending, err := st.PendingRollupDays(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, day := range pending {
		_, err := st.RollupPendingDay(ctx, day, func(obs []Observation) DayRollup {
			return DayRollup{UserID: day.UserID, LocalDay: day.LocalDay.Format(time.DateOnly), NObs: len(obs)}
		})
		if err != nil {
			t.Fatalf("roll up %v: %v", day, err)
		}
	}
	return len(pending)
}

func TestHistoricalRollupAndBackfillIntegration(t *testing.T) {
	st, ctx := isolatedRollupStore(t)
	user, err := st.CreateUser(ctx, "rollup", 0, 0, "Asia/Tokyo", "en", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte(`{"weather":{"temperature":15}}`)
	if inserted, err := st.InsertObservationIfDue(ctx, user.ID, 0, 0, payload, 0); err != nil || !inserted {
		t.Fatalf("insert current observation: %v, %v", inserted, err)
	}
	if got := drainRollup(t, st, ctx); got != 1 {
		t.Fatalf("initial pending days = %d, want 1", got)
	}

	// Both UTC timestamps belong to the same Tokyo date.
	at := time.Date(2025, 1, 10, 23, 0, 0, 0, time.UTC)
	insert := func(at time.Time) bool {
		inserted, err := st.InsertMissingObservationAt(ctx, user.ID, 0, 0, at, payload)
		if err != nil {
			t.Fatalf("insert at %s: %v", at, err)
		}
		return inserted
	}
	if !insert(at) || insert(at.Add(2*time.Hour)) {
		t.Fatal("only the first backfill for a local date should insert")
	}
	if err := st.InsertObservationAt(ctx, user.ID, 0, 0, at.Add(2*time.Hour), payload); err != nil {
		t.Fatal(err)
	}
	pending, err := st.PendingRollupDays(ctx)
	if err != nil || len(pending) != 1 {
		t.Fatalf("historical pending days: %v, %v", pending, err)
	}
	_, err = st.RollupPendingDay(ctx, pending[0], func([]Observation) DayRollup {
		return DayRollup{LocalDay: pending[0].LocalDay.Format(time.DateOnly)}
	})
	if !isForeignKeyViolation(err) {
		t.Fatalf("roll up nonexistent user: %v", err)
	}
	if got := drainRollup(t, st, ctx); got != 1 {
		t.Fatalf("historical pending days = %d, want 1", got)
	}
	checkRollup := func() {
		t.Helper()
		days, err := st.DayRollups(ctx, user.ID, "")
		if err != nil {
			t.Fatal(err)
		}
		if len(days) != 2 || days[0].LocalDay != "2025-01-11" || days[0].NObs != 2 {
			t.Fatalf("invalid Tokyo rollup: %+v", days)
		}
	}
	checkRollup()
	if n, err := st.PruneObservations(ctx, 10); err != nil || n != 2 {
		t.Fatalf("prune = %d, %v, want 2 rows", n, err)
	}
	if !insert(at) {
		t.Fatal("a pruned local date can be backfilled")
	}
	if got := drainRollup(t, st, ctx); got != 1 {
		t.Fatalf("pending after prune and backfill = %d, want 1", got)
	}
	checkRollup()
}

func TestRollupRequeuesTimezoneAndSupportsLegacyZoneIntegration(t *testing.T) {
	st, ctx := isolatedRollupStore(t)
	user, err := st.CreateUser(ctx, "legacy timezone", 0, 0, "Mars/Olympus", "en", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2025, 1, 11, 2, 0, 0, 0, time.UTC)
	if err := st.InsertObservationAt(ctx, user.ID, 0, 0, at, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if got := drainRollup(t, st, ctx); got != 1 {
		t.Fatalf("legacy pending days = %d, want 1", got)
	}
	tz := "Pacific/Honolulu"
	if _, err := st.UpdateUser(ctx, user.ID, nil, nil, nil, &tz, nil, nil, ""); err != nil {
		t.Fatal(err)
	}
	if got := drainRollup(t, st, ctx); got != 1 {
		t.Fatalf("pending after timezone update = %d, want 1", got)
	}
	days, err := st.DayRollups(ctx, user.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(days) != 2 || days[0].LocalDay != "2025-01-10" || days[1].LocalDay != "2025-01-11" {
		t.Fatalf("invalid timezone rollups: %+v", days)
	}
}

func TestRetentionPreservesRatedDatesLagAndPendingIntegration(t *testing.T) {
	st, ctx := isolatedRollupStore(t)
	const tz = "America/New_York"
	user, err := st.CreateUser(ctx, "retention", 0, 0, tz, "en", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	loc := loadLocation(tz)
	now := time.Now().In(loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	day := func(offset, hour int) time.Time {
		return today.AddDate(0, 0, offset).Add(time.Duration(hour) * time.Hour)
	}
	if _, err := st.UpsertRating(ctx, user.ID, 70, "", day(-9, 23), day(-10, 0).Format(time.DateOnly), tz); err != nil {
		t.Fatal(err)
	}
	if _, err := st.pool.Exec(ctx, `
		INSERT INTO symptom_diary (user_id, local_day, symptoms) VALUES ($1, $2, '{}')`,
		user.ID, day(-20, 0).Format(time.DateOnly)); err != nil {
		t.Fatal(err)
	}
	for _, offset := range []int{-10, -13, -14, -23, -4} {
		if err := st.InsertObservationAt(ctx, user.ID, 0, 0, day(offset, 1), []byte(`{}`)); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := st.PruneObservations(ctx, 1); err != nil || n != 0 {
		t.Fatalf("prune while pending = %d, %v, want 0 rows", n, err)
	}
	if got := drainRollup(t, st, ctx); got != 5 {
		t.Fatalf("pending days = %d, want 5", got)
	}
	if n, err := st.PruneObservations(ctx, 1); err != nil || n != 1 {
		t.Fatalf("prune after rollup = %d, %v, want 1 row", n, err)
	}
	covered, err := st.ObservationDays(ctx, user.ID, day(-25, 0))
	if err != nil {
		t.Fatal(err)
	}
	for _, offset := range []int{-10, -13, -23, -4} {
		date := day(offset, 0).Format(time.DateOnly)
		if !covered[date] {
			t.Errorf("missing protected local date %s", date)
		}
	}
	if covered[day(-14, 0).Format(time.DateOnly)] {
		t.Error("unlabelled local date survived retention")
	}
}
