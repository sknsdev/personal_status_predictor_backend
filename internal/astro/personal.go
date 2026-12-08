package astro

import (
	"errors"
	"math"
	"time"

	"github.com/soniakeys/meeus/v3/julian"
	"github.com/soniakeys/meeus/v3/solar"

	"psp/internal/model"
)

// Персональный блок: транзиты текущих тел к натальному Солнцу
// пользователя и гармония элементов Луны. Дельта объяснима и ограничена,
// базовый индекс качества дня не меняется.

const (
	personalHarmonyStep = 2.0  // + за каждый гармоничный транзит (conjunction/sextile/trine)
	personalHarmonyCap  = 6.0  // потолок гармоничной части
	personalStressStep  = -3.0 // − за квадрат/оппозицию к натальному Солнцу
	personalStressCap   = -9.0 // пол стрессовой части
	personalMoonDelta   = 3.0  // ± за гармонию/напряжение элементов Луны
	personalDeltaMin    = -12.0
	personalDeltaMax    = 8.0
)

// elements — стихия знака по индексу: fire/earth/air/water.
var elements = [12]string{
	"fire", "earth", "air", "water", "fire", "earth",
	"air", "water", "fire", "earth", "air", "water",
}

// elementOf — стихия знака (пустая строка для неизвестного знака).
func elementOf(sign string) string {
	for i, s := range signs {
		if s == sign {
			return elements[i]
		}
	}
	return ""
}

// complementary — пары стихий, работающие вместе: огонь+воздух, земля+вода.
var complementary = [4][2]string{
	{"fire", "air"}, {"earth", "water"},
}

// harmonyOf — отношение стихии транзитной Луны к стихии натального
// Солнца: одинаковая стихия или комплементарная пара → "harmonious",
// квадратные пары (огонь+вода, огонь+земля, воздух+земля, воздух+вода)
// → "tense". Пустая строка — стихия не определена.
func harmonyOf(moonEl, sunEl string) string {
	if moonEl == "" || sunEl == "" {
		return ""
	}
	if moonEl == sunEl {
		return "harmonious"
	}
	for _, pair := range complementary {
		if (moonEl == pair[0] && sunEl == pair[1]) || (moonEl == pair[1] && sunEl == pair[0]) {
			return "harmonious"
		}
	}
	return "tense"
}

// clamp — ограничение значения отрезком [lo, hi].
func clamp(v, lo, hi float64) float64 {
	return math.Max(lo, math.Min(hi, v))
}

// SunLongitudeAt — видимая тропическая долгота Солнца (0..360) на полдень UTC
// даты рождения "YYYY-MM-DD"; тот же путь расчёта, что в SunSignAt.
func SunLongitudeAt(birthDate string) (float64, error) {
	t, err := time.Parse("2006-01-02", birthDate)
	if err != nil {
		return 0, err
	}
	jde := julian.CalendarGregorianToJD(t.Year(), int(t.Month()), float64(t.Day())+0.5)
	T := (jde - 2451545.0) / 36525
	return norm360(solar.ApparentLongitude(T).Deg()), nil
}

// PersonalFor считает персональный блок дня для даты рождения против
// текущего астро-снапшота a: натальное Солнце, транзитные аспекты к нему,
// гармония Луны и объяснимая дельта, сдвигающая базовый dayIndex
// в personal_day_index (0..100).
func PersonalFor(birthDate string, dayIndex float64, a *model.Astro) (*model.Personal, error) {
	if a == nil {
		return nil, errors.New("astro snapshot is nil")
	}
	natalLon, err := SunLongitudeAt(birthDate)
	if err != nil {
		return nil, err
	}
	sign, err := SunSignAt(birthDate)
	if err != nil {
		return nil, err
	}

	p := &model.Personal{
		SunSign:      sign,
		SunLongitude: round1(natalLon),
	}

	// транзитные точки: текущие Солнце и Луна + восемь планет из снапшота.
	type transit struct {
		name string
		lon  float64
	}
	points := make([]transit, 0, len(a.Bodies)+2)
	points = append(points, transit{"Sun", a.SunLongitude}, transit{"Moon", a.MoonLongitude})
	for _, b := range a.Bodies {
		points = append(points, transit{b.Name, b.Longitude})
	}

	p.Aspects = make([]model.AstroAspect, 0, len(points))
	var harmonyPts, stressPts float64
	for _, pt := range points {
		sep := math.Abs(norm180(pt.lon - natalLon))
		for _, d := range aspectDefs {
			orb := math.Abs(sep - d.ang)
			if orb > aspectOrb {
				continue
			}
			p.Aspects = append(p.Aspects, model.AstroAspect{
				Type: d.name, A: pt.name, B: "Sun",
				Orb: math.Round(orb*100) / 100,
			})
			if d.name == "square" || d.name == "opposition" {
				stressPts += personalStressStep
			} else {
				harmonyPts += personalHarmonyStep
			}
		}
	}

	harmonyPts = math.Min(harmonyPts, personalHarmonyCap)
	stressPts = math.Max(stressPts, personalStressCap)

	delta := harmonyPts + stressPts
	p.MoonHarmony = harmonyOf(elementOf(a.MoonSign), elementOf(sign))
	switch p.MoonHarmony {
	case "harmonious":
		delta += personalMoonDelta
	case "tense":
		delta -= personalMoonDelta
	}
	p.Delta = clamp(delta, personalDeltaMin, personalDeltaMax)
	p.PersonalDayIndex = clamp(round1(dayIndex+p.Delta), 0, 100)
	return p, nil
}
