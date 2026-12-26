// Package health describes personal associations, never clinical diagnoses.
package health

import (
	"slices"
	"sort"

	"psp/internal/features"
	"psp/internal/model"
	"psp/internal/sensitivity"
)

type label struct{ ru, en string }

func (l label) name(lang string) string {
	if lang == "ru" {
		return l.ru
	}
	return l.en
}

var symptoms = map[string]label{
	"headache":               {"головная боль", "headache"},
	"sleepiness":             {"сонливость", "sleepiness"},
	"weakness":               {"слабость", "weakness"},
	"dizziness":              {"головокружение", "dizziness"},
	"nasal_congestion":       {"заложенность носа", "nasal congestion"},
	"sneezing":               {"чихание", "sneezing"},
	"watery_eyes":            {"слезотечение", "watery eyes"},
	"itchy_eyes":             {"зуд глаз", "itchy eyes"},
	"breathlessness":         {"затруднённое дыхание", "breathlessness"},
	"insomnia":               {"бессонница", "insomnia"},
	"blood_pressure_changes": {"перепады давления", "blood pressure changes"},
	"irritability":           {"раздражительность", "irritability"},
	"joint_pain":             {"боль в суставах", "joint pain"},
	"brain_fog":              {"туманное сознание", "brain fog"},
}
var circumstances = map[string]label{
	"poor_sleep":        {"плохой сон", "poor sleep"},
	"stress":            {"стресс", "stress"},
	"illness":           {"болезнь", "illness"},
	"antihistamines":    {"приём антигистаминных препаратов", "antihistamine use"},
	"physical_exertion": {"повышенная физическая нагрузка", "physical exertion"},
}

func Catalog(lang string) map[string]map[string]string {
	result := map[string]map[string]string{}
	for k, labels := range map[string]map[string]label{"symptoms": symptoms, "circumstances": circumstances} {
		result[k] = map[string]string{}
		for id, l := range labels {
			result[k][id] = l.name(lang)
		}
	}
	return result
}
func Valid(c model.Checklist) bool {
	valid := func(ids []string, dict map[string]label) bool {
		seen := map[string]bool{}
		for _, id := range ids {
			if _, ok := dict[id]; !ok || seen[id] {
				return false
			}
			seen[id] = true
		}
		return true
	}
	validScore := func(v *int) bool { return v == nil || (*v >= 0 && *v <= 100) }
	return c.Consent && c.Symptoms != nil && valid(c.Symptoms, symptoms) && valid(c.Circumstances, circumstances) &&
		validScore(c.Stress) && validScore(c.Fatigue) && validScore(c.PhysicalActivity) && validScore(c.Mood)
}

type Trigger struct {
	WorseWhen string             `json:"worse_when"`
	Outcome   string             `json:"outcome"`
	Factor    sensitivity.Factor `json:"factor"`
	AboveDays int                `json:"above_days"`
	OtherDays int                `json:"other_days"`
	AboveMean float64            `json:"above_mean"`
	OtherMean float64            `json:"other_mean"`
	FamilyP   float64            `json:"family_p"`
}
type Report struct {
	RatedDays   int            `json:"rated_days"`
	DiaryDays   int            `json:"diary_days"`
	MatchedDays int            `json:"matched_days"`
	SymptomDays map[string]int `json:"symptom_days"`
	Triggers    []Trigger      `json:"triggers"`
}

// Detect reuses the same chronological screen for wellbeing and binary symptom
// rates (0 or 100). A missing diary day never supplies a negative label.
func Detect(days []features.Day, diary []model.DiaryDay) Report {
	report := Report{DiaryDays: len(diary), Triggers: []Trigger{}, SymptomDays: map[string]int{}}
	byDate := map[string]model.DiaryDay{}
	for _, d := range diary {
		byDate[d.Date] = d
	}

	for _, d := range days {
		if entry, ok := byDate[d.Date]; ok {
			report.MatchedDays++
			for _, id := range entry.Symptoms {
				report.SymptomDays[id]++
			}
		}
	}
	screen := func(outcome string, series []features.Day) {
		profile := sensitivity.Analyze(series)
		if outcome == "wellbeing" {
			report.RatedDays = profile.RatedDays
		}
		for _, f := range profile.Factors {
			if !f.Reliable || f.ValidationEffect == nil {
				continue
			}
			// Correct for the full, predefined set of outcomes, even if some were rare.
			p := min(1, f.AdjustedP*float64(1+len(symptoms)))
			if p > .05 {
				continue
			}
			t := Trigger{Outcome: outcome, Factor: f, FamilyP: p}
			t.AboveDays, t.OtherDays = f.ValidationAbove, f.ValidationDays-f.ValidationAbove
			t.AboveMean, t.OtherMean = f.ValidationAboveMean, f.ValidationOtherMean
			t.WorseWhen = "at_or_below"
			if (outcome == "wellbeing" && t.AboveMean < t.OtherMean) || (outcome != "wellbeing" && t.AboveMean > t.OtherMean) {
				t.WorseWhen = "above"
			}
			report.Triggers = append(report.Triggers, t)
		}
	}
	days = slices.Clone(days)

	screen("wellbeing", days)
	if report.MatchedDays >= 36 {
		for id := range symptoms {
			n := report.SymptomDays[id]
			if min(n, report.MatchedDays-n) < 6 {
				continue
			}
			for i, d := range days {
				days[i].Rating = nil
				if entry, ok := byDate[d.Date]; ok {
					y := 0.
					if slices.Contains(entry.Symptoms, id) {
						y = 100
					}
					days[i].Rating = &y
					days[i].Submitted = entry.Submitted
				}
			}
			screen(id, days)
		}
	}
	sort.Slice(report.Triggers, func(i, j int) bool {
		a, b := report.Triggers[i], report.Triggers[j]
		if a.FamilyP != b.FamilyP {
			return a.FamilyP < b.FamilyP
		}
		if a.Outcome != b.Outcome {
			return a.Outcome < b.Outcome
		}
		if a.Factor.PredictionGain != b.Factor.PredictionGain {
			return a.Factor.PredictionGain > b.Factor.PredictionGain
		}
		return a.Factor.Feature < b.Factor.Feature
	})
	return report
}
