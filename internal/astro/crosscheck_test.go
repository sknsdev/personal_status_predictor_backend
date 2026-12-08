package astro

import (
	"fmt"
	"os"
	"testing"
	"time"
)

// TestCrossCheckPrint — ручная кросс-сверка с JPL Horizons.
// Запускается только при установленном PSP_CROSSCHECK=1:
// печатает долготы тел на 2026-12-08 12:00 UTC для сравнения с
// https://ssd.jpl.nasa.gov/api/horizons.api (QUANTITIES='31', CENTER='500@399').
func TestCrossCheckPrint(t *testing.T) {
	if os.Getenv("PSP_CROSSCHECK") == "" {
		t.Skip("set PSP_CROSSCHECK=1 to print ephemeris for manual JPL cross-check")
	}
	a := Compute(time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC))
	if a == nil {
		t.Fatal("nil")
	}
	fmt.Printf("Sun   %.4f %s\n", a.SunLongitude, a.SunSign)
	fmt.Printf("Moon  %.4f %s illum=%.3f age=%.2f (%s)\n", a.MoonLongitude, a.MoonSign, a.MoonIllumination, a.MoonAgeDays, a.MoonPhase)
	for _, b := range a.Bodies {
		retro := ""
		if b.Retro {
			retro = " RETRO"
		}
		fmt.Printf("%-7s %.4f %s%s\n", b.Name, b.Longitude, b.Sign, retro)
	}
	fmt.Printf("retro_count=%d aspects=%d stress=%d\n", a.RetroCount, a.AspectCount, a.StressAspects)
	for _, asp := range a.Aspects {
		fmt.Printf("  %s %s-%s orb=%.2f\n", asp.Type, asp.A, asp.B, asp.Orb)
	}
}
