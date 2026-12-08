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
// Козерога — персональные индексы обязаны разойтись.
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

	// Лев: квадрат Марса −3, Луна-вода против огня −3 → дельта −6.
	if pA.Delta != -6 {
		t.Errorf("Leo delta = %v, want -6", pA.Delta)
	}
	if pA.PersonalDayIndex != 44 {
		t.Errorf("Leo personal_day_index = %v, want 44", pA.PersonalDayIndex)
	}
	if pA.MoonHarmony != "tense" {
		t.Errorf("Leo moon_harmony = %q, want tense", pA.MoonHarmony)
	}
	if len(pA.Aspects) != 1 || pA.Aspects[0].Type != "square" || pA.Aspects[0].A != "Mars" || pA.Aspects[0].B != "Sun" || pA.Aspects[0].Orb != 0 {
		t.Errorf("Leo aspects = %+v, want one exact Mars square to natal Sun", pA.Aspects)
	}

	// Козерог: трин Марса +2, Луна-вода к земле +3 → дельта +5.
	if pB.Delta != 5 {
		t.Errorf("Capricorn delta = %v, want +5", pB.Delta)
	}
	if pB.PersonalDayIndex != 55 {
		t.Errorf("Capricorn personal_day_index = %v, want 55", pB.PersonalDayIndex)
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

	if pA.Delta == pB.Delta || pA.PersonalDayIndex == pB.PersonalDayIndex {
		t.Fatalf("same astro input must personalize: delta %v vs %v, index %v vs %v",
			pA.Delta, pB.Delta, pA.PersonalDayIndex, pB.PersonalDayIndex)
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

// TestPersonalForDeltaCaps — потолки частей дельты и общий клэмп.
func TestPersonalForDeltaCaps(t *testing.T) {
	natalLon, err := SunLongitudeAt("1990-04-05") // Aries
	if err != nil {
		t.Fatal(err)
	}

	neutral := norm360(natalLon + 45) // 45° — не аспект ни к чему
	makeAstro := func(moonSign string, bodyOffsets ...float64) *model.Astro {
		bodies := make([]model.AstroBody, len(bodyOffsets))
		for i, off := range bodyOffsets {
			lon := norm360(natalLon + off)
			bodies[i] = model.AstroBody{Name: "Mars", Longitude: lon, Sign: signOf(lon)}
		}
		return &model.Astro{
			SunLongitude: neutral, SunSign: signOf(neutral),
			MoonLongitude: neutral, MoonSign: moonSign,
			Bodies: bodies,
		}
	}

	// 4 трина = +8, но потолок гармоничной части +6.
	p, err := PersonalFor("1990-04-05", 50, makeAstro("", 120, 120, 120, 120))
	if err != nil {
		t.Fatal(err)
	}
	if p.Delta != 6 {
		t.Errorf("harmony cap: delta = %v, want 6", p.Delta)
	}
	// та же картина + гармоничная Луна: 6+3=9 → общий клэмп +8.
	p, err = PersonalFor("1990-04-05", 50, makeAstro("Leo", 120, 120, 120, 120))
	if err != nil {
		t.Fatal(err)
	}
	if p.Delta != 8 {
		t.Errorf("total clamp: delta = %v, want 8", p.Delta)
	}
	if p.MoonHarmony != "harmonious" {
		t.Errorf("moon_harmony = %q, want harmonious", p.MoonHarmony)
	}

	// 4 квадрата = −12, но потолок стрессовой части −9.
	p, err = PersonalFor("1990-04-05", 50, makeAstro("", 90, 90, 90, 90))
	if err != nil {
		t.Fatal(err)
	}
	if p.Delta != -9 {
		t.Errorf("stress cap: delta = %v, want -9", p.Delta)
	}
	// 4 квадрата + напряжённая Луна: −9−3=−12 — нижняя граница клэмпа.
	p, err = PersonalFor("1990-04-05", 5, makeAstro("Cancer", 90, 90, 90, 90))
	if err != nil {
		t.Fatal(err)
	}
	if p.Delta != -12 {
		t.Errorf("stress + moon clamp: delta = %v, want -12", p.Delta)
	}
	if p.MoonHarmony != "tense" {
		t.Errorf("moon_harmony = %q, want tense", p.MoonHarmony)
	}
	if p.PersonalDayIndex != 0 {
		t.Errorf("personal_day_index = %v, want 0 (5-12 clamped)", p.PersonalDayIndex)
	}

	// индекс сверху: 95+8=103 → 100.
	p, err = PersonalFor("1990-04-05", 95, makeAstro("Leo", 120, 120, 120, 120))
	if err != nil {
		t.Fatal(err)
	}
	if p.PersonalDayIndex != 100 {
		t.Errorf("personal_day_index = %v, want 100 (95+8 clamped)", p.PersonalDayIndex)
	}
}

// TestPersonalForOrbBoundary — орбис 6° включительно, за границей аспект
// не собирается.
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
	if p.Delta < -12 || p.Delta > 8 {
		t.Errorf("delta %v out of [-12,+8]", p.Delta)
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
