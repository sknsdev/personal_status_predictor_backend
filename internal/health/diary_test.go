package health

import (
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"psp/internal/features"
	"psp/internal/model"
)

func TestChecklist(t *testing.T) {
	for _, c := range []model.Checklist{
		{Symptoms: []string{}}, {Consent: true}, {Consent: true, Symptoms: []string{"invalid"}},
		{Consent: true, Symptoms: []string{"sneezing", "sneezing"}}, {Consent: true, Symptoms: []string{}, Circumstances: []string{"unknown"}},
	} {
		if Valid(c) {
			t.Fatal(c)
		}
	}
	if !Valid(model.Checklist{Consent: true, Symptoms: []string{}}) {
		t.Fatal("explicit negative")
	}
}

func TestTriggerEvidence(t *testing.T) {
	rng := rand.New(rand.NewPCG(4, 5))
	start := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	var days []features.Day
	var diary []model.DiaryDay
	for i := range 320 {
		date := start.AddDate(0, 0, i).Format(time.DateOnly)
		x := float64(rng.IntN(2)) * 100
		y := 80. - x/5
		days = append(days, features.Day{Date: date, Submitted: date, Values: map[string]float64{"pollen_birch": x, "noise": rng.Float64()}, Rating: &y})
		if i%5 == 0 {
			continue
		}
		c := model.DiaryDay{Date: date, Submitted: date, Symptoms: []string{}}
		if days[i-1].Values["pollen_birch"] > 0 {
			c.Symptoms = []string{"sneezing"}
		}
		diary = append(diary, c)
	}
	r := Detect(days, diary)
	if r.MatchedDays != 256 || r.RatedDays != 320 || len(r.Triggers) != 2 {
		t.Fatal(r)
	}
	found := false
	for _, v := range r.Triggers {
		if v.Outcome == "sneezing" {
			found = true
			if v.Factor.Lag != 1 || v.AboveMean != 100 || v.OtherMean != 0 || v.AboveDays+v.OtherDays != v.Factor.ValidationDays {
				t.Fatal(v)
			}
		}
	}
	if !found || days[0].Rating == nil {
		t.Fatal(r)
	}
	for lang, want := range map[string]string{"ru": "чихание", "en": "sneezing"} {
		out := Explain(r, lang)
		if len(out.Items) != 2 || !strings.Contains(out.Items[0].Message+out.Items[1].Message, want) {
			t.Fatal(out)
		}
	}
	for i := range diary {
		diary[i].Symptoms = []string{"sneezing"}
	}
	if got := Detect(days, diary); len(got.Triggers) != 1 || got.Triggers[0].Outcome != "wellbeing" {
		t.Fatal("missing days counted as no symptoms", got)
	}
	for i := range diary {
		diary[i].Submitted = "2026-01-01"
	}
	if got := Detect(days, diary); len(got.Triggers) != 1 {
		t.Fatal(got)
	}
}
