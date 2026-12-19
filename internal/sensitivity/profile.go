// Package sensitivity describes within-user associations. Scores are not
// diagnoses or causal estimates. Each feature is evaluated independently.
package sensitivity

import (
	"math"
	"math/rand/v2"
	"sort"
	"strings"
	"time"

	"psp/internal/features"
)

type Profile struct {
	RatedDays int      `json:"rated_days"`
	Factors   []Factor `json:"factors"`
}

type Factor struct {
	ValidationAbove     int         `json:"validation_above"`
	ValidationAboveMean float64     `json:"validation_above_mean"`
	ValidationOtherMean float64     `json:"validation_other_mean"`
	ValidationEffect    *float64    `json:"validation_effect,omitempty"`
	ValidationInterval  *[2]float64 `json:"validation_interval_95,omitempty"`
	Feature             string      `json:"feature"`
	Lag                 int         `json:"lag_days"`
	Reliable            bool        `json:"reliable"`
	Samples             int         `json:"samples"`      // training pairs only
	ExposedDays         int         `json:"exposed_days"` // training pairs above threshold
	Threshold           float64     `json:"threshold"`
	EffectSize          float64     `json:"effect_size"` // mean rating above threshold minus mean at/below
	Correlation         float64     `json:"correlation"` // Spearman, training pairs
	AdjustedP           float64     `json:"adjusted_p"`
	ValidationDays      int         `json:"validation_days"`
	PredictionGain      float64     `json:"prediction_gain"` // validation MAE improvement over training mean
	Stable              bool        `json:"stable"`
	Confidence          string      `json:"confidence"`
	Direction           string      `json:"direction"`
}

type pair struct {
	day  int
	x, y float64
}

func valid(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }

// Analyze chooses the lag and threshold on the earlier 70% of rated dates.
// Later outcomes are used only to check the selected association.
func Analyze(days []features.Day) Profile {
	byDay := make(map[int]features.Day, len(days))
	keys := map[string]bool{}
	for _, d := range days {
		t, err := time.Parse(time.DateOnly, d.Date)
		if err != nil {
			continue
		}
		byDay[int(t.Unix()/86400)] = d
		for k := range d.Values {
			if k != "" && k != "day_index" && k != "rating" && !strings.HasPrefix(k, "personal_") {
				keys[k] = true
			}
		}
	}
	var dates []int
	for n, d := range byDay {
		if d.Rating != nil && *d.Rating >= 0 && *d.Rating <= 100 {
			dates = append(dates, n)
		}
	}
	sort.Ints(dates)
	p := Profile{RatedDays: len(dates), Factors: make([]Factor, 0, len(keys))}
	split := len(dates) * 7 / 10
	for k := range keys {
		best := Factor{Feature: k, Confidence: "insufficient", Direction: "unknown", AdjustedP: 1}
		var chosen, validation []pair
		for lag := 0; lag <= 3; lag++ {
			var train, test []pair
			for i, n := range dates {
				d := byDay[n]
				x, ok := byDay[n-lag].Values[k]
				if !ok || !valid(x) {
					continue
				}
				v := pair{n, x, *d.Rating}
				if i >= split {
					test = append(test, v)
				} else if d.Submitted == "" || d.Submitted < byDay[dates[split]].Date {
					train = append(train, v)
				}
			}
			if chosen == nil && len(train) > best.Samples {
				best.Samples, best.ValidationDays, best.Lag = len(train), len(test), lag
			}
			if len(train) < 24 || len(dates) < 36 {
				continue
			}
			f, ok := fit(train)
			if !ok || (chosen != nil && !better(f, best)) {
				continue
			}
			f.Feature, f.Lag = k, lag
			best, chosen, validation = f, train, test
		}
		if chosen != nil {
			best.Correlation = spearman(chosen)
			best.Confidence = "low"
			best.ValidationDays = len(validation)
			validate(&best, chosen, validation)
		}
		// Up to 3 thresholds x 4 lags searched for each feature.
		best.AdjustedP = min(1, best.AdjustedP*12)
		p.Factors = append(p.Factors, best)
	}
	// Benjamini-Hochberg adjustment across all feature names.
	sort.Slice(p.Factors, func(i, j int) bool { return p.Factors[i].AdjustedP < p.Factors[j].AdjustedP })
	q := 1.
	for i := len(p.Factors) - 1; i >= 0; i-- {
		f := &p.Factors[i]
		q = min(q, f.AdjustedP*float64(len(p.Factors))/float64(i+1))
		f.AdjustedP = q
		f.Reliable = q <= .05 && f.Stable && f.PredictionGain >= .5 && math.Abs(f.EffectSize) >= 2
		if f.Reliable {
			f.Confidence = "medium"
			if q <= .01 && f.ValidationDays >= 30 && f.PredictionGain >= 1 {
				f.Confidence = "high"
			}
		}
	}
	sort.Slice(p.Factors, func(i, j int) bool {
		a, b := p.Factors[i], p.Factors[j]
		if a.Reliable != b.Reliable {
			return a.Reliable
		}
		if a.PredictionGain != b.PredictionGain {
			return a.PredictionGain > b.PredictionGain
		}
		return a.Feature < b.Feature
	})
	return p
}

func better(a, b Factor) bool {
	if a.AdjustedP != b.AdjustedP {
		return a.AdjustedP < b.AdjustedP
	}
	return math.Abs(a.EffectSize) > math.Abs(b.EffectSize)
}

type means struct {
	n   [2]int
	sum [2]float64
}

func (m *means) add(v pair, cut float64) {
	i := 0
	if v.x > cut {
		i = 1
	}
	m.n[i]++
	m.sum[i] += v.y
}
func (m means) mean(i int) float64 { return m.sum[i] / float64(m.n[i]) }
func (m means) diff() float64      { return m.mean(1) - m.mean(0) }

func fit(rows []pair) (Factor, bool) {
	x := make([]float64, len(rows))
	for i, r := range rows {
		x[i] = r.x
	}
	sort.Float64s(x)
	var best Factor
	for _, i := range []int{1, 2, 3} {
		cut := x[(len(x)*i-1)/4]
		var all means
		blocks := map[int]means{}
		for _, r := range rows {
			all.add(r, cut)
			b := r.day / 4
			m := blocks[b]
			m.add(r, cut)
			blocks[b] = m
		}
		if min(all.n[0], all.n[1]) < 6 {
			continue
		}
		// One vote per non-overlapping four-day block with both levels.
		// Purely seasonal differences between blocks cannot establish reliability.
		pos, neg := 0, 0
		for _, m := range blocks {
			if min(m.n[0], m.n[1]) == 0 {
				continue
			}
			if m.diff() > 0 {
				pos++
			} else if m.diff() < 0 {
				neg++
			}
		}
		f := Factor{Samples: len(rows), Threshold: cut, ExposedDays: all.n[1], EffectSize: all.diff(), AdjustedP: 1, Direction: "neutral"}
		if f.EffectSize > 0 {
			f.Direction = "positive"
		} else if f.EffectSize < 0 {
			f.Direction = "negative"
		}
		if float64(pos-neg)*f.EffectSize > 0 {
			f.AdjustedP = signTest(pos, neg)
		}
		if best.Samples == 0 || better(f, best) {
			best = f
		}
	}
	return best, best.Samples != 0
}

// Exact two-sided binomial tail under independent equiprobable block signs.
// Residual autocorrelation and confounding can still affect this screen.
func signTest(pos, neg int) float64 {
	n := pos + neg
	term := math.Exp2(-float64(n))
	sum := term
	for i := 1; i <= min(pos, neg); i++ {
		term *= float64(n-i+1) / float64(i)
		sum += term
	}
	return min(1, 2*sum)
}

func validate(f *Factor, train, test []pair) {
	var a, b means
	for _, v := range train {
		a.add(v, f.Threshold)
	}
	baseline := (a.sum[0] + a.sum[1]) / float64(len(train))
	gain := 0.
	for _, v := range test {
		b.add(v, f.Threshold)
		i := 0
		if v.x > f.Threshold {
			i = 1
		}
		gain += math.Abs(v.y-baseline) - math.Abs(v.y-a.mean(i))
	}
	if len(test) < 8 || min(b.n[0], b.n[1]) < 3 {
		f.Confidence = "insufficient_validation"
		return
	}
	f.ValidationAbove = b.n[1]
	f.ValidationAboveMean = b.mean(1)
	f.ValidationOtherMean = b.mean(0)
	effect := b.diff()
	f.ValidationEffect = &effect
	f.ValidationInterval = validationInterval(test, f.Threshold)
	f.PredictionGain = gain / float64(len(test))
	f.Stable = b.diff()*f.EffectSize > 0 && math.Abs(b.diff()) >= 1
}

// Descriptive percentile interval for the held-out difference at a fixed
// training threshold. Resample whole four-calendar-day blocks together.
func validationInterval(test []pair, cut float64) *[2]float64 {
	var blocks []means
	for i, r := range test {
		if i == 0 || test[i-1].day/4 != r.day/4 {
			blocks = append(blocks, means{})
		}
		blocks[len(blocks)-1].add(r, cut)
	}
	if len(blocks) < 10 {
		return nil
	}
	rng := rand.New(rand.NewPCG(123, 456))
	var diffs []float64
	for range 500 {
		var m means
		for range blocks {
			b := blocks[rng.IntN(len(blocks))]
			for i := range 2 {
				m.n[i] += b.n[i]
				m.sum[i] += b.sum[i]
			}
		}
		if min(m.n[0], m.n[1]) > 0 {
			diffs = append(diffs, m.diff())
		}
	}
	if len(diffs) < 475 {
		return nil
	}
	sort.Float64s(diffs)
	k := len(diffs) / 40
	return &[2]float64{diffs[k], diffs[len(diffs)-1-k]}
}

func ranks(values []float64) []float64 {
	ids := make([]int, len(values))
	for i := range ids {
		ids[i] = i
	}
	sort.Slice(ids, func(i, j int) bool { return values[ids[i]] < values[ids[j]] })
	out := make([]float64, len(ids))
	for i := 0; i < len(ids); {
		j := i + 1
		for j < len(ids) && values[ids[j]] == values[ids[i]] {
			j++
		}
		for _, idx := range ids[i:j] {
			out[idx] = float64(i+j-len(ids)) / 2
		}
		i = j
	}
	return out
}

func spearman(rows []pair) float64 {
	x, y := make([]float64, len(rows)), make([]float64, len(rows))
	for i, r := range rows {
		x[i], y[i] = r.x, r.y
	}
	a, b := ranks(x), ranks(y)
	var xx, xy, yy float64
	for i := range a {
		xx += a[i] * a[i]
		xy += a[i] * b[i]
		yy += b[i] * b[i]
	}
	if xx*yy == 0 {
		return 0
	}
	return max(-1, min(1, xy/math.Sqrt(xx*yy)))
}
