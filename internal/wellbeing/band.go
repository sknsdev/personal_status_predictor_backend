package wellbeing

// BandForScore maps a 0–100 day-index score to its band using the shared
// inclusive lower bounds: extreme 0, very_poor 10, poor 20, adverse 30,
// fair 40, normal 45, good 55, very_good 70, excellent 85.
func BandForScore(score float64) string {
	switch {
	case score < 10:
		return "extreme"
	case score < 20:
		return "very_poor"
	case score < 30:
		return "poor"
	case score < 40:
		return "adverse"
	case score < 45:
		return "fair"
	case score < 55:
		return "normal"
	case score < 70:
		return "good"
	case score < 85:
		return "very_good"
	default:
		return "excellent"
	}
}
