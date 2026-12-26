package store

import (
	"crypto/sha256"
	"errors"
	"psp/internal/model"
	"testing"
	"time"
)

func TestDiaryContextIntegration(t *testing.T) {
	st, ctx := isolatedRollupStore(t)
	u, err := st.CreateUser(ctx, "diary", 0, 0, "UTC", "en", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	date := time.Now().UTC().Format(time.DateOnly)
	zero, high := 0, 100
	check := model.Checklist{Consent: true, Symptoms: []string{}, Stress: &zero, Mood: &high}
	if err := st.SaveDiary(ctx, u.ID, date, check); err != nil {
		t.Fatal(err)
	}
	days, err := st.Diary(ctx, u.ID, 2)
	if err != nil || len(days) != 1 || days[0].Stress == nil || *days[0].Stress != 0 || days[0].Mood == nil || *days[0].Mood != 100 || days[0].Fatigue != nil {
		t.Fatal(days, err)
	}
	if err := st.DeleteDiary(ctx, u.ID, date); err != nil {
		t.Fatal(err)
	}
	if days, err = st.Diary(ctx, u.ID, 2); err != nil || len(days) != 0 {
		t.Fatal(days, err)
	}
}

func TestRatingTargetDayRevisionsAndIdempotencyIntegration(t *testing.T) {
	st, ctx := isolatedRollupStore(t)
	u, err := st.CreateUser(ctx, "rating target", 0, 0, "Europe/Moscow", "en", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	tz := "Europe/Moscow"
	loc := time.FixedZone("MSK", 3*3600)
	now := time.Now().In(loc)
	day := time.Date(now.Year(), now.Month(), now.Day(), 12, 0, 0, 0, loc)
	yesterday := day.AddDate(0, 0, -1).Format(time.DateOnly)
	today := day.Format(time.DateOnly)

	// Both entries are submitted today; the yesterday entry must not overwrite today.
	ry, err := st.UpsertRatingWithDiaryRequest(ctx, u.ID, 62, "yesterday note", now, yesterday, tz, "req-y", nil)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := st.UpsertRatingWithDiaryRequest(ctx, u.ID, 80, "today note", now, today, tz, "req-t", nil)
	if err != nil {
		t.Fatal(err)
	}
	if ry.RatedFor != yesterday || rt.RatedFor != today || ry.ID == rt.ID {
		t.Fatalf("ratings = %+v / %+v", ry, rt)
	}
	if ry.RatedOn != today || rt.RatedOn != today || ry.ReceivedAt.IsZero() || ry.FirstReceivedAt.IsZero() {
		t.Fatalf("dates = %+v / %+v", ry, rt)
	}

	// Reusing request_id is idempotent even if the body changed.
	retry, err := st.UpsertRatingWithDiaryRequest(ctx, u.ID, 1, "changed", now, yesterday, tz, "req-y", nil)
	if err != nil {
		t.Fatal(err)
	}
	if retry.ID != ry.ID || retry.Value != 62 || retry.Note != "yesterday note" {
		t.Fatalf("idempotent retry changed rating: %+v", retry)
	}

	// A new request updates the same target entry and archives its previous state.
	updatedAt := now.Add(time.Minute)
	updated, err := st.UpsertRatingWithDiaryRequest(ctx, u.ID, 55, "edited", updatedAt, yesterday, tz, "req-y2", nil)
	if err != nil {
		t.Fatal(err)
	}
	if updated.ID != ry.ID || updated.Value != 55 || updated.FirstReceivedAt != ry.FirstReceivedAt || !updated.ReceivedAt.After(ry.ReceivedAt) {
		t.Fatalf("updated = %+v, old = %+v", updated, ry)
	}
	revs, err := st.RatingRevisions(ctx, u.ID, ry.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(revs) != 1 || revs[0].Value != 62 || revs[0].Note != "yesterday note" || revs[0].RatedFor != yesterday {
		t.Fatalf("revisions = %+v", revs)
	}

	list, err := st.ListRatings(ctx, u.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].RatedFor != today || list[1].RatedFor != yesterday || list[1].Value != 55 {
		t.Fatalf("list = %+v", list)
	}
	// Another user's revision query must not expose this row.
	other, err := st.CreateUser(ctx, "other", 0, 0, tz, "en", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if revs, err := st.RatingRevisions(ctx, other.ID, ry.ID, 10); err != nil || len(revs) != 0 {
		t.Fatalf("cross-user revisions = %+v, %v", revs, err)
	}
}

func TestForecastArchiveAndTelegramSessionIntegration(t *testing.T) {
	st, ctx := isolatedRollupStore(t)
	u, err := st.CreateUser(ctx, "archive user", 0, 0, "Europe/Moscow", "en", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	spread := 4.5
	row := ForecastArchiveRow{
		UserID: u.ID, TargetDate: "2026-12-21", IssuedOn: "2026-12-20",
		IssuedAt: time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC), HorizonDays: 1,
		AlgorithmVersion: "forecast-v1", Method: "index_shift", Predicted: 65,
		Confidence: "medium", RangeLow: 50, RangeHigh: 80, DayIndex: 70,
		Coverage: 85, ModelSpread: &spread, Payload: []byte(`{"personal":{"personal_day_index":71}}`),
	}
	if err := st.ArchiveForecast(ctx, row); err != nil {
		t.Fatal(err)
	}
	row.Predicted = 99
	row.IssuedAt = row.IssuedAt.Add(time.Hour)
	row.Payload = []byte(`{"personal":{"personal_day_index":58}}`)
	if err := st.ArchiveForecast(ctx, row); err != nil {
		t.Fatal(err)
	}
	rows, err := st.ForecastArchive(ctx, u.ID, 10)
	if err != nil || len(rows) != 1 || rows[0].Predicted != 65 || rows[0].ModelSpread == nil || *rows[0].ModelSpread != 4.5 {
		t.Fatalf("archive = %+v, %v", rows, err)
	}

	if rows[0].PersonalMaxDrift == nil || *rows[0].PersonalMaxDrift != 13 {
		t.Fatal("expected a 13-point change from the first personal forecast")
	}
	code := sha256.Sum256([]byte("K7M4P2QX"))
	session := sha256.Sum256([]byte("session-token"))
	if err := st.CreateTelegramLink(ctx, u.ID, code[:], time.Now().UTC().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	got, err := st.RedeemTelegramLink(ctx, code[:], session[:])
	if err != nil || got.ID != u.ID {
		t.Fatalf("redeem = %+v, %v", got, err)
	}
	if _, err := st.RedeemTelegramLink(ctx, code[:], session[:]); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second redeem err = %v, want not found", err)
	}
	bySession, err := st.GetUserByToken(ctx, "session-token")
	if err != nil || bySession.ID != u.ID {
		t.Fatalf("GetUserByToken(session) = %+v, %v", bySession, err)
	}
	linked, err := st.HasTelegramSession(ctx, u.ID)
	if err != nil || !linked {
		t.Fatalf("linked = %v, %v", linked, err)
	}
	if _, err := st.ResetToken(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetUserByToken(ctx, "session-token"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("session survived primary reset: %v", err)
	}
}
