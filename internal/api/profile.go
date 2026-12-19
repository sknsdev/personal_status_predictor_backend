package api

import (
	"encoding/json"
	"net/http"

	"psp/internal/i18n"
	"psp/internal/model"
	"psp/internal/wellbeing"
)

// profile.go — GET /api/v1/users/{id}/profile
//
// Личные триггеры пользователя: признаки его ridge-модели с подписями
// на его языке, отсортированные по вкладу в оценку самочувствия.
// Требует >= 5 обучающих пар (оценка + снимок за местный день оценки).

func (s *Server) profile(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	u, ok := s.authUser(w, r, id)
	if !ok {
		return
	}

	raw, err := s.store.TrainingSamples(r.Context(), id)
	if err != nil {
		s.failUser(w, r, u, http.StatusInternalServerError, "internal")
		return
	}
	samples := make([]wellbeing.TrainSample, 0, len(raw))
	for _, smp := range raw {
		var c model.Conditions
		if json.Unmarshal(smp.Payload, &c) != nil {
			continue
		}
		samples = append(samples, wellbeing.TrainSample{
			X: wellbeing.FeaturesFromConditions(&c),
			Y: float64(smp.Value),
		})
	}

	pf := wellbeing.Profile(samples)
	if pf == nil {
		s.failUser(w, r, u, http.StatusBadRequest, "profile_low_data")
		return
	}

	type factor struct {
		Feature string  `json:"feature"`
		Label   string  `json:"label"` // подпись на языке пользователя
		Weight  float64 `json:"weight"`
		Impact  float64 `json:"impact"` // размах вклада в пунктах оценки
	}
	out := make([]factor, 0, len(pf))
	for _, f := range pf {
		out = append(out, factor{
			Feature: f.Feature,
			Label:   i18n.FeatureLabel(u.Locale, f.Feature),
			Weight:  f.Weight,
			Impact:  f.Impact,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"user_id": id,
		"count":   len(out),
		"factors": out,
	})
}
