package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"psp/internal/astro"
	"psp/internal/config"
	"psp/internal/model"
	"psp/internal/store"
)

// admin_users_test.go — тесты новых admin-эндпоинтов (docs/admin-upgrade-contract.md §1.1–1.8)
// на фейковом authStore. Проверяются коды/статусы, «голые» объекты ответов,
// admin-представление (email/location_set/has_password/oauth_providers,
// отсутствие api_token), PATCH-семантика absent vs null, атомарность
// (ошибка → нет частичных изменений), рейтинги (upsert на день, 404).
//
// store/agg не нужны: все маршруты работают через s.authStore() и s.oauthService().

const testAdminToken = "test-admin-token"

func adminTestCfg() config.Config {
	cfg := testCfg()
	cfg.AdminToken = testAdminToken
	cfg.RetentionDays = 30
	cfg.BackfillMaxDays = 45
	cfg.RateRPS = 5
	cfg.RateBurst = 20
	cfg.ClimateYears = 10
	cfg.SnapshotInterval = 15 * time.Minute
	cfg.SnapshotPoll = 5 * time.Minute
	cfg.SnapshotWorkers = 2
	cfg.SeismicRadiusKm = 300
	cfg.FireRadiusKm = 40
	cfg.FireLimit = 5
	cfg.OpenAQRadiusM = 25000
	cfg.FIRMSKey = "firms-key"
	cfg.OpenAQKey = ""
	return cfg
}

func adminServer(t *testing.T, f *fakeAuthStore, cfg config.Config) *httptest.Server {
	t.Helper()
	return newAuthTestServer(t, f, cfg, nil)
}

// adminDo — запрос к admin-маршруту с X-Admin-Token.
func adminDo(t *testing.T, ts *httptest.Server, method, path string, body any) (*http.Response, []byte) {
	t.Helper()
	return doReq(t, method, ts.URL+path, body, withHeader("X-Admin-Token", testAdminToken))
}

func strPtr(s string) *string { return &s }
func intPtr(i int) *int       { return &i }

// --- мелкие проверки JSON-объекта пользователя ---

// requireNoToken — в admin-представлении нет ни api_token, ни password_hash.
func requireNoToken(t *testing.T, m map[string]any) {
	t.Helper()
	if _, ok := m["api_token"]; ok {
		t.Errorf("api_token must not leak: %v", m["api_token"])
	}
	if _, ok := m["password_hash"]; ok {
		t.Errorf("password_hash must not be serialized")
	}
}

// requireNoPasswordHash — в create-ответе api_token обязан быть, но password_hash
// не сериализуется никогда.
func requireNoPasswordHash(t *testing.T, m map[string]any) {
	t.Helper()
	if _, ok := m["password_hash"]; ok {
		t.Errorf("password_hash must not be serialized")
	}
}

// requireEmptyProviders — oauth_providers всегда массив ([]), не null/отсутствие.
func requireEmptyProviders(t *testing.T, m map[string]any) {
	t.Helper()
	v, ok := m["oauth_providers"]
	if !ok {
		t.Fatalf("oauth_providers key missing: %v", m)
	}
	arr, ok := v.([]any)
	if !ok {
		t.Fatalf("oauth_providers = %T (%v), want JSON array", v, v)
	}
	if len(arr) != 0 {
		t.Fatalf("oauth_providers = %v, want []", arr)
	}
}

func requireProviders(t *testing.T, m map[string]any, want ...string) {
	t.Helper()
	v, ok := m["oauth_providers"]
	if !ok {
		t.Fatalf("oauth_providers key missing: %v", m)
	}
	arr, ok := v.([]any)
	if !ok {
		t.Fatalf("oauth_providers = %T (%v), want JSON array", v, v)
	}
	got := make([]string, len(arr))
	for i, x := range arr {
		s, _ := x.(string)
		got[i] = s
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("oauth_providers = %v, want %v", got, want)
	}
}

func requireNum(t *testing.T, m map[string]any, key string, want float64) {
	t.Helper()
	v, ok := m[key]
	if !ok {
		t.Fatalf("%s key missing: %v", key, m)
	}
	f, ok := v.(float64)
	if !ok {
		t.Fatalf("%s = %T (%v), want number", key, v, v)
	}
	if f != want {
		t.Fatalf("%s = %v, want %v", key, f, want)
	}
}

func requireAbsent(t *testing.T, m map[string]any, key string) {
	t.Helper()
	if v, ok := m[key]; ok {
		t.Fatalf("%s must be absent, got %v", key, v)
	}
}

func requireNull(t *testing.T, m map[string]any, key string) {
	t.Helper()
	v, ok := m[key]
	if !ok {
		t.Fatalf("%s key missing (want null)", key)
	}
	if v != nil {
		t.Fatalf("%s = %v, want null", key, v)
	}
}

// ---------- маршруты и авторизация ----------

func TestAdminUpgradeRoutesAuth(t *testing.T) {
	f := newFakeAuthStore()
	ts := adminServer(t, f, adminTestCfg())
	routes := []struct{ method, path string }{
		{"GET", "/api/v1/admin/info"},
		{"POST", "/api/v1/admin/users"},
		{"PATCH", "/api/v1/admin/users/1"},
		{"POST", "/api/v1/admin/users/1/password"},
		{"POST", "/api/v1/admin/users/1/oauth/yandex/unlink"},
		{"POST", "/api/v1/admin/users/1/ratings"},
		{"DELETE", "/api/v1/admin/users/1/ratings/1"},
	}
	for _, rt := range routes {
		t.Run(rt.method+" "+rt.path, func(t *testing.T) {
			// без токена и с неверным токеном — 401 auth_required
			for _, opts := range [][]reqOpt{nil, {withHeader("X-Admin-Token", "wrong")}} {
				resp, body := doReq(t, rt.method, ts.URL+rt.path, nil, opts...)
				requireErr(t, resp, body, http.StatusUnauthorized, "auth_required", "")
			}
			// Bearer-токен тоже принимается (как у существующих admin-маршрутов)
			resp, body := doReq(t, rt.method, ts.URL+rt.path, nil, withToken(testAdminToken))
			if resp.StatusCode == http.StatusUnauthorized {
				t.Fatalf("Bearer admin token rejected: %s", body)
			}
		})
	}
}

func TestAdminRoutesDisabledWithoutToken(t *testing.T) {
	cfg := testCfg() // AdminToken пуст
	ts := newAuthTestServer(t, newFakeAuthStore(), cfg, nil)
	for _, path := range []string{"/api/v1/admin/info", "/api/v1/admin/users"} {
		resp, body := doReq(t, "GET", ts.URL+path, nil, withHeader("X-Admin-Token", testAdminToken))
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s status = %d, want 404 when AdminToken is empty; body=%s", path, resp.StatusCode, body)
		}
	}
}

// ---------- GET /admin/info ----------

func TestAdminInfo(t *testing.T) {
	f := newFakeAuthStore()
	ts := adminServer(t, f, adminTestCfg())

	resp, body := adminDo(t, ts, "GET", "/api/v1/admin/info", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", resp.StatusCode, body)
	}
	m := decodeMap(t, body)

	// time — RFC3339
	tm, ok := m["time"].(string)
	if !ok {
		t.Fatalf("time = %T, want string", m["time"])
	}
	if _, err := time.Parse(time.RFC3339, tm); err != nil {
		t.Errorf("time %q is not RFC3339: %v", tm, err)
	}
	if m["public_url"] != "https://psp.example" {
		t.Errorf("public_url = %v", m["public_url"])
	}
	if m["firms_enabled"] != true {
		t.Errorf("firms_enabled = %v, want true", m["firms_enabled"])
	}
	if m["openaq_enabled"] != false {
		t.Errorf("openaq_enabled = %v, want false", m["openaq_enabled"])
	}
	if m["db_ok"] != true {
		t.Errorf("db_ok = %v, want true", m["db_ok"])
	}
	requireNum(t, m, "retention_days", 30)
	requireNum(t, m, "backfill_max_days", 45)
	requireNum(t, m, "rate_rps", 5)
	requireNum(t, m, "rate_burst", 20)
	requireNum(t, m, "climate_years", 10)
	requireNum(t, m, "snapshot_workers", 2)
	requireNum(t, m, "seismic_radius_km", 300)
	requireNum(t, m, "fire_radius_km", 40)
	requireNum(t, m, "fire_limit", 5)
	requireNum(t, m, "openaq_radius_m", 25000)
	if m["snapshot_interval"] != "15m0s" {
		t.Errorf("snapshot_interval = %v, want 15m0s", m["snapshot_interval"])
	}
	if m["snapshot_poll"] != "5m0s" {
		t.Errorf("snapshot_poll = %v, want 5m0s", m["snapshot_poll"])
	}
	// oauth_enabled — все три настроенных провайдера из testCfg.
	arr, ok := m["oauth_enabled"].([]any)
	if !ok {
		t.Fatalf("oauth_enabled = %T (%v), want array", m["oauth_enabled"], m["oauth_enabled"])
	}
	got := map[string]bool{}
	for _, x := range arr {
		s, _ := x.(string)
		got[s] = true
	}
	for _, want := range []string{"yandex", "vk", "google"} {
		if !got[want] {
			t.Errorf("oauth_enabled missing %q: %v", want, arr)
		}
	}
	if len(arr) != 3 {
		t.Errorf("oauth_enabled = %v, want 3 providers", arr)
	}
}

func TestAdminInfoDBDown(t *testing.T) {
	f := newFakeAuthStore()
	f.pingErr = errors.New("db down")
	ts := adminServer(t, f, adminTestCfg())
	resp, body := adminDo(t, ts, "GET", "/api/v1/admin/info", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 even when DB is down; body=%s", resp.StatusCode, body)
	}
	m := decodeMap(t, body)
	if m["db_ok"] != false {
		t.Errorf("db_ok = %v, want false", m["db_ok"])
	}
}

func TestAdminInfoOAuthNoneEnabled(t *testing.T) {
	cfg := adminTestCfg()
	cfg.YandexClientID, cfg.YandexClientSecret = "", ""
	cfg.VKClientID, cfg.VKClientSecret = "", ""
	cfg.GoogleClientID, cfg.GoogleClientSecret = "", ""
	ts := adminServer(t, newFakeAuthStore(), cfg)
	resp, body := adminDo(t, ts, "GET", "/api/v1/admin/info", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", resp.StatusCode, body)
	}
	m := decodeMap(t, body)
	arr, ok := m["oauth_enabled"].([]any)
	if !ok {
		t.Fatalf("oauth_enabled = %T (%v), want [] not null", m["oauth_enabled"], m["oauth_enabled"])
	}
	if len(arr) != 0 {
		t.Errorf("oauth_enabled = %v, want []", arr)
	}
}

// ---------- POST /admin/users ----------

func TestAdminCreateUserWithEmailAndPassword(t *testing.T) {
	f := newFakeAuthStore()
	ts := adminServer(t, f, adminTestCfg())
	resp, body := adminDo(t, ts, "POST", "/api/v1/admin/users", map[string]any{
		"name":       "  Иван Петров  ",
		"latitude":   55.75,
		"longitude":  37.62,
		"locale":     "ru",
		"birth_date": "1990-05-01",
		"email":      "Ivan@Example.COM",
		"password":   "secret-123",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body=%s", resp.StatusCode, body)
	}
	m := decodeMap(t, body)
	requireNoPasswordHash(t, m)
	if m["name"] != "Иван Петров" {
		t.Errorf("name = %q, want trimmed", m["name"])
	}
	if m["email"] != "ivan@example.com" {
		t.Errorf("email = %v, want normalized", m["email"])
	}
	if m["has_password"] != true {
		t.Errorf("has_password = %v, want true", m["has_password"])
	}
	if m["location_set"] != true {
		t.Errorf("location_set = %v, want true", m["location_set"])
	}
	requireNum(t, m, "latitude", 55.75)
	requireNum(t, m, "longitude", 37.62)
	if m["locale"] != "ru" {
		t.Errorf("locale = %v, want ru", m["locale"])
	}
	if m["timezone"] != "UTC" {
		t.Errorf("timezone = %v, want UTC (no aggregator in test server)", m["timezone"])
	}
	wantSign, err := astro.SunSignAt("1990-05-01")
	if err != nil {
		t.Fatalf("SunSignAt: %v", err)
	}
	if m["birth_date"] != "1990-05-01" || m["sun_sign"] != wantSign {
		t.Errorf("birth_date/sun_sign = %v / %v, want 1990-05-01 / %v", m["birth_date"], m["sun_sign"], wantSign)
	}
	requireEmptyProviders(t, m)
	// api_token — ровно один раз, в ответе create.
	tok, _ := m["api_token"].(string)
	if tok == "" {
		t.Fatalf("api_token missing in create response: %v", m)
	}
	// В фейке сохранён bcrypt-хеш, а не открытый пароль.
	f.mu.Lock()
	u := f.users[int64(m["id"].(float64))]
	if u == nil {
		f.mu.Unlock()
		t.Fatalf("user not created in fake store")
	}
	hash := u.PasswordHash
	f.mu.Unlock()
	if hash == "" || hash == "secret-123" {
		t.Fatalf("password not hashed: %q", hash)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte("secret-123")); err != nil {
		t.Errorf("stored hash does not match password: %v", err)
	}
	if f.userCount() != 1 {
		t.Errorf("userCount = %d, want 1", f.userCount())
	}
}

func TestAdminCreateUserMinimal(t *testing.T) {
	f := newFakeAuthStore()
	ts := adminServer(t, f, adminTestCfg())
	resp, body := adminDo(t, ts, "POST", "/api/v1/admin/users", map[string]any{"name": "Без почты"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body=%s", resp.StatusCode, body)
	}
	m := decodeMap(t, body)
	requireNoPasswordHash(t, m)
	requireAbsent(t, m, "email")
	if m["has_password"] != false {
		t.Errorf("has_password = %v, want false", m["has_password"])
	}
	if m["location_set"] != false {
		t.Errorf("location_set = %v, want false", m["location_set"])
	}
	requireNull(t, m, "latitude")
	requireNull(t, m, "longitude")
	requireEmptyProviders(t, m)
	if m["locale"] != "en" {
		t.Errorf("locale = %v, want default en", m["locale"])
	}
	requireAbsent(t, m, "birth_date")
	requireAbsent(t, m, "sun_sign")
	requireAbsent(t, m, "notify_hour")
	requireAbsent(t, m, "webhook_url")
	if tok, _ := m["api_token"].(string); tok == "" {
		t.Errorf("api_token missing: %v", m)
	}
}

func TestAdminCreateUserValidation(t *testing.T) {
	cases := []struct {
		name   string
		body   any
		status int
		code   string
		lang   string
	}{
		{"missing name", map[string]any{"email": "a@b.c", "password": "secret-123"}, 400, "name_required", ""},
		{"blank name", map[string]any{"name": "   ", "email": "a@b.c", "password": "secret-123"}, 400, "name_required", ""},
		{"null name", map[string]any{"name": nil}, 400, "name_required", ""},
		{"lat without lon", map[string]any{"name": "A", "latitude": 55.0}, 400, "invalid_coords", ""},
		{"lon without lat", map[string]any{"name": "A", "longitude": 37.0}, 400, "invalid_coords", ""},
		{"lat out of range", map[string]any{"name": "A", "latitude": 91.0, "longitude": 37.0}, 400, "invalid_coords", ""},
		{"lon out of range", map[string]any{"name": "A", "latitude": 55.0, "longitude": -181.0}, 400, "invalid_coords", ""},
		{"email only", map[string]any{"name": "A", "email": "a@b.c"}, 400, "password_required", ""},
		{"password only", map[string]any{"name": "A", "password": "secret-123"}, 400, "email_required", ""},
		{"password only ru", map[string]any{"name": "A", "password": "secret-123"}, 400, "email_required", "ru"},
		{"invalid email", map[string]any{"name": "A", "email": "not-an-email", "password": "secret-123"}, 400, "email_invalid", ""},
		{"short password", map[string]any{"name": "A", "email": "a@b.c", "password": "short"}, 400, "password_too_short", ""},
		{"long password", map[string]any{"name": "A", "email": "a@b.c", "password": strings.Repeat("x", 73)}, 400, "password_too_long", ""},
		{"invalid birth_date", map[string]any{"name": "A", "birth_date": "01.05.1990"}, 400, "birth_date_invalid", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeAuthStore()
			ts := adminServer(t, f, adminTestCfg())
			opts := []reqOpt{withHeader("X-Admin-Token", testAdminToken)}
			if tc.lang != "" {
				opts = append(opts, withHeader("Accept-Language", tc.lang))
			}
			resp, body := doReq(t, "POST", ts.URL+"/api/v1/admin/users", tc.body, opts...)
			requireErr(t, resp, body, tc.status, tc.code, tc.lang)
			if f.userCount() != 0 {
				t.Errorf("userCount = %d after rejected create, want 0", f.userCount())
			}
		})
	}
}

func TestAdminCreateUserEmailTaken(t *testing.T) {
	f := newFakeAuthStore()
	f.addUser(model.User{Name: "Existing", Email: "taken@example.com"})
	ts := adminServer(t, f, adminTestCfg())
	resp, body := adminDo(t, ts, "POST", "/api/v1/admin/users", map[string]any{
		"name": "New", "email": "TAKEN@example.com", "password": "secret-123",
	})
	requireErr(t, resp, body, http.StatusConflict, "email_taken", "")
	if f.userCount() != 1 {
		t.Errorf("userCount = %d, want 1", f.userCount())
	}
	// Занятый email без пароля тоже запрещён: сначала срабатывает пара-проверка.
	resp, body = adminDo(t, ts, "POST", "/api/v1/admin/users", map[string]any{
		"name": "New", "email": "taken@example.com",
	})
	requireErr(t, resp, body, http.StatusBadRequest, "password_required", "")
}

func TestAdminCreateUserInvalidJSON(t *testing.T) {
	f := newFakeAuthStore()
	ts := adminServer(t, f, adminTestCfg())
	resp, body := adminDo(t, ts, "POST", "/api/v1/admin/users", "{not json")
	requireErr(t, resp, body, http.StatusBadRequest, "invalid_json", "")
	if f.userCount() != 0 {
		t.Errorf("userCount = %d, want 0", f.userCount())
	}
}

// ---------- PATCH /admin/users/{id} ----------

// seedPatchUser — пользователь со всеми полями для PATCH-тестов.
func seedPatchUser(t *testing.T, f *fakeAuthStore) *model.User {
	t.Helper()
	return f.addUser(model.User{
		Name:         "Старое Имя",
		Email:        "old@example.com",
		Latitude:     55.75,
		Longitude:    37.62,
		Timezone:     "Europe/Moscow",
		Locale:       "ru",
		LocationSet:  true,
		PasswordHash: pwHash(t, "old-password-1"),
		BirthDate:    strPtr("1990-05-01"),
		SunSign:      "Taurus",
		NotifyHour:   intPtr(9),
		WebhookURL:   strPtr("https://hook.example/old"),
	})
}

func TestAdminPatchUserFull(t *testing.T) {
	f := newFakeAuthStore()
	u := seedPatchUser(t, f)
	ts := adminServer(t, f, adminTestCfg())

	resp, body := adminDo(t, ts, "PATCH", "/api/v1/admin/users/1", map[string]any{
		"name":         "  Новое Имя  ",
		"email":        "NEW@Example.com",
		"latitude":     59.93,
		"longitude":    30.33,
		"locale":       "en",
		"birth_date":   "1992-08-01",
		"notify_hour":  8,
		"webhook_url":  "https://hook.example/new",
		"unknown_fld":  "ignored",
		"has_password": false, // вычисляемое поле — не должно приниматься во внимание
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", resp.StatusCode, body)
	}
	m := decodeMap(t, body)
	requireNoToken(t, m)
	if m["id"].(float64) != float64(u.ID) {
		t.Errorf("id = %v, want %d", m["id"], u.ID)
	}
	if m["name"] != "Новое Имя" {
		t.Errorf("name = %v", m["name"])
	}
	if m["email"] != "new@example.com" {
		t.Errorf("email = %v", m["email"])
	}
	requireNum(t, m, "latitude", 59.93)
	requireNum(t, m, "longitude", 30.33)
	if m["location_set"] != true {
		t.Errorf("location_set = %v", m["location_set"])
	}
	if m["timezone"] != "UTC" {
		t.Errorf("timezone = %v, want UTC (no aggregator; tz пересчитан по координатам)", m["timezone"])
	}
	if m["locale"] != "en" {
		t.Errorf("locale = %v", m["locale"])
	}
	if m["birth_date"] != "1992-08-01" {
		t.Errorf("birth_date = %v", m["birth_date"])
	}
	wantSign, _ := astro.SunSignAt("1992-08-01")
	if m["sun_sign"] != wantSign {
		t.Errorf("sun_sign = %v, want %v (recomputed)", m["sun_sign"], wantSign)
	}
	requireNum(t, m, "notify_hour", 8)
	if m["webhook_url"] != "https://hook.example/new" {
		t.Errorf("webhook_url = %v", m["webhook_url"])
	}
	if m["has_password"] != true {
		t.Errorf("has_password = %v, want true (не перезаписывается PATCH-ем)", m["has_password"])
	}
	requireEmptyProviders(t, m)
}

func TestAdminPatchUserNotFoundAndBadID(t *testing.T) {
	f := newFakeAuthStore()
	ts := adminServer(t, f, adminTestCfg())
	resp, body := adminDo(t, ts, "PATCH", "/api/v1/admin/users/abc", map[string]any{"name": "X"})
	requireErr(t, resp, body, http.StatusBadRequest, "invalid_id", "")
	resp, body = adminDo(t, ts, "PATCH", "/api/v1/admin/users/999", map[string]any{"name": "X"})
	requireErr(t, resp, body, http.StatusNotFound, "user_not_found", "")
	// Ошибка декодирования тела не должна затираться 404: пользователь есть.
	seedPatchUser(t, f)
	resp, body = adminDo(t, ts, "PATCH", "/api/v1/admin/users/1", "{bad")
	requireErr(t, resp, body, http.StatusBadRequest, "invalid_json", "")
	// Тело null — не объект патча.
	resp, body = adminDo(t, ts, "PATCH", "/api/v1/admin/users/1", json.RawMessage("null"))
	requireErr(t, resp, body, http.StatusBadRequest, "invalid_json", "")
}

func TestAdminPatchUserAbsentFieldsUnchanged(t *testing.T) {
	f := newFakeAuthStore()
	seedPatchUser(t, f)
	ts := adminServer(t, f, adminTestCfg())

	resp, body := adminDo(t, ts, "PATCH", "/api/v1/admin/users/1", map[string]any{"name": "Только имя"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d; body=%s", resp.StatusCode, body)
	}
	m := decodeMap(t, body)
	if m["name"] != "Только имя" {
		t.Errorf("name = %v", m["name"])
	}
	if m["email"] != "old@example.com" {
		t.Errorf("email changed: %v", m["email"])
	}
	requireNum(t, m, "latitude", 55.75)
	requireNum(t, m, "longitude", 37.62)
	if m["location_set"] != true {
		t.Errorf("location_set = %v", m["location_set"])
	}
	if m["timezone"] != "Europe/Moscow" {
		t.Errorf("timezone = %v, want untouched Europe/Moscow", m["timezone"])
	}
	if m["locale"] != "ru" {
		t.Errorf("locale = %v, want untouched ru", m["locale"])
	}
	if m["birth_date"] != "1990-05-01" || m["sun_sign"] != "Taurus" {
		t.Errorf("birth fields changed: %v / %v", m["birth_date"], m["sun_sign"])
	}
	requireNum(t, m, "notify_hour", 9)
	if m["webhook_url"] != "https://hook.example/old" {
		t.Errorf("webhook_url = %v, want untouched", m["webhook_url"])
	}
	if m["has_password"] != true {
		t.Errorf("has_password = %v", m["has_password"])
	}

	// Пустой PATCH — no-op, 200.
	resp, body = adminDo(t, ts, "PATCH", "/api/v1/admin/users/1", map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("empty PATCH status = %d; body=%s", resp.StatusCode, body)
	}

	// Ровно один UPDATE в фейке: UpdatedAt изменился, остальное — нет.
	f.mu.Lock()
	got := *f.users[1]
	f.mu.Unlock()
	if got.Email != "old@example.com" || got.Name != "Только имя" {
		t.Errorf("store state = %+v", got)
	}
}

func TestAdminPatchUserNullClears(t *testing.T) {
	f := newFakeAuthStore()
	seedPatchUser(t, f)
	ts := adminServer(t, f, adminTestCfg())

	resp, body := adminDo(t, ts, "PATCH", "/api/v1/admin/users/1", map[string]any{
		"email":       nil,
		"latitude":    nil,
		"longitude":   nil,
		"birth_date":  nil,
		"notify_hour": nil,
		"webhook_url": nil,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", resp.StatusCode, body)
	}
	m := decodeMap(t, body)
	requireAbsent(t, m, "email")
	requireAbsent(t, m, "birth_date")
	requireAbsent(t, m, "sun_sign")
	requireAbsent(t, m, "notify_hour")
	requireAbsent(t, m, "webhook_url")
	if m["location_set"] != false {
		t.Errorf("location_set = %v, want false", m["location_set"])
	}
	requireNull(t, m, "latitude")
	requireNull(t, m, "longitude")
	// Локация очищена → tz сброшен в UTC (как в PATCH /users/{id}).
	if m["timezone"] != "UTC" {
		t.Errorf("timezone = %v, want UTC after location clear", m["timezone"])
	}
	// Очистка email у пользователя с паролем разрешена, has_password остаётся.
	if m["has_password"] != true {
		t.Errorf("has_password = %v, want true", m["has_password"])
	}
	// Остальные поля не тронуты.
	if m["name"] != "Старое Имя" || m["locale"] != "ru" {
		t.Errorf("untouched fields changed: name=%v locale=%v", m["name"], m["locale"])
	}
	requireEmptyProviders(t, m)

	// В хранилище: email/birth_date/notify/webhook очищены, lat/lon NULL.
	f.mu.Lock()
	got := *f.users[1]
	f.mu.Unlock()
	if got.Email != "" || got.BirthDate != nil || got.SunSign != "" || got.NotifyHour != nil || got.WebhookURL != nil || got.LocationSet {
		t.Errorf("store not cleared: %+v", got)
	}
}

func TestAdminPatchUserEmptyStringsClear(t *testing.T) {
	f := newFakeAuthStore()
	seedPatchUser(t, f)
	ts := adminServer(t, f, adminTestCfg())

	resp, body := adminDo(t, ts, "PATCH", "/api/v1/admin/users/1", map[string]any{
		"email":       "   ",
		"birth_date":  "",
		"webhook_url": "",
		"notify_hour": nil,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", resp.StatusCode, body)
	}
	m := decodeMap(t, body)
	requireAbsent(t, m, "email")
	requireAbsent(t, m, "birth_date")
	requireAbsent(t, m, "sun_sign")
	requireAbsent(t, m, "webhook_url")
	requireAbsent(t, m, "notify_hour")
	// Локация не трогалась — tz остался прежним.
	if m["timezone"] != "Europe/Moscow" || m["location_set"] != true {
		t.Errorf("location unexpectedly changed: tz=%v set=%v", m["timezone"], m["location_set"])
	}
}

func TestAdminPatchUserEmailUnique(t *testing.T) {
	f := newFakeAuthStore()
	seedPatchUser(t, f)
	f.addUser(model.User{Name: "Other", Email: "other@example.com"})
	ts := adminServer(t, f, adminTestCfg())

	// email занят другим пользователем → 409, никаких изменений (даже name).
	resp, body := adminDo(t, ts, "PATCH", "/api/v1/admin/users/1", map[string]any{
		"name":  "Не должно примениться",
		"email": "OTHER@example.com",
	})
	requireErr(t, resp, body, http.StatusConflict, "email_taken", "")
	f.mu.Lock()
	got := *f.users[1]
	other := *f.users[2]
	f.mu.Unlock()
	if got.Name != "Старое Имя" || got.Email != "old@example.com" {
		t.Errorf("partial update on error: %+v", got)
	}
	if other.Email != "other@example.com" {
		t.Errorf("other user's email changed: %+v", other)
	}

	// Свой же email (в другом регистре) — не конфликт.
	resp, body = adminDo(t, ts, "PATCH", "/api/v1/admin/users/1", map[string]any{"email": "OLD@example.com"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("same email status = %d; body=%s", resp.StatusCode, body)
	}
}

func TestAdminPatchUserAtomicOnValidationErrors(t *testing.T) {
	cases := []struct {
		name   string
		body   map[string]any
		status int
		code   string
	}{
		{"blank name", map[string]any{"name": "  ", "email": "changed@example.com"}, 400, "name_required"},
		{"null name", map[string]any{"name": nil}, 400, "name_required"},
		{"bad email", map[string]any{"name": "Changed", "email": "not-an-email"}, 400, "email_invalid"},
		{"lat only", map[string]any{"name": "Changed", "latitude": 10.0}, 400, "invalid_coords"},
		{"lon only", map[string]any{"name": "Changed", "longitude": 10.0}, 400, "invalid_coords"},
		{"lat number lon null", map[string]any{"name": "Changed", "latitude": 10.0, "longitude": nil}, 400, "invalid_coords"},
		{"lat null lon number", map[string]any{"name": "Changed", "latitude": nil, "longitude": 10.0}, 400, "invalid_coords"},
		{"out of range lat", map[string]any{"name": "Changed", "latitude": 95.0, "longitude": 10.0}, 400, "invalid_coords"},
		{"out of range lon", map[string]any{"name": "Changed", "latitude": 10.0, "longitude": 200.0}, 400, "invalid_coords"},
		{"bad birth_date", map[string]any{"name": "Changed", "birth_date": "1990/05/01"}, 400, "birth_date_invalid"},
		{"hour too big", map[string]any{"name": "Changed", "notify_hour": 24}, 400, "hour_range"},
		{"hour negative", map[string]any{"name": "Changed", "notify_hour": -1}, 400, "hour_range"},
		{"hour wrong type", map[string]any{"name": "Changed", "notify_hour": "nine"}, 400, "invalid_json"},
		{"bad webhook", map[string]any{"name": "Changed", "webhook_url": "ftp://example.com/hook"}, 400, "webhook_invalid"},
		{"webhook no host", map[string]any{"name": "Changed", "webhook_url": "https://"}, 400, "webhook_invalid"},
		{"hour without webhook", map[string]any{"name": "Changed", "notify_hour": 10}, 400, "webhook_required"},
		{"hour with cleared webhook", map[string]any{"name": "Changed", "notify_hour": 10, "webhook_url": nil}, 400, "webhook_required"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeAuthStore()
			seedPatchUser(t, f)
			// Для webhook_required-кейсов у пользователя не должно быть
			// сохранённого webhook, иначе включение часа валидно.
			if tc.code == "webhook_required" {
				f.mu.Lock()
				f.users[1].WebhookURL = nil
				f.mu.Unlock()
			}
			ts := adminServer(t, f, adminTestCfg())
			f.mu.Lock()
			before := *f.users[1]
			f.mu.Unlock()
			resp, body := adminDo(t, ts, "PATCH", "/api/v1/admin/users/1", tc.body)
			requireErr(t, resp, body, tc.status, tc.code, "")
			f.mu.Lock()
			got := *f.users[1]
			f.mu.Unlock()
			// Ни одно поле не изменилось (атомарность).
			if !reflect.DeepEqual(before, got) {
				t.Errorf("partial update after error:\nbefore: %+v\n after: %+v", before, got)
			}
		})
	}
}

func TestAdminPatchUserNotifyRules(t *testing.T) {
	t.Run("webhook without hour allowed and keeps hour", func(t *testing.T) {
		f := newFakeAuthStore()
		seedPatchUser(t, f)
		ts := adminServer(t, f, adminTestCfg())
		resp, body := adminDo(t, ts, "PATCH", "/api/v1/admin/users/1", map[string]any{
			"webhook_url": "https://new.example/hook",
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d; body=%s", resp.StatusCode, body)
		}
		m := decodeMap(t, body)
		requireNum(t, m, "notify_hour", 9)
		if m["webhook_url"] != "https://new.example/hook" {
			t.Errorf("webhook_url = %v", m["webhook_url"])
		}
	})

	t.Run("clear webhook without hour keeps hour", func(t *testing.T) {
		f := newFakeAuthStore()
		seedPatchUser(t, f)
		ts := adminServer(t, f, adminTestCfg())
		resp, body := adminDo(t, ts, "PATCH", "/api/v1/admin/users/1", map[string]any{
			"webhook_url": nil,
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d; body=%s", resp.StatusCode, body)
		}
		m := decodeMap(t, body)
		requireAbsent(t, m, "webhook_url")
		requireNum(t, m, "notify_hour", 9)
	})

	t.Run("enable hour with existing webhook", func(t *testing.T) {
		f := newFakeAuthStore()
		seedPatchUser(t, f)
		ts := adminServer(t, f, adminTestCfg())
		resp, body := adminDo(t, ts, "PATCH", "/api/v1/admin/users/1", map[string]any{
			"notify_hour": 7,
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d; body=%s", resp.StatusCode, body)
		}
		m := decodeMap(t, body)
		requireNum(t, m, "notify_hour", 7)
		if m["webhook_url"] != "https://hook.example/old" {
			t.Errorf("webhook_url = %v, want kept", m["webhook_url"])
		}
	})

	t.Run("enable hour and set webhook in one patch", func(t *testing.T) {
		f := newFakeAuthStore()
		seedPatchUser(t, f)
		f.mu.Lock()
		f.users[1].WebhookURL = nil
		f.users[1].NotifyHour = nil
		f.mu.Unlock()
		ts := adminServer(t, f, adminTestCfg())
		resp, body := adminDo(t, ts, "PATCH", "/api/v1/admin/users/1", map[string]any{
			"notify_hour": 6, "webhook_url": "https://hook.example/new",
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d; body=%s", resp.StatusCode, body)
		}
		m := decodeMap(t, body)
		requireNum(t, m, "notify_hour", 6)
		if m["webhook_url"] != "https://hook.example/new" {
			t.Errorf("webhook_url = %v", m["webhook_url"])
		}
	})

	t.Run("invalid webhook with hour null is still webhook_invalid", func(t *testing.T) {
		f := newFakeAuthStore()
		seedPatchUser(t, f)
		ts := adminServer(t, f, adminTestCfg())
		resp, body := adminDo(t, ts, "PATCH", "/api/v1/admin/users/1", map[string]any{
			"notify_hour": nil, "webhook_url": "not-a-url",
		})
		requireErr(t, resp, body, http.StatusBadRequest, "webhook_invalid", "")
	})

	t.Run("hour null and webhook null both clear", func(t *testing.T) {
		f := newFakeAuthStore()
		seedPatchUser(t, f)
		ts := adminServer(t, f, adminTestCfg())
		resp, body := adminDo(t, ts, "PATCH", "/api/v1/admin/users/1", map[string]any{
			"notify_hour": nil, "webhook_url": nil,
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d; body=%s", resp.StatusCode, body)
		}
		m := decodeMap(t, body)
		requireAbsent(t, m, "notify_hour")
		requireAbsent(t, m, "webhook_url")
	})

	t.Run("webhook_required message localized", func(t *testing.T) {
		f := newFakeAuthStore()
		seedPatchUser(t, f)
		f.mu.Lock()
		f.users[1].WebhookURL = nil
		f.users[1].NotifyHour = nil
		f.mu.Unlock()
		ts := adminServer(t, f, adminTestCfg())
		resp, body := doReq(t, "PATCH", ts.URL+"/api/v1/admin/users/1",
			map[string]any{"notify_hour": 8},
			withHeader("X-Admin-Token", testAdminToken), withHeader("Accept-Language", "ru"))
		requireErr(t, resp, body, http.StatusBadRequest, "webhook_required", "ru")
	})
}

func TestAdminPatchUserLocaleAndBirthDateSemantics(t *testing.T) {
	t.Run("locale null defaults to en (PATCH /users behavior)", func(t *testing.T) {
		f := newFakeAuthStore()
		seedPatchUser(t, f)
		ts := adminServer(t, f, adminTestCfg())
		resp, body := adminDo(t, ts, "PATCH", "/api/v1/admin/users/1", map[string]any{"locale": nil})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d; body=%s", resp.StatusCode, body)
		}
		m := decodeMap(t, body)
		if m["locale"] != "en" {
			t.Errorf("locale = %v, want en", m["locale"])
		}
	})

	t.Run("unknown locale normalizes to en", func(t *testing.T) {
		f := newFakeAuthStore()
		seedPatchUser(t, f)
		ts := adminServer(t, f, adminTestCfg())
		resp, body := adminDo(t, ts, "PATCH", "/api/v1/admin/users/1", map[string]any{"locale": "de-DE"})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d; body=%s", resp.StatusCode, body)
		}
		if m := decodeMap(t, body); m["locale"] != "en" {
			t.Errorf("locale = %v, want en", m["locale"])
		}
	})

	t.Run("birth_date set recomputes sun_sign", func(t *testing.T) {
		f := newFakeAuthStore()
		seedPatchUser(t, f)
		f.mu.Lock()
		f.users[1].BirthDate = nil
		f.users[1].SunSign = ""
		f.mu.Unlock()
		ts := adminServer(t, f, adminTestCfg())
		resp, body := adminDo(t, ts, "PATCH", "/api/v1/admin/users/1", map[string]any{"birth_date": "1985-01-15"})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d; body=%s", resp.StatusCode, body)
		}
		m := decodeMap(t, body)
		wantSign, _ := astro.SunSignAt("1985-01-15")
		if m["birth_date"] != "1985-01-15" || m["sun_sign"] != wantSign {
			t.Errorf("birth_date/sun_sign = %v/%v, want 1985-01-15/%v", m["birth_date"], m["sun_sign"], wantSign)
		}
	})
}

func TestAdminPatchUserLocationClearKeepsOthers(t *testing.T) {
	f := newFakeAuthStore()
	seedPatchUser(t, f)
	ts := adminServer(t, f, adminTestCfg())
	resp, body := adminDo(t, ts, "PATCH", "/api/v1/admin/users/1", map[string]any{
		"latitude": nil, "longitude": nil,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d; body=%s", resp.StatusCode, body)
	}
	m := decodeMap(t, body)
	if m["location_set"] != false {
		t.Errorf("location_set = %v, want false", m["location_set"])
	}
	requireNull(t, m, "latitude")
	requireNull(t, m, "longitude")
	if m["timezone"] != "UTC" {
		t.Errorf("timezone = %v, want UTC", m["timezone"])
	}
	if m["name"] != "Старое Имя" || m["email"] != "old@example.com" {
		t.Errorf("other fields changed: name=%v email=%v", m["name"], m["email"])
	}
	if m["birth_date"] != "1990-05-01" || m["sun_sign"] != "Taurus" {
		t.Errorf("birth fields changed: %v/%v", m["birth_date"], m["sun_sign"])
	}
}

// ---------- POST /admin/users/{id}/password ----------

func TestAdminSetPassword(t *testing.T) {
	f := newFakeAuthStore()
	seedPatchUser(t, f)
	ts := adminServer(t, f, adminTestCfg())

	resp, body := adminDo(t, ts, "POST", "/api/v1/admin/users/1/password", map[string]any{
		"password": "brand-new-password",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", resp.StatusCode, body)
	}
	m := decodeMap(t, body)
	requireNoToken(t, m)
	if m["has_password"] != true {
		t.Errorf("has_password = %v, want true", m["has_password"])
	}
	if m["name"] != "Старое Имя" || m["email"] != "old@example.com" {
		t.Errorf("user fields changed: name=%v email=%v", m["name"], m["email"])
	}
	requireNum(t, m, "notify_hour", 9)
	if m["webhook_url"] != "https://hook.example/old" {
		t.Errorf("webhook_url = %v", m["webhook_url"])
	}
	requireEmptyProviders(t, m)

	f.mu.Lock()
	hash := f.users[1].PasswordHash
	f.mu.Unlock()
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte("brand-new-password")); err != nil {
		t.Errorf("new password hash mismatch: %v", err)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte("old-password-1")); err == nil {
		t.Errorf("old password still matches")
	}
}

func TestAdminSetPasswordOAuthOnlyUser(t *testing.T) {
	f := newFakeAuthStore()
	f.addUser(model.User{Name: "OAuth Only", Email: "o@example.com"})
	f.addLink(1, "yandex", "y-1", "o@example.com")
	ts := adminServer(t, f, adminTestCfg())

	resp, body := adminDo(t, ts, "POST", "/api/v1/admin/users/1/password", map[string]any{
		"password": "secret-123",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d; body=%s", resp.StatusCode, body)
	}
	m := decodeMap(t, body)
	if m["has_password"] != true {
		t.Errorf("has_password = %v, want true", m["has_password"])
	}
	requireProviders(t, m, "yandex")
}

func TestAdminSetPasswordValidation(t *testing.T) {
	cases := []struct {
		name   string
		body   any
		status int
		code   string
	}{
		{"missing", map[string]any{}, 400, "password_required"},
		{"empty", map[string]any{"password": ""}, 400, "password_required"},
		{"short", map[string]any{"password": "short"}, 400, "password_too_short"},
		{"long", map[string]any{"password": strings.Repeat("x", 73)}, 400, "password_too_long"},
		{"null", map[string]any{"password": nil}, 400, "password_required"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeAuthStore()
			seedPatchUser(t, f)
			ts := adminServer(t, f, adminTestCfg())
			resp, body := adminDo(t, ts, "POST", "/api/v1/admin/users/1/password", tc.body)
			requireErr(t, resp, body, tc.status, tc.code, "")
			f.mu.Lock()
			hash := f.users[1].PasswordHash
			f.mu.Unlock()
			if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte("old-password-1")); err != nil {
				t.Errorf("old password hash changed after rejected request: %v", err)
			}
		})
	}
}

func TestAdminSetPasswordErrors(t *testing.T) {
	f := newFakeAuthStore()
	seedPatchUser(t, f)
	ts := adminServer(t, f, adminTestCfg())
	resp, body := adminDo(t, ts, "POST", "/api/v1/admin/users/999/password", map[string]any{"password": "secret-123"})
	requireErr(t, resp, body, http.StatusNotFound, "user_not_found", "")
	resp, body = adminDo(t, ts, "POST", "/api/v1/admin/users/abc/password", map[string]any{"password": "secret-123"})
	requireErr(t, resp, body, http.StatusBadRequest, "invalid_id", "")
	resp, body = adminDo(t, ts, "POST", "/api/v1/admin/users/1/password", "{bad")
	requireErr(t, resp, body, http.StatusBadRequest, "invalid_json", "")
}

// ---------- POST /admin/users/{id}/oauth/{provider}/unlink ----------

func TestAdminUnlinkOAuth(t *testing.T) {
	t.Run("unlink one of two keeps other", func(t *testing.T) {
		f := newFakeAuthStore()
		f.addUser(model.User{Name: "U", Email: "u@example.com", PasswordHash: pwHash(t, "secret-123")})
		f.addLink(1, "yandex", "y-1", "u@example.com")
		f.addLink(1, "vk", "vk-1", "u@example.com")
		ts := adminServer(t, f, adminTestCfg())

		resp, body := adminDo(t, ts, "POST", "/api/v1/admin/users/1/oauth/yandex/unlink", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", resp.StatusCode, body)
		}
		m := decodeMap(t, body)
		requireNoToken(t, m)
		requireProviders(t, m, "vk")
		if m["has_password"] != true {
			t.Errorf("has_password = %v", m["has_password"])
		}
		if f.linkCount() != 1 {
			t.Errorf("linkCount = %d, want 1", f.linkCount())
		}
	})

	t.Run("unlink last oauth with password succeeds and leaves []", func(t *testing.T) {
		f := newFakeAuthStore()
		f.addUser(model.User{Name: "U", Email: "u@example.com", PasswordHash: pwHash(t, "secret-123")})
		f.addLink(1, "vk", "vk-1", "u@example.com")
		ts := adminServer(t, f, adminTestCfg())

		resp, body := adminDo(t, ts, "POST", "/api/v1/admin/users/1/oauth/vk/unlink", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", resp.StatusCode, body)
		}
		requireEmptyProviders(t, decodeMap(t, body))
		if f.linkCount() != 0 {
			t.Errorf("linkCount = %d, want 0", f.linkCount())
		}
	})

	t.Run("last method without password is rejected and link kept", func(t *testing.T) {
		f := newFakeAuthStore()
		f.addUser(model.User{Name: "U", Email: "u@example.com"})
		f.addLink(1, "yandex", "y-1", "u@example.com")
		ts := adminServer(t, f, adminTestCfg())

		resp, body := adminDo(t, ts, "POST", "/api/v1/admin/users/1/oauth/yandex/unlink", nil)
		requireErr(t, resp, body, http.StatusBadRequest, "oauth_unlink_last_method", "")
		if f.linkCount() != 1 {
			t.Errorf("link was removed on error: linkCount = %d", f.linkCount())
		}
		resp, body = adminDo(t, ts, "GET", "/api/v1/admin/users/1", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET user status = %d; body=%s", resp.StatusCode, body)
		}
		requireProviders(t, decodeMap(t, body), "yandex")
	})

	t.Run("not linked provider", func(t *testing.T) {
		f := newFakeAuthStore()
		f.addUser(model.User{Name: "U", Email: "u@example.com", PasswordHash: pwHash(t, "secret-123")})
		f.addLink(1, "yandex", "y-1", "u@example.com")
		ts := adminServer(t, f, adminTestCfg())

		// google известен, но не привязан
		resp, body := adminDo(t, ts, "POST", "/api/v1/admin/users/1/oauth/google/unlink", nil)
		requireErr(t, resp, body, http.StatusNotFound, "oauth_not_linked", "")
		// неизвестный провайдер — 400
		resp, body = adminDo(t, ts, "POST", "/api/v1/admin/users/1/oauth/github/unlink", nil)
		requireErr(t, resp, body, http.StatusBadRequest, "oauth_provider_unknown", "")
		if f.linkCount() != 1 {
			t.Errorf("linkCount = %d, want 1", f.linkCount())
		}
	})

	t.Run("not found and bad id", func(t *testing.T) {
		f := newFakeAuthStore()
		ts := adminServer(t, f, adminTestCfg())
		resp, body := adminDo(t, ts, "POST", "/api/v1/admin/users/999/oauth/yandex/unlink", nil)
		requireErr(t, resp, body, http.StatusNotFound, "user_not_found", "")
		resp, body = adminDo(t, ts, "POST", "/api/v1/admin/users/abc/oauth/yandex/unlink", nil)
		requireErr(t, resp, body, http.StatusBadRequest, "invalid_id", "")
	})
}

// ---------- POST /admin/users/{id}/ratings ----------

// fixedRatedAt — фиксированное мгновение для детерминированного rated_on.
const fixedRatedAt = "2026-12-17T10:00:00Z"

func TestAdminCreateRating(t *testing.T) {
	f := newFakeAuthStore()
	f.addUser(model.User{Name: "U", Email: "u@example.com", Timezone: "UTC"})
	ts := adminServer(t, f, adminTestCfg())

	resp, body := adminDo(t, ts, "POST", "/api/v1/admin/users/1/ratings", map[string]any{
		"value": 80, "note": "хорошо", "rated_at": fixedRatedAt,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body=%s", resp.StatusCode, body)
	}
	m := decodeMap(t, body)
	if m["user_id"].(float64) != 1 {
		t.Errorf("user_id = %v, want 1", m["user_id"])
	}
	requireNum(t, m, "value", 80)
	if m["note"] != "хорошо" {
		t.Errorf("note = %v", m["note"])
	}
	if m["rated_on"] != "2026-12-17" {
		t.Errorf("rated_on = %v, want 2026-12-17", m["rated_on"])
	}
	if m["rated_for"] != "2026-12-17" {
		t.Errorf("rated_for = %v, want 2026-12-17 (default = rated_on)", m["rated_for"])
	}
	if id, _ := m["id"].(float64); id <= 0 {
		t.Errorf("rating id = %v, want positive", m["id"])
	}
}

func TestAdminCreateRatingUpsertSameDay(t *testing.T) {
	f := newFakeAuthStore()
	f.addUser(model.User{Name: "U", Email: "u@example.com", Timezone: "UTC"})
	ts := adminServer(t, f, adminTestCfg())

	resp, body := adminDo(t, ts, "POST", "/api/v1/admin/users/1/ratings", map[string]any{
		"value": 60, "note": "first", "rated_at": fixedRatedAt,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("first status = %d; body=%s", resp.StatusCode, body)
	}
	first := decodeMap(t, body)
	firstID := first["id"].(float64)

	// Вторая оценка на тот же местный день — заменяет первую (тот же id).
	resp, body = adminDo(t, ts, "POST", "/api/v1/admin/users/1/ratings", map[string]any{
		"value": 75, "note": "updated", "rated_at": "2026-12-17T20:00:00Z",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("second status = %d; body=%s", resp.StatusCode, body)
	}
	second := decodeMap(t, body)
	if second["id"].(float64) != firstID {
		t.Errorf("upsert created new id %v, want %v", second["id"], firstID)
	}
	requireNum(t, second, "value", 75)
	if second["note"] != "updated" {
		t.Errorf("note = %v, want updated", second["note"])
	}
	f.mu.Lock()
	n := len(f.ratings[1])
	f.mu.Unlock()
	if n != 1 {
		t.Errorf("ratings count = %d, want 1 (upsert per day)", n)
	}

	// Оценка за вчера (rated_at и rated_for вчера) — отдельная запись.
	yTime := time.Now().UTC().AddDate(0, 0, -1)
	yesterday := yTime.Format("2006-01-02")
	resp, body = adminDo(t, ts, "POST", "/api/v1/admin/users/1/ratings", map[string]any{
		"value": 50, "rated_for": yesterday, "rated_at": yTime.Format(time.RFC3339),
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("yesterday status = %d; body=%s", resp.StatusCode, body)
	}
	if m := decodeMap(t, body); m["rated_for"] != yesterday {
		t.Errorf("rated_for = %v, want %v", m["rated_for"], yesterday)
	}
	f.mu.Lock()
	n = len(f.ratings[1])
	f.mu.Unlock()
	if n != 2 {
		t.Errorf("ratings count = %d, want 2", n)
	}
}

func TestAdminCreateRatingValidation(t *testing.T) {
	twoDaysAgo := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02")
	tomorrow := time.Now().UTC().AddDate(0, 0, 1).Format("2006-01-02")
	cases := []struct {
		name   string
		body   any
		status int
		code   string
		lang   string
	}{
		{"value negative", map[string]any{"value": -1}, 400, "value_range", ""},
		{"value over 100", map[string]any{"value": 101}, 400, "value_range", ""},
		{"bad rated_at", map[string]any{"value": 50, "rated_at": "17.12.2026"}, 400, "rated_at_invalid", ""},
		{"bad rated_for format", map[string]any{"value": 50, "rated_for": "2026/12/17"}, 400, "rated_for_invalid", ""},
		{"future rated_for", map[string]any{"value": 50, "rated_for": tomorrow}, 400, "rated_for_invalid", ""},
		{"too old rated_for", map[string]any{"value": 50, "rated_for": twoDaysAgo}, 400, "rated_for_invalid", ""},
		{"rated_for invalid ru", map[string]any{"value": 50, "rated_for": "nope"}, 400, "rated_for_invalid", "ru"},
		{"invalid json", "{bad", 400, "invalid_json", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeAuthStore()
			f.addUser(model.User{Name: "U", Email: "u@example.com", Timezone: "UTC"})
			ts := adminServer(t, f, adminTestCfg())
			opts := []reqOpt{withHeader("X-Admin-Token", testAdminToken)}
			if tc.lang != "" {
				opts = append(opts, withHeader("Accept-Language", tc.lang))
			}
			resp, body := doReq(t, "POST", ts.URL+"/api/v1/admin/users/1/ratings", tc.body, opts...)
			requireErr(t, resp, body, tc.status, tc.code, tc.lang)
			f.mu.Lock()
			n := len(f.ratings[1])
			f.mu.Unlock()
			if n != 0 {
				t.Errorf("rating stored on rejected request: %d", n)
			}
		})
	}
}

func TestAdminCreateRatingValidRatedForToday(t *testing.T) {
	f := newFakeAuthStore()
	f.addUser(model.User{Name: "U", Email: "u@example.com", Timezone: "UTC"})
	ts := adminServer(t, f, adminTestCfg())
	today := time.Now().UTC().Format("2006-01-02")
	resp, body := adminDo(t, ts, "POST", "/api/v1/admin/users/1/ratings", map[string]any{
		"value": 0, "rated_for": today,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d; body=%s", resp.StatusCode, body)
	}
	requireNum(t, decodeMap(t, body), "value", 0)
}

func TestAdminCreateRatingErrors(t *testing.T) {
	f := newFakeAuthStore()
	f.addUser(model.User{Name: "U", Email: "u@example.com"})
	ts := adminServer(t, f, adminTestCfg())

	resp, body := adminDo(t, ts, "POST", "/api/v1/admin/users/999/ratings", map[string]any{"value": 50})
	requireErr(t, resp, body, http.StatusNotFound, "user_not_found", "")
	resp, body = adminDo(t, ts, "POST", "/api/v1/admin/users/abc/ratings", map[string]any{"value": 50})
	requireErr(t, resp, body, http.StatusBadRequest, "invalid_id", "")
	// нецелое value → ошибка декодирования JSON
	resp, body = adminDo(t, ts, "POST", "/api/v1/admin/users/1/ratings", map[string]any{"value": 50.5})
	requireErr(t, resp, body, http.StatusBadRequest, "invalid_json", "")
}

// ---------- DELETE /admin/users/{id}/ratings/{ratingID} ----------

func TestAdminDeleteRating(t *testing.T) {
	f := newFakeAuthStore()
	f.addUser(model.User{Name: "U", Email: "u@example.com", Timezone: "UTC"})
	ts := adminServer(t, f, adminTestCfg())

	// Две оценки: за сегодня и за вчера.
	resp, body := adminDo(t, ts, "POST", "/api/v1/admin/users/1/ratings", map[string]any{"value": 70, "rated_at": fixedRatedAt})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create today status = %d; body=%s", resp.StatusCode, body)
	}
	todayID := int64(decodeMap(t, body)["id"].(float64))
	yTime := time.Now().UTC().AddDate(0, 0, -1)
	yesterday := yTime.Format("2006-01-02")
	resp, body = adminDo(t, ts, "POST", "/api/v1/admin/users/1/ratings", map[string]any{
		"value": 40, "rated_for": yesterday, "rated_at": yTime.Format(time.RFC3339),
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create yesterday status = %d; body=%s", resp.StatusCode, body)
	}
	yesterdayID := int64(decodeMap(t, body)["id"].(float64))

	// Удаляем сегодняшнюю.
	resp, body = adminDo(t, ts, "DELETE", "/api/v1/admin/users/1/ratings/"+itoa(todayID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete status = %d, want 200; body=%s", resp.StatusCode, body)
	}
	m := decodeMap(t, body)
	requireNum(t, m, "deleted", float64(todayID))
	requireNum(t, m, "user_id", 1)
	f.mu.Lock()
	left := append([]*model.Rating(nil), f.ratings[1]...)
	f.mu.Unlock()
	if len(left) != 1 || left[0].ID != yesterdayID {
		t.Errorf("ratings left = %+v, want only id=%d", left, yesterdayID)
	}

	// Повторное удаление → 404 rating_not_found (в т.ч. с ru-локализацией).
	resp, body = doReq(t, "DELETE", ts.URL+"/api/v1/admin/users/1/ratings/"+itoa(todayID), nil,
		withHeader("X-Admin-Token", testAdminToken), withHeader("Accept-Language", "ru"))
	requireErr(t, resp, body, http.StatusNotFound, "rating_not_found", "ru")

	// Удаление вчерашней.
	resp, body = adminDo(t, ts, "DELETE", "/api/v1/admin/users/1/ratings/"+itoa(yesterdayID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete yesterday status = %d; body=%s", resp.StatusCode, body)
	}
	f.mu.Lock()
	n := len(f.ratings[1])
	f.mu.Unlock()
	if n != 0 {
		t.Errorf("ratings count = %d, want 0", n)
	}
}

func TestAdminDeleteRatingForeignAndNotFound(t *testing.T) {
	f := newFakeAuthStore()
	f.addUser(model.User{Name: "U1", Email: "u1@example.com", Timezone: "UTC"})
	f.addUser(model.User{Name: "U2", Email: "u2@example.com", Timezone: "UTC"})
	ts := adminServer(t, f, adminTestCfg())

	resp, body := adminDo(t, ts, "POST", "/api/v1/admin/users/2/ratings", map[string]any{"value": 55, "rated_at": fixedRatedAt})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create status = %d; body=%s", resp.StatusCode, body)
	}
	rid := int64(decodeMap(t, body)["id"].(float64))

	// Чужая оценка (rating принадлежит user 2, путь — user 1) → 404 и не удалена.
	resp, body = adminDo(t, ts, "DELETE", "/api/v1/admin/users/1/ratings/"+itoa(rid), nil)
	requireErr(t, resp, body, http.StatusNotFound, "rating_not_found", "")
	f.mu.Lock()
	n2 := len(f.ratings[2])
	f.mu.Unlock()
	if n2 != 1 {
		t.Errorf("foreign rating deleted: ratings[2] count = %d", n2)
	}

	// Несуществующий ratingID → 404.
	resp, body = adminDo(t, ts, "DELETE", "/api/v1/admin/users/1/ratings/9999", nil)
	requireErr(t, resp, body, http.StatusNotFound, "rating_not_found", "")

	// Несуществующий пользователь → 404 rating_not_found (оценки нет).
	resp, body = adminDo(t, ts, "DELETE", "/api/v1/admin/users/999/ratings/1", nil)
	requireErr(t, resp, body, http.StatusNotFound, "rating_not_found", "")

	// Невалидные id.
	resp, body = adminDo(t, ts, "DELETE", "/api/v1/admin/users/abc/ratings/1", nil)
	requireErr(t, resp, body, http.StatusBadRequest, "invalid_id", "")
	resp, body = adminDo(t, ts, "DELETE", "/api/v1/admin/users/1/ratings/abc", nil)
	requireErr(t, resp, body, http.StatusBadRequest, "invalid_id", "")
	resp, body = adminDo(t, ts, "DELETE", "/api/v1/admin/users/1/ratings/0", nil)
	requireErr(t, resp, body, http.StatusBadRequest, "invalid_id", "")
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// ---------- GET /admin/users и /admin/users/{id}: admin-представление (§3) ----------

func TestAdminUsersView(t *testing.T) {
	f := newFakeAuthStore()
	f.addUser(model.User{
		Name: "Анна", Email: "anna@example.com", Latitude: 55.75, Longitude: 37.62,
		Timezone: "Europe/Moscow", Locale: "ru", LocationSet: true,
		PasswordHash: pwHash(t, "secret-123"),
		BirthDate:    strPtr("1990-05-01"), SunSign: "Taurus",
		NotifyHour: intPtr(9), WebhookURL: strPtr("https://hook.example/a"),
	})
	f.addUser(model.User{Name: "Без всего"})
	f.addLink(1, "yandex", "y-1", "anna@example.com")
	f.addLink(1, "vk", "vk-1", "anna@example.com")
	ts := adminServer(t, f, adminTestCfg())

	// Оценка для агрегатов карточки/списка.
	resp, body := adminDo(t, ts, "POST", "/api/v1/admin/users/1/ratings", map[string]any{"value": 77, "rated_at": fixedRatedAt})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create rating status = %d; body=%s", resp.StatusCode, body)
	}

	resp, body = adminDo(t, ts, "GET", "/api/v1/admin/users", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /admin/users status = %d; body=%s", resp.StatusCode, body)
	}
	m := decodeMap(t, body)
	if m["count"].(float64) != 2 {
		t.Errorf("count = %v, want 2", m["count"])
	}
	items, ok := m["items"].([]any)
	if !ok || len(items) != 2 {
		t.Fatalf("items = %v, want 2 entries", m["items"])
	}
	first := items[0].(map[string]any)
	second := items[1].(map[string]any)

	// Пользователь 1: все поля admin-представления.
	if first["email"] != "anna@example.com" {
		t.Errorf("email = %v, want string", first["email"])
	}
	if first["location_set"] != true {
		t.Errorf("location_set = %v, want true", first["location_set"])
	}
	if first["has_password"] != true {
		t.Errorf("has_password = %v, want true", first["has_password"])
	}
	requireProviders(t, first, "vk", "yandex")
	requireNoToken(t, first)
	requireNum(t, first, "latitude", 55.75)
	requireNum(t, first, "longitude", 37.62)
	if first["timezone"] != "Europe/Moscow" || first["locale"] != "ru" {
		t.Errorf("tz/locale = %v/%v", first["timezone"], first["locale"])
	}
	requireNum(t, first, "ratings_count", 1)
	requireNull(t, first, "last_observation_at")
	if first["last_rating_at"] == nil {
		t.Errorf("last_rating_at = nil after rating create, want timestamp")
	}
	if first["notify_hour"].(float64) != 9 || first["webhook_url"] != "https://hook.example/a" {
		t.Errorf("notify fields = %v / %v", first["notify_hour"], first["webhook_url"])
	}

	// Пользователь 2: email отсутствует, координаты null, oauth_providers [].
	requireAbsent(t, second, "email")
	if second["location_set"] != false || second["has_password"] != false {
		t.Errorf("second location_set/has_password = %v/%v, want false/false", second["location_set"], second["has_password"])
	}
	requireNull(t, second, "latitude")
	requireNull(t, second, "longitude")
	requireEmptyProviders(t, second)
	requireNoToken(t, second)
	requireNum(t, second, "ratings_count", 0)
	if v, ok := second["last_rating_at"]; !ok || v != nil {
		t.Errorf("last_rating_at = %v (present=%v), want null", v, ok)
	}

	// GET /admin/users/{id} — тот же объект, что элемент списка.
	resp, body = adminDo(t, ts, "GET", "/api/v1/admin/users/1", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /admin/users/1 status = %d; body=%s", resp.StatusCode, body)
	}
	one := decodeMap(t, body)
	requireNoToken(t, one)
	if one["email"] != "anna@example.com" || one["has_password"] != true || one["location_set"] != true {
		t.Errorf("single view = %v", one)
	}
	requireProviders(t, one, "vk", "yandex")
	requireNum(t, one, "ratings_count", 1)

	// 404/400 для карточки.
	resp, body = adminDo(t, ts, "GET", "/api/v1/admin/users/999", nil)
	requireErr(t, resp, body, http.StatusNotFound, "user_not_found", "")
	resp, body = adminDo(t, ts, "GET", "/api/v1/admin/users/abc", nil)
	requireErr(t, resp, body, http.StatusBadRequest, "invalid_id", "")

	// Пользователь 2 без локации — карточка: latitude/longitude null, без email.
	resp, body = adminDo(t, ts, "GET", "/api/v1/admin/users/2", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /admin/users/2 status = %d; body=%s", resp.StatusCode, body)
	}
	two := decodeMap(t, body)
	requireAbsent(t, two, "email")
	requireNull(t, two, "latitude")
	requireNull(t, two, "longitude")
	requireEmptyProviders(t, two)
	requireNoToken(t, two)
}

// ---------- POST /admin/users/{id}/notify: admin-представление пользователя ----------

func TestAdminNotifyReturnsAdminView(t *testing.T) {
	f := newFakeAuthStore()
	seedPatchUser(t, f)
	ts := adminServer(t, f, adminTestCfg())
	resp, body := adminDo(t, ts, "POST", "/api/v1/admin/users/1/notify", map[string]any{
		"hour": 8, "webhook_url": "https://hook.example/notify",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d; body=%s", resp.StatusCode, body)
	}
	m := decodeMap(t, body)
	requireNoToken(t, m)
	requireNum(t, m, "notify_hour", 8)
	if m["webhook_url"] != "https://hook.example/notify" {
		t.Errorf("webhook_url = %v", m["webhook_url"])
	}
	requireEmptyProviders(t, m)
	if m["has_password"] != true {
		t.Errorf("has_password = %v, want true", m["has_password"])
	}
}

// ---------- store-level: UpdateUserAdmin применяет только заданные поля ----------

func TestAdminUserPatchStructZero(t *testing.T) {
	// Нулевой patch не должен ничего менять (страховка семантики absent).
	f := newFakeAuthStore()
	seedPatchUser(t, f)
	ts := adminServer(t, f, adminTestCfg())
	resp, body := adminDo(t, ts, "PATCH", "/api/v1/admin/users/1", map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d; body=%s", resp.StatusCode, body)
	}
	f.mu.Lock()
	got := *f.users[1]
	f.mu.Unlock()
	if got.Name != "Старое Имя" || got.Email != "old@example.com" || got.Latitude != 55.75 ||
		got.BirthDate == nil || *got.BirthDate != "1990-05-01" || got.NotifyHour == nil || *got.NotifyHour != 9 ||
		got.WebhookURL == nil || *got.WebhookURL != "https://hook.example/old" {
		t.Errorf("zero patch mutated user: %+v", got)
	}
	_ = store.AdminUserPatch{} // тип существует и используется хендлером
}
