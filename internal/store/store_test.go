package store

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

func TestMigrateDoesNotReplayAppliedFilesIntegration(t *testing.T) {
	st, ctx := isolatedRollupStore(t)
	user, err := st.CreateUser(ctx, "migration journal", 0, 0, "UTC", "en", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.pool.Exec(ctx, `INSERT INTO ratings (user_id, value, rated_on) VALUES ($1, 50, current_date)`, user.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	var missingTarget bool
	if err := st.pool.QueryRow(ctx, `SELECT rated_for IS NULL FROM ratings WHERE user_id = $1`, user.ID).Scan(&missingTarget); err != nil {
		t.Fatal(err)
	}
	if !missingTarget {
		t.Fatal("applied migration 006 ran a second time")
	}
}

func TestConcurrentProfilePatchesIntegration(t *testing.T) {
	st, ctx := isolatedRollupStore(t)
	user, err := st.CreateUser(ctx, "original", 0, 0, "UTC", "en", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		name := fmt.Sprintf("profile %d", i)
		locale := []string{"ru", "en"}[i%2]
		start := make(chan struct{})
		errs := make(chan error, 2)
		go func() {
			<-start
			_, err := st.UpdateUser(ctx, user.ID, &name, nil, nil, nil, nil, nil, "")
			errs <- err
		}()
		go func() {
			<-start
			_, err := st.UpdateUserAdmin(ctx, user.ID, AdminUserPatch{Locale: &locale})
			errs <- err
		}()
		close(start)
		for range 2 {
			if err := <-errs; err != nil {
				t.Fatal(err)
			}
		}
		got, err := st.GetUser(ctx, user.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Name != name || got.Locale != locale {
			t.Fatalf("profile = (%q, %q), want (%q, %q)", got.Name, got.Locale, name, locale)
		}
	}
}

// TestDayInLocation — местный день, а не UTC-день: 23:30 UTC — это уже
// следующий день в Риге (UTC+2 зимой), но ещё текущий в Нью-Йорке (UTC−5).
func TestDayInLocation(t *testing.T) {
	moment := time.Date(2026, 12, 8, 23, 30, 0, 0, time.UTC)

	cases := []struct {
		tz   string
		want string
	}{
		{"Europe/Riga", "2026-12-09"},
		{"America/New_York", "2026-12-08"},
		{"UTC", "2026-12-08"},
		{"", "2026-12-08"},             // пусто → UTC
		{"auto", "2026-12-08"},         // старые записи до резолва → UTC
		{"Mars/Olympus", "2026-12-08"}, // мусорная зона → UTC
	}
	for _, c := range cases {
		if got := dayInLocation(moment, c.tz); got != c.want {
			t.Errorf("dayInLocation(%q) = %q, want %q", c.tz, got, c.want)
		}
	}
}

func TestBirthDateOrNULL(t *testing.T) {
	if got := birthDateOrNULL(nil); got != nil {
		t.Errorf("birthDateOrNULL(nil) = %v, want nil", *got)
	}
	empty := ""
	if got := birthDateOrNULL(&empty); got != nil {
		t.Errorf("birthDateOrNULL(\"\") = %q, want nil", *got)
	}
	date := "1990-05-01"
	if got := birthDateOrNULL(&date); got == nil || *got != date {
		t.Errorf("birthDateOrNULL(%q) = %v, want same pointer", date, got)
	}
}

// TestUpdateUserClearsBirthDateIntegration проверяет реальный UPDATE по
// DATE-колонке: PATCH с birth_date:"" очищает дату и солнечный знак, а не
// падает в PostgreSQL. Запускается только при PSP_TEST_DB_URL.
func TestUpdateUserClearsBirthDateIntegration(t *testing.T) {
	url := os.Getenv("PSP_TEST_DB_URL")
	if url == "" {
		t.Skip("PSP_TEST_DB_URL не задан — интеграционный тест пропущен")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st, err := Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	birth := "1990-05-01"
	u, err := st.CreateUser(ctx, "birth date test", 0, 0, "UTC", "en", &birth, "taurus")
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	defer func() {
		bg, c := context.WithTimeout(context.Background(), 5*time.Second)
		defer c()
		_, _ = st.pool.Exec(bg, `DELETE FROM users WHERE id = $1`, u.ID)
	}()

	empty := ""
	got, err := st.UpdateUser(ctx, u.ID, nil, nil, nil, nil, nil, &empty, "")
	if err != nil {
		t.Fatalf("UpdateUser(clear birth_date): %v", err)
	}
	if got.BirthDate != nil || got.SunSign != "" {
		t.Errorf("after clear: birth_date=%v sun_sign=%q, want nil/empty", got.BirthDate, got.SunSign)
	}

	legacy, err := st.CreateUser(ctx, "birth date legacy", 0, 0, "UTC", "en", &empty, "")
	if err != nil {
		t.Fatalf("CreateUser(empty birth_date): %v", err)
	}
	defer func() {
		bg, c := context.WithTimeout(context.Background(), 5*time.Second)
		defer c()
		_, _ = st.pool.Exec(bg, `DELETE FROM users WHERE id = $1`, legacy.ID)
	}()
	if legacy.BirthDate != nil {
		t.Errorf("legacy create: birth_date=%q, want nil", *legacy.BirthDate)
	}
}
