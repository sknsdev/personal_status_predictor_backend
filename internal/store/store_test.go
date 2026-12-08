package store

import (
	"testing"
	"time"
)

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
