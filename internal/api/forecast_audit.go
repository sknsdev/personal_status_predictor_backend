package api

import (
	"context"
	"encoding/json"
	"log"
	"time"

	"psp/internal/model"
	"psp/internal/personalpredict"
	"psp/internal/store"
	"psp/internal/wellbeing"
)

const forecastAlgorithmVersion = "forecast-v1"

func (s *Server) recordForecast(ctx context.Context, u *model.User, f *model.ForecastDay, week []model.WeeklyForecastDay, pred wellbeing.Prediction, personal personalpredict.Result, personalBlock *model.Personal, now time.Time) {
	if s.store == nil || len(week) == 0 || f.DayIndex == nil {
		return
	}
	target := week[0].Date
	if target == "" {
		return
	}
	issuedOn := now.In(userLocation(u.Timezone)).Format(time.DateOnly)
	horizon := 0
	if td, err := time.Parse(time.DateOnly, target); err == nil {
		if id, err := time.Parse(time.DateOnly, issuedOn); err == nil {
			horizon = int(td.Sub(id).Hours() / 24)
		}
	}
	if horizon < 0 {
		return
	}
	missing := []string{}
	if f.DayIndex.DataQuality != nil {
		missing = f.DayIndex.DataQuality.Missing
	}
	aqPresent := f.AQForecast != nil
	kpSource := f.KpSource
	weatherModel := ""
	if f.ForecastWeather != nil {
		weatherModel = f.WeatherModel
	}
	// Historical Apple entries keep the issued scores and predictions.
	var featureValues map[string]float64
	var factors []model.IndexFactor
	if weatherModel != model.WeatherKitModel {
		featureValues = map[string]float64{}
		if xs := wellbeing.FeaturesFromForecast(f); len(xs) == len(wellbeing.FeatureNames) {
			for i, name := range wellbeing.FeatureNames {
				featureValues[name] = xs[i]
			}
		}
		factors = f.DayIndex.Factors
	}
	payload, err := json.Marshal(map[string]any{
		"features":            featureValues,
		"factors":             factors,
		"missing":             missing,
		"aq_present":          aqPresent,
		"kp_source":           kpSource,
		"weather_model":       weatherModel,
		"personal_prediction": personal,
		"personal":            personalBlock,
	})
	if err != nil {
		payload = []byte("{}")
	}
	row := store.ForecastArchiveRow{
		UserID:           u.ID,
		TargetDate:       target,
		IssuedOn:         issuedOn,
		IssuedAt:         now,
		HorizonDays:      horizon,
		AlgorithmVersion: forecastAlgorithmVersion,
		Method:           pred.Method,
		Predicted:        pred.Value,
		Confidence:       pred.Confidence,
		RangeLow:         pred.RangeLow,
		RangeHigh:        pred.RangeHigh,
		DayIndex:         f.DayIndex.Score,
		Coverage:         f.DayIndex.Coverage,
		ModelSpread:      f.ModelSpread,
		Stale:            week[0].Stale,
		WeatherModel:     weatherModel,
		Payload:          payload,
	}
	if err := s.store.ArchiveForecast(ctx, row); err != nil {
		log.Printf("forecast archive: user %d: %v", u.ID, err)
	}
}

func (s *Server) issuedForecastReplay(ctx context.Context, u *model.User) *model.IssuedReplayReport {
	if s.store == nil {
		return nil
	}
	rows, err := s.store.ForecastArchive(ctx, u.ID, 2000)
	if err != nil {
		return nil
	}
	if len(rows) == 0 {
		return nil
	}
	ratings, err := s.store.ListRatings(ctx, u.ID, 2000)
	if err != nil {
		return nil
	}
	forecasts := make([]wellbeing.IssuedForecast, 0, len(rows))
	for _, row := range rows {
		dayIndex := row.DayIndex
		forecasts = append(forecasts, wellbeing.IssuedForecast{
			TargetDate:       row.TargetDate,
			IssuedOn:         row.IssuedOn,
			IssuedAt:         row.IssuedAt,
			HorizonDays:      row.HorizonDays,
			Predicted:        row.Predicted,
			RangeLow:         row.RangeLow,
			RangeHigh:        row.RangeHigh,
			DayIndex:         &dayIndex,
			PersonalDayIndex: archivedPersonalDayIndex(row.Payload),
			PersonalMaxDrift: row.PersonalMaxDrift,
		})
	}
	actual := make([]wellbeing.IssuedRating, 0, len(ratings))
	for _, r := range ratings {
		actual = append(actual, wellbeing.IssuedRating{
			RatedFor:        r.RatedFor,
			Value:           r.Value,
			FirstReceivedAt: r.FirstReceivedAt,
		})
	}
	return wellbeing.IssuedReplay(forecasts, actual)
}

func archivedPersonalDayIndex(payload []byte) *float64 {
	if len(payload) == 0 {
		return nil
	}
	var archived struct {
		Personal *struct {
			PersonalDayIndex *float64 `json:"personal_day_index"`
		} `json:"personal"`
	}
	if err := json.Unmarshal(payload, &archived); err != nil || archived.Personal == nil {
		return nil
	}
	return archived.Personal.PersonalDayIndex
}
