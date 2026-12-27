package wellbeing

import "testing"

func TestBandForScoreBounds(t *testing.T) {
	cases := []struct {
		score float64
		want  string
	}{
		{0, "extreme"}, {9.9, "extreme"},
		{10, "very_poor"}, {19.9, "very_poor"},
		{20, "poor"}, {29.9, "poor"},
		{30, "adverse"}, {39.9, "adverse"},
		{40, "fair"}, {44.9, "fair"},
		{45, "normal"}, {50, "normal"}, {54.9, "normal"},
		{55, "good"}, {69.9, "good"},
		{70, "very_good"}, {84.9, "very_good"},
		{85, "excellent"}, {100, "excellent"},
	}
	for _, tc := range cases {
		if got := BandForScore(tc.score); got != tc.want {
			t.Errorf("BandForScore(%v) = %q, want %q", tc.score, got, tc.want)
		}
	}
}
