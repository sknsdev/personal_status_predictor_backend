package astro

import (
	"testing"
	"time"
)

func TestSunSignRange(t *testing.T) {
	a := Compute(time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC))
	if a == nil {
		t.Fatal("Compute returned nil — VSOP87 load failed")
	}
	if a.SunLongitude < 0 || a.SunLongitude >= 360 {
		t.Fatalf("sun longitude out of range: %v", a.SunLongitude)
	}
	if a.SunSign == "" {
		t.Fatal("empty sun sign")
	}
	// 8 декабря солнце в Стрельце (~16°)
	if a.SunSign != "Sagittarius" {
		t.Errorf("sun sign = %q, want Sagittarius", a.SunSign)
	}
}

func TestMoonIlluminationRange(t *testing.T) {
	for _, d := range []int{1, 8, 15, 22, 28} {
		a := Compute(time.Date(2026, 12, d, 12, 0, 0, 0, time.UTC))
		if a == nil {
			t.Fatal("Compute nil")
		}
		if a.MoonIllumination < 0 || a.MoonIllumination > 1 {
			t.Errorf("day %d: illumination %v out of [0,1]", d, a.MoonIllumination)
		}
		if a.MoonAgeDays < 0 || a.MoonAgeDays >= 29.54 {
			t.Errorf("day %d: moon age %v out of [0,29.53)", d, a.MoonAgeDays)
		}
	}
}

func TestMercuryRetrogradePeriod(t *testing.T) {
	// по данным cazimi.live Меркурий ретрограден примерно 26.02–20.03.2026
	retro := Compute(time.Date(2026, 3, 5, 12, 0, 0, 0, time.UTC))
	direct := Compute(time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC))
	if retro == nil || direct == nil {
		t.Fatal("Compute nil")
	}
	if !retro.Bodies[0].Retro {
		t.Errorf("mercury on 2026-03-05 should be retrograde, longitude %.1f", retro.Bodies[0].Longitude)
	}
	if direct.Bodies[0].Retro {
		t.Errorf("mercury on 2026-12-08 should be direct, longitude %.1f", direct.Bodies[0].Longitude)
	}
}

func TestAspectsSanity(t *testing.T) {
	a := Compute(time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC))
	if a == nil {
		t.Fatal("Compute nil")
	}
	if len(a.Bodies) != 8 {
		t.Fatalf("bodies = %d, want 8 (Mercury..Pluto)", len(a.Bodies))
	}
	if a.AspectCount != len(a.Aspects) {
		t.Errorf("aspect_count %d != len(aspects) %d", a.AspectCount, len(a.Aspects))
	}
	if a.StressAspects > a.AspectCount {
		t.Errorf("stress %d > total %d", a.StressAspects, a.AspectCount)
	}
}

func TestSunSignAtBirthDate(t *testing.T) {
	sign, err := SunSignAt("1990-08-01")
	if err != nil {
		t.Fatal(err)
	}
	if sign != "Leo" {
		t.Errorf("sign = %q, want Leo", sign)
	}
	sign2, err := SunSignAt("2000-01-01")
	if err != nil {
		t.Fatal(err)
	}
	if sign2 != "Capricorn" {
		t.Errorf("sign = %q, want Capricorn", sign2)
	}
	if _, err := SunSignAt("not-a-date"); err == nil {
		t.Error("expected parse error")
	}
}
