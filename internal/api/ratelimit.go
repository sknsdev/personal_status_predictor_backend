package api

import (
	"crypto/sha256"
	"math"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"psp/internal/i18n"
)

const (
	rateClientCapacity = 10_000
	rateClientIdle     = 5 * time.Minute
	rateCleanupPeriod  = time.Minute
)

// rateMW shares an overflow bucket while all client slots are occupied.
func (s *Server) rateMW(next http.Handler) http.Handler {
	type entry struct {
		limiter  *rate.Limiter
		lastSeen time.Time
	}
	rps := rate.Limit(s.cfg.RateRPS)
	burst := s.cfg.RateBurst
	overflow := rate.NewLimiter(rps, burst)
	var (
		mu          sync.Mutex
		limiters    = make(map[[sha256.Size]byte]entry)
		nextCleanup time.Time
	)
	get := func(key [sha256.Size]byte) *rate.Limiter {
		mu.Lock()
		defer mu.Unlock()
		now := time.Now()
		if !now.Before(nextCleanup) {
			for key, client := range limiters {
				if now.Sub(client.lastSeen) >= rateClientIdle && client.limiter.TokensAt(now) >= float64(burst) {
					delete(limiters, key)
				}
			}
			nextCleanup = now.Add(rateCleanupPeriod)
		}
		client, exists := limiters[key]
		if !exists {
			if len(limiters) >= rateClientCapacity {
				return overflow
			}
			client.limiter = rate.NewLimiter(rps, burst)
		}
		client.lastSeen = now
		limiters[key] = client
		return client.limiter
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := tokenFrom(r)
		if key == "" {
			if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
				key = host
			} else {
				key = r.RemoteAddr
			}
			key = "ip:" + key
		} else {
			key = "token:" + key
		}
		limiter := get(sha256.Sum256([]byte(key)))
		if !limiter.Allow() {
			if rps > 0 && burst > 0 {
				delay := math.Max(1, math.Ceil((1-limiter.Tokens())/float64(rps)))
				w.Header().Set("Retry-After", strconv.FormatFloat(delay, 'f', 0, 64))
			}
			writeJSON(w, http.StatusTooManyRequests,
				errBody(i18n.Negotiate(r.Header.Get("Accept-Language")), "rate_limited"))
			return
		}
		next.ServeHTTP(w, r)
	})
}
