package api

import (
	"net/http"

	"psp/internal/i18n"
	"psp/internal/model"
)

// errBody — единый формат ошибки API: стабильный код для программ
// + локализованное сообщение для людей.
//
//	{"error":{"code":"user_not_found","message":"пользователь не найден"}}
func errBody(lang, code string) map[string]any {
	return map[string]any{
		"error": map[string]string{
			"code":    code,
			"message": i18n.Message(lang, code),
		},
	}
}

// langOf — язык ответа. Приоритет:
//  1. явный параметр ?lang= (любой эндпоинт, для отладки/клиентов);
//  2. локаль пользователя (если она известна в этом запросе);
//  3. заголовок Accept-Language;
//  4. английский.
func (s *Server) langOf(r *http.Request, u *model.User) string {
	if v := r.URL.Query().Get("lang"); v != "" {
		return i18n.Get(v).Language
	}
	if u != nil && u.Locale != "" {
		return i18n.Get(u.Locale).Language
	}
	return i18n.Negotiate(r.Header.Get("Accept-Language"))
}

// fail — ошибка с локализацией по запросу.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, status int, code string) {
	s.failUser(w, r, nil, status, code)
}

// failUser — ошибка с учётом локали пользователя (когда он уже загружен).
func (s *Server) failUser(w http.ResponseWriter, r *http.Request, u *model.User, status int, code string) {
	writeJSON(w, status, errBody(s.langOf(r, u), code))
}
