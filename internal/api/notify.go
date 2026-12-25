package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"psp/internal/model"
	"psp/internal/store"
)

// notify.go — POST /api/v1/users/{id}/notify
//
// Управление утренним дайджестом. Обновление частичное: отсутствующее поле
// сохраняет текущее значение, явный null (или пустой webhook_url) очищает его.
//
//	{"hour": 8, "webhook_url": "https://example.com/hook"} — включить,
//	{"hour": 8}     — сменить час (требует уже сохранённый webhook),
//	{"hour": null}  — выключить дайджест (webhook сохраняется),
//	{"webhook_url": "https://example.com/hook"} — сменить webhook,
//	{"webhook_url": null} — очистить webhook.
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
	as := s.authStore()
	if err := as.SetNotify(r.Context(), id, hour, webhook); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.failUser(w, r, u, http.StatusNotFound, "user_not_found")
			return
		}
		s.failUser(w, r, u, http.StatusInternalServerError, "internal")
		return
	}

	updated, err := as.GetUser(r.Context(), id)
	if err != nil {
		s.failUser(w, r, u, http.StatusInternalServerError, "internal")
		return
	}
	writeJSON(w, http.StatusOK, hideToken(updated))
}

// notifyInput — разбор и валидация тела запроса настроек дайджеста
// (общее для пользовательского и админского маршрутов). Возвращает итоговые
// значения после частичного обновления: отсутствующие поля берутся из u.
// При ошибке пишет ответ в w и возвращает ok=false.
func (s *Server) notifyInput(w http.ResponseWriter, r *http.Request, u *model.User) (hour *int, webhook *string, ok bool) {
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&raw); err != nil || raw == nil {
		s.failUser(w, r, u, http.StatusBadRequest, "invalid_json")
		return nil, nil, false
	}

	hour = cloneIntPtr(u.NotifyHour)
	webhook = cloneStringPtr(u.WebhookURL)

	// hour: отсутствует — не трогать; null — выключить; число 0..23 — установить.
	hourPresent := false
	if v, present := raw["hour"]; present {
		hourPresent = true
		h, valid := rawNullableInt(v)
		if !valid {
			s.failUser(w, r, u, http.StatusBadRequest, "invalid_json")
			return nil, nil, false
		}
		if h != nil && (*h < 0 || *h > 23) {
			s.failUser(w, r, u, http.StatusBadRequest, "hour_range")
			return nil, nil, false
		}
		hour = h
	}

	// webhook_url: отсутствует — не трогать; null/"" — очистить; иначе http(s).
	// Валидируется всегда, даже если hour в этом запросе не передан.
	if v, present := raw["webhook_url"]; present {
		p, valid := rawNullableString(v)
		if !valid {
			s.failUser(w, r, u, http.StatusBadRequest, "invalid_json")
			return nil, nil, false
		}
		webhook = nil
		if p != nil {
			web := strings.TrimSpace(*p)
			if web != "" {
				if !validWebhookURL(web) {
					s.failUser(w, r, u, http.StatusBadRequest, "webhook_invalid")
					return nil, nil, false
				}
				webhook = &web
			}
		}
	}

	// Включение дайджеста (hour явно задан не-null) требует webhook —
	// либо нового из этого запроса, либо уже сохранённого у пользователя.
	if hourPresent && hour != nil {
		if webhook == nil || *webhook == "" {
			s.failUser(w, r, u, http.StatusBadRequest, "webhook_required")
			return nil, nil, false
		}
		if !validWebhookURL(*webhook) {
			s.failUser(w, r, u, http.StatusBadRequest, "webhook_invalid")
			return nil, nil, false
		}
	}

	return hour, webhook, true
}

func cloneIntPtr(v *int) *int {
	if v == nil {
		return nil
	}
	cp := *v
	return &cp
}

func cloneStringPtr(v *string) *string {
	if v == nil {
		return nil
	}
	cp := *v
	return &cp
}
