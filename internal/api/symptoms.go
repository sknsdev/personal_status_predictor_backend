package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"time"

	"psp/internal/health"
	"psp/internal/model"
)

func validDiaryDate(date, zone string) bool {
	today := time.Now().In(userLocation(zone))
	_, err := time.Parse(time.DateOnly, date)
	return err == nil && date <= today.Format(time.DateOnly) && date >= today.AddDate(0, 0, 1-maxFeatureDays).Format(time.DateOnly)
}

func (s *Server) validChecklist(w http.ResponseWriter, r *http.Request, u *model.User, date string, c model.Checklist) bool {
	if !c.Consent {
		s.failUser(w, r, u, http.StatusBadRequest, "symptom_consent")
		return false
	}
	if !validDiaryDate(date, u.Timezone) || !health.Valid(c) {
		s.failUser(w, r, u, http.StatusBadRequest, "invalid_checklist")
		return false
	}
	return true
}

func (s *Server) healthDiary(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	u, ok := s.authUser(w, r, id)
	if !ok {
		return
	}
	ctx := r.Context()
	date := r.PathValue("date")
	fail := func() { s.failUser(w, r, u, http.StatusInternalServerError, "internal") }
	switch r.Method {
	case http.MethodPut:
		var c model.Checklist
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
		dec.DisallowUnknownFields()
		if dec.Decode(&c) != nil || dec.Decode(new(any)) != io.EOF {
			s.failUser(w, r, u, http.StatusBadRequest, "invalid_json")
			return
		}
		if !s.validChecklist(w, r, u, date, c) {
			return
		}
		if err := s.store.SaveDiary(ctx, id, date, c); err != nil {
			fail()
			return
		}
		s.invalidateML(id)
		w.WriteHeader(http.StatusNoContent)
		return
	case http.MethodDelete:
		if date != "" {
			if _, err := time.Parse(time.DateOnly, date); err != nil {
				s.failUser(w, r, u, http.StatusBadRequest, "invalid_checklist")
				return
			}
		} else if r.URL.RawQuery != "" {
			s.failUser(w, r, u, http.StatusBadRequest, "invalid_checklist")
			return
		}
		if err := s.store.DeleteDiary(ctx, id, date); err != nil {
			fail()
			return
		}
		s.invalidateML(id)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	days := maxFeatureDays
	if raw := r.URL.Query().Get("days"); raw != "" {
		days, err = strconv.Atoi(raw)
		if err != nil || days < 1 || days > maxFeatureDays {
			s.failUser(w, r, u, http.StatusBadRequest, "history_days_range")
			return
		}
	}
	diary, err := s.store.Diary(ctx, id, days)
	if err != nil {
		fail()
		return
	}
	lang := s.langOf(r, u)
	switch r.Pattern {
	case "GET /api/v1/users/{id}/symptoms":
		writeJSON(w, http.StatusOK, map[string]any{"items": diary, "catalog": health.Catalog(lang)})
		return
	}
	data, err := s.loadFeatures(ctx, u, days)
	if err != nil {
		fail()
		return
	}
	report := health.Detect(data, diary)
	if r.Pattern == "GET /api/v1/users/{id}/health-insights" {
		writeJSON(w, http.StatusOK, health.Explain(report, lang))
		return
	}
	writeJSON(w, http.StatusOK, report)
}
