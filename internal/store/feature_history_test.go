package store

import (
	"os"
	"testing"
	"time"
)

// Uses only a temporary user on an explicitly configured migrated test DB.
func TestFeatureHistoryIntegration(t *testing.T) {
	url := os.Getenv("PSP_TEST_DB_URL")
	if url == "" {
		t.Skip("PSP_TEST_DB_URL not set")
	}
	ctx := t.Context()
	s, err := Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	const tz = "Europe/Moscow"
	u, err := s.CreateUser(ctx, "feature history test", 0, 0, tz, "en", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.pool.Exec(ctx, "DELETE FROM users WHERE id=$1", u.ID)
	loc := time.FixedZone("MSK", 3*3600)
	now := time.Now().In(loc)
	day := time.Date(now.Year(), now.Month(), now.Day()-3, 0, 0, 0, 0, loc)
	for _, x := range []struct {
		offset  time.Duration
		payload string
	}{
		{-time.Minute, `{"air_quality":{"pollen":{"birch":45}}}`},
		{time.Minute, `{"air_quality":{"pollen":{"birch":7}}}`},
		{time.Hour, `{"air_quality":{"pollen":{"birch":4}}}`},
	} {
		if err = s.InsertObservationAt(ctx, u.ID, 0, 0, day.Add(x.offset), []byte(x.payload)); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 2; i++ {
		if _, err = s.UpsertRating(ctx, u.ID, 70+i, "private", day.AddDate(0, 0, i), day.Format(time.DateOnly), tz); err != nil {
			t.Fatal(err)
		}
	}
	h, err := s.FeatureHistory(ctx, u.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(h) != 2 || h[0].Rating != nil || h[0].Values["pollen_birch"] != 45 || h[1].Rating == nil || *h[1].Rating != 72 || h[1].Values["pollen_birch"] != 7 || h[1].Submitted != day.AddDate(0, 0, 2).Format(time.DateOnly) {
		t.Fatal(h)
	}
	h, err = s.FeatureHistory(ctx, u.ID, 4)
	if err != nil || len(h) != 1 || h[0].Date != day.Format(time.DateOnly) {
		t.Fatal(h, err)
	}
}
