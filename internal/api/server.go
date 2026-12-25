package api

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"time"

	"psp/internal/cache"
	"psp/internal/config"
	"psp/internal/i18n"
	"psp/internal/metrics"
	"psp/internal/oauth"
	"psp/internal/source"
	"psp/internal/store"
)

// Server — HTTP-слой: роутинг, локализация ответов, снапшотинг.
type Server struct {
	featureCache historyCache
	store        *store.Store
	agg          *source.Aggregator
	cfg          config.Config
	dbHealth     *cache.TTL[bool]
	// auth — то же хранилище, что store, но через узкий интерфейс: auth-хендлеры
	// тестируются без PostgreSQL. oauth — настроенные провайдеры (из cfg).
	auth  authStore
	oauth *oauth.Service

	// rollupMark — водяной знак дневного rollup: снапшоты старше уже
	// свернуты в day_conditions. Нулевое значение = истории ещё нет,
	// первый проход делает backfill всего (см. rollup.go).
	rollupMu   sync.Mutex
	rollupMark time.Time

	// mlCache — личные остаточные модели по пользователям (TTL 5 мин,
	// см. personal_ml.go). Пересборка после новой оценки — через TTL.
	mlMu    sync.Mutex
	mlCache map[int64]mlEntry
}

func New(st *store.Store, agg *source.Aggregator, cfg config.Config) *Server {
	return &Server{store: st, agg: agg, cfg: cfg, auth: st, oauth: newOAuthService(cfg), dbHealth: cache.New[bool](5 * time.Second)}
}

// Routes собирает роутер (Go 1.22+ pattern mux) + middleware.
// Порядок цепочки: panic-защита → лог+метрики → CORS → rate limit → роуты.
func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.health)
	mux.Handle("GET /metrics", metrics.Handler())
	mux.HandleFunc("GET /openapi.yaml", s.openapiHandler)
	mux.HandleFunc("GET /docs", s.docsHandler)
	mux.HandleFunc("GET /api/v1/i18n", s.i18nCatalog)
	mux.HandleFunc("GET /api/v1/config", s.clientConfig)
	mux.HandleFunc("POST /api/v1/users", s.createUser)
	// Аутентификация: email/пароль и OAuth (docs/auth-contract.md).
	mux.HandleFunc("GET /api/v1/auth/providers", s.authProviders)
	mux.HandleFunc("POST /api/v1/auth/register", s.authRegister)
	mux.HandleFunc("POST /api/v1/auth/login", s.authLogin)
	mux.HandleFunc("POST /api/v1/auth/oauth/poll", s.oauthPoll)
	mux.HandleFunc("POST /api/v1/auth/oauth/{provider}/start", s.oauthStart)
	mux.HandleFunc("GET /api/v1/auth/oauth/{provider}/callback", s.oauthCallback)
	mux.HandleFunc("GET /api/v1/users/{id}", s.getUser)
	mux.HandleFunc("PATCH /api/v1/users/{id}", s.patchUser)
	mux.HandleFunc("POST /api/v1/users/{id}/token/reset", s.resetToken)
	mux.HandleFunc("POST /api/v1/users/{id}/password", s.changePassword)
	mux.HandleFunc("POST /api/v1/users/{id}/oauth/{provider}/unlink", s.unlinkOAuth)
	mux.HandleFunc("GET /api/v1/users/{id}/telegram", s.telegramStatus)
	mux.HandleFunc("POST /api/v1/users/{id}/telegram/link-code", s.telegramLinkCode)
	mux.HandleFunc("POST /api/v1/users/{id}/telegram/unlink", s.telegramUnlink)
	mux.HandleFunc("POST /api/v1/telegram/redeem", s.telegramRedeem)
	mux.HandleFunc("GET /api/v1/users/{id}/history", s.history)
	mux.HandleFunc("GET /api/v1/users/{id}/feature-history", s.featureHistory)
	mux.HandleFunc("GET /api/v1/users/{id}/sensitivity-profile", s.sensitivityProfile)
	mux.HandleFunc("GET /api/v1/users/{id}/symptoms", s.healthDiary)
	mux.HandleFunc("PUT /api/v1/users/{id}/symptoms/{date}", s.healthDiary)
	mux.HandleFunc("DELETE /api/v1/users/{id}/symptoms/{date}", s.healthDiary)
	mux.HandleFunc("DELETE /api/v1/users/{id}/symptoms", s.healthDiary)
	mux.HandleFunc("GET /api/v1/users/{id}/triggers", s.healthDiary)
	mux.HandleFunc("GET /api/v1/users/{id}/health-insights", s.healthDiary)
	mux.HandleFunc("POST /api/v1/users/{id}/ratings", s.postRating)
	mux.HandleFunc("GET /api/v1/users/{id}/ratings", s.listRatings)
	mux.HandleFunc("GET /api/v1/users/{id}/forecast", s.forecast)
	mux.HandleFunc("GET /api/v1/users/{id}/profile", s.profile)
	mux.HandleFunc("GET /api/v1/users/{id}/export", s.export)
	mux.HandleFunc("POST /api/v1/users/{id}/notify", s.setNotify)
	mux.HandleFunc("POST /api/v1/users/{id}/backfill", s.backfill)
	mux.HandleFunc("GET /api/v1/conditions", s.conditions)
	mux.HandleFunc("GET /api/v1/day-index", s.dayIndex)
	mux.HandleFunc("GET /api/v1/planning-windows", s.planningWindows)
	mux.HandleFunc("GET /api/v1/horoscope", s.horoscope)
	// админ-API — только при непустом PSP_ADMIN_TOKEN
	if s.cfg.AdminToken != "" {
		mux.HandleFunc("GET /api/v1/admin/info", s.adminInfo)
		mux.HandleFunc("GET /api/v1/admin/stats", s.adminStats)
		mux.HandleFunc("GET /api/v1/admin/users", s.adminUsers)
		mux.HandleFunc("POST /api/v1/admin/users", s.adminCreateUser)
		mux.HandleFunc("POST /api/v1/admin/snapshot", s.adminSnapshot)
		mux.HandleFunc("POST /api/v1/admin/prune", s.adminPrune)
		mux.HandleFunc("GET /api/v1/admin/users/{id}", s.adminUser)
		mux.HandleFunc("PATCH /api/v1/admin/users/{id}", s.adminPatchUser)
		mux.HandleFunc("DELETE /api/v1/admin/users/{id}", s.adminDeleteUser)
		mux.HandleFunc("POST /api/v1/admin/users/{id}/token/reset", s.adminResetToken)
		mux.HandleFunc("POST /api/v1/admin/users/{id}/password", s.adminSetPassword)
		mux.HandleFunc("POST /api/v1/admin/users/{id}/oauth/{provider}/unlink", s.adminUnlinkOAuth)
		mux.HandleFunc("POST /api/v1/admin/users/{id}/ratings", s.adminCreateRating)
		mux.HandleFunc("DELETE /api/v1/admin/users/{id}/ratings/{ratingID}", s.adminDeleteRating)
		mux.HandleFunc("POST /api/v1/admin/users/{id}/notify", s.adminNotify)
		mux.HandleFunc("POST /api/v1/admin/users/{id}/backfill", s.adminBackfill)
		mux.HandleFunc("POST /api/v1/admin/users/{id}/snapshot", s.adminUserSnapshot)
		mux.HandleFunc("GET /api/v1/admin/users/{id}/conditions", s.adminUserConditions)
		mux.HandleFunc("GET /api/v1/admin/users/{id}/ratings", s.adminUserRatings)
		mux.HandleFunc("GET /api/v1/admin/users/{id}/history", s.adminUserHistory)
		mux.HandleFunc("GET /api/v1/admin/users/{id}/forecast", s.adminUserForecast)
	}
	return recoverMW(logMW(corsMW(s.rateMW(mux))))
}

// ---- middleware ----

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

// routeLabel — путь для метрик: числовые сегменты схлопываются в {id},
// чтобы /users/1 и /users/42 попадали в один счётчик.
var routeNum = regexp.MustCompile(`/\d+`)

func routeLabel(path string) string { return routeNum.ReplaceAllString(path, "/{id}") }

func logMW(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		d := time.Since(start)
		metrics.ObserveRequest(routeLabel(r.URL.Path), r.Method, sw.status, d)
		if r.URL.Path == "/healthz" && sw.status == http.StatusOK {
			return
		}
		log.Printf("%s %s -> %d (%s)", r.Method, r.URL.RequestURI(), sw.status, d.Round(time.Millisecond))
	})
}

func recoverMW(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("panic: %v", rec)
				writeJSON(w, http.StatusInternalServerError, errBody(i18n.Negotiate(r.Header.Get("Accept-Language")), "internal"))
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// ---- helpers ----

// health — liveness-проба: БД доступна. К внешним источникам не обращается.
func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	healthy, _ := s.dbHealth.GetOrFetch(r.Context(), "postgres", func(ctx context.Context) (bool, error) {
		probe, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		return s.store.Ping(probe) == nil, nil
	})
	if !healthy {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "degraded", "db": "unreachable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func pathID(r *http.Request) (int64, error) {
	return strconv.ParseInt(r.PathValue("id"), 10, 64)
}

func parseInt(s string) (int, error) { return strconv.Atoi(s) }

func validCoords(lat, lon float64) bool {
	return lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180
}
