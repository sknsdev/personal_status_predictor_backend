package api

import (
	"context"
	"encoding/json"
	"log"
	"time"

	"psp/internal/model"
	"psp/internal/store"
	"psp/internal/wellbeing"
)

// hasPersonalData reports whether a user has enough personal context for a
// personal day index (birth date or at least one residual-model sample).
func hasPersonalData(u *model.User, ml *wellbeing.ResidualModel) bool {
	return (u != nil && u.BirthDate != nil) || (ml != nil && ml.N > 0)
}

// personalDayScore computes the personal index for a concrete day using the
// same residual model path as the live conditions and tomorrow's forecast.
func personalDayScore(u *model.User, ml *wellbeing.ResidualModel, index float64, agg wellbeing.DayAgg, date string, quality float64) *float64 {
	if !hasPersonalData(u, ml) {
		return nil
	}
	p := &model.Personal{}
	applyPersonalDay(p, index, ml, agg, date, quality)
	return &p.PersonalDayIndex
}

func weekPersonalQuality(day model.WeeklyForecastDay, active *model.DayIndex) float64 {
	quality := 1.0
	if active != nil {
		quality = active.Coverage / 100
	}
	if day.Stale {
		quality *= 0.5
	}
	if day.ModelRange != nil {
		if spread := day.ModelRange.Max - day.ModelRange.Min; spread >= 10 {
			quality *= 10 / (10 + spread)
		}
	}
	return quality
}

// attachWeekPersonal adds personal_day_index to every weekly row that has a
// current index and detailed forecast inputs. It follows the same displayed
// index the client plots: plan.day_index when a planning estimate exists,
// otherwise day_index.
func attachWeekPersonal(u *model.User, week []model.WeeklyForecastDay, details []*model.ForecastDay, ml *wellbeing.ResidualModel) {
	if !hasPersonalData(u, ml) {
		return
	}
	for i := range week {
		if i >= len(details) || details[i] == nil {
			continue
		}
		active := week[i].DayIndex
		if week[i].Plan != nil && week[i].Plan.DayIndex != nil {
			active = week[i].Plan.DayIndex
		}
		if active == nil {
			continue
		}
		score := personalDayScore(u, ml, active.Score, wellbeing.AggFromForecastDay(details[i]), week[i].Date, weekPersonalQuality(week[i], active))
		if score != nil {
			week[i].PersonalDayIndex = score
		}
	}
}

type previousDayState struct {
	conditions *model.Conditions
	stored     *model.Personal
}

// previousDays returns the two completed local days before today (oldest
// first) with their last usable day index and the personal index computed by
// the current residual model. Missing snapshots degrade to variables without
// an index rather than failing the forecast request.
func (s *Server) previousDays(ctx context.Context, u *model.User, ml *wellbeing.ResidualModel) []model.PreviousDay {
	loc := userLocation(u.Timezone)
	now := time.Now().In(loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	dates := []string{
		today.AddDate(0, 0, -2).Format(time.DateOnly),
		today.AddDate(0, 0, -1).Format(time.DateOnly),
	}
	if s.store == nil {
		return buildPreviousDays(u, ml, loc, dates, nil, nil)
	}
	obs, err := s.store.ObservationsRange(ctx, u.ID, today.AddDate(0, 0, -2).UTC(), today.UTC())
	if err != nil {
		log.Printf("forecast: previous days user %d: %v", u.ID, err)
		obs = nil
	}
	rows, err := s.store.DayRollups(ctx, u.ID, dates[0])
	if err != nil {
		log.Printf("forecast: previous rollups user %d: %v", u.ID, err)
		rows = nil
	}
	return buildPreviousDays(u, ml, loc, dates, obs, rows)
}

func buildPreviousDays(u *model.User, ml *wellbeing.ResidualModel, loc *time.Location, dates []string, obs []store.Observation, rollupRows []store.DayRollup) []model.PreviousDay {
	out := make([]model.PreviousDay, len(dates))
	for i, date := range dates {
		out[i] = model.PreviousDay{Date: date}
	}

	states := make(map[string]*previousDayState, len(dates))
	for _, o := range obs {
		date := o.ObservedAt.In(loc).Format(time.DateOnly)
		if date != dates[0] && date != dates[1] {
			continue
		}
		var c model.Conditions
		if json.Unmarshal(o.Payload, &c) != nil {
			continue
		}
		st := states[date]
		if st == nil {
			st = &previousDayState{}
			states[date] = st
		}
		if c.Personal != nil {
			st.stored = c.Personal
		}
		if c.DayIndex != nil {
			copied := c
			st.conditions = &copied
		}
	}

	rollups := make(map[string]wellbeing.DayAgg, len(dates))
	for _, row := range rollupRows {
		if row.LocalDay != dates[0] && row.LocalDay != dates[1] {
			continue
		}
		rollups[row.LocalDay] = rollupAgg(row)
		if row.DayIndex != nil {
			if states[row.LocalDay] == nil {
				states[row.LocalDay] = &previousDayState{}
			}
			if states[row.LocalDay].conditions == nil {
				score := float64(*row.DayIndex)
				states[row.LocalDay].conditions = &model.Conditions{
					DayIndex: &model.DayIndex{
						Score:   score,
						Band:    bandForScore(score),
						Factors: []model.IndexFactor{},
					},
				}
			}
		}
	}

	for i, date := range dates {
		st := states[date]
		if st == nil || st.conditions == nil || st.conditions.DayIndex == nil {
			if st != nil && st.stored != nil && hasPersonalData(u, ml) {
				out[i].PersonalDayIndex = &st.stored.PersonalDayIndex
			}
			continue
		}
		idx := st.conditions.DayIndex
		out[i].DayIndex = idx
		quality := idx.Coverage / 100
		if quality == 0 && rollups[date].PressureMSL > 0 {
			quality = 1
		}
		agg := wellbeing.AggFromConditions(st.conditions)
		if st.conditions.Weather == nil {
			if roll, ok := rollups[date]; ok {
				agg = roll
			}
		}
		if score := personalDayScore(u, ml, idx.Score, agg, date, quality); score != nil {
			out[i].PersonalDayIndex = score
		} else if st.stored != nil {
			out[i].PersonalDayIndex = &st.stored.PersonalDayIndex
		}
	}
	return out
}

// bandForScore mirrors the day-index band boundaries for rollups that only
// retain the numeric score.
func bandForScore(score float64) string {
	switch {
	case score < 20:
		return "extreme"
	case score < 30:
		return "very_poor"
	case score < 40:
		return "poor"
	case score < 50:
		return "adverse"
	case score < 60:
		return "fair"
	case score < 70:
		return "normal"
	case score < 80:
		return "good"
	case score < 90:
		return "very_good"
	default:
		return "excellent"
	}
}
