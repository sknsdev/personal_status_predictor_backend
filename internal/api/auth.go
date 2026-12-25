package api

import (
	"crypto/subtle"
	"errors"
	"net/http"
	"strings"

	"psp/internal/model"
	"psp/internal/store"
)

// auth.go — аутентификация по персональному API-токену.
//
// Токен выдаётся при регистрации (POST /users) и виден один раз;
// сброс — POST /users/{id}/token/reset (старый мгновенно перестаёт
// работать). Все маршруты с {id} требуют токен этого же пользователя:
// чужие данные недоступны даже с валидным токеном (403 forbidden).

// tokenFrom — токен из запроса: Authorization: Bearer <t> либо X-API-Key: <t>.
func tokenFrom(r *http.Request) string {
	if h := r.Header.Get("Authorization"); h != "" {
		if len(h) > 7 && strings.EqualFold(h[:7], "Bearer ") {
			return strings.TrimSpace(h[7:])
		}
	}
	return strings.TrimSpace(r.Header.Get("X-API-Key"))
}

// authUser — токен обязателен и должен принадлежать пользователю id.
// При проблеме ошибка уже записана в w, ok=false.
func (s *Server) authUser(w http.ResponseWriter, r *http.Request, id int64) (*model.User, bool) {
	token := tokenFrom(r)
	if token == "" {
		s.fail(w, r, http.StatusUnauthorized, "auth_required")
		return nil, false
	}
	u, err := s.authStore().GetUserByToken(r.Context(), token)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.fail(w, r, http.StatusUnauthorized, "auth_required")
			return nil, false
		}
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return nil, false
	}
	if u.ID != id {
		s.failUser(w, r, u, http.StatusForbidden, "forbidden")
		return nil, false
	}
	return u, true
}

// authPrimaryUser authenticates the account's primary token and rejects
// scoped Telegram session tokens for sensitive account operations.
func (s *Server) authPrimaryUser(w http.ResponseWriter, r *http.Request, id int64) (*model.User, bool) {
	u, ok := s.authUser(w, r, id)
	if !ok {
		return nil, false
	}
	if subtle.ConstantTimeCompare([]byte(tokenFrom(r)), []byte(u.ApiToken)) != 1 {
		s.failUser(w, r, u, http.StatusForbidden, "forbidden")
		return nil, false
	}
	return u, true
}

// hideToken — скрыть токен из ответа: он виден только при создании и сбросе.
func hideToken(u *model.User) *model.User {
	u.ApiToken = ""
	return u
}
