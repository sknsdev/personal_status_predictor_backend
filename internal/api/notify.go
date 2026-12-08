package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"

	"psp/internal/model"
	"psp/internal/store"
)

// notify.go — POST /api/v1/users/{id}/notify
//
// Управление утренним дайджестом:
//
//	{"hour": 8, "webhook_url": "https://example.com/hook"} — включить,
//	{"hour": 8}                            — сменить час (webhook прежний),
//	{"hour": null}                         — выключить.
//
// Дайджест уходит на webhook один раз в день, когда местный час >= hour.
func (s *Server) setNotify(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	u, ok := s.authUser(w, r, id)
	if !ok {
		return
	}
	hour, webhook, ok := s.notifyInput(w, r, u)
	if !ok {
		return
	}
	if err := s.store.SetNotify(r.Context(), id, hour, webhook); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.failUser(w, r, u, http.StatusNotFound, "user_not_found")
			return
		}
		s.failUser(w, r, u, http.StatusInternalServerError, "internal")
		return
	}

	updated, err := s.store.GetUser(r.Context(), id)
	if err != nil {
		s.failUser(w, r, u, http.StatusInternalServerError, "internal")
		return
	}
	writeJSON(w, http.StatusOK, hideToken(updated))
}

// notifyInput — разбор и валидация тела запроса настроек дайджеста
// (общее для пользовательского и админского маршрутов).
// При ошибке пишет ответ в w и возвращает ok=false.
func (s *Server) notifyInput(w http.ResponseWriter, r *http.Request, u *model.User) (hour *int, webhook *string, ok bool) {
	var req struct {
		Hour       *int    `json:"hour"`
		WebhookURL *string `json:"webhook_url"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		s.failUser(w, r, u, http.StatusBadRequest, "invalid_json")
		return nil, nil, false
	}
	if req.Hour != nil {
		if *req.Hour < 0 || *req.Hour > 23 {
			s.failUser(w, r, u, http.StatusBadRequest, "hour_range")
			return nil, nil, false
		}
		if req.WebhookURL != nil {
			pu, perr := url.Parse(*req.WebhookURL)
			if perr != nil || pu.Host == "" || (pu.Scheme != "http" && pu.Scheme != "https") {
				s.failUser(w, r, u, http.StatusBadRequest, "webhook_invalid")
				return nil, nil, false
			}
		}
	}
	return req.Hour, req.WebhookURL, true
}
