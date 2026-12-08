package api

import (
	"net/http"

	"psp/internal/i18n"
)

// i18nCatalog — справочник локализации для клиентов.
//
//	GET /api/v1/i18n            → список языков + каталог по Accept-Language
//	GET /api/v1/i18n?lang=ru    → каталог конкретного языка
//
// Каталог содержит: messages — тексты кодов ошибок API; factors — подписи
// идентификаторов факторов индекса качества дня (в ответах приходят
// стабильные id: pressure_deviation, smoke, …); confidence — подписи
// уровней уверенности прогноза. Клиент любого языка рендерит их сам.
func (s *Server) i18nCatalog(w http.ResponseWriter, r *http.Request) {
	lang := r.URL.Query().Get("lang")
	if lang == "" {
		lang = i18n.Negotiate(r.Header.Get("Accept-Language"))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"languages": i18n.Supported(),
		"default":   i18n.Default,
		"catalog":   i18n.Get(lang),
	})
}
