package api

import (
	"net/http"
	"strings"

	"psp/internal/i18n"
	"psp/internal/source"
)

// horoscope.go — GET /api/v1/horoscope?user_id=N (по своему знаку,
// определяется по birth_date) или ?sign=leo (публично, без токена).
//
// Тексты — внешний источник (freehoroscopeapi.com); они нужны, чтобы
// сверять «предсказание» с реальной оценкой самочувствия. Позиции
// планет считаются локально и приходят в каждом Conditions (блок astro).

func (s *Server) horoscope(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	// публичный путь: явный знак
	if sign := strings.ToLower(strings.TrimSpace(q.Get("sign"))); sign != "" {
		s.serveHoroscope(w, r, sign)
		return
	}

	// путь пользователя: знак из birth_date, доступ по токену
	if uid := q.Get("user_id"); uid != "" {
		n, err := parseInt(uid)
		if err != nil {
			s.fail(w, r, http.StatusBadRequest, "invalid_id")
			return
		}
		id := int64(n)
		u, ok := s.authUser(w, r, id)
		if !ok {
			return
		}
		if u.SunSign == "" {
			s.failUser(w, r, u, http.StatusBadRequest, "horoscope_no_birth_date")
			return
		}
		s.serveHoroscope(w, r, strings.ToLower(u.SunSign))
		return
	}

	s.fail(w, r, http.StatusBadRequest, "point_required")
}

// serveHoroscope — общий хвост: валидация знака и поход в кэш источника.
func (s *Server) serveHoroscope(w http.ResponseWriter, r *http.Request, sign string) {
	if !source.ValidSign(sign) {
		s.fail(w, r, http.StatusBadRequest, "horoscope_bad_sign")
		return
	}
	h, err := s.agg.Horoscope(r.Context(), sign)
	if err != nil {
		s.fail(w, r, http.StatusBadGateway, "horoscope_failed")
		return
	}
	lang := i18n.Negotiate(r.Header.Get("Accept-Language"))
	writeJSON(w, http.StatusOK, map[string]any{
		"sign":      sign,
		"language":  lang,
		"horoscope": h,
	})
}
