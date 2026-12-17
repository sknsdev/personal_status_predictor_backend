package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"psp/internal/astro"
	"psp/internal/i18n"
	"psp/internal/model"
	"psp/internal/oauth"
	"psp/internal/store"
)

// admin_users.go — новые admin-эндпоинты (docs/admin-upgrade-contract.md §1):
//
//	GET    /api/v1/admin/info
//	POST   /api/v1/admin/users
//	PATCH  /api/v1/admin/users/{id}
//	POST   /api/v1/admin/users/{id}/password
//	POST   /api/v1/admin/users/{id}/oauth/{provider}/unlink
//	POST   /api/v1/admin/users/{id}/ratings
//	DELETE /api/v1/admin/users/{id}/ratings/{ratingID}
//
// Все — под adminAuth (X-Admin-Token / Bearer); ответы create/patch/password/
// unlink/rating — «голые» объекты (как у существующих /users-эндпоинтов).
// Хранилище — через authStore: в проде это *store.Store, в тестах — fake.

// ---------- admin-представление пользователя (§3 контракта) ----------

// adminUserView — пользователь для админки: без api_token (он виден только
// в ответе create и token/reset), oauth_providers — всегда массив, добавлены
// email/location_set/has_password. latitude/longitude — null, если локация
// не задана (LocationSet=false).
type adminUserView struct {
	ID             int64     `json:"id"`
	Name           string    `json:"name"`
	Email          string    `json:"email,omitempty"`
	Latitude       *float64  `json:"latitude"`
	Longitude      *float64  `json:"longitude"`
	Timezone       string    `json:"timezone"`
	Locale         string    `json:"locale"`
	LocationSet    bool      `json:"location_set"`
	BirthDate      *string   `json:"birth_date,omitempty"`
	SunSign        string    `json:"sun_sign,omitempty"`
	NotifyHour     *int      `json:"notify_hour,omitempty"`
	WebhookURL     *string   `json:"webhook_url,omitempty"`
	HasPassword    bool      `json:"has_password"`
	OAuthProviders []string  `json:"oauth_providers"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// adminUserStatView — adminUserView + агрегаты для списка/карточки
// (GET /admin/users, GET /admin/users/{id}).
type adminUserStatView struct {
	adminUserView
	RatingsCount      int64      `json:"ratings_count"`
	LastObservationAt *time.Time `json:"last_observation_at"`
	LastRatingAt      *time.Time `json:"last_rating_at"`
}

// adminCreatedUserView — ответ POST /admin/users: тот же объект + api_token
// один раз (как POST /users).
type adminCreatedUserView struct {
	adminUserView
	APIToken string `json:"api_token,omitempty"`
}

func newAdminUserView(u *model.User) adminUserView {
	v := adminUserView{
		ID:             u.ID,
		Name:           u.Name,
		Email:          u.Email,
		Timezone:       u.Timezone,
		Locale:         u.Locale,
		LocationSet:    u.LocationSet,
		BirthDate:      u.BirthDate,
		SunSign:        u.SunSign,
		NotifyHour:     u.NotifyHour,
		WebhookURL:     u.WebhookURL,
		HasPassword:    u.HasPassword,
		OAuthProviders: sortedProviders(u.OAuthProviders),
		CreatedAt:      u.CreatedAt,
		UpdatedAt:      u.UpdatedAt,
	}
	if u.LocationSet {
		lat, lon := u.Latitude, u.Longitude
		v.Latitude, v.Longitude = &lat, &lon
	}
	return v
}

func newAdminUserStatView(us *store.UserStat) adminUserStatView {
	return adminUserStatView{
		adminUserView:     newAdminUserView(&us.User),
		RatingsCount:      us.RatingsCount,
		LastObservationAt: us.LastObsAt,
		LastRatingAt:      us.LastRatingAt,
	}
}

// sortedProviders — копия списка провайдеров, всегда не nil ([] в JSON).
func sortedProviders(in []string) []string {
	out := make([]string, len(in))
	copy(out, in)
	sort.Strings(out)
	return out
}

// timezoneAt — IANA-зона по координатам (как в PATCH /users/{id}).
// В юнит-тестах без Aggregator'а — UTC.
func (s *Server) timezoneAt(ctx context.Context, lat, lon float64) string {
	if s.agg == nil {
		return "UTC"
	}
	return s.agg.TimezoneAt(ctx, lat, lon)
}

// ---------- GET /api/v1/admin/info ----------

// adminInfo — диагностика инстанса для страницы System: конфигурация
// (без секретов), включённые источники/OAuth и доступность БД.
func (s *Server) adminInfo(w http.ResponseWriter, r *http.Request) {
	if !s.adminAuth(w, r) {
		return
	}
	enabled := s.oauthService().EnabledIDs()
	if enabled == nil {
		enabled = []string{}
	}
	dbOK := s.authStore().Ping(r.Context()) == nil
	writeJSON(w, http.StatusOK, struct {
		Time             string   `json:"time"`
		PublicURL        string   `json:"public_url"`
		OAuthEnabled     []string `json:"oauth_enabled"`
		FirmsEnabled     bool     `json:"firms_enabled"`
		OpenAQEnabled    bool     `json:"openaq_enabled"`
		RetentionDays    int      `json:"retention_days"`
		BackfillMaxDays  int      `json:"backfill_max_days"`
		RateRPS          float64  `json:"rate_rps"`
		RateBurst        int      `json:"rate_burst"`
		ClimateYears     int      `json:"climate_years"`
		SnapshotInterval string   `json:"snapshot_interval"`
		SnapshotPoll     string   `json:"snapshot_poll"`
		SnapshotWorkers  int      `json:"snapshot_workers"`
		SeismicRadiusKm  float64  `json:"seismic_radius_km"`
		FireRadiusKm     float64  `json:"fire_radius_km"`
		FireLimit        int      `json:"fire_limit"`
		OpenAQRadiusM    int      `json:"openaq_radius_m"`
		DBOK             bool     `json:"db_ok"`
	}{
		Time:             time.Now().UTC().Format(time.RFC3339),
		PublicURL:        s.cfg.PublicURL,
		OAuthEnabled:     enabled,
		FirmsEnabled:     s.cfg.FIRMSKey != "",
		OpenAQEnabled:    s.cfg.OpenAQKey != "",
		RetentionDays:    s.cfg.RetentionDays,
		BackfillMaxDays:  s.cfg.BackfillMaxDays,
		RateRPS:          s.cfg.RateRPS,
		RateBurst:        s.cfg.RateBurst,
		ClimateYears:     s.cfg.ClimateYears,
		SnapshotInterval: s.cfg.SnapshotInterval.String(),
		SnapshotPoll:     s.cfg.SnapshotPoll.String(),
		SnapshotWorkers:  s.cfg.SnapshotWorkers,
		SeismicRadiusKm:  s.cfg.SeismicRadiusKm,
		FireRadiusKm:     s.cfg.FireRadiusKm,
		FireLimit:        s.cfg.FireLimit,
		OpenAQRadiusM:    s.cfg.OpenAQRadiusM,
		DBOK:             dbOK,
	})
}

// ---------- POST /api/v1/admin/users ----------

// adminCreateUser — создание пользователя админом. email+password — либо
// оба, либо ни одного; координаты — либо обе, либо ни одной. Email без
// пароля запрещён (password_required), пароль без email — email_required.
func (s *Server) adminCreateUser(w http.ResponseWriter, r *http.Request) {
	if !s.adminAuth(w, r) {
		return
	}
	var req struct {
		Name      string   `json:"name"`
		Latitude  *float64 `json:"latitude"`
		Longitude *float64 `json:"longitude"`
		Locale    string   `json:"locale"`
		BirthDate *string  `json:"birth_date"`
		Email     string   `json:"email"`
		Password  string   `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_json")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		s.fail(w, r, http.StatusBadRequest, "name_required")
		return
	}
	// Координаты: отсутствуют оба — локация не задаётся; иначе только парой.
	hasLat, hasLon := req.Latitude != nil, req.Longitude != nil
	if hasLat != hasLon {
		s.fail(w, r, http.StatusBadRequest, "invalid_coords")
		return
	}
	var lat, lon *float64
	if hasLat {
		if !validCoords(*req.Latitude, *req.Longitude) {
			s.fail(w, r, http.StatusBadRequest, "invalid_coords")
			return
		}
		lat, lon = req.Latitude, req.Longitude
	}
	birthDate, sunSign, ok := s.resolveBirthDate(w, r, req.BirthDate)
	if !ok {
		return
	}
	email := normalizeEmail(req.Email)
	hasEmail, hasPassword := email != "", req.Password != ""
	if hasEmail != hasPassword {
		if hasEmail {
			s.fail(w, r, http.StatusBadRequest, "password_required")
		} else {
			s.fail(w, r, http.StatusBadRequest, "email_required")
		}
		return
	}
	var passwordHash string
	if hasEmail {
		if !validEmail(req.Email) {
			s.fail(w, r, http.StatusBadRequest, "email_invalid")
			return
		}
		if code := passwordError(req.Password); code != "" {
			s.fail(w, r, http.StatusBadRequest, code)
			return
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcryptCost)
		if err != nil {
			s.fail(w, r, http.StatusInternalServerError, "internal")
			return
		}
		passwordHash = string(hash)
	}
	tz := "UTC"
	if lat != nil {
		tz = s.timezoneAt(r.Context(), *lat, *lon)
	}
	locale := i18n.Get(req.Locale).Language

	u, err := s.authStore().CreateUserWithAuth(r.Context(), email, passwordHash, name, lat, lon, tz, locale, birthDate, sunSign)
	if err != nil {
		if errors.Is(err, store.ErrEmailTaken) {
			s.fail(w, r, http.StatusConflict, "email_taken")
			return
		}
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	v := adminCreatedUserView{adminUserView: newAdminUserView(u), APIToken: u.ApiToken}
	writeJSON(w, http.StatusCreated, v)
}

// ---------- PATCH /api/v1/admin/users/{id} ----------

// adminPatchUser — частичное редактирование (RFC 7396-подобно): отсутствующее
// поле не трогается, null (или "" для строк) очищает. Тело разбирается в
// map[string]json.RawMessage, чтобы отличать отсутствие поля от null
// (Go-указатели этого не различают). Все проверки — до единственного UPDATE
// (store.UpdateUserAdmin), поэтому частичных изменений при ошибке нет.
func (s *Server) adminPatchUser(w http.ResponseWriter, r *http.Request) {
	if !s.adminAuth(w, r) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	as := s.authStore()
	cur, err := as.GetUser(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.fail(w, r, http.StatusNotFound, "user_not_found")
			return
		}
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&raw); err != nil || raw == nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_json")
		return
	}
	var patch store.AdminUserPatch

	// name: присутствует → непустой после trim.
	if v, ok := raw["name"]; ok {
		var n string
		if err := json.Unmarshal(v, &n); err != nil {
			s.fail(w, r, http.StatusBadRequest, "invalid_json")
			return
		}
		n = strings.TrimSpace(n)
		if n == "" {
			s.fail(w, r, http.StatusBadRequest, "name_required")
			return
		}
		patch.Name = &n
	}

	// email: null/"" → очистить; иначе валидировать и нормализовать.
	if v, ok := raw["email"]; ok {
		p, ok := rawNullableString(v)
		if !ok {
			s.fail(w, r, http.StatusBadRequest, "invalid_json")
			return
		}
		empty := ""
		if p == nil || strings.TrimSpace(*p) == "" {
			patch.Email = &empty
		} else {
			if !validEmail(*p) {
				s.fail(w, r, http.StatusBadRequest, "email_invalid")
				return
			}
			e := normalizeEmail(*p)
			patch.Email = &e
		}
	}

	// locale: как в PATCH /users/{id} — i18n.Get(locale).Language, неизвестное
	// значение нормализуется в "en" (locale_invalid не возвращается).
	if v, ok := raw["locale"]; ok {
		p, ok := rawNullableString(v)
		if !ok {
			s.fail(w, r, http.StatusBadRequest, "invalid_json")
			return
		}
		lang := "en"
		if p != nil {
			lang = i18n.Get(*p).Language
		}
		patch.Locale = &lang
	}

	// Координаты: только парой. Оба null → очистить локацию (tz → UTC);
	// оба числа → validCoords + пересчёт timezone; иначе invalid_coords.
	_, latPresent := raw["latitude"]
	_, lonPresent := raw["longitude"]
	if latPresent || lonPresent {
		if latPresent != lonPresent {
			s.fail(w, r, http.StatusBadRequest, "invalid_coords")
			return
		}
		lat, ok1 := rawNullableFloat(raw["latitude"])
		lon, ok2 := rawNullableFloat(raw["longitude"])
		if !ok1 || !ok2 {
			s.fail(w, r, http.StatusBadRequest, "invalid_json")
			return
		}
		switch {
		case lat == nil && lon == nil:
			patch.ClearLocation = true
			utc := "UTC"
			patch.Timezone = &utc
		case lat == nil || lon == nil:
			s.fail(w, r, http.StatusBadRequest, "invalid_coords")
			return
		default:
			if !validCoords(*lat, *lon) {
				s.fail(w, r, http.StatusBadRequest, "invalid_coords")
				return
			}
			patch.Latitude, patch.Longitude = lat, lon
			tz := s.timezoneAt(r.Context(), *lat, *lon)
			patch.Timezone = &tz
		}
	}

	// birth_date: null/"" → очистить (sun_sign тоже); иначе вычислить знак.
	if v, ok := raw["birth_date"]; ok {
		p, ok := rawNullableString(v)
		if !ok {
			s.fail(w, r, http.StatusBadRequest, "invalid_json")
			return
		}
		if p == nil || *p == "" {
			empty := ""
			patch.BirthDate = &empty
			patch.SunSign = ""
		} else {
			sign, err := astro.SunSignAt(*p)
			if err != nil {
				s.fail(w, r, http.StatusBadRequest, "birth_date_invalid")
				return
			}
			patch.BirthDate = p
			patch.SunSign = sign
		}
	}

	// notify_hour: null → выключить; иначе целое 0..23 (hour_range).
	if v, ok := raw["notify_hour"]; ok {
		h, ok := rawNullableInt(v)
		if !ok {
			s.fail(w, r, http.StatusBadRequest, "invalid_json")
			return
		}
		if h != nil && (*h < 0 || *h > 23) {
			s.fail(w, r, http.StatusBadRequest, "hour_range")
			return
		}
		patch.SetNotifyHour = true
		patch.NotifyHour = h
	}

	// webhook_url: null/"" → очистить; иначе http(s) с хостом (webhook_invalid).
	if v, ok := raw["webhook_url"]; ok {
		p, ok := rawNullableString(v)
		if !ok {
			s.fail(w, r, http.StatusBadRequest, "invalid_json")
			return
		}
		patch.SetWebhook = true
		web := ""
		if p != nil {
			web = strings.TrimSpace(*p)
		}
		if web != "" {
			pu, perr := url.Parse(web)
			if perr != nil || pu.Host == "" || (pu.Scheme != "http" && pu.Scheme != "https") {
				s.fail(w, r, http.StatusBadRequest, "webhook_invalid")
				return
			}
			patch.WebhookURL = &web
		}
	}

	// Дайджест: включение часа требует webhook — нового из этого же PATCH
	// либо уже сохранённого у пользователя. Очистка только webhook_url
	// (без notify_hour) допустима и просто убирает адрес.
	if patch.SetNotifyHour && patch.NotifyHour != nil {
		hasWebhook := cur.WebhookURL != nil && *cur.WebhookURL != ""
		if patch.SetWebhook {
			hasWebhook = patch.WebhookURL != nil
		}
		if !hasWebhook {
			s.fail(w, r, http.StatusBadRequest, "webhook_required")
			return
		}
	}

	nu, err := as.UpdateUserAdmin(r.Context(), id, patch)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			s.fail(w, r, http.StatusNotFound, "user_not_found")
		case errors.Is(err, store.ErrEmailTaken):
			s.fail(w, r, http.StatusConflict, "email_taken")
		default:
			s.fail(w, r, http.StatusInternalServerError, "internal")
		}
		return
	}
	writeJSON(w, http.StatusOK, newAdminUserView(nu))
}

// ---------- POST /api/v1/admin/users/{id}/password ----------

// adminSetPassword — установка пароля без current_password. Ответ — «голый»
// объект пользователя (has_password=true, api_token скрыт).
func (s *Server) adminSetPassword(w http.ResponseWriter, r *http.Request) {
	if !s.adminAuth(w, r) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	as := s.authStore()
	if _, err := as.GetUser(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.fail(w, r, http.StatusNotFound, "user_not_found")
			return
		}
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_json")
		return
	}
	if req.Password == "" {
		s.fail(w, r, http.StatusBadRequest, "password_required")
		return
	}
	if code := passwordError(req.Password); code != "" {
		s.fail(w, r, http.StatusBadRequest, code)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcryptCost)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	nu, err := as.UpdatePasswordHash(r.Context(), id, string(hash))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.fail(w, r, http.StatusNotFound, "user_not_found")
			return
		}
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	writeJSON(w, http.StatusOK, newAdminUserView(nu))
}

// ---------- POST /api/v1/admin/users/{id}/oauth/{provider}/unlink ----------

// adminUnlinkOAuth — та же логика и коды, что у пользовательского unlink:
// неизвестный провайдер → 400 oauth_provider_unknown, не привязан →
// 404 oauth_not_linked, последний способ входа → 400 oauth_unlink_last_method.
func (s *Server) adminUnlinkOAuth(w http.ResponseWriter, r *http.Request) {
	if !s.adminAuth(w, r) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	as := s.authStore()
	if _, err := as.GetUser(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.fail(w, r, http.StatusNotFound, "user_not_found")
			return
		}
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	provider := r.PathValue("provider")
	if !oauth.Known(provider) {
		s.fail(w, r, http.StatusBadRequest, "oauth_provider_unknown")
		return
	}
	if err := as.UnlinkOAuth(r.Context(), id, provider); err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			s.fail(w, r, http.StatusNotFound, "oauth_not_linked")
		case errors.Is(err, store.ErrOAuthLastMethod):
			s.fail(w, r, http.StatusBadRequest, "oauth_unlink_last_method")
		default:
			s.fail(w, r, http.StatusInternalServerError, "internal")
		}
		return
	}
	nu, err := as.GetUser(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.fail(w, r, http.StatusNotFound, "user_not_found")
			return
		}
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	writeJSON(w, http.StatusOK, newAdminUserView(nu))
}

// ---------- POST /api/v1/admin/users/{id}/ratings ----------

// adminCreateRating — создать/заменить оценку (одна на местный день).
// Валидация и коды — как у пользовательского POST /users/{id}/ratings;
// 201 — «голый» объект Rating. Нет пользователя → 404 user_not_found.
func (s *Server) adminCreateRating(w http.ResponseWriter, r *http.Request) {
	if !s.adminAuth(w, r) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	as := s.authStore()
	u, err := as.GetUser(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.fail(w, r, http.StatusNotFound, "user_not_found")
			return
		}
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	var req struct {
		Value    int    `json:"value"`
		Note     string `json:"note"`
		RatedAt  string `json:"rated_at"`
		RatedFor string `json:"rated_for"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_json")
		return
	}
	if req.Value < 0 || req.Value > 100 {
		s.fail(w, r, http.StatusBadRequest, "value_range")
		return
	}
	ratedAt := time.Now().UTC()
	if req.RatedAt != "" {
		t, err := time.Parse(time.RFC3339, req.RatedAt)
		if err != nil {
			s.fail(w, r, http.StatusBadRequest, "rated_at_invalid")
			return
		}
		ratedAt = t
	}
	ratedFor, ok := ratedForDay(req.RatedFor, userLocation(u.Timezone), time.Now())
	if !ok {
		s.fail(w, r, http.StatusBadRequest, "rated_for_invalid")
		return
	}
	rt, err := as.UpsertRating(r.Context(), id, req.Value, req.Note, ratedAt, ratedFor, u.Timezone)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	writeJSON(w, http.StatusCreated, rt)
}

// ---------- DELETE /api/v1/admin/users/{id}/ratings/{ratingID} ----------

// adminDeleteRating — удалить оценку пользователя. Нет такой (или она чужая)
// → 404 rating_not_found; 200 {"deleted": ratingID, "user_id": userID}.
func (s *Server) adminDeleteRating(w http.ResponseWriter, r *http.Request) {
	if !s.adminAuth(w, r) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	ratingID, err := parseInt(r.PathValue("ratingID"))
	if err != nil || ratingID <= 0 {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	if err := s.authStore().DeleteRating(r.Context(), id, int64(ratingID)); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.fail(w, r, http.StatusNotFound, "rating_not_found")
			return
		}
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": int64(ratingID), "user_id": id})
}

// ---------- разбор raw-JSON полей PATCH ----------

// rawNullableString: null → (nil, true); строка → (&s, true); иное → (nil, false).
func rawNullableString(v json.RawMessage) (*string, bool) {
	var p *string
	if err := json.Unmarshal(v, &p); err != nil {
		return nil, false
	}
	return p, true
}

// rawNullableFloat: null → (nil, true); число → (&f, true); иное → (nil, false).
func rawNullableFloat(v json.RawMessage) (*float64, bool) {
	var p *float64
	if err := json.Unmarshal(v, &p); err != nil {
		return nil, false
	}
	return p, true
}

// rawNullableInt: null → (nil, true); целое → (&n, true); иное → (nil, false).
func rawNullableInt(v json.RawMessage) (*int, bool) {
	var p *int
	if err := json.Unmarshal(v, &p); err != nil {
		return nil, false
	}
	return p, true
}
