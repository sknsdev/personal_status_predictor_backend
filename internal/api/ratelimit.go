package api

import (
	"net"
	"net/http"
	"sync"

	"golang.org/x/time/rate"

	"psp/internal/i18n"
)

// ratelimit.go — token bucket на ключ аутентификации (или на IP для анонимных
// запросов). Один лимитер на клиента, всплески сглаживаются burst'ом.
// Ключ — 32-символьный токен, поэтому словарь растёт только с числом
// пользователей; для анонимных IP-ключей словарь обнуляется при 10k записей.

func (s *Server) rateMW(next http.Handler) http.Handler {
	var (
		mu       sync.Mutex
		limiters = make(map[string]*rate.Limiter)
	)
	get := func(key string) *rate.Limiter {
		mu.Lock()
		defer mu.Unlock()
		if l, ok := limiters[key]; ok {
			return l
		}
		if len(limiters) > 10_000 { // защита от исчерпания памяти анонимными IP
			limiters = make(map[string]*rate.Limiter, 64)
		}
		l := rate.NewLimiter(rate.Limit(s.cfg.RateRPS), s.cfg.RateBurst)
		limiters[key] = l
		return l
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := tokenFrom(r)
		if key == "" {
			if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
				key = host
			} else {
				key = r.RemoteAddr
			}
		}
		if !get(key).Allow() {
			writeJSON(w, http.StatusTooManyRequests,
				errBody(i18n.Negotiate(r.Header.Get("Accept-Language")), "rate_limited"))
			return
		}
		next.ServeHTTP(w, r)
	})
}
