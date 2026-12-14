package api

import (
	"testing"
	"time"
)

// TestRatedForDay — rated_for допустим только «сегодня» или «вчера»
// ПО МЕСТНОМУ календарю пользователя. Сравниваются календарные дни,
// а не UTC-мгновения: полночь 2026-12-09 в UTC — это ещё вечер
// 2026-12-08 в Нью-Йорке.
func TestRatedForDay(t *testing.T) {
	cases := []struct {
		tz   string
		now  time.Time
		day  string
		want bool
		note string
	}{
		{"Europe/Moscow", time.Date(2026, 12, 9, 2, 0, 0, 0, time.UTC), "2026-12-09", true, "утро, за сегодня"},
		{"Europe/Moscow", time.Date(2026, 12, 9, 2, 0, 0, 0, time.UTC), "2026-12-08", true, "утро, за вчера"},
		{"Europe/Moscow", time.Date(2026, 12, 9, 2, 0, 0, 0, time.UTC), "2026-12-07", false, "позавчера"},
		{"Europe/Moscow", time.Date(2026, 12, 9, 2, 0, 0, 0, time.UTC), "2026-12-10", false, "будущее"},
		{"Europe/Moscow", time.Date(2026, 12, 9, 2, 0, 0, 0, time.UTC), "2026-12-9", false, "день без ведущего нуля"},
		{"Europe/Moscow", time.Date(2026, 12, 9, 2, 0, 0, 0, time.UTC), "не-дата", false, "мусор"},
		{"Europe/Moscow", time.Date(2026, 12, 9, 2, 0, 0, 0, time.UTC), "2026-12-09T00:00:00Z", false, "полный timestamp вместо даты"},
		{"America/New_York", time.Date(2026, 12, 9, 2, 0, 0, 0, time.UTC), "2026-12-09", false, "NY: завтрашний UTC-день ещё не наступил"},
		{"America/New_York", time.Date(2026, 12, 9, 2, 0, 0, 0, time.UTC), "2026-12-08", true, "NY: местное сегодня"},
		{"America/New_York", time.Date(2026, 12, 9, 2, 0, 0, 0, time.UTC), "2026-12-07", true, "NY: местное вчера"},
		{"America/New_York", time.Date(2026, 12, 9, 2, 0, 0, 0, time.UTC), "2026-12-06", false, "NY: позавчера"},
	}
	for _, c := range cases {
		got, ok := ratedForDay(c.day, userLocation(c.tz), c.now)
		if ok != c.want {
			t.Errorf("%s (%s): ok=%v, want %v", c.note, c.day, ok, c.want)
			continue
		}
		if ok && got != c.day {
			t.Errorf("%s: got %q, want echo %q", c.note, got, c.day)
		}
	}

	// пустое значение — «за сегодня», store посчитает день сам
	if got, ok := ratedForDay("", userLocation("Europe/Moscow"), time.Date(2026, 12, 9, 2, 0, 0, 0, time.UTC)); !ok || got != "" {
		t.Errorf("empty rated_for: got (%q,%v), want (\"\",true)", got, ok)
	}
}
