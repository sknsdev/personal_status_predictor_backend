package store

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"psp/internal/model"
)

func runtimeTestStore(t *testing.T) (context.Context, *Store, model.User) {
	t.Helper()
	url := os.Getenv("PSP_TEST_DB_URL")
	if url == "" {
		t.Skip("PSP_TEST_DB_URL не задан")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	s, err := Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	u, err := s.CreateUser(ctx, t.Name(), 0, 0, "UTC", "en", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := s.pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, u.ID); err != nil {
			t.Error(err)
		}
	})
	return ctx, s, *u
}

func oneConcurrentWinner(t *testing.T, run func() (bool, error)) {
	t.Helper()
	type result struct {
		won bool
		err error
	}
	const workers = 8
	start := make(chan struct{})
	results := make(chan result, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			<-start
			won, err := run()
			results <- result{won, err}
		})
	}
	close(start)
	wg.Wait()
	close(results)
	winners := 0
	for r := range results {
		if r.err != nil {
			t.Error(r.err)
		}
		if r.won {
			winners++
		}
	}
	if winners != 1 {
		t.Fatalf("got %d successful writes, want 1", winners)
	}
}

func TestSnapshotConcurrentWriters(t *testing.T) {
	ctx, s, u := runtimeTestStore(t)
	insert := func(minInterval time.Duration) (bool, error) {
		return s.InsertObservationIfDue(ctx, u.ID, u.Latitude, u.Longitude, []byte(`{}`), minInterval)
	}
	oneConcurrentWinner(t, func() (bool, error) { return insert(15 * time.Minute) })
	if written, err := insert(0); !written || err != nil {
		t.Fatalf("force snapshot: written=%v, err=%v", written, err)
	}
	if written, err := insert(15 * time.Minute); written || err != nil {
		t.Fatalf("snapshot after force: written=%v, err=%v", written, err)
	}
	var count int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM observations WHERE user_id = $1`, u.ID).Scan(&count); err != nil || count != 2 {
		t.Fatalf("observations=%d, want 2; err=%v", count, err)
	}
}

func TestDigestClaimsAndRetries(t *testing.T) {
	ctx, s, u := runtimeTestStore(t)
	hour := 8
	webhook := "https://example.com/hook"
	u.NotifyHour, u.WebhookURL = &hour, &webhook
	if err := s.SetNotify(ctx, u.ID, u.NotifyHour, u.WebhookURL); err != nil {
		t.Fatal(err)
	}
	day := "2026-01-01"
	claim := func() (bool, error) { return s.ClaimDigest(ctx, u, day) }
	setRetryDue := func() {
		t.Helper()
		_, err := s.pool.Exec(ctx, `UPDATE digest_deliveries SET retry_at = now() - interval '1 minute'
			WHERE user_id = $1 AND local_day = $2::text::date`, u.ID, day)
		if err != nil {
			t.Fatal(err)
		}
	}
	oneConcurrentWinner(t, claim)
	for attempt := 1; attempt < digestMaxAttempts; attempt++ {
		if claimed, err := claim(); claimed || err != nil {
			t.Fatalf("claim during backoff: claimed=%v, err=%v", claimed, err)
		}
		setRetryDue()
		if claimed, err := claim(); !claimed || err != nil {
			t.Fatalf("retry after attempt %d: claimed=%v, err=%v", attempt, claimed, err)
		}
	}
	setRetryDue()
	if claimed, err := claim(); claimed || err != nil {
		t.Fatalf("claim after retry limit: claimed=%v, err=%v", claimed, err)
	}
	if ready, err := s.DigestReady(ctx, u.ID, day); ready || err != nil {
		t.Fatalf("ready after retry limit: ready=%v, err=%v", ready, err)
	}

	day = "2026-01-02"
	if claimed, err := claim(); !claimed || err != nil {
		t.Fatalf("claim on new day: claimed=%v, err=%v", claimed, err)
	}
	if err := s.MarkDigest(ctx, u.ID, day); err != nil {
		t.Fatal(err)
	}
	setRetryDue()
	if claimed, err := claim(); claimed || err != nil {
		t.Fatalf("claim after success: claimed=%v, err=%v", claimed, err)
	}
	if ready, err := s.DigestReady(ctx, u.ID, day); ready || err != nil {
		t.Fatalf("ready after success: ready=%v, err=%v", ready, err)
	}
	var markedDay string
	if err := s.pool.QueryRow(ctx, `SELECT last_digest_on::text FROM users WHERE id = $1`, u.ID).Scan(&markedDay); err != nil || markedDay != day {
		t.Fatalf("last delivery=%q, want %q; err=%v", markedDay, day, err)
	}

	day = "2026-01-03"
	if err := s.SetNotify(ctx, u.ID, nil, u.WebhookURL); err != nil {
		t.Fatal(err)
	}
	if claimed, err := claim(); claimed || err != nil {
		t.Fatalf("claim with stale settings: claimed=%v, err=%v", claimed, err)
	}
}
