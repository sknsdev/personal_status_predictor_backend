package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"psp/internal/astro"
	"psp/internal/config"
	"psp/internal/i18n"
	"psp/internal/model"
	"psp/internal/oauth"
	"psp/internal/store"
)

// auth_handlers.go — email/пароль и OAuth: регистрация, вход, смена пароля,
// привязка/отвязка провайдеров, flow start → callback → poll.
//
// Контракт: docs/auth-contract.md (разделы 4–7). Хендлеры работают через
// узкий интерфейс authStore, поэтому poll/HTML/валидаторы тестируются без БД.

// authStore — методы store, нужные auth-хендлерам.
type authStore interface {
	GetUser(ctx context.Context, id int64) (*model.User, error)
	GetUserByToken(ctx context.Context, token string) (*model.User, error)
	GetUserByEmail(ctx context.Context, email string) (*model.User, error)
	CreateUserWithAuth(ctx context.Context, email, passwordHash, name string, lat, lon *float64, tz, locale string, birthDate *string, sunSign string) (*model.User, error)
	UpdatePasswordHash(ctx context.Context, id int64, hash string) (*model.User, error)
	CreateOAuthFlow(ctx context.Context, f store.OAuthFlow) error
	GetOAuthFlowByState(ctx context.Context, state string) (*store.OAuthFlow, error)
	GetOAuthFlowByPollToken(ctx context.Context, pollToken string) (*store.OAuthFlow, error)
	UpdateOAuthFlow(ctx context.Context, state, status string, resultUserID *int64, errorCode string) error
	DeleteExpiredOAuthFlows(ctx context.Context) error
	DeleteOAuthFlow(ctx context.Context, state string) error
	GetOAuthLink(ctx context.Context, provider, providerUserID string) (int64, string, error)
	LinkOAuth(ctx context.Context, userID int64, provider, providerUserID, email string) error
	UnlinkOAuth(ctx context.Context, userID int64, provider string) error
	GetUserByOAuth(ctx context.Context, provider, providerUserID string) (*model.User, error)
	GetOAuthProviders(ctx context.Context, userID int64) ([]string, error)
	// admin-эндпоинты (admin_users.go): info/create/patch/password/rating-ы.
	Ping(ctx context.Context) error
	UpdateUserAdmin(ctx context.Context, id int64, patch store.AdminUserPatch) (*model.User, error)
	UpsertRating(ctx context.Context, userID int64, value int, note string, ratedAt time.Time, ratedFor, tz string) (*model.Rating, error)
	DeleteRating(ctx context.Context, userID, ratingID int64) error
	ListUserStats(ctx context.Context) ([]store.UserStat, error)
	UserStatByID(ctx context.Context, id int64) (*store.UserStat, error)
	SetNotify(ctx context.Context, id int64, hour *int, webhook *string) error
}

// authStore возвращает хранилище для auth-хендлеров (в тестах — фейк).
func (s *Server) authStore() authStore {
	if s.auth != nil {
		return s.auth
	}
	return s.store
}

// oauthService возвращает настроенный набор OAuth-провайдеров.
func (s *Server) oauthService() *oauth.Service {
	if s.oauth != nil {
		return s.oauth
	}
	return newOAuthService(s.cfg)
}

// OAuthEnabledProviders возвращает id включённых OAuth-провайдеров — для
// стартового лога (только имена, без client_id/secret).
func (s *Server) OAuthEnabledProviders() []string {
	if s.oauth == nil {
		return nil
	}
	return s.oauth.EnabledIDs()
}

// newOAuthService собирает провайдеров из конфигурации.
func newOAuthService(cfg config.Config) *oauth.Service {
	return oauth.NewService(oauth.ServiceOptions{
		PublicURL:          cfg.PublicURL,
		HTTPTimeout:        cfg.HTTPTimeout,
		YandexClientID:     cfg.YandexClientID,
		YandexClientSecret: cfg.YandexClientSecret,
		VKClientID:         cfg.VKClientID,
		VKClientSecret:     cfg.VKClientSecret,
		GoogleClientID:     cfg.GoogleClientID,
		GoogleClientSecret: cfg.GoogleClientSecret,
	})
}

const (
	maxEmailLen    = 254
	minPasswordLen = 8
	maxPasswordLen = 72
	bcryptCost     = 10
	// dummyPasswordHash — валидный bcrypt-хеш (cost 10) для фиктивного
	// сравнения при входе с несуществующим email: время ответа не должно
	// выдавать, зарегистрирован ли аккаунт. Хеш от случайной строки.
	dummyPasswordHash = "$2a$10$TSBgZdgw4eBqT8w5MqNYfOZ29ylQ.1Lno9tj/b6jjSJP9or9Ny9f6"
)

// --- чистые валидаторы (тестируются без БД) ---

// normalizeEmail — каноническая форма email: trim + lower.
func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// validEmail — базовая проверка email: длина ≤ 254, ровно один '@',
// непустые local/domain, домен с точкой, без пробелов/управляющих символов.
func validEmail(email string) bool {
	email = normalizeEmail(email)
	if email == "" || len(email) > maxEmailLen {
		return false
	}
	for _, r := range email {
		if r <= 0x20 || r == 0x7f {
			return false
		}
	}
	at := strings.IndexByte(email, '@')
	if at <= 0 || at != strings.LastIndexByte(email, '@') {
		return false
	}
	local, domain := email[:at], email[at+1:]
	if len(local) > 64 || domain == "" || len(domain) > 253 {
		return false
	}
	if strings.HasPrefix(local, ".") || strings.HasSuffix(local, ".") || strings.Contains(local, "..") {
		return false
	}
	if !strings.Contains(domain, ".") || strings.HasPrefix(domain, ".") ||
		strings.HasSuffix(domain, ".") || strings.Contains(domain, "..") {
		return false
	}
	return true
}

// passwordError — код ошибки валидации пароля или "" если пароль корректен.
// Длина считается в байтах UTF-8 (требование bcrypt: 8..72 байта).
func passwordError(pw string) string {
	if len(pw) < minPasswordLen {
		return "password_too_short"
	}
	if len(pw) > maxPasswordLen {
		return "password_too_long"
	}
	return ""
}

// emailLocalPart — часть email до '@' (используется как имя по умолчанию).
func emailLocalPart(email string) string {
	email = normalizeEmail(email)
	if i := strings.IndexByte(email, '@'); i > 0 {
		return email[:i]
	}
	return email
}

// requestLocale — язык запроса: явное поле (locale) или Accept-Language;
// нормализуется через i18n.Get / i18n.Negotiate.
func requestLocale(r *http.Request, explicit string) string {
	if strings.TrimSpace(explicit) != "" {
		return i18n.Get(explicit).Language
	}
	return i18n.Negotiate(r.Header.Get("Accept-Language"))
}

// failLocale — ошибка на выбранном языке запроса; ?lang= по-прежнему
// имеет приоритет (см. langOf).
func (s *Server) failLocale(w http.ResponseWriter, r *http.Request, locale string, status int, code string) {
	writeJSON(w, status, errBody(s.langOf(r, &model.User{Locale: locale}), code))
}

// --- GET /api/v1/auth/providers ---

func (s *Server) authProviders(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"providers": s.oauthService().Infos()})
}

// --- POST /api/v1/auth/register ---

func (s *Server) authRegister(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email     string   `json:"email"`
		Password  string   `json:"password"`
		Name      string   `json:"name"`
		Locale    string   `json:"locale"`
		Latitude  *float64 `json:"latitude"`
		Longitude *float64 `json:"longitude"`
		BirthDate *string  `json:"birth_date"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_json")
		return
	}
	locale := requestLocale(r, req.Locale)

	email := normalizeEmail(req.Email)
	if !validEmail(email) {
		s.failLocale(w, r, locale, http.StatusBadRequest, "email_invalid")
		return
	}
	if code := passwordError(req.Password); code != "" {
		s.failLocale(w, r, locale, http.StatusBadRequest, code)
		return
	}
	// Координаты — только парой.
	if (req.Latitude == nil) != (req.Longitude == nil) {
		s.failLocale(w, r, locale, http.StatusBadRequest, "invalid_coords")
		return
	}
	var lat, lon *float64
	if req.Latitude != nil {
		if !validCoords(*req.Latitude, *req.Longitude) {
			s.failLocale(w, r, locale, http.StatusBadRequest, "invalid_coords")
			return
		}
		lat, lon = req.Latitude, req.Longitude
	}
	birthDate, sunSign, ok := s.resolveBirthDate(w, r, req.BirthDate)
	if !ok {
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = emailLocalPart(email)
	}
	tz := "UTC"
	if lat != nil && s.agg != nil {
		tz = s.agg.TimezoneAt(r.Context(), *lat, *lon)
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcryptCost)
	if err != nil {
		s.failLocale(w, r, locale, http.StatusInternalServerError, "internal")
		return
	}
	u, err := s.authStore().CreateUserWithAuth(r.Context(), email, string(hash), name, lat, lon, tz, locale, birthDate, sunSign)
	if err != nil {
		if errors.Is(err, store.ErrEmailTaken) {
			s.failLocale(w, r, locale, http.StatusConflict, "email_taken")
			return
		}
		s.failLocale(w, r, locale, http.StatusInternalServerError, "internal")
		return
	}
	writeJSON(w, http.StatusCreated, u)
}

// --- POST /api/v1/auth/login ---

func (s *Server) authLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_json")
		return
	}
	email := normalizeEmail(req.Email)
	user, err := s.authStore().GetUserByEmail(r.Context(), email)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	// Фиктивное сравнение: для несуществующего email и пользователя без
	// пароля всё равно тратим bcrypt, чтобы время ответа не выдавало наличие
	// аккаунта.
	hash := dummyPasswordHash
	if user != nil && user.PasswordHash != "" {
		hash = user.PasswordHash
	}
	match := bcrypt.CompareHashAndPassword([]byte(hash), []byte(req.Password)) == nil
	if user == nil || user.PasswordHash == "" || !match {
		// Не используем локаль пользователя: ответ не должен отличаться
		// для существующего и несуществующего email.
		s.fail(w, r, http.StatusUnauthorized, "invalid_credentials")
		return
	}
	writeJSON(w, http.StatusOK, user)
}

// --- POST /api/v1/users/{id}/password ---

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	u, ok := s.authPrimaryUser(w, r, id)
	if !ok {
		return
	}
	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		s.failUser(w, r, u, http.StatusBadRequest, "invalid_json")
		return
	}
	if u.HasPassword {
		if req.CurrentPassword == "" ||
			bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(req.CurrentPassword)) != nil {
			s.failUser(w, r, u, http.StatusBadRequest, "invalid_current_password")
			return
		}
	}
	if req.NewPassword == "" {
		s.failUser(w, r, u, http.StatusBadRequest, "password_required")
		return
	}
	if code := passwordError(req.NewPassword); code != "" {
		s.failUser(w, r, u, http.StatusBadRequest, code)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), bcryptCost)
	if err != nil {
		s.failUser(w, r, u, http.StatusInternalServerError, "internal")
		return
	}
	nu, err := s.authStore().UpdatePasswordHash(r.Context(), id, string(hash))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.failUser(w, r, u, http.StatusNotFound, "user_not_found")
			return
		}
		s.failUser(w, r, u, http.StatusInternalServerError, "internal")
		return
	}
	writeJSON(w, http.StatusOK, hideToken(nu))
}

// --- POST /api/v1/users/{id}/oauth/{provider}/unlink ---

func (s *Server) unlinkOAuth(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	u, ok := s.authPrimaryUser(w, r, id)
	if !ok {
		return
	}
	provider := r.PathValue("provider")
	if !oauth.Known(provider) {
		s.failUser(w, r, u, http.StatusBadRequest, "oauth_provider_unknown")
		return
	}
	if err := s.authStore().UnlinkOAuth(r.Context(), id, provider); err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			s.failUser(w, r, u, http.StatusNotFound, "oauth_not_linked")
		case errors.Is(err, store.ErrOAuthLastMethod):
			s.failUser(w, r, u, http.StatusBadRequest, "oauth_unlink_last_method")
		default:
			s.failUser(w, r, u, http.StatusInternalServerError, "internal")
		}
		return
	}
	nu, err := s.authStore().GetUser(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.failUser(w, r, u, http.StatusNotFound, "user_not_found")
			return
		}
		s.failUser(w, r, u, http.StatusInternalServerError, "internal")
		return
	}
	writeJSON(w, http.StatusOK, hideToken(nu))
}

// --- POST /api/v1/auth/oauth/{provider}/start ---

func (s *Server) oauthStart(w http.ResponseWriter, r *http.Request) {
	provider := r.PathValue("provider")
	svc := s.oauthService()
	p := svc.Provider(provider)
	if p == nil {
		s.fail(w, r, http.StatusBadRequest, "oauth_provider_unknown")
		return
	}
	if !p.Enabled() {
		s.fail(w, r, http.StatusBadRequest, "oauth_provider_disabled")
		return
	}

	var req struct {
		Mode   string `json:"mode"`
		Locale string `json:"locale"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			s.fail(w, r, http.StatusBadRequest, "invalid_json")
			return
		}
	}
	// Режим по умолчанию — login; всё, что не "link", трактуем как login.
	mode := "login"
	if strings.EqualFold(strings.TrimSpace(req.Mode), "link") {
		mode = "link"
	}
	locale := requestLocale(r, req.Locale)

	var linkUserID *int64
	if mode == "link" {
		token := tokenFrom(r)
		if token == "" {
			s.failLocale(w, r, locale, http.StatusUnauthorized, "auth_required")
			return
		}
		u, err := s.authStore().GetUserByToken(r.Context(), token)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				s.failLocale(w, r, locale, http.StatusUnauthorized, "auth_required")
				return
			}
			s.failLocale(w, r, locale, http.StatusInternalServerError, "internal")
			return
		}
		if subtle.ConstantTimeCompare([]byte(token), []byte(u.ApiToken)) != 1 {
			s.failLocale(w, r, locale, http.StatusForbidden, "forbidden")
			return
		}
		id := u.ID
		linkUserID = &id
	}

	state, err := oauth.GenerateState()
	if err != nil {
		s.failLocale(w, r, locale, http.StatusInternalServerError, "internal")
		return
	}
	pollToken, err := oauth.GeneratePollToken()
	if err != nil {
		s.failLocale(w, r, locale, http.StatusInternalServerError, "internal")
		return
	}
	codeVerifier := ""
	codeChallenge := ""
	if provider == oauth.ProviderVK {
		codeVerifier, codeChallenge, err = oauth.NewPKCE()
		if err != nil {
			s.failLocale(w, r, locale, http.StatusInternalServerError, "internal")
			return
		}
	}
	// Уборка просроченных flow — чтобы таблица не росла; ошибка не критична.
	_ = s.authStore().DeleteExpiredOAuthFlows(r.Context())
	now := time.Now().UTC()
	err = s.authStore().CreateOAuthFlow(r.Context(), store.OAuthFlow{
		State:         state,
		PollTokenHash: oauth.HashPollToken(pollToken),
		Provider:      provider,
		Mode:          mode,
		LinkUserID:    linkUserID,
		Locale:        locale,
		CodeVerifier:  codeVerifier,
		Status:        "pending",
		CreatedAt:     now,
		ExpiresAt:     now.Add(oauth.FlowTTL),
	})
	if err != nil {
		s.failLocale(w, r, locale, http.StatusInternalServerError, "internal")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"provider":   provider,
		"auth_url":   p.AuthorizeURL(state, codeChallenge, locale),
		"poll_token": pollToken,
		"expires_in": int(oauth.FlowTTL / time.Second),
	})
}

// oauthFlowError — зафиксировать ошибку flow и отдать HTML 400.
func (s *Server) oauthFlowError(w http.ResponseWriter, r *http.Request, flow *store.OAuthFlow, code string) {
	_ = s.authStore().UpdateOAuthFlow(r.Context(), flow.State, "error", nil, code)
	lang := s.langOf(r, &model.User{Locale: flow.Locale})
	writeHTML(w, http.StatusBadRequest, oauthResultHTML(lang, false, code))
}

// --- GET /api/v1/auth/oauth/{provider}/callback ---

func (s *Server) oauthCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	state := q.Get("state")
	flow, err := s.authStore().GetOAuthFlowByState(r.Context(), state)
	if err != nil {
		lang := s.langOf(r, nil)
		if errors.Is(err, store.ErrNotFound) {
			writeHTML(w, http.StatusBadRequest, oauthResultHTML(lang, false, "oauth_state_invalid"))
			return
		}
		writeHTML(w, http.StatusBadRequest, oauthResultHTML(lang, false, "internal"))
		return
	}
	lang := s.langOf(r, &model.User{Locale: flow.Locale})

	// Повторный заход по уже завершённому flow (например, обновление
	// страницы): code уже использован, поэтому не обмениваем его заново.
	if !time.Now().Before(flow.ExpiresAt) {
		_ = s.authStore().UpdateOAuthFlow(r.Context(), flow.State, "error", nil, "oauth_expired")
		writeHTML(w, http.StatusBadRequest, oauthResultHTML(lang, false, "oauth_expired"))
		return
	}
	switch flow.Status {
	case "authorized":
		writeHTML(w, http.StatusOK, oauthResultHTML(lang, true, ""))
		return
	case "error":
		code := flow.ErrorCode
		if code == "" {
			code = "oauth_exchange_failed"
		}
		writeHTML(w, http.StatusBadRequest, oauthResultHTML(lang, false, code))
		return
	}
	// Ошибка от провайдера: пользователь отказал в доступе.
	if q.Get("error") != "" {
		s.oauthFlowError(w, r, flow, "oauth_denied")
		return
	}
	provider := flow.Provider
	svc := s.oauthService()
	p := svc.Provider(provider)
	if p == nil {
		s.oauthFlowError(w, r, flow, "oauth_provider_unknown")
		return
	}
	if !p.Enabled() {
		s.oauthFlowError(w, r, flow, "oauth_provider_disabled")
		return
	}
	code := q.Get("code")
	if code == "" {
		s.oauthFlowError(w, r, flow, "oauth_exchange_failed")
		return
	}
	deviceID := q.Get("device_id")
	if provider == oauth.ProviderVK && deviceID == "" {
		// VK ID не отдаст токен без device_id из callback'а.
		s.oauthFlowError(w, r, flow, "oauth_exchange_failed")
		return
	}

	ex, err := p.Exchange(r.Context(), code, flow.CodeVerifier, deviceID, flow.State)
	if err != nil {
		if errors.Is(err, oauth.ErrState) {
			s.oauthFlowError(w, r, flow, "oauth_state_invalid")
			return
		}
		s.oauthFlowError(w, r, flow, "oauth_exchange_failed")
		return
	}
	profile, err := p.FetchProfile(r.Context(), ex.AccessToken)
	if err != nil {
		s.oauthFlowError(w, r, flow, "oauth_profile_failed")
		return
	}
	providerUserID := profile.ProviderUserID
	if providerUserID == "" {
		providerUserID = ex.UserID
	}
	if providerUserID == "" {
		s.oauthFlowError(w, r, flow, "oauth_profile_failed")
		return
	}
	email := normalizeEmail(profile.Email)

	user, flowErr := s.resolveOAuthUser(r.Context(), flow, provider, providerUserID, email, profile)
	if flowErr != "" {
		s.oauthFlowError(w, r, flow, flowErr)
		return
	}
	if err := s.authStore().UpdateOAuthFlow(r.Context(), flow.State, "authorized", &user.ID, ""); err != nil {
		writeHTML(w, http.StatusBadRequest, oauthResultHTML(lang, false, "internal"))
		return
	}
	writeHTML(w, http.StatusOK, oauthResultHTML(lang, true, ""))
}

// resolveOAuthUser находит/создаёт пользователя для успешного OAuth-callback'а
// и привязывает провайдер-аккаунт. Возвращает код flow-ошибки или "".
func (s *Server) resolveOAuthUser(ctx context.Context, flow *store.OAuthFlow, provider, providerUserID, email string, profile *oauth.Profile) (*model.User, string) {
	st := s.authStore()

	// 1. Провайдер-аккаунт уже привязан — входим под этим пользователем
	// (в обоих режимах: login и link).
	if u, err := st.GetUserByOAuth(ctx, provider, providerUserID); err == nil {
		if flow.Mode == "link" && flow.LinkUserID != nil && u.ID != *flow.LinkUserID {
			return nil, "oauth_already_linked"
		}
		return u, ""
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, "internal"
	}

	// 2. Режим привязки: привязываем к пользователю из flow.
	if flow.Mode == "link" {
		if flow.LinkUserID == nil {
			return nil, "oauth_already_linked"
		}
		if err := st.LinkOAuth(ctx, *flow.LinkUserID, provider, providerUserID, email); err != nil {
			switch {
			case errors.Is(err, store.ErrOAuthAlreadyLinked):
				return nil, "oauth_already_linked"
			case errors.Is(err, store.ErrNotFound):
				// Пользователь из flow исчез (удалён) — завершить привязку нельзя.
				return nil, "oauth_already_linked"
			default:
				return nil, "internal"
			}
		}
		u, err := st.GetUser(ctx, *flow.LinkUserID)
		if err != nil {
			return nil, "internal"
		}
		return u, ""
	}

	// 3. Режим входа: email провайдера совпал с email существующего
	// пользователя — авто-привязка и вход.
	if email != "" {
		if u, err := st.GetUserByEmail(ctx, email); err == nil {
			if err := st.LinkOAuth(ctx, u.ID, provider, providerUserID, email); err != nil {
				if errors.Is(err, store.ErrOAuthAlreadyLinked) {
					return nil, "oauth_already_linked"
				}
				return nil, "internal"
			}
			return u, ""
		} else if !errors.Is(err, store.ErrNotFound) {
			return nil, "internal"
		}
	}

	// 4. Новый пользователь: локация не задана, пароль не задан.
	name := strings.TrimSpace(profile.Name)
	if name == "" && email != "" {
		name = emailLocalPart(email)
	}
	if name == "" {
		name = "User"
	}
	var birthDate *string
	sunSign := ""
	if bd := strings.TrimSpace(profile.Birthday); bd != "" {
		if sign, err := astro.SunSignAt(bd); err == nil {
			birthDate, sunSign = &bd, sign
		}
	}
	locale := flow.Locale
	if locale == "" {
		locale = i18n.Default
	}
	u, err := st.CreateUserWithAuth(ctx, email, "", name, nil, nil, "UTC", locale, birthDate, sunSign)
	if err != nil {
		if errors.Is(err, store.ErrEmailTaken) {
			// Гонка: пользователь с таким email появился между проверкой и
			// вставкой (регистрация или параллельный OAuth). Перечитываем
			// и привязываем провайдера к нему.
			existing, gerr := st.GetUserByEmail(ctx, email)
			if gerr != nil {
				return nil, "internal"
			}
			if lerr := st.LinkOAuth(ctx, existing.ID, provider, providerUserID, email); lerr != nil {
				if errors.Is(lerr, store.ErrOAuthAlreadyLinked) {
					// Параллельный callback уже привязал этот провайдер-аккаунт.
					if owner, oerr := st.GetUserByOAuth(ctx, provider, providerUserID); oerr == nil {
						return owner, ""
					}
					return nil, "oauth_already_linked"
				}
				return nil, "internal"
			}
			return existing, ""
		}
		return nil, "internal"
	}
	if err := st.LinkOAuth(ctx, u.ID, provider, providerUserID, email); err != nil {
		if errors.Is(err, store.ErrOAuthAlreadyLinked) {
			// Гонка: параллельный callback успел привязать этот провайдер-аккаунт.
			// Созданный «осиротевший» пользователь без привязки и пароля
			// бесполезен, но удалять его здесь нечем — просто входим под
			// владельцем привязки.
			if owner, oerr := st.GetUserByOAuth(ctx, provider, providerUserID); oerr == nil {
				return owner, ""
			}
			return nil, "oauth_already_linked"
		}
		return nil, "internal"
	}
	return u, ""
}

// --- POST /api/v1/auth/oauth/poll ---

type pollState int

const (
	pollPending pollState = iota
	pollAuthorized
	pollError
	pollExpired
)

// pollFlowState — решение по flow на момент now (чистая функция).
func pollFlowState(f *store.OAuthFlow, now time.Time) pollState {
	if now.After(f.ExpiresAt) {
		return pollExpired
	}
	switch f.Status {
	case "authorized":
		return pollAuthorized
	case "error":
		return pollError
	default:
		return pollPending
	}
}

// pollResponse — ответ poll: поля пользователя + status=authorized.
type pollResponse struct {
	*model.User
	Status string `json:"status"`
}

func (s *Server) oauthPoll(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PollToken string `json:"poll_token"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_json")
		return
	}
	flow, err := s.authStore().GetOAuthFlowByPollToken(r.Context(), req.PollToken)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.fail(w, r, http.StatusNotFound, "oauth_flow_not_found")
			return
		}
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	lang := s.langOf(r, &model.User{Locale: flow.Locale})
	switch pollFlowState(flow, time.Now()) {
	case pollExpired:
		// Просроченный flow больше не нужен — удаляем, чтобы не копился.
		_ = s.authStore().DeleteOAuthFlow(r.Context(), flow.State)
		writeJSON(w, http.StatusGone, errBody(lang, "oauth_expired"))
		return
	case pollPending:
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "pending"})
		return
	case pollError:
		code := flow.ErrorCode
		if code == "" {
			code = "oauth_exchange_failed"
		}
		writeJSON(w, http.StatusBadRequest, errBody(lang, code))
		return
	}
	// authorized
	if flow.ResultUserID == nil {
		writeJSON(w, http.StatusBadRequest, errBody(lang, "oauth_exchange_failed"))
		return
	}
	u, err := s.authStore().GetUser(r.Context(), *flow.ResultUserID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeJSON(w, http.StatusNotFound, errBody(lang, "oauth_flow_not_found"))
			return
		}
		writeJSON(w, http.StatusInternalServerError, errBody(lang, "internal"))
		return
	}
	writeJSON(w, http.StatusOK, pollResponse{User: u, Status: "authorized"})
}
