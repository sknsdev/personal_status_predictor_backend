package astro

import (
	"testing"
	"time"

	"psp/internal/model"
)

// TestSunLongitudeAtMatchesSunSignAt — долгота и знак считаются одним
// путём (полдень UTC даты рождения) и обязаны быть согласованы.
func TestSunLongitudeAtMatchesSunSignAt(t *testing.T) {
	dates := []struct {
		date string
		sign string
	}{
		{"1990-08-01", "Leo"},
		{"2000-01-01", "Capricorn"},
		{"1990-03-21", "Aries"},
		{"2000-02-29", "Pisces"},
		{"2010-06-15", "Gemini"}, // за 6 дней до солнцестояния Солнце ещё в Близнецах
		{"1995-12-25", "Capricorn"},
	}
	for _, d := range dates {
		lon, err := SunLongitudeAt(d.date)
		if err != nil {
			t.Fatalf("%s: %v", d.date, err)
		}
		if lon < 0 || lon >= 360 {
			t.Errorf("%s: longitude %v out of [0,360)", d.date, lon)
		}
		if s := signOf(lon); s != d.sign {
			t.Errorf("%s: signOf(%.2f) = %q, want %q", d.date, lon, s, d.sign)
		}
		sign, err := SunSignAt(d.date)
		if err != nil {
			t.Fatalf("%s: %v", d.date, err)
		}
		if sign != d.sign {
			t.Errorf("%s: SunSignAt = %q, want %q", d.date, sign, d.sign)
		}
	}
	if _, err := SunLongitudeAt("not-a-date"); err == nil {
		t.Error("expected parse error for invalid birth date")
	}
}

// TestPersonalForDifferentBirthDates — один и тот же астро-снапшот,
// две даты рождения: Марс стоит ровно в квадрате (90°) к натальному
// Солнцу Льва и одновременно в трине (~120°) к натальному Солнцу
// Козерога — аспекты различаются, физическая оценка одинакова.
func TestPersonalForDifferentBirthDates(t *testing.T) {
	lonA, err := SunLongitudeAt("1990-08-01") // Leo, ~128.98°
	if err != nil {
		t.Fatal(err)
	}

	marsLon := norm360(lonA - 90)
	// Синтетика: транзитные Солнце/Луна нейтральны к обоим натальным
	// Солнцам, Луна в Раке (вода): Льву (огонь) — напряжение, Козерогу
	// (земля) — гармония.
	a := &model.Astro{
		SunLongitude:  55, // Taurus, 74° от Льва и 225° от Козерога — без аспектов
		SunSign:       "Taurus",
		MoonLongitude: 110, // Cancer, ~19° от Льва и ~170° от Козерога — без аспектов
		MoonSign:      "Cancer",
		Bodies: []model.AstroBody{
			{Name: "Mars", Longitude: marsLon, Sign: signOf(marsLon)},
		},
	}

	pA, err := PersonalFor("1990-08-01", 50, a)
	if err != nil {
		t.Fatal(err)
	}
	pB, err := PersonalFor("2000-01-01", 50, a)
	if err != nil {
		t.Fatal(err)
	}

	if pA.SunSign != "Leo" || pB.SunSign != "Capricorn" {
		t.Fatalf("natal signs: %q / %q, want Leo / Capricorn", pA.SunSign, pB.SunSign)
	}

	if pA.MoonHarmony != "tense" {
		t.Errorf("Leo moon_harmony = %q, want tense", pA.MoonHarmony)
	}
	if len(pA.Aspects) != 1 || pA.Aspects[0].Type != "square" || pA.Aspects[0].A != "Mars" || pA.Aspects[0].B != "Sun" || pA.Aspects[0].Orb != 0 {
		t.Errorf("Leo aspects = %+v, want one exact Mars square to natal Sun", pA.Aspects)
	}

	if pB.MoonHarmony != "harmonious" {
		t.Errorf("Capricorn moon_harmony = %q, want harmonious", pB.MoonHarmony)
	}
	if len(pB.Aspects) != 1 || pB.Aspects[0].Type != "trine" || pB.Aspects[0].A != "Mars" {
		t.Errorf("Capricorn aspects = %+v, want one Mars trine", pB.Aspects)
	}
	if orb := pB.Aspects[0].Orb; orb < 1.3 || orb > 1.5 {
		t.Errorf("Capricorn trine orb = %v, want ~1.39", orb)
	}

	if pA.Delta != 0 || pB.Delta != 0 || pA.PersonalDayIndex != 50 || pB.PersonalDayIndex != 50 {
		t.Fatal("birth date affected physical score")
	}
}

// TestHarmonyOfAllElementPairs — все 16 упорядоченных пар стихий.
func TestHarmonyOfAllElementPairs(t *testing.T) {
	els := []string{"fire", "earth", "air", "water"}
	want := map[string]string{
		"fire|fire": "harmonious", "earth|earth": "harmonious",
		"air|air": "harmonious", "water|water": "harmonious",
		"fire|air": "harmonious", "air|fire": "harmonious",
		"earth|water": "harmonious", "water|earth": "harmonious",
		"fire|earth": "tense", "fire|water": "tense",
		"earth|fire": "tense", "earth|air": "tense",
		"air|earth": "tense", "air|water": "tense",
		"water|fire": "tense", "water|air": "tense",
	}
	for _, moon := range els {
		for _, sun := range els {
			key := moon + "|" + sun
			if got := harmonyOf(moon, sun); got != want[key] {
				t.Errorf("harmonyOf(%s,%s) = %q, want %q", moon, sun, got, want[key])
			}
		}
	}
}

// TestHarmonyOfAllSignPairs — все 144 пары знаков: elementOf переводит
// знак в стихию, harmonyOf считает отношение стихий.
func TestHarmonyOfAllSignPairs(t *testing.T) {
	for i := range signs {
		if got := elementOf(signs[i]); got != elements[i] {
			t.Errorf("elementOf(%s) = %q, want %q", signs[i], got, elements[i])
		}
		for j := range signs {
			want := harmonyOf(elements[i], elements[j])
			got := harmonyOf(elementOf(signs[i]), elementOf(signs[j]))
			if got != want {
				t.Errorf("harmonyOf(%s,%s) = %q, want %q", signs[i], signs[j], got, want)
			}
		}
	}
	if got := harmonyOf("", "fire"); got != "" {
		t.Errorf("harmonyOf(empty, fire) = %q, want empty", got)
	}
}

func TestPhysicalScoreIndependentOfTransits(t *testing.T) {
	for _, score := range []float64{0, 5, 50, 95, 100} {
		for _, sign := range signs {
			p, err := PersonalFor("1990-08-01", score, &model.Astro{MoonSign: sign})
			if err != nil || p.Delta != 0 || p.PersonalDayIndex != score {
				t.Fatal(p, err)
			}
		}
	}
}

func TestPersonalForOrbBoundary(t *testing.T) {
	natalLon, err := SunLongitudeAt("1990-04-05")
	if err != nil {
		t.Fatal(err)
	}
	neutral := norm360(natalLon + 45)
	mk := func(offset float64) *model.Astro {
		lon := norm360(natalLon + offset)
		return &model.Astro{
			SunLongitude: neutral, SunSign: signOf(neutral),
			MoonLongitude: neutral, MoonSign: "",
			Bodies: []model.AstroBody{{Name: "Venus", Longitude: lon, Sign: signOf(lon)}},
		}
	}
	cases := []struct {
		offset float64
		aspect string // "" — аспект не собирается
	}{
		{96, "square"},      // орбис ровно 6°
		{97, ""},            // орбис 7° — мимо
		{-6, "conjunction"}, // орбис ровно 6°
		{-7, ""},
		{54, "sextile"}, // орбис 6° к 60°
		{114, "trine"},
		{174, "opposition"},
	}
	for _, c := range cases {
		p, err := PersonalFor("1990-04-05", 50, mk(c.offset))
		if err != nil {
			t.Fatalf("offset %v: %v", c.offset, err)
		}
		if c.aspect == "" {
			if len(p.Aspects) != 0 {
				t.Errorf("offset %v: unexpected aspects %+v", c.offset, p.Aspects)
			}
			continue
		}
		if len(p.Aspects) != 1 || p.Aspects[0].Type != c.aspect {
			t.Errorf("offset %v: aspects %+v, want single %q", c.offset, p.Aspects, c.aspect)
		}
	}
}

// TestPersonalForErrors — nil-снапшот и битая дата.
func TestPersonalForErrors(t *testing.T) {
	if _, err := PersonalFor("1990-08-01", 50, nil); err == nil {
		t.Error("expected error for nil astro snapshot")
	}
	if _, err := PersonalFor("31.12.1990", 50, &model.Astro{}); err == nil {
		t.Error("expected error for invalid birth date")
	}
}

// TestPersonalForRealSnapshot — живой снапшот: дельта в пределах,
// индекс в 0..100, аспекты уникальны по телу.
func TestPersonalForRealSnapshot(t *testing.T) {
	snap := Compute(time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC))
	if snap == nil {
		t.Fatal("Compute returned nil — VSOP87 load failed")
	}
	p, err := PersonalFor("1990-08-01", 72.3, snap)
	if err != nil {
		t.Fatal(err)
	}
	if p.Delta != 0 {
		t.Errorf("delta %v want zero", p.Delta)
	}
	if p.PersonalDayIndex < 0 || p.PersonalDayIndex > 100 {
		t.Errorf("personal_day_index %v out of [0,100]", p.PersonalDayIndex)
	}
	seen := map[string]bool{}
	for _, asp := range p.Aspects {
		if seen[asp.A] {
			t.Errorf("body %q appears twice in aspects", asp.A)
		}
		seen[asp.A] = true
	}
}
