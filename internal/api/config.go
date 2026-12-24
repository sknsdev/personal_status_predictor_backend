package api

import "net/http"

// config.go — GET /api/v1/config
//
// Публичные лимиты backend, которые нужны клиентскому UI до запроса
// (например, максимальное окно backfill для слайдера в дневнике).
func (s *Server) clientConfig(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"backfill_max_days": s.cfg.BackfillMaxDays,
	})
}
