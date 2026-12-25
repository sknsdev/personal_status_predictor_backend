package wellbeing

import (
	"math"
	"sort"
	"time"

	"psp/internal/model"
)

// IssuedForecast is a compact forecast snapshot stored when it was shown.
type IssuedForecast struct {
	TargetDate  string
	IssuedOn    string
	IssuedAt    time.Time
	HorizonDays int
	Predicted   float64
	RangeLow    float64
	RangeHigh   float64
}

// IssuedRating is an actual self-rating with its target date and server receipt.
type IssuedRating struct {
	RatedFor        string
	Value           int
	FirstReceivedAt time.Time
}

type issuedPair struct {
	forecast IssuedForecast
	actual   int
}

// IssuedReplay evaluates forecasts actually issued before their target date.
// For each target day it uses the earliest-horizon forecast archived before
// the target (normally the day before) and compares it with the actual rating,
// the personal mean available at issue time, and the last available rating.
func IssuedReplay(forecasts []IssuedForecast, ratings []IssuedRating) *model.IssuedReplayMetrics {
	if len(forecasts) == 0 || len(ratings) == 0 {
		return nil
	}
	actualByDay := make(map[string]int, len(ratings))
	for _, r := range ratings {
		if r.RatedFor != "" {
			actualByDay[r.RatedFor] = r.Value
		}
	}
	byTarget := make(map[string]IssuedForecast)
	for _, f := range forecasts {
		if f.HorizonDays < 1 || f.TargetDate == "" || f.IssuedOn >= f.TargetDate {
			continue
		}
		old, ok := byTarget[f.TargetDate]
		if !ok || f.HorizonDays < old.HorizonDays ||
			(f.HorizonDays == old.HorizonDays && f.IssuedAt.After(old.IssuedAt)) {
			byTarget[f.TargetDate] = f
		}
	}
	pairs := make([]issuedPair, 0, len(byTarget))
	for target, f := range byTarget {
		if v, ok := actualByDay[target]; ok {
			pairs = append(pairs, issuedPair{forecast: f, actual: v})
		}
	}
	if len(pairs) == 0 {
		return nil
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].forecast.TargetDate < pairs[j].forecast.TargetDate })

	m := &model.IssuedReplayMetrics{Count: len(pairs)}
	var sumAbs, sumBias, sumWidth float64
	var intervalHits int
	var meanCount, meanMAE float64
	var lastCount, lastMAE float64
	var lowDays, lowHits int
	var prevDate time.Time
	var prevActual, prevPred float64
	var directionCount, directionHits int

	for _, p := range pairs {
		f, actual := p.forecast, float64(p.actual)
		if f.HorizonDays > m.HorizonDays {
			m.HorizonDays = f.HorizonDays
		}
		sumAbs += math.Abs(f.Predicted - actual)
		sumBias += f.Predicted - actual
		sumWidth += math.Max(0, f.RangeHigh-f.RangeLow)
		if actual >= f.RangeLow && actual <= f.RangeHigh {
			intervalHits++
		}
		if p.actual < 40 {
			lowDays++
			if f.Predicted < 40 {
				lowHits++
			}
		}

		available := make([]IssuedRating, 0, len(ratings))
		for _, r := range ratings {
			if r.RatedFor < p.forecast.TargetDate && !r.FirstReceivedAt.IsZero() && r.FirstReceivedAt.Before(p.forecast.IssuedAt) {
				available = append(available, r)
			}
		}
		if len(available) > 0 {
			var sum float64
			for _, r := range available {
				sum += float64(r.Value)
			}
			mean := sum / float64(len(available))
			meanMAE += math.Abs(mean - actual)
			meanCount++
			last := available[0]
			for _, r := range available[1:] {
				if r.RatedFor > last.RatedFor {
					last = r
				}
			}
			lastMAE += math.Abs(float64(last.Value) - actual)
			lastCount++
		}

		if d, err := time.Parse(time.DateOnly, p.forecast.TargetDate); err == nil {
			if !prevDate.IsZero() && d.Sub(prevDate) == 24*time.Hour && actual != prevActual {
				directionCount++
				if (actual-prevActual)*(f.Predicted-prevPred) > 0 {
					directionHits++
				}
			}
			prevDate = d
		}
		prevActual, prevPred = actual, f.Predicted
	}

	m.MAE = sumAbs / float64(m.Count)
	m.Bias = sumBias / float64(m.Count)
	m.AvgIntervalWidth = sumWidth / float64(m.Count)
	ratio := func(a, b int) *float64 {
		if b == 0 {
			return nil
		}
		v := float64(a) / float64(b)
		return &v
	}
	m.IntervalHitRate = ratio(intervalHits, m.Count)
	m.LowDayRecall = ratio(lowHits, lowDays)
	m.DirectionAccuracy = ratio(directionHits, directionCount)
	if meanCount > 0 {
		v := meanMAE / float64(meanCount)
		m.MeanBaselineMAE = &v
		if v > 0 {
			g := 1 - m.MAE/v
			m.RelativeGainMean = &g
		}
	}
	if lastCount > 0 {
		v := lastMAE / float64(lastCount)
		m.LastBaselineMAE = &v
		if v > 0 {
			g := 1 - m.MAE/v
			m.RelativeGainLast = &g
		}
	}
	return m
}
