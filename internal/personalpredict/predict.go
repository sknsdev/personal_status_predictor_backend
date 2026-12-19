// Package personalpredict validates a user's sensitivity factors before applying
// them to the forecast. Validation measures associations with observed conditions,
// not the accuracy of the weather provider's historical forecasts.
package personalpredict

import (
	"math"
	"sort"
	"time"

	"psp/internal/features"
	"psp/internal/sensitivity"
)

type Factor struct {
	Feature      string  `json:"feature"`
	Lag          int     `json:"lag_days"`
	Contribution float64 `json:"contribution"`
}

type Result struct {
	Applied        bool     `json:"applied"`
	Value          float64  `json:"value"`
	Base           float64  `json:"base"`
	Reason         string   `json:"reason"`
	TrainDays      int      `json:"train_days"`
	ValidationDays int      `json:"validation_days"`
	MAE            float64  `json:"mae"`
	BaselineMAE    float64  `json:"baseline_mae"`
	LegacyMAE      *float64 `json:"legacy_mae,omitempty"`
	Factors        []Factor `json:"factors,omitempty"`
	Offset         float64  `json:"offset"`
}

const (
	minTrain      = 36
	minValidation = 12
	maxFactors    = 6
)

type calendar map[string]map[string]float64

func valid(v float64) bool               { return !math.IsNaN(v) && !math.IsInf(v, 0) }
func hasIndex(v map[string]float64) bool { x, ok := v["day_index"]; return ok && x >= 0 && x <= 100 }

func (c calendar) read(date string, f sensitivity.Factor) (float64, bool) {
	if f.Lag != 0 {
		t, err := time.Parse(time.DateOnly, date)
		if err != nil || f.Lag < 0 || f.Lag > 3 {
			return 0, false
		}
		date = t.AddDate(0, 0, -f.Lag).Format(time.DateOnly)
	}
	x, ok := c[date][f.Feature]
	return x, ok && valid(x)
}

// Predict uses only submissions known before target. Unrated observation days
// remain in the calendar because they can still supply lagged inputs.
func Predict(days []features.Day, target string, values map[string]float64, base float64) Result {
	return PredictWithBaseline(days, target, values, base, nil)
}

// PredictWithBaseline optionally compares a promising candidate against a
// legacy forecast computed on the same holdout dates. The callback must fit
// only on ratings submitted before split.
func PredictWithBaseline(days []features.Day, target string, values map[string]float64, base float64, baseline func(split string, dates []string) map[string]float64) Result {
	out := Result{Value: base, Base: base}
	if _, err := time.Parse(time.DateOnly, target); err != nil || !hasIndex(values) {
		out.Reason = "missing_target"
		return out
	}
	c := calendar{target: values}
	byDate := make(map[string]features.Day, len(days))
	for _, d := range days {
		if d.Date >= target {
			continue
		}
		if _, err := time.Parse(time.DateOnly, d.Date); err != nil {
			continue
		}
		if d.Submitted == "" {
			d.Submitted = d.Date
		}
		_, err := time.Parse(time.DateOnly, d.Submitted)
		if d.Rating != nil && (err != nil || d.Submitted >= target || *d.Rating < 0 || *d.Rating > 100 || !valid(*d.Rating)) {
			d.Rating = nil
		}
		// Storage normally produces one observation per local day. Do not
		// inflate sample counts when replaying overlapping history windows.
		if old, ok := byDate[d.Date]; ok && old.Rating != nil && (d.Rating == nil || d.Submitted < old.Submitted) {
			continue
		}
		byDate[d.Date] = d
	}
	var rated []string
	for _, d := range byDate {
		c[d.Date] = d.Values
		if d.Rating != nil && hasIndex(d.Values) {
			rated = append(rated, d.Date)
		}
	}
	if len(rated) < minTrain+minValidation {
		out.Reason = "insufficient_history"
		return out
	}
	sort.Strings(rated)
	split := rated[len(rated)-len(rated)/4]
	var train, test []features.Day
	for _, d := range byDate {
		if d.Date < split {
			if d.Submitted >= split {
				d.Rating = nil
			}
			train = append(train, d)
		} else if d.Rating != nil && hasIndex(d.Values) {
			test = append(test, d)
		}
	}
	sort.Slice(train, func(i, j int) bool { return train[i].Date < train[j].Date })
	sort.Slice(test, func(i, j int) bool { return test[i].Date < test[j].Date })
	profile := sensitivity.Analyze(train)
	var selected []sensitivity.Factor
	var eligible int
	for _, f := range profile.Factors {
		if !f.Reliable || f.Feature == "day_index" {
			continue
		}
		eligible++
		if _, ok := c.read(target, f); !ok {
			continue
		}
		if len(c.samples(train, append(selected, f))) < minTrain {
			continue
		}
		selected = append(selected, f)
		if len(selected) == maxFactors {
			break
		}
	}
	if len(selected) == 0 {
		out.Reason = "no_reliable_factors"
		if eligible > 0 {
			out.Reason = "insufficient_feature_data"
		}
		return out
	}
	training, validation := c.samples(train, selected), c.samples(test, selected)
	out.TrainDays, out.ValidationDays = len(training), len(validation)
	if len(validation) < minValidation || len(validation)*4 < len(test)*3 {
		out.Reason = "insufficient_validation"
		return out
	}
	fit := fitResidual(training)
	var modelError, meanError, shiftError, indexError float64
	for _, s := range validation {
		y := s.y
		modelError += math.Abs(y - score(fit.predict(s)))
		meanError += math.Abs(y - fit.meanY)
		shiftError += math.Abs(y - score(s.index+fit.meanY-fit.meanIndex))
		indexError += math.Abs(y - score(fit.meanY+fit.slope*(s.index-fit.meanIndex)))
	}
	n := float64(len(validation))
	out.MAE = modelError / n
	out.BaselineMAE = min(meanError, shiftError, indexError) / n
	// Require a material gain over the best comparator on identical dates.
	if baseline != nil && out.hasGain() {
		dates := make([]string, len(validation))
		for i, s := range validation {
			dates[i] = s.date
		}
		predictions := baseline(split, dates)
		if mae, ok := legacyError(validation, predictions); ok {
			out.LegacyMAE = &mae
			out.BaselineMAE = min(out.BaselineMAE, mae)
		}
	}
	if !out.hasGain() {
		out.Reason = "no_validation_gain"
		return out
	}
	// Keep the validated weights fixed. Reusing the holdout for feature
	// selection or model fitting would change the forecast being evaluated.
	tomorrow := c.input(target, selected)
	v := fit.predict(tomorrow)
	if !valid(v) {
		out.Reason = "invalid_estimate"
		return out
	}
	out.Offset = fit.meanY - fit.meanIndex
	for i, f := range selected {
		out.Factors = append(out.Factors, Factor{Feature: f.Feature, Lag: f.Lag, Contribution: fit.effect(tomorrow, i)})
	}
	out.Value = math.Round(score(v)*10) / 10
	out.Applied = true
	out.Reason = "validated"
	return out
}

func (r Result) hasGain() bool {
	return valid(r.MAE) && r.BaselineMAE-r.MAE >= max(1, 0.05*r.BaselineMAE)
}

func legacyError(rows []sample, predictions map[string]float64) (float64, bool) {
	var sum float64
	for _, s := range rows {
		v, ok := predictions[s.date]
		if !ok || !valid(v) || v < 0 || v > 100 {
			return 0, false
		}
		sum += math.Abs(v - s.y)
	}
	return sum / float64(len(rows)), true
}

func score(x float64) float64 { return min(100, max(0, x)) }

type sample struct {
	date     string
	index, y float64
	x        []float64
}

// Pair each continuous input with its training-only threshold indicator.
// This allows a gradual response and a step response to the same exposure.
func (c calendar) input(date string, factors []sensitivity.Factor) sample {
	s := sample{date: date, index: c[date]["day_index"], x: make([]float64, 2*len(factors))}
	for i, f := range factors {
		x, ok := c.read(date, f)
		if !ok {
			return sample{}
		}
		s.x[2*i] = x
		if x > f.Threshold {
			s.x[2*i+1] = 1
		}
	}
	return s
}

func (c calendar) samples(days []features.Day, factors []sensitivity.Factor) []sample {
	var out []sample
	for _, d := range days {
		if d.Rating == nil || !hasIndex(d.Values) {
			continue
		}
		s := c.input(d.Date, factors)
		if s.x == nil {
			continue
		}
		s.y = *d.Rating
		out = append(out, s)
	}
	return out
}

type residual struct {
	meanIndex, meanY, slope float64
	center, scale, weights  []float64
}

func (r residual) standard(x float64, i int) float64 {
	if r.scale[i] == 0 {
		return 0
	}
	return max(-4, min(4, (x-r.center[i])/r.scale[i]))
}

func (r residual) effect(s sample, i int) float64 {
	j := 2 * i
	return r.weights[j]*r.standard(s.x[j], j) + r.weights[j+1]*r.standard(s.x[j+1], j+1)
}

func (r residual) predict(s sample) float64 {
	v := s.index + r.meanY - r.meanIndex
	for i := 0; i < len(s.x)/2; i++ {
		v += r.effect(s, i)
	}
	return v
}

// Ridge on standardized predictors using cyclic coordinate descent. The
// intercept is the mean residual. No missing exposure is replaced by zero.
func fitResidual(rows []sample) residual {
	n, p := float64(len(rows)), len(rows[0].x)
	r := residual{center: make([]float64, p), scale: make([]float64, p), weights: make([]float64, p)}
	for _, s := range rows {
		r.meanIndex += s.index / n
		r.meanY += s.y / n
		for j, x := range s.x {
			r.center[j] += x / n
		}
	}
	var variance, cov float64
	errors := make([]float64, len(rows))
	for i, s := range rows {
		variance += (s.index - r.meanIndex) * (s.index - r.meanIndex)
		cov += (s.index - r.meanIndex) * (s.y - r.meanY)
		errors[i] = (s.y - r.meanY) - (s.index - r.meanIndex)
		for j, x := range s.x {
			r.scale[j] += (x - r.center[j]) * (x - r.center[j]) / n
		}
	}
	if variance > 1e-8 {
		r.slope = cov / variance
	}
	for j := range r.scale {
		r.scale[j] = math.Sqrt(r.scale[j])
	}
	for iter := 0; iter < 100; iter++ {
		var change float64
		for j := range r.weights {
			var cross, sq float64
			for i, s := range rows {
				x := r.standard(s.x[j], j)
				cross += x * errors[i]
				sq += x * x
			}
			delta := (cross - 4*r.weights[j]) / (sq + 4)
			r.weights[j] += delta
			change = max(change, math.Abs(delta))
			for i, s := range rows {
				errors[i] -= delta * r.standard(s.x[j], j)
			}
		}
		if change < 1e-6 {
			break
		}
	}
	return r
}
