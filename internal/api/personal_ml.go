package api

import (
	"context"
	"encoding/json"
	"log"
	"math"
	"time"

	"psp/internal/model"
	"psp/internal/store"
	"psp/internal/wellbeing"
)

// personal_ml.go — личная ML-поправка к индексу качества дня.
//
// Остаточная модель (wellbeing.CalibrateResiduals) обучается на парах
// «день → (оценка − day_index этого дня)»: она выучивает ИНДИВИДУАЛЬНУЮ
// чувствительность пользователя к отклонениям условий от норм — давлению
// относительно его личной скользящей нормы, температуре относительно
// сезонной нормы, воздуху и геомагнитике. Астрология в расчёт не входит.

// mlCacheTTL — время жизни кэша личной модели: честный компромисс между
// свежестью оценок и числом походов в БД.
const mlCacheTTL = 5 * time.Minute

type mlEntry struct {
	m  *wellbeing.ResidualModel
	at time.Time
}

func (s *Server) invalidateML(id int64) {
	s.mlMu.Lock()
	defer s.mlMu.Unlock()
	if s.mlCache == nil {
		s.mlCache = make(map[int64]mlEntry)
	}
	s.mlCache[id] = mlEntry{at: time.Now()}
}

// mlFor — личная модель пользователя из кэша (или пересборка).
// Ошибки БД не паникуют: возвращается пустая модель с Trust=0,
// ml_delta просто обнуляется — ответ не ломается.
func (s *Server) mlFor(ctx context.Context, u *model.User) *wellbeing.ResidualModel {
	if u == nil || u.ID == 0 {
		return nil
	}
	now := time.Now()
	s.mlMu.Lock()
	loc := userLocation(u.Timezone)
	if e, ok := s.mlCache[u.ID]; ok && e.m != nil && now.Sub(e.at) < mlCacheTTL && e.at.In(loc).Format(time.DateOnly) == now.In(loc).Format(time.DateOnly) {
		s.mlMu.Unlock()
		return e.m
	}
	s.mlMu.Unlock()

	m := s.buildML(ctx, u)

	s.mlMu.Lock()
	if s.mlCache == nil {
		s.mlCache = make(map[int64]mlEntry)
	}
	if !s.mlCache[u.ID].at.After(now) {
		s.mlCache[u.ID] = mlEntry{m: m, at: now}
	}
	s.mlMu.Unlock()
	return m
}

// buildML — сборка модели: пары «оценка ↔ её местный день» (TrainingResiduals,
// rated_for-джойн) + история rollup-дней для персональных норм.
func (s *Server) buildML(ctx context.Context, u *model.User) *wellbeing.ResidualModel {
	rows, err := s.store.TrainingResiduals(ctx, u.ID)
	if err != nil {
		log.Printf("ml: residuals user %d: %v", u.ID, err)
		rows = nil
	}

	// история дней за 30 дней — персональные скользящие нормы
	now := time.Now().In(userLocation(u.Timezone))
	today := now.Format(time.DateOnly)
	since := now.AddDate(0, 0, -maxFeatureDays-3).Format(time.DateOnly)
	hist, err := s.store.DayRollups(ctx, u.ID, since)
	if err != nil {
		log.Printf("ml: day rollups user %d: %v", u.ID, err)
		hist = nil
	}
	history := make(map[string]wellbeing.DayAgg)
	aggs := make([]wellbeing.DayAgg, 0, 30)
	start := now.AddDate(0, 0, -30).Format(time.DateOnly)
	for _, r := range hist {
		if r.LocalDay >= today {
			continue
		}
		history[r.LocalDay] = rollupAgg(r)
		if r.LocalDay >= start && r.PressureMean > 0 {
			aggs = append(aggs, rollupAgg(r))
		}
	}
	diary := make(map[string]model.DiaryDay)
	entries, err := s.store.Diary(ctx, u.ID, maxFeatureDays)
	if err != nil {
		log.Printf("ml: diary user %d: %v", u.ID, err)
	}
	for _, entry := range entries {
		diary[entry.Date] = entry
	}

	norms := wellbeing.BuildNorms(aggs, s.lastClimate(ctx, u.ID))

	pairs := make([]wellbeing.ResidualPair, 0, len(rows))
	for _, row := range rows {
		var c model.Conditions
		var index float64
		var agg wellbeing.DayAgg
		if json.Unmarshal(row.Payload, &c) == nil && c.DayIndex != nil && c.Weather != nil {
			index = c.DayIndex.Score
			agg = wellbeing.AggFromConditions(&c)
		} else if row.Rollup.DayIndex != nil {
			index = float64(*row.Rollup.DayIndex)
			agg = rollupAgg(row.Rollup)
		} else {
			continue
		}
		pairs = append(pairs, wellbeing.ResidualPair{
			Day: row.Rollup.LocalDay, Submitted: row.Submitted,
			Index: index,
			X:     wellbeing.PersonalFeatures(agg, norms, row.Rollup.LocalDay, history, diary),
			Resid: float64(row.Value) - index,
		})
	}
	m := wellbeing.CalibrateResiduals(pairs, norms)
	m.History, m.Diary = history, diary
	m.FeatureNames = wellbeing.PersonalFeatureNames
	return m
}

func applyPersonalDay(p *model.Personal, index float64, ml *wellbeing.ResidualModel, agg wellbeing.DayAgg, date string, quality float64) {
	m := ml.ForDay(date, quality)
	if m == nil {
		applyML(p, index, nil, nil)
		return
	}
	x := []float64{1, index}
	if !m.LevelOnly {
		x = wellbeing.PersonalFeatures(agg, m.Norms, date, m.History, m.Diary)
	}
	applyML(p, index, m, x)
}

// lastClimate — климатическая норма из последнего снапшота пользователя
// (источник кладёт Climate в каждый live-снапшот). Fallback-норма для
// дней, когда личной истории ещё мало.
func (s *Server) lastClimate(ctx context.Context, userID int64) *model.ClimateNormals {
	obs, err := s.store.ObservationsRange(ctx, userID, time.Now().UTC().Add(-48*time.Hour), time.Now().UTC())
	if err != nil || len(obs) == 0 {
		return nil
	}
	var c model.Conditions
	if json.Unmarshal(obs[len(obs)-1].Payload, &c) != nil {
		return nil
	}
	return c.Climate
}

// rollupAgg — дневной rollup БД → DayAgg модели (тот же вектор, что
// AggFromConditions для live и AggFromForecastDay для прогноза).
func rollupAgg(r store.DayRollup) wellbeing.DayAgg {
	return wellbeing.DayAgg{
		PressureMSL: r.PressureMean,
		PressureMin: r.PressureMin,
		PressureMax: r.PressureMax,
		TempMean:    r.TempMean,
		Humidity:    r.HumidityMean,
		UV:          r.UVMax,
		Wind:        r.WindMax,
		Precip:      r.PrecipSum,
		EAQI:        r.EAQIMean,
		PM25:        r.PM25Mean,
		Pollen:      r.PollenMax,
		Kp:          r.KpMax,
	}
}

// applyML — слияние ML-поправки в персональный блок. Чистая функция
// (тестируется без БД): обновляет дельту, индекс и метаданные модели.
func applyML(p *model.Personal, dayIndex float64, m *wellbeing.ResidualModel, x []float64) {
	if p == nil {
		return
	}
	p.Delta = 0
	p.PersonalDayIndex = dayIndex
	p.MlConfidence = "none"
	p.MLFactors = nil
	if m == nil {
		return
	}
	mlDelta, conf := m.Adjust(x)
	p.MlDelta = round1(mlDelta)
	p.MlSamples = m.N
	p.MlConfidence = conf
	p.NormMode = m.Norms.PressureMode
	p.Delta = round1(clampF(p.MlDelta, -dayIndex, 100-dayIndex))
	p.PersonalDayIndex = round1(clampF(dayIndex+p.Delta, 0, 100))
	p.MLFactors = m.ExplainResidual(x, p.Delta)
}

func clampF(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }
