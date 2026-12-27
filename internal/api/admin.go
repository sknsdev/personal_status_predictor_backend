package api

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"

	"psp/internal/store"
)

// admin.go — маршруты /api/v1/admin/* для панели администратора.
//
// Регистрируются ТОЛЬКО при непустом PSP_ADMIN_TOKEN; авторизация —
// заголовок X-Admin-Token (или Authorization: Bearer), сравнение
// constant-time. Админ видит данные всех пользователей, может
// перевыпускать токены, запускать backfill/снапшот/retention и
// удалять пользователей. Токены пользователей админу не выдаются
// (кроме перевыпуска — как и самим пользователям).

// adminAuth — проверка админского токена. Пишет 401 и возвращает false при ошибке.
func (s *Server) adminAuth(w http.ResponseWriter, r *http.Request) bool {
	tok := r.Header.Get("X-Admin-Token")
	if tok == "" {
		tok = tokenFrom(r) // Authorization: Bearer / X-API-Key — как удобнее клиенту
	}
	if tok == "" || subtle.ConstantTimeCompare([]byte(tok), []byte(s.cfg.AdminToken)) != 1 {
		s.fail(w, r, http.StatusUnauthorized, "auth_required")
		return false
	}
	return true
}

// GET /api/v1/admin/stats — счётчики всего инстанса.
func (s *Server) adminStats(w http.ResponseWriter, r *http.Request) {
	if !s.adminAuth(w, r) {
		return
	}
	st, err := s.store.Stats(r.Context())
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// GET /api/v1/admin/users — все пользователи с агрегатами (без токенов).
func (s *Server) adminUsers(w http.ResponseWriter, r *http.Request) {
	if !s.adminAuth(w, r) {
		return
	}
	items, err := s.authStore().ListUserStats(r.Context())
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	views := make([]adminUserStatView, len(items))
	for i := range items {
		views[i] = newAdminUserStatView(&items[i])
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"count": len(views),
		"items": views,
	})
}

// GET /api/v1/admin/users/{id} — один пользователь с агрегатами.
func (s *Server) adminUser(w http.ResponseWriter, r *http.Request) {
	if !s.adminAuth(w, r) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	us, err := s.authStore().UserStatByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.fail(w, r, http.StatusNotFound, "user_not_found")
			return
		}
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	writeJSON(w, http.StatusOK, newAdminUserStatView(us))
}

// DELETE /api/v1/admin/users/{id} — удаление пользователя
// (наблюдения и оценки удаляются каскадом).
func (s *Server) adminDeleteUser(w http.ResponseWriter, r *http.Request) {
	if !s.adminAuth(w, r) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	if err := s.store.DeleteUser(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.fail(w, r, http.StatusNotFound, "user_not_found")
			return
		}
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": id})
}

// POST /api/v1/admin/users/{id}/token/reset — перевыпуск токена пользователя.
// Как и в пользовательском маршруте, новый токен показывается один раз.
func (s *Server) adminResetToken(w http.ResponseWriter, r *http.Request) {
	if !s.adminAuth(w, r) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	if _, err := s.store.GetUser(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.fail(w, r, http.StatusNotFound, "user_not_found")
			return
		}
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	token, err := s.store.ResetToken(r.Context(), id)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"user_id": strconv.FormatInt(id, 10), "api_token": token})
}

// POST /api/v1/admin/users/{id}/notify — настройки дайджеста (как у пользователя).
func (s *Server) adminNotify(w http.ResponseWriter, r *http.Request) {
	if !s.adminAuth(w, r) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	u, err := s.authStore().GetUser(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.fail(w, r, http.StatusNotFound, "user_not_found")
			return
		}
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	hour, webhook, ok := s.notifyInput(w, r, u)
	if !ok {
		return
	}
	if err := s.authStore().SetNotify(r.Context(), id, hour, webhook); err != nil {
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	updated, err := s.authStore().GetUser(r.Context(), id)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	writeJSON(w, http.StatusOK, newAdminUserView(updated))
}

// POST /api/v1/admin/users/{id}/backfill?days=N — заполнение истории
// прошедшими днями (то же ядро, что и у пользователя).
func (s *Server) adminBackfill(w http.ResponseWriter, r *http.Request) {
	if !s.adminAuth(w, r) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	u, err := s.store.GetUser(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.fail(w, r, http.StatusNotFound, "user_not_found")
			return
		}
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	if !u.LocationSet {
		s.fail(w, r, http.StatusBadRequest, "location_required")
		return
	}
	days := s.backfillDays(w, r, u)
	if days == 0 {
		return
	}
	dates, aqPartial, err := s.backfillCore(r.Context(), u, days)
	if err != nil {
		if errors.Is(err, errForecastSource) {
			s.fail(w, r, http.StatusBadGateway, "forecast_failed")
		} else {
			s.fail(w, r, http.StatusInternalServerError, "internal")
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user_id":    id,
		"days":       days,
		"written":    len(dates),
		"dates":      dates,
		"aq_partial": aqPartial,
	})
}

// POST /api/v1/admin/users/{id}/snapshot — принудительный снапшот сейчас
// (без дедупликации по SnapshotInterval). Возвращает свежий индекс дня.
func (s *Server) adminUserSnapshot(w http.ResponseWriter, r *http.Request) {
	if !s.adminAuth(w, r) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	u, err := s.store.GetUser(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.fail(w, r, http.StatusNotFound, "user_not_found")
			return
		}
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	if !u.LocationSet {
		s.fail(w, r, http.StatusBadRequest, "location_required")
		return
	}
	conds := s.agg.Conditions(r.Context(), u.Latitude, u.Longitude)
	payload, merr := json.Marshal(conds)
	if merr != nil {
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	if _, ierr := s.store.InsertObservationIfDue(r.Context(), u.ID, u.Latitude, u.Longitude, payload, 0); ierr != nil {
		logSnapshotErr(u.ID, ierr)
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user_id":     id,
		"snapshotted": true,
		"day_index":   conds.DayIndex,
	})
}

// GET /api/v1/admin/users/{id}/conditions — живые условия пользователя
// (только чтение, без записи снапшота).
func (s *Server) adminUserConditions(w http.ResponseWriter, r *http.Request) {
	if !s.adminAuth(w, r) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	u, err := s.store.GetUser(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.fail(w, r, http.StatusNotFound, "user_not_found")
			return
		}
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	if !u.LocationSet {
		s.fail(w, r, http.StatusBadRequest, "location_required")
		return
	}
	conds := s.agg.Conditions(r.Context(), u.Latitude, u.Longitude)
	s.attachPersonal(r.Context(), u, conds)
	writeJSON(w, http.StatusOK, conds)
}

// GET /api/v1/admin/users/{id}/ratings — оценки пользователя.
func (s *Server) adminUserRatings(w http.ResponseWriter, r *http.Request) {
	if !s.adminAuth(w, r) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	limit := 100
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, perr := parseInt(v); perr == nil {
			limit = n
		}
	}
	if limit < 1 || limit > 1000 {
		s.fail(w, r, http.StatusBadRequest, "limit_range")
		return
	}
	items, err := s.store.ListRatings(r.Context(), id, limit)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user_id": id,
		"count":   len(items),
		"items":   items,
	})
}

// GET /api/v1/admin/users/{id}/history — сохранённые снапшоты пользователя.
func (s *Server) adminUserHistory(w http.ResponseWriter, r *http.Request) {
	if !s.adminAuth(w, r) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	limit := 100
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, perr := parseInt(v); perr == nil {
			limit = n
		}
	}
	if limit < 1 || limit > 1000 {
		s.fail(w, r, http.StatusBadRequest, "limit_range")
		return
	}
	obs, err := s.store.History(r.Context(), id, time.Time{}, time.Time{}, limit)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	type item struct {
		ID         int64           `json:"id"`
		ObservedAt time.Time       `json:"observed_at"`
		Latitude   float64         `json:"latitude"`
		Longitude  float64         `json:"longitude"`
		Conditions json.RawMessage `json:"conditions"`
	}
	items := make([]item, 0, len(obs))
	for _, o := range obs {
		items = append(items, item{ID: o.ID, ObservedAt: o.ObservedAt, Latitude: o.Latitude, Longitude: o.Longitude, Conditions: reclassifyConditionsPayload(o.Payload)})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user_id": id,
		"count":   len(items),
		"items":   items,
	})
}

// GET /api/v1/admin/users/{id}/forecast — прогноз самочувствия (то же ядро).
func (s *Server) adminUserForecast(w http.ResponseWriter, r *http.Request) {
	if !s.adminAuth(w, r) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	u, err := s.store.GetUser(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.fail(w, r, http.StatusNotFound, "user_not_found")
			return
		}
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	if !u.LocationSet {
		s.fail(w, r, http.StatusBadRequest, "location_required")
		return
	}
	resp, err := s.forecastCoreWithRecord(r.Context(), u, false)
	if err != nil {
		if errors.Is(err, errForecastSource) {
			s.fail(w, r, http.StatusBadGateway, "forecast_failed")
		} else {
			s.fail(w, r, http.StatusInternalServerError, "internal")
		}
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// POST /api/v1/admin/snapshot — принудительный проход снапшоттера по всем.
func (s *Server) adminSnapshot(w http.ResponseWriter, r *http.Request) {
	if !s.adminAuth(w, r) {
		return
	}
	written := s.snapshotPass(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"written": written})
}

// POST /api/v1/admin/prune?days=N — retention вручную (N по умолчанию = PSP_RETENTION_DAYS).
func (s *Server) adminPrune(w http.ResponseWriter, r *http.Request) {
	if !s.adminAuth(w, r) {
		return
	}
	days := s.cfg.RetentionDays
	if v := r.URL.Query().Get("days"); v != "" {
		if n, perr := parseInt(v); perr == nil {
			days = n
		}
	}
	if days < 1 || days > 3650 {
		s.fail(w, r, http.StatusBadRequest, "days_range")
		return
	}
	pruned, err := s.store.PruneObservations(r.Context(), days)
	if err != nil {
		log.Printf("admin prune: %v", err)
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"pruned": pruned, "days": days})
}
