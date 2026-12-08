// Тесты индекса качества дня: фактор дыма от пожаров.
package wellbeing

import (
	"testing"

	"psp/internal/model"
)

func mkConditions() *model.Conditions {
	return &model.Conditions{
		Location: &model.Location{Latitude: 55.75, Longitude: 37.62},
	}
}

func factor(di *model.DayIndex, name string) float64 {
	if di == nil {
		return 0
	}
	for _, f := range di.Factors {
		if f.Name == name {
			return -f.Delta
		}
	}
	return 0
}

func TestSmokeFactorUpwindClose(t *testing.T) {
	c := mkConditions()
	// очаг в 50 км к северу, ветер с севера 20 км/ч — дым несёт прямо к нам
	c.Weather = &model.Weather{WindSpeed: 20, WindDirection: 0}
	c.Fires = &model.Fires{
		RadiusKm: 500,
		Count:    1,
		Fires: []model.Fire{{
			Latitude: 56.2, Longitude: 37.62, // ~50 км севернее
			DistanceKm: 50,
		}},
	}
	di := DayQualityIndex(c)
	got := factor(di, "smoke")
	// (1 − 50/400) × 1.5 / 5 × 15 ≈ 3.9 пункта — заметный, но не подавляющий штраф
	if got < 3.5 || got > 15 {
		t.Fatalf("smoke = %v, want 3.5..15 (близкий наветренный очаг)", got)
	}
}

func TestSmokeFactorFarNegligible(t *testing.T) {
	c := mkConditions()
	c.Fires = &model.Fires{
		RadiusKm: 1000,
		Count:    1,
		Fires: []model.Fire{{
			Latitude: 60.0, Longitude: 37.62, // ~470 км, за effectiveKm=400
			DistanceKm: 470,
		}},
	}
	di := DayQualityIndex(c)
	if got := factor(di, "smoke"); got != 0 {
		t.Fatalf("smoke = %v, want 0 (очаг за пределами зоны влияния)", got)
	}
}

func TestSmokeFactorDownwindHalved(t *testing.T) {
	up := mkConditions()
	up.Weather = &model.Weather{WindSpeed: 20, WindDirection: 0} // ветер с севера
	up.Fires = &model.Fires{Count: 1, Fires: []model.Fire{{
		Latitude: 56.2, Longitude: 37.62, DistanceKm: 50, // очаг к северу = наветренный
	}}}

	down := mkConditions()
	down.Weather = &model.Weather{WindSpeed: 20, WindDirection: 180} // ветер с юга
	down.Fires = &model.Fires{Count: 1, Fires: []model.Fire{{
		Latitude: 56.2, Longitude: 37.62, DistanceKm: 50, // тот же очаг, но теперь подветренный
	}}}

	gotUp := factor(DayQualityIndex(up), "smoke")
	gotDown := factor(DayQualityIndex(down), "smoke")
	if gotDown >= gotUp {
		t.Fatalf("downwind smoke = %v should be < upwind = %v", gotDown, gotUp)
	}
}

func TestNoFiresNoSmoke(t *testing.T) {
	c := mkConditions()
	di := DayQualityIndex(c)
	if got := factor(di, "smoke"); got != 0 {
		t.Fatalf("smoke = %v, want 0 без блока пожаров", got)
	}
}

func TestBearingAndAngDiff(t *testing.T) {
	if b := bearingDeg(55.75, 37.62, 56.75, 37.62); b < 359 && b > 1 {
		t.Fatalf("bearing north = %v, want ~0", b)
	}
	if d := angDiffDeg(10, 350); d != 20 {
		t.Fatalf("angDiff(10,350) = %v, want 20", d)
	}
}
