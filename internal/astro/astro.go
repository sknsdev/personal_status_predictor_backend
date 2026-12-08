// Package astro computes deterministic astrological data locally:
// tropical longitudes of the Sun, Moon and planets (Mercury..Pluto),
// Moon phase and illumination, zodiac signs, retrograde flags and
// major aspects. All computation is offline (VSOP87B data embedded),
// so the same code produces features for history, today and forecast.
//
// NOTE: astro data is exposed as ML features only — it deliberately
// does NOT affect the day quality index (wellbeing). Whether astrology
// influences a user is the hypothesis the regression is testing.
package astro

import (
	"embed"
	"log"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/soniakeys/meeus/v3/julian"
	"github.com/soniakeys/meeus/v3/moonillum"
	"github.com/soniakeys/meeus/v3/moonposition"
	"github.com/soniakeys/meeus/v3/planetposition"
	"github.com/soniakeys/meeus/v3/pluto"
	"github.com/soniakeys/meeus/v3/solar"

	"psp/internal/model"
)

//go:embed data/VSOP87B.*
var vsopFS embed.FS

// Planet constants (planetposition): 0=Mercury, 1=Venus, 2=Earth,
// 3=Mars, 4=Jupiter, 5=Saturn, 6=Uranus, 7=Neptune. Earth is the
// geocentric reference, never exposed as a body. Pluto is computed
// separately via pluto.Heliocentric.
var bodyNames = [8]string{
	"Mercury", "Venus", "Earth", "Mars", "Jupiter", "Saturn", "Uranus", "Neptune",
}

var signs = [12]string{
	"Aries", "Taurus", "Gemini", "Cancer", "Leo", "Virgo",
	"Libra", "Scorpio", "Sagittarius", "Capricorn", "Aquarius", "Pisces",
}

// ValidSign — имя знака в нижнем регистре ("leo", "capricorn").
func ValidSign(sign string) bool {
	for _, s := range signs {
		if sign == lower(s) {
			return true
		}
	}
	return false
}

// lower — ASCII lower без strings-зависимости в горячем пути.
func lower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

var (
	loadOnce sync.Once
	planets  [8]*planetposition.V87Planet
	loadErr  error
)

func ensurePlanets() {
	loadOnce.Do(func() {
		dir, err := os.MkdirTemp("", "vsop87-*")
		if err != nil {
			loadErr = err
			return
		}
		for i, ext := range []string{"mer", "ven", "ear", "mar", "jup", "sat", "ura", "nep"} {
			data, err := vsopFS.ReadFile("data/VSOP87B." + ext)
			if err != nil {
				loadErr = err
				return
			}
			if err := os.WriteFile(filepath.Join(dir, "VSOP87B."+ext), data, 0o644); err != nil {
				loadErr = err
				return
			}
			p, err := planetposition.LoadPlanetPath(i, dir)
			if err != nil {
				loadErr = err
				return
			}
			planets[i] = p
		}
	})
	if loadErr != nil {
		log.Printf("astro: VSOP87 load failed: %v", loadErr)
	}
}

const radToDeg = 180 / math.Pi

func norm360(d float64) float64 {
	d = math.Mod(d, 360)
	if d < 0 {
		d += 360
	}
	return d
}

func norm180(d float64) float64 {
	d = math.Mod(d, 360)
	if d > 180 {
		d -= 360
	}
	if d < -180 {
		d += 360
	}
	return d
}

func signOf(lon float64) string {
	return signs[int(norm360(lon)/30)%12]
}

// eclToRect converts heliocentric spherical coordinates to rectangular.
func eclToRect(l, b, r float64) (x, y, z float64) {
	cb := math.Cos(b)
	return r * cb * math.Cos(l), r * cb * math.Sin(l), r * math.Sin(b)
}

// planetGeoLon returns the geocentric ecliptic longitude of planet
// (0..7, Mercury..Neptune) at jde, in degrees 0..360.
func planetGeoLon(jde float64, planet int) float64 {
	l, b, r := planets[planet].Position(jde)
	el, eb, er := planets[planetposition.Earth].Position(jde)
	x, y, z := eclToRect(l.Rad(), b.Rad(), r)
	ex, ey, ez := eclToRect(el.Rad(), eb.Rad(), er)
	gx, gy, _ := x-ex, y-ey, z-ez
	return norm360(math.Atan2(gy, gx) * radToDeg)
}

// plutoGeoLon returns the geocentric ecliptic longitude of Pluto at jde.
func plutoGeoLon(jde float64) float64 {
	l, b, r := pluto.Heliocentric(jde)
	el, eb, er := planets[planetposition.Earth].Position(jde)
	x, y, z := eclToRect(l.Rad(), b.Rad(), r)
	ex, ey, ez := eclToRect(el.Rad(), eb.Rad(), er)
	gx, gy, _ := x-ex, y-ey, z-ez
	return norm360(math.Atan2(gy, gx) * radToDeg)
}

// retroAt reports whether the body's longitude is decreasing at jde,
// comparing longitudes jde-0.5 .. jde+0.5 (±12h window).
func retroAt(lon func(float64) float64, jde float64) bool {
	d := norm180(lon(jde+0.5) - lon(jde-0.5))
	return d < 0
}

func phaseName(ageDays float64) string {
	switch {
	case ageDays < 1.84566 || ageDays >= 27.68493:
		return "new"
	case ageDays < 5.53699:
		return "waxing_crescent"
	case ageDays < 9.22831:
		return "first_quarter"
	case ageDays < 12.91963:
		return "waxing_gibbous"
	case ageDays < 16.61096:
		return "full"
	case ageDays < 20.30228:
		return "waning_gibbous"
	case ageDays < 23.99361:
		return "last_quarter"
	default:
		return "waning_crescent"
	}
}

// aspectDefs: major aspects, angle in degrees and default orb.
var aspectDefs = []struct {
	name string
	ang  float64
}{
	{"conjunction", 0}, {"sextile", 60}, {"square", 90}, {"trine", 120}, {"opposition", 180},
}

const aspectOrb = 6.0

// Compute returns the full astro snapshot for time t (pure math, no I/O).
// Returns nil if the VSOP87 data could not be loaded (logged once).
func Compute(t time.Time) *model.Astro {
	ensurePlanets()
	if loadErr != nil {
		return nil
	}
	jde := julian.TimeToJD(t)
	T := (jde - 2451545.0) / 36525

	sunLon := norm360(solar.ApparentLongitude(T).Deg())
	moonLonA, _, _ := moonposition.Position(jde)
	moonLon := norm360(moonLonA.Deg())

	i := moonillum.PhaseAngle3(jde)
	illum := (1 + math.Cos(i.Rad())) / 2
	elong := norm360(moonLon - sunLon)
	age := elong / 360 * 29.530588853

	a := &model.Astro{
		Time:             t,
		SunLongitude:     round1(sunLon),
		SunSign:          signOf(sunLon),
		MoonLongitude:    round1(moonLon),
		MoonSign:         signOf(moonLon),
		MoonIllumination: math.Round(illum*1000) / 1000,
		MoonAgeDays:      math.Round(age*100) / 100,
		MoonPhase:        phaseName(age),
	}

	a.Bodies = make([]model.AstroBody, 0, 8)
	type bodyLon struct {
		name  string
		lon   float64
		retro bool
	}
	all := make([]bodyLon, 0, 11)

	// Sun and Moon never retrograde.
	all = append(all, bodyLon{"Sun", sunLon, false}, bodyLon{"Moon", moonLon, false})

	for p := 0; p < 8; p++ {
		if p == planetposition.Earth {
			continue // geocentric reference, not a body
		}
		lon := func(j float64) float64 { return planetGeoLon(j, p) }
		retro := retroAt(lon, jde)
		a.Bodies = append(a.Bodies, model.AstroBody{
			Name:      bodyNames[p],
			Longitude: round1(lon(jde)),
			Sign:      signOf(lon(jde)),
			Retro:     retro,
		})
		all = append(all, bodyLon{bodyNames[p], lon(jde), retro})
		if retro {
			a.RetroCount++
		}
	}
	{
		lon := func(j float64) float64 { return plutoGeoLon(j) }
		retro := retroAt(lon, jde)
		a.Bodies = append(a.Bodies, model.AstroBody{
			Name:      "Pluto",
			Longitude: round1(lon(jde)),
			Sign:      signOf(lon(jde)),
			Retro:     retro,
		})
		all = append(all, bodyLon{"Pluto", lon(jde), retro})
		if retro {
			a.RetroCount++
		}
	}

	a.Aspects = make([]model.AstroAspect, 0, 12)
	for i := 0; i < len(all); i++ {
		for j := i + 1; j < len(all); j++ {
			sep := math.Abs(norm180(all[i].lon - all[j].lon))
			for _, d := range aspectDefs {
				orb := math.Abs(sep - d.ang)
				if orb <= aspectOrb {
					a.Aspects = append(a.Aspects, model.AstroAspect{
						Type: d.name, A: all[i].name, B: all[j].name,
						Orb: math.Round(orb*100) / 100,
					})
					a.AspectCount++
					if d.name == "square" || d.name == "opposition" {
						a.StressAspects++
					}
				}
			}
		}
	}
	return a
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

// SunSignAt computes the tropical sun sign for a birth date (YYYY-MM-DD),
// evaluating the sun's apparent longitude at noon UTC of that date.
func SunSignAt(birthDate string) (string, error) {
	t, err := time.Parse("2006-01-02", birthDate)
	if err != nil {
		return "", err
	}
	jde := julian.CalendarGregorianToJD(t.Year(), int(t.Month()), float64(t.Day())+0.5)
	T := (jde - 2451545.0) / 36525
	lon := norm360(solar.ApparentLongitude(T).Deg())
	return signOf(lon), nil
}
