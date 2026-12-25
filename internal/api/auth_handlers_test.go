package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"psp/internal/astro"
	"psp/internal/config"
	"psp/internal/i18n"
	"psp/internal/model"
	"psp/internal/oauth"
	"psp/internal/store"
)

// auth_handlers_test.go — тесты auth-хендлеров без БД: фейковый authStore +
// httptest-сервер с настоящим s.Routes() (проверяются и маршруты).

// ---------- фейковый authStore ----------

type fakeLink struct {
	provider       string
	providerUserID string
	userID         int64
	email          string
}

type fakeAuthStore struct {
	mu                 sync.Mutex
	users              map[int64]*model.User
	byToken            map[string]int64
	byEmail            map[string]int64
	links              map[string]fakeLink
	flows              map[string]*store.OAuthFlow
	pollIndex          map[string]string
	ratings            map[int64][]*model.Rating
	nextID             int64
	nextRatingID       int64
	deleteExpiredCalls int
	createFlowErr      error
	createUserErr      error
	pingErr            error
	// createUserHook вызывается в CreateUserWithAuth до проверки уникальности —
	// позволяет смоделировать гонку (email заняли между чтением и вставкой).
	createUserHook func(email string)
}

func newFakeAuthStore() *fakeAuthStore {
	return &fakeAuthStore{
		users:        make(map[int64]*model.User),
		byToken:      make(map[string]int64),
		byEmail:      make(map[string]int64),
		links:        make(map[string]fakeLink),
		flows:        make(map[string]*store.OAuthFlow),
		pollIndex:    make(map[string]string),
		ratings:      make(map[int64][]*model.Rating),
		nextID:       1,
		nextRatingID: 1,
	}
}

func linkKey(provider, providerUserID string) string {
	return provider + "\x00" + providerUserID
}

func (f *fakeAuthStore) addUser(u model.User) *model.User {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.addUserLocked(&u)
}

// addUserLocked добавляет пользователя; вызывается с удержанным mu.
func (f *fakeAuthStore) addUserLocked(u *model.User) *model.User {
	if u.ID == 0 {
		u.ID = f.nextID
		f.nextID++
	} else if u.ID >= f.nextID {
		f.nextID = u.ID + 1
	}
	if u.ApiToken == "" {
		u.ApiToken = fmt.Sprintf("tok_%d_secret", u.ID)
	}
	if u.CreatedAt.IsZero() {
		u.CreatedAt = time.Now().UTC()
	}
	u.UpdatedAt = u.CreatedAt
	cp := *u
	f.users[u.ID] = &cp
	f.byToken[u.ApiToken] = u.ID
	if e := normalizeEmail(u.Email); e != "" {
		f.byEmail[e] = u.ID
	}
	out := f.snapshotLocked(u)
	return &out
}

// snapshotLocked — копия пользователя с вычисляемыми полями (HasPassword,
// OAuthProviders), как их отдаёт реальный store.
func (f *fakeAuthStore) snapshotLocked(u *model.User) model.User {
	cp := *u
	cp.HasPassword = cp.PasswordHash != ""
	var provs []string
	for _, l := range f.links {
		if l.userID == u.ID {
			provs = append(provs, l.provider)
		}
	}
	sort.Strings(provs)
	cp.OAuthProviders = provs
	return cp
}

func (f *fakeAuthStore) countLocked(pred func(*model.User) bool) int {
	n := 0
	for _, u := range f.users {
		if pred(u) {
			n++
		}
	}
	return n
}

func (f *fakeAuthStore) userCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.users)
}

func (f *fakeAuthStore) linkCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.links)
}

func (f *fakeAuthStore) deleteExpiredCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.deleteExpiredCalls
}

func (f *fakeAuthStore) putFlow(flow store.OAuthFlow, pollToken string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if pollToken != "" {
		flow.PollTokenHash = oauth.HashPollToken(pollToken)
	}
	cp := flow
	f.flows[flow.State] = &cp
	if cp.PollTokenHash != "" {
		f.pollIndex[cp.PollTokenHash] = cp.State
	}
}

func (f *fakeAuthStore) getFlow(state string) *store.OAuthFlow {
	f.mu.Lock()
	defer f.mu.Unlock()
	fl, ok := f.flows[state]
	if !ok {
		return nil
	}
	cp := *fl
	return &cp
}

func (f *fakeAuthStore) flowCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.flows)
}

func (f *fakeAuthStore) addLink(userID int64, provider, providerUserID, email string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.links[linkKey(provider, providerUserID)] = fakeLink{provider: provider, providerUserID: providerUserID, userID: userID, email: email}
}

// --- реализация authStore ---

func (f *fakeAuthStore) GetUser(_ context.Context, id int64) (*model.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	u, ok := f.users[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	cp := f.snapshotLocked(u)
	return &cp, nil
}

func (f *fakeAuthStore) GetUserByToken(_ context.Context, token string) (*model.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if token == "" {
		return nil, store.ErrNotFound
	}
	id, ok := f.byToken[token]
	if !ok {
		return nil, store.ErrNotFound
	}
	u, ok := f.users[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	cp := f.snapshotLocked(u)
	return &cp, nil
}

func (f *fakeAuthStore) GetUserByEmail(_ context.Context, email string) (*model.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	email = normalizeEmail(email)
	if email == "" {
		return nil, store.ErrNotFound
	}
	id, ok := f.byEmail[email]
	if !ok {
		return nil, store.ErrNotFound
	}
	u, ok := f.users[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	cp := f.snapshotLocked(u)
	return &cp, nil
}

func (f *fakeAuthStore) CreateUserWithAuth(_ context.Context, email, passwordHash, name string, lat, lon *float64, tz, locale string, birthDate *string, sunSign string) (*model.User, error) {
	if f.createUserHook != nil {
		f.createUserHook(email)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.createUserErr != nil {
		return nil, f.createUserErr
	}
	email = normalizeEmail(email)
	if email != "" {
		if _, ok := f.byEmail[email]; ok {
			return nil, store.ErrEmailTaken
		}
	}
	u := &model.User{
		Name:         name,
		Email:        email,
		Timezone:     tz,
		Locale:       locale,
		LocationSet:  lat != nil && lon != nil,
		PasswordHash: passwordHash,
		BirthDate:    birthDate,
		SunSign:      sunSign,
		CreatedAt:    time.Now().UTC(),
		UpdatedAt:    time.Now().UTC(),
	}
	if lat != nil {
		u.Latitude = *lat
	}
	if lon != nil {
		u.Longitude = *lon
	}
	u.ID = f.nextID
	f.nextID++
	u.ApiToken = fmt.Sprintf("tok_%d_secret", u.ID)
	f.users[u.ID] = u
	f.byToken[u.ApiToken] = u.ID
	if email != "" {
		f.byEmail[email] = u.ID
	}
	cp := f.snapshotLocked(u)
	return &cp, nil
}

func (f *fakeAuthStore) UpdatePasswordHash(_ context.Context, id int64, hash string) (*model.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	u, ok := f.users[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	u.PasswordHash = hash
	u.UpdatedAt = time.Now().UTC()
	cp := f.snapshotLocked(u)
	return &cp, nil
}

func (f *fakeAuthStore) CreateOAuthFlow(_ context.Context, flow store.OAuthFlow) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.createFlowErr != nil {
		return f.createFlowErr
	}
	cp := flow
	f.flows[flow.State] = &cp
	if flow.PollTokenHash != "" {
		f.pollIndex[flow.PollTokenHash] = flow.State
	}
	return nil
}

func (f *fakeAuthStore) GetOAuthFlowByState(_ context.Context, state string) (*store.OAuthFlow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if state == "" {
		return nil, store.ErrNotFound
	}
	fl, ok := f.flows[state]
	if !ok {
		return nil, store.ErrNotFound
	}
	cp := *fl
	return &cp, nil
}

func (f *fakeAuthStore) GetOAuthFlowByPollToken(_ context.Context, pollToken string) (*store.OAuthFlow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if pollToken == "" {
		return nil, store.ErrNotFound
	}
	state, ok := f.pollIndex[oauth.HashPollToken(pollToken)]
	if !ok {
		return nil, store.ErrNotFound
	}
	fl, ok := f.flows[state]
	if !ok {
		return nil, store.ErrNotFound
	}
	cp := *fl
	return &cp, nil
}

func (f *fakeAuthStore) UpdateOAuthFlow(_ context.Context, state, status string, resultUserID *int64, errorCode string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	fl, ok := f.flows[state]
	if !ok {
		return store.ErrNotFound
	}
	fl.Status = status
	fl.ResultUserID = resultUserID
	fl.ErrorCode = errorCode
	return nil
}

func (f *fakeAuthStore) DeleteExpiredOAuthFlows(_ context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleteExpiredCalls++
	return nil
}

func (f *fakeAuthStore) DeleteOAuthFlow(_ context.Context, state string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	fl, ok := f.flows[state]
	if !ok {
		return nil
	}
	if fl.PollTokenHash != "" {
		delete(f.pollIndex, fl.PollTokenHash)
	}
	delete(f.flows, state)
	return nil
}

func (f *fakeAuthStore) GetOAuthLink(_ context.Context, provider, providerUserID string) (int64, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, ok := f.links[linkKey(provider, providerUserID)]
	if !ok {
		return 0, "", store.ErrNotFound
	}
	return l.userID, l.email, nil
}

// LinkOAuth зеркалит ограничения реального store: PK (provider,
// provider_user_id) и unique (user_id, provider).
func (f *fakeAuthStore) LinkOAuth(_ context.Context, userID int64, provider, providerUserID, email string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.users[userID]; !ok {
		return store.ErrNotFound
	}
	if _, ok := f.links[linkKey(provider, providerUserID)]; ok {
		return store.ErrOAuthAlreadyLinked
	}
	for _, l := range f.links {
		if l.userID == userID && l.provider == provider {
			return store.ErrOAuthAlreadyLinked
		}
	}
	f.links[linkKey(provider, providerUserID)] = fakeLink{
		provider: provider, providerUserID: providerUserID, userID: userID, email: normalizeEmail(email),
	}
	return nil
}

func (f *fakeAuthStore) UnlinkOAuth(_ context.Context, userID int64, provider string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	u, ok := f.users[userID]
	if !ok {
		return store.ErrNotFound
	}
	foundKey := ""
	for k, l := range f.links {
		if l.userID == userID && l.provider == provider {
			foundKey = k
			break
		}
	}
	if foundKey == "" {
		return store.ErrNotFound
	}
	delete(f.links, foundKey)
	if u.PasswordHash == "" {
		left := 0
		for _, l := range f.links {
			if l.userID == userID {
				left++
			}
		}
		if left == 0 {
			// Возвращаем связь обратно — как откат транзакции в store.
			f.links[foundKey] = fakeLink{provider: provider, providerUserID: strings.TrimPrefix(foundKey, provider+"\x00"), userID: userID}
			return store.ErrOAuthLastMethod
		}
	}
	return nil
}

func (f *fakeAuthStore) GetUserByOAuth(_ context.Context, provider, providerUserID string) (*model.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, ok := f.links[linkKey(provider, providerUserID)]
	if !ok {
		return nil, store.ErrNotFound
	}
	u, ok := f.users[l.userID]
	if !ok {
		return nil, store.ErrNotFound
	}
	cp := f.snapshotLocked(u)
	return &cp, nil
}

func (f *fakeAuthStore) GetOAuthProviders(_ context.Context, userID int64) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var provs []string
	for _, l := range f.links {
		if l.userID == userID {
			provs = append(provs, l.provider)
		}
	}
	sort.Strings(provs)
	return provs, nil
}

// --- admin-эндпоинты (admin_users.go) ---

// Ping — имитация доступности БД (для GET /admin/info).
func (f *fakeAuthStore) Ping(context.Context) error { return f.pingErr }

// UpdateUserAdmin — та же семантика, что store.UpdateUserAdmin: поля patch
// применяются точечно (nil — не трогать), email проверяется на уникальность,
// пустой email/birth_date очищают значение.
func (f *fakeAuthStore) UpdateUserAdmin(_ context.Context, id int64, p store.AdminUserPatch) (*model.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	u, ok := f.users[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	// Уникальность email проверяется ДО любых мутаций — как атомарный UPDATE.
	if p.Email != nil && *p.Email != "" {
		e := normalizeEmail(*p.Email)
		if other, exists := f.byEmail[e]; exists && other != id {
			return nil, store.ErrEmailTaken
		}
	}
	if p.Name != nil {
		u.Name = *p.Name
	}
	if p.Email != nil {
		old := normalizeEmail(u.Email)
		if *p.Email == "" {
			delete(f.byEmail, old)
			u.Email = ""
		} else {
			e := normalizeEmail(*p.Email)
			if old != "" && old != e {
				delete(f.byEmail, old)
			}
			u.Email = e
			f.byEmail[e] = id
		}
	}
	if p.Locale != nil {
		u.Locale = *p.Locale
	}
	if p.ClearLocation {
		u.Latitude, u.Longitude, u.LocationSet = 0, 0, false
	} else if p.Latitude != nil && p.Longitude != nil {
		u.Latitude, u.Longitude, u.LocationSet = *p.Latitude, *p.Longitude, true
	}
	if p.Timezone != nil {
		u.Timezone = *p.Timezone
	}
	if p.BirthDate != nil {
		if *p.BirthDate == "" {
			u.BirthDate = nil
			u.SunSign = ""
		} else {
			bd := *p.BirthDate
			u.BirthDate = &bd
			u.SunSign = p.SunSign
		}
	}
	if p.SetNotifyHour {
		if p.NotifyHour == nil {
			u.NotifyHour = nil
		} else {
			h := *p.NotifyHour
			u.NotifyHour = &h
		}
	}
	if p.SetWebhook {
		if p.WebhookURL == nil {
			u.WebhookURL = nil
		} else {
			w := *p.WebhookURL
			u.WebhookURL = &w
		}
	}
	u.UpdatedAt = time.Now().UTC()
	cp := f.snapshotLocked(u)
	return &cp, nil
}

// UpsertRating — одна оценка на местный день (upsert по (user_id, rated_on)),
// как store.UpsertRating.
func (f *fakeAuthStore) UpsertRating(_ context.Context, userID int64, value int, note string, ratedAt time.Time, ratedFor, tz string) (*model.Rating, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.users[userID]; !ok {
		return nil, store.ErrNotFound
	}
	loc := time.UTC
	if tz != "" {
		if l, err := time.LoadLocation(tz); err == nil {
			loc = l
		}
	}
	ratedOn := ratedAt.In(loc).Format("2006-01-02")
	if ratedFor == "" {
		ratedFor = ratedOn
	}
	now := time.Now().UTC()
	for _, rt := range f.ratings[userID] {
		if rt.RatedFor == ratedFor {
			rt.Value, rt.Note, rt.RatedAt, rt.RatedOn, rt.ReceivedAt = value, note, ratedAt, ratedOn, now
			cp := *rt
			return &cp, nil
		}
	}
	rt := &model.Rating{
		ID: f.nextRatingID, UserID: userID, Value: value, Note: note,
		RatedAt: ratedAt, RatedOn: ratedOn, RatedFor: ratedFor,
		ReceivedAt: now, FirstReceivedAt: now,
	}
	f.nextRatingID++
	f.ratings[userID] = append(f.ratings[userID], rt)
	cp := *rt
	return &cp, nil
}

// DeleteRating — удаление оценки пользователя; нет такой/чужая → ErrNotFound.
func (f *fakeAuthStore) DeleteRating(_ context.Context, userID, ratingID int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	list := f.ratings[userID]
	for i, rt := range list {
		if rt.ID == ratingID {
			f.ratings[userID] = append(list[:i], list[i+1:]...)
			return nil
		}
	}
	return store.ErrNotFound
}

// userStatLocked — пользователь + агрегаты (для GET /admin/users и /{id});
// наблюдений в фейке нет, поэтому LastObsAt всегда nil.
func (f *fakeAuthStore) userStatLocked(id int64) store.UserStat {
	st := store.UserStat{User: f.snapshotLocked(f.users[id]), RatingsCount: int64(len(f.ratings[id]))}
	for _, rt := range f.ratings[id] {
		t := rt.RatedAt
		if st.LastRatingAt == nil || t.After(*st.LastRatingAt) {
			tt := t
			st.LastRatingAt = &tt
		}
	}
	return st
}

func (f *fakeAuthStore) ListUserStats(context.Context) ([]store.UserStat, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ids := make([]int64, 0, len(f.users))
	for id := range f.users {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := make([]store.UserStat, 0, len(ids))
	for _, id := range ids {
		out = append(out, f.userStatLocked(id))
	}
	return out, nil
}

func (f *fakeAuthStore) UserStatByID(_ context.Context, id int64) (*store.UserStat, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.users[id]; !ok {
		return nil, store.ErrNotFound
	}
	st := f.userStatLocked(id)
	return &st, nil
}

// SetNotify — перезапись часа и webhook дайджеста (как store.SetNotify).
func (f *fakeAuthStore) SetNotify(_ context.Context, id int64, hour *int, webhook *string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	u, ok := f.users[id]
	if !ok {
		return store.ErrNotFound
	}
	if hour == nil {
		u.NotifyHour = nil
	} else {
		h := *hour
		u.NotifyHour = &h
	}
	if webhook == nil {
		u.WebhookURL = nil
	} else {
		w := *webhook
		u.WebhookURL = &w
	}
	u.UpdatedAt = time.Now().UTC()
	return nil
}

// ---------- HTTP/тестовые хелперы ----------

const testPassword = "correct-horse-1"

func testCfg() config.Config {
	return config.Config{
		PublicURL:          "https://psp.example",
		HTTPTimeout:        5 * time.Second,
		RateRPS:            100000,
		RateBurst:          100000,
		YandexClientID:     "yandex-id",
		YandexClientSecret: "yandex-secret",
		VKClientID:         "vk-id",
		VKClientSecret:     "vk-secret",
		GoogleClientID:     "google-id",
		GoogleClientSecret: "google-secret",
	}
}

func pwHash(t *testing.T, pw string) string {
	t.Helper()
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcryptCost)
	if err != nil {
		t.Fatalf("bcrypt: %v", err)
	}
	return string(h)
}

// newAuthTestServer поднимает httptest-сервер с реальным Server.Routes().
// store/agg не нужны: auth-маршруты работают через s.authStore() и s.oauthService().
func newAuthTestServer(t *testing.T, f authStore, cfg config.Config, svc *oauth.Service) *httptest.Server {
	t.Helper()
	if svc == nil {
		svc = newOAuthService(cfg)
	}
	s := &Server{cfg: cfg, auth: f, oauth: svc}
	ts := httptest.NewServer(s.Routes())
	t.Cleanup(ts.Close)
	return ts
}

func svcWithOverrides(cfg config.Config, provider string, ep oauth.Endpoints) *oauth.Service {
	return oauth.NewService(oauth.ServiceOptions{
		PublicURL:          cfg.PublicURL,
		HTTPTimeout:        cfg.HTTPTimeout,
		YandexClientID:     cfg.YandexClientID,
		YandexClientSecret: cfg.YandexClientSecret,
		VKClientID:         cfg.VKClientID,
		VKClientSecret:     cfg.VKClientSecret,
		GoogleClientID:     cfg.GoogleClientID,
		GoogleClientSecret: cfg.GoogleClientSecret,
		Overrides:          map[string]oauth.Endpoints{provider: ep},
	})
}

type reqOpt func(*http.Request)

func withHeader(k, v string) reqOpt {
	return func(r *http.Request) { r.Header.Set(k, v) }
}

func withToken(tok string) reqOpt {
	return withHeader("Authorization", "Bearer "+tok)
}

func doReq(t *testing.T, method, rawURL string, body any, opts ...reqOpt) (*http.Response, []byte) {
	t.Helper()
	var rdr io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rdr = strings.NewReader(b)
	case []byte:
		rdr = bytes.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, rawURL, rdr)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, o := range opts {
		o(req)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, rawURL, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp, data
}

func decodeMap(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("decode JSON %q: %v", data, err)
	}
	return m
}

func decodeUser(t *testing.T, data []byte) model.User {
	t.Helper()
	var u model.User
	if err := json.Unmarshal(data, &u); err != nil {
		t.Fatalf("decode user %q: %v", data, err)
	}
	return u
}

type apiError struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func decodeErr(t *testing.T, data []byte) apiError {
	t.Helper()
	var e apiError
	if err := json.Unmarshal(data, &e); err != nil {
		t.Fatalf("decode error %q: %v", data, err)
	}
	return e
}

// requireErr проверяет статус и код ошибки; при wantLang != "" — сообщение
// должно совпадать с каталогом i18n для этого языка (и не быть самим кодом).
func requireErr(t *testing.T, resp *http.Response, body []byte, status int, code, wantLang string) {
	t.Helper()
	if resp.StatusCode != status {
		t.Fatalf("status = %d, want %d; body=%s", resp.StatusCode, status, body)
	}
	e := decodeErr(t, body)
	if e.Error.Code != code {
		t.Fatalf("error.code = %q, want %q; body=%s", e.Error.Code, code, body)
	}
	if e.Error.Message == "" || e.Error.Message == code {
		t.Fatalf("error.message for %q is empty/untranslated: %q", code, e.Error.Message)
	}
	if wantLang != "" {
		if want := i18n.Message(wantLang, code); e.Error.Message != want {
			t.Fatalf("error.message = %q, want %q (lang %s)", e.Error.Message, want, wantLang)
		}
	}
}

func requireHTML(t *testing.T, resp *http.Response, body []byte, status int, contains ...string) {
	t.Helper()
	if resp.StatusCode != status {
		t.Fatalf("status = %d, want %d; body=%s", resp.StatusCode, status, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want text/html; charset=utf-8", ct)
	}
	page := string(body)
	for _, want := range contains {
		if !strings.Contains(page, want) {
			t.Fatalf("HTML missing %q; body=%s", want, page)
		}
	}
}

// makeFlow — pending-flow с будущим сроком действия.
func makeFlow(state, provider, mode, locale string, linkUserID *int64) store.OAuthFlow {
	now := time.Now().UTC()
	return store.OAuthFlow{
		State:      state,
		Provider:   provider,
		Mode:       mode,
		LinkUserID: linkUserID,
		Locale:     locale,
		Status:     "pending",
		CreatedAt:  now,
		ExpiresAt:  now.Add(oauth.FlowTTL),
	}
}

// yandexStubs поднимает заглушки token/info для Yandex ID.
func yandexStubs(t *testing.T, tokenBody, profileBody string) (tokenURL, profileURL string) {
	t.Helper()
	tok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method", http.StatusMethodNotAllowed)
			return
		}
		if err := r.ParseForm(); err != nil || r.PostForm.Get("code") == "" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(tokenBody))
	}))
	t.Cleanup(tok.Close)
	prof := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(profileBody))
	}))
	t.Cleanup(prof.Close)
	return tok.URL, prof.URL
}

// ---------- GET /api/v1/auth/providers ----------

func TestAuthProvidersHandler(t *testing.T) {
	// Настроены все три провайдера.
	f := newFakeAuthStore()
	ts := newAuthTestServer(t, f, testCfg(), nil)
	resp, body := doReq(t, "GET", ts.URL+"/api/v1/auth/providers", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body=%s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q", ct)
	}
	var out struct {
		Providers []oauth.Info `json:"providers"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode: %v (body=%s)", err, body)
	}
	if len(out.Providers) != 3 {
		t.Fatalf("providers = %d, want 3", len(out.Providers))
	}
	wantIDs := []string{oauth.ProviderYandex, oauth.ProviderVK, oauth.ProviderGoogle}
	wantLabels := []string{"Yandex", "VK ID", "Google"}
	for i, p := range out.Providers {
		if p.ID != wantIDs[i] || p.Label != wantLabels[i] || !p.Enabled {
			t.Errorf("providers[%d] = %+v, want id=%q label=%q enabled", i, p, wantIDs[i], wantLabels[i])
		}
	}
	// Секреты и client_id не должны утекать в публичный ответ.
	raw := string(body)
	for _, secret := range []string{"yandex-secret", "yandex-id", "vk-secret", "google-secret", "client_secret"} {
		if strings.Contains(raw, secret) {
			t.Errorf("providers response leaks %q: %s", secret, raw)
		}
	}

	// Ничего не настроено → все disabled.
	f2 := newFakeAuthStore()
	cfgEmpty := testCfg()
	cfgEmpty.YandexClientID, cfgEmpty.YandexClientSecret = "", ""
	cfgEmpty.VKClientID, cfgEmpty.VKClientSecret = "", ""
	cfgEmpty.GoogleClientID, cfgEmpty.GoogleClientSecret = "", ""
	ts2 := newAuthTestServer(t, f2, cfgEmpty, nil)
	resp, body = doReq(t, "GET", ts2.URL+"/api/v1/auth/providers", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body=%s", resp.StatusCode, body)
	}
	out.Providers = nil
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Providers) != 3 {
		t.Fatalf("providers = %d, want 3", len(out.Providers))
	}
	for _, p := range out.Providers {
		if p.Enabled {
			t.Errorf("provider %q enabled without creds", p.ID)
		}
	}
}

// ---------- POST /api/v1/auth/register ----------

func TestAuthRegisterHandler(t *testing.T) {
	t.Run("success with coords and birth_date", func(t *testing.T) {
		f := newFakeAuthStore()
		ts := newAuthTestServer(t, f, testCfg(), nil)
		resp, body := doReq(t, "POST", ts.URL+"/api/v1/auth/register", map[string]any{
			"email":      "  New.User@Example.COM ",
			"password":   testPassword,
			"name":       "  Иван  ",
			"locale":     "ru-RU",
			"latitude":   55.7558,
			"longitude":  37.6173,
			"birth_date": "1990-08-01",
		})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("status = %d, want 201; body=%s", resp.StatusCode, body)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			t.Errorf("Content-Type = %q", ct)
		}
		u := decodeUser(t, body)
		if u.ID == 0 {
			t.Error("id = 0")
		}
		if u.Email != "new.user@example.com" {
			t.Errorf("email = %q, want normalized", u.Email)
		}
		if u.Name != "Иван" {
			t.Errorf("name = %q, want trimmed", u.Name)
		}
		if u.Locale != "ru" {
			t.Errorf("locale = %q, want ru", u.Locale)
		}
		if !u.LocationSet || u.Latitude != 55.7558 || u.Longitude != 37.6173 {
			t.Errorf("location fields = (%v, %v, %v)", u.LocationSet, u.Latitude, u.Longitude)
		}
		if u.Timezone != "UTC" {
			t.Errorf("timezone = %q, want UTC (agg нет)", u.Timezone)
		}
		if !u.HasPassword {
			t.Error("has_password = false, want true")
		}
		if u.ApiToken == "" {
			t.Error("api_token is empty in register response")
		}
		wantSign, err := astro.SunSignAt("1990-08-01")
		if err != nil {
			t.Fatalf("SunSignAt: %v", err)
		}
		if u.BirthDate == nil || *u.BirthDate != "1990-08-01" || u.SunSign != wantSign {
			t.Errorf("birth_date/sun_sign = %v / %q, want 1990-08-01 / %q", u.BirthDate, u.SunSign, wantSign)
		}
		// В JSON нет password_hash, но в фейке лежит bcrypt-хеш.
		if strings.Contains(string(body), "password_hash") {
			t.Errorf("response leaks password_hash: %s", body)
		}
		stored, err := f.GetUser(context.Background(), u.ID)
		if err != nil {
			t.Fatalf("stored user: %v", err)
		}
		if err := bcrypt.CompareHashAndPassword([]byte(stored.PasswordHash), []byte(testPassword)); err != nil {
			t.Errorf("stored hash does not match password: %v", err)
		}
		if c, _ := bcrypt.Cost([]byte(stored.PasswordHash)); c != bcryptCost {
			t.Errorf("bcrypt cost = %d, want %d", c, bcryptCost)
		}
		if got, _ := f.GetUserByToken(context.Background(), u.ApiToken); got == nil || got.ID != u.ID {
			t.Errorf("api_token does not authenticate the new user")
		}
	})

	t.Run("minimal: name defaults to local-part, no location", func(t *testing.T) {
		f := newFakeAuthStore()
		ts := newAuthTestServer(t, f, testCfg(), nil)
		resp, body := doReq(t, "POST", ts.URL+"/api/v1/auth/register", map[string]any{
			"email":    "john.doe+tag@example.com",
			"password": "12345678",
		}, withHeader("Accept-Language", "ru-RU,ru;q=0.9"))
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("status = %d; body=%s", resp.StatusCode, body)
		}
		u := decodeUser(t, body)
		if u.Name != "john.doe+tag" {
			t.Errorf("name = %q, want local part", u.Name)
		}
		if u.LocationSet || u.Latitude != 0 || u.Longitude != 0 {
			t.Errorf("location = (%v, %v, %v), want unset", u.LocationSet, u.Latitude, u.Longitude)
		}
		if u.Timezone != "UTC" {
			t.Errorf("timezone = %q, want UTC", u.Timezone)
		}
		if u.Locale != "ru" {
			t.Errorf("locale = %q, want ru (Accept-Language)", u.Locale)
		}
		if u.SunSign != "" || u.BirthDate != nil {
			t.Errorf("birth fields = %q / %v, want empty", u.SunSign, u.BirthDate)
		}
	})

	t.Run("validation errors", func(t *testing.T) {
		f := newFakeAuthStore()
		ts := newAuthTestServer(t, f, testCfg(), nil)
		cases := []struct {
			name     string
			body     any
			status   int
			code     string
			opts     []reqOpt
			wantLang string
		}{
			{"bad json", `{not json`, 400, "invalid_json", nil, ""},
			{"bad email", map[string]any{"email": "not-an-email", "password": testPassword}, 400, "email_invalid", nil, "en"},
			{"empty email", map[string]any{"email": "   ", "password": testPassword}, 400, "email_invalid", nil, ""},
			{"short password", map[string]any{"email": "a@b.co", "password": "1234567"}, 400, "password_too_short", nil, "en"},
			{"long password", map[string]any{"email": "a@b.co", "password": strings.Repeat("x", 73)}, 400, "password_too_long", nil, "en"},
			{"lat without lon", map[string]any{"email": "a@b.co", "password": testPassword, "latitude": 55.0}, 400, "invalid_coords", nil, ""},
			{"lon without lat", map[string]any{"email": "a@b.co", "password": testPassword, "longitude": 37.0}, 400, "invalid_coords", nil, ""},
			{"lat out of range", map[string]any{"email": "a@b.co", "password": testPassword, "latitude": 91.0, "longitude": 37.0}, 400, "invalid_coords", nil, ""},
			{"lon out of range", map[string]any{"email": "a@b.co", "password": testPassword, "latitude": 55.0, "longitude": 181.0}, 400, "invalid_coords", nil, ""},
			{"bad birth_date", map[string]any{"email": "a@b.co", "password": testPassword, "birth_date": "1990-13-40"}, 400, "birth_date_invalid", nil, ""},
			// Локаль ошибки: явный locale в теле важнее Accept-Language; ?lang= важнее всего.
			{"locale ru from body", map[string]any{"email": "bad", "password": "x", "locale": "ru"}, 400, "email_invalid", []reqOpt{withHeader("Accept-Language", "en")}, "ru"},
			{"locale ru from accept", map[string]any{"email": "bad", "password": "x"}, 400, "email_invalid", []reqOpt{withHeader("Accept-Language", "ru")}, "ru"},
			{"lang query overrides", map[string]any{"email": "bad", "password": "x", "locale": "ru"}, 400, "email_invalid", []reqOpt{withHeader("Accept-Language", "ru")}, ""},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				url := ts.URL + "/api/v1/auth/register"
				opts := c.opts
				if c.name == "lang query overrides" {
					url += "?lang=en"
					c.wantLang = "en"
				}
				resp, body := doReq(t, "POST", url, c.body, opts...)
				requireErr(t, resp, body, c.status, c.code, c.wantLang)
			})
		}
		if n := f.userCount(); n != 0 {
			t.Errorf("users created on invalid requests: %d", n)
		}
	})

	t.Run("email taken", func(t *testing.T) {
		f := newFakeAuthStore()
		f.addUser(model.User{Name: "First", Email: "taken@example.com", PasswordHash: pwHash(t, "password-1"), Timezone: "UTC", Locale: "en"})
		ts := newAuthTestServer(t, f, testCfg(), nil)
		resp, body := doReq(t, "POST", ts.URL+"/api/v1/auth/register", map[string]any{
			"email": "  TAKEN@Example.com ", "password": testPassword, "locale": "ru",
		})
		requireErr(t, resp, body, http.StatusConflict, "email_taken", "ru")
		if n := f.userCount(); n != 1 {
			t.Errorf("user count = %d, want 1", n)
		}
	})

	t.Run("empty birth_date allowed", func(t *testing.T) {
		f := newFakeAuthStore()
		ts := newAuthTestServer(t, f, testCfg(), nil)
		resp, body := doReq(t, "POST", ts.URL+"/api/v1/auth/register", map[string]any{
			"email": "b@example.com", "password": testPassword, "birth_date": "",
		})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("status = %d, body=%s", resp.StatusCode, body)
		}
		u := decodeUser(t, body)
		if u.SunSign != "" || u.BirthDate == nil || *u.BirthDate != "" {
			t.Errorf("birth = %q / %v, want empty string/empty sign", u.SunSign, u.BirthDate)
		}
	})
}

// ---------- POST /api/v1/auth/login ----------

func TestAuthLoginHandler(t *testing.T) {
	f := newFakeAuthStore()
	hash := pwHash(t, testPassword)
	alice := f.addUser(model.User{Name: "Alice", Email: "alice@example.com", PasswordHash: hash, Timezone: "Europe/Moscow", Locale: "ru", Latitude: 55.75, Longitude: 37.61, LocationSet: true})
	// OAuth-only пользователь: пароля нет.
	f.addUser(model.User{Name: "OAuthOnly", Email: "oauth@example.com", Timezone: "UTC", Locale: "en"})
	ts := newAuthTestServer(t, f, testCfg(), nil)

	t.Run("success, case-insensitive email", func(t *testing.T) {
		resp, body := doReq(t, "POST", ts.URL+"/api/v1/auth/login", map[string]any{
			"email": "  ALICE@Example.COM ", "password": testPassword,
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, body=%s", resp.StatusCode, body)
		}
		u := decodeUser(t, body)
		if u.ID != alice.ID || u.Email != "alice@example.com" || u.Name != "Alice" {
			t.Errorf("user = %+v", u)
		}
		if u.ApiToken != alice.ApiToken {
			t.Errorf("api_token = %q, want %q", u.ApiToken, alice.ApiToken)
		}
		if !u.HasPassword || !u.LocationSet {
			t.Errorf("has_password/location_set = %v/%v, want true/true", u.HasPassword, u.LocationSet)
		}
		if strings.Contains(string(body), "password_hash") {
			t.Errorf("response leaks password_hash: %s", body)
		}
	})

	t.Run("wrong password", func(t *testing.T) {
		resp, body := doReq(t, "POST", ts.URL+"/api/v1/auth/login", map[string]any{
			"email": "alice@example.com", "password": "wrong-password",
		})
		requireErr(t, resp, body, http.StatusUnauthorized, "invalid_credentials", "en")
		if strings.Contains(string(body), alice.ApiToken) {
			t.Errorf("error response leaks api_token: %s", body)
		}
	})

	t.Run("unknown email", func(t *testing.T) {
		resp, body := doReq(t, "POST", ts.URL+"/api/v1/auth/login", map[string]any{
			"email": "nobody@example.com", "password": testPassword,
		}, withHeader("Accept-Language", "ru"))
		requireErr(t, resp, body, http.StatusUnauthorized, "invalid_credentials", "ru")
	})

	t.Run("oauth-only user cannot log in by password", func(t *testing.T) {
		resp, body := doReq(t, "POST", ts.URL+"/api/v1/auth/login", map[string]any{
			"email": "oauth@example.com", "password": testPassword,
		})
		requireErr(t, resp, body, http.StatusUnauthorized, "invalid_credentials", "")
	})

	t.Run("unknown email and wrong password are indistinguishable", func(t *testing.T) {
		resp1, body1 := doReq(t, "POST", ts.URL+"/api/v1/auth/login", map[string]any{"email": "nobody@example.com", "password": "wrong-password"})
		resp2, body2 := doReq(t, "POST", ts.URL+"/api/v1/auth/login", map[string]any{"email": "alice@example.com", "password": "wrong-password"})
		if resp1.StatusCode != resp2.StatusCode || string(body1) != string(body2) {
			t.Errorf("responses differ:\nunknown: %d %s\nexisting: %d %s", resp1.StatusCode, body1, resp2.StatusCode, body2)
		}
	})

	t.Run("invalid json", func(t *testing.T) {
		resp, body := doReq(t, "POST", ts.URL+"/api/v1/auth/login", `{"email":`)
		requireErr(t, resp, body, http.StatusBadRequest, "invalid_json", "")
	})
}

// ---------- POST /api/v1/users/{id}/password ----------

func TestChangePasswordHandler(t *testing.T) {
	setup := func(t *testing.T) (*fakeAuthStore, *httptest.Server, model.User) {
		t.Helper()
		f := newFakeAuthStore()
		u := f.addUser(model.User{Name: "Alice", Email: "alice@example.com", PasswordHash: pwHash(t, testPassword), Timezone: "UTC", Locale: "ru", ApiToken: "tok-alice"})
		ts := newAuthTestServer(t, f, testCfg(), nil)
		return f, ts, *u
	}
	pwURL := func(ts *httptest.Server, id int64) string {
		return fmt.Sprintf("%s/api/v1/users/%d/password", ts.URL, id)
	}

	t.Run("success", func(t *testing.T) {
		f, ts, u := setup(t)
		resp, body := doReq(t, "POST", pwURL(ts, u.ID), map[string]any{
			"current_password": testPassword, "new_password": "new-password-2",
		}, withToken("tok-alice"))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, body=%s", resp.StatusCode, body)
		}
		got := decodeUser(t, body)
		if got.ID != u.ID || !got.HasPassword {
			t.Errorf("response user = %+v", got)
		}
		if got.ApiToken != "" {
			t.Errorf("api_token must be hidden in password response, got %q", got.ApiToken)
		}
		if strings.Contains(string(body), "password_hash") {
			t.Errorf("response leaks password_hash: %s", body)
		}
		stored, _ := f.GetUser(context.Background(), u.ID)
		if err := bcrypt.CompareHashAndPassword([]byte(stored.PasswordHash), []byte("new-password-2")); err != nil {
			t.Errorf("new password does not verify: %v", err)
		}
		if err := bcrypt.CompareHashAndPassword([]byte(stored.PasswordHash), []byte(testPassword)); err == nil {
			t.Error("old password still verifies")
		}
		// Вход с новым паролем работает, со старым — нет.
		resp, body = doReq(t, "POST", ts.URL+"/api/v1/auth/login", map[string]any{"email": "alice@example.com", "password": "new-password-2"})
		if resp.StatusCode != http.StatusOK {
			t.Errorf("login with new password: %d %s", resp.StatusCode, body)
		}
		resp, body = doReq(t, "POST", ts.URL+"/api/v1/auth/login", map[string]any{"email": "alice@example.com", "password": testPassword})
		requireErr(t, resp, body, http.StatusUnauthorized, "invalid_credentials", "")
	})

	t.Run("auth and ownership", func(t *testing.T) {
		f := newFakeAuthStore()
		alice := f.addUser(model.User{Name: "Alice", Email: "alice@example.com", PasswordHash: pwHash(t, testPassword), Locale: "en", ApiToken: "tok-alice"})
		bob := f.addUser(model.User{Name: "Bob", Email: "bob@example.com", PasswordHash: pwHash(t, testPassword), Locale: "ru", ApiToken: "tok-bob"})
		ts := newAuthTestServer(t, f, testCfg(), nil)
		resp, body := doReq(t, "POST", pwURL(ts, alice.ID), map[string]any{"current_password": testPassword, "new_password": "new-password-2"})
		requireErr(t, resp, body, http.StatusUnauthorized, "auth_required", "")

		resp, body = doReq(t, "POST", pwURL(ts, alice.ID), map[string]any{"current_password": testPassword, "new_password": "new-password-2"}, withToken("wrong-token"))
		requireErr(t, resp, body, http.StatusUnauthorized, "auth_required", "")

		// Валидный токен другого пользователя → 403 forbidden (локаль владельца токена).
		resp, body = doReq(t, "POST", pwURL(ts, alice.ID), map[string]any{"current_password": testPassword, "new_password": "new-password-2"}, withToken("tok-bob"))
		requireErr(t, resp, body, http.StatusForbidden, "forbidden", "ru")
		// Обратное направление: токен Alice на ресурсе Bob → 403 на языке Alice (en).
		resp, body = doReq(t, "POST", pwURL(ts, bob.ID), map[string]any{"current_password": testPassword, "new_password": "new-password-2"}, withToken("tok-alice"))
		requireErr(t, resp, body, http.StatusForbidden, "forbidden", "en")

		resp, body = doReq(t, "POST", ts.URL+"/api/v1/users/abc/password", map[string]any{"new_password": "new-password-2"}, withToken("tok-alice"))
		requireErr(t, resp, body, http.StatusBadRequest, "invalid_id", "")
	})

	t.Run("validation and wrong current password", func(t *testing.T) {
		f, ts, u := setup(t)
		cases := []struct {
			name   string
			body   any
			status int
			code   string
		}{
			{"invalid json", `{`, 400, "invalid_json"},
			{"missing current", map[string]any{"new_password": "new-password-2"}, 400, "invalid_current_password"},
			{"wrong current", map[string]any{"current_password": "nope-nope", "new_password": "new-password-2"}, 400, "invalid_current_password"},
			{"missing new", map[string]any{"current_password": testPassword}, 400, "password_required"},
			{"empty new", map[string]any{"current_password": testPassword, "new_password": ""}, 400, "password_required"},
			{"short new", map[string]any{"current_password": testPassword, "new_password": "1234567"}, 400, "password_too_short"},
			{"long new", map[string]any{"current_password": testPassword, "new_password": strings.Repeat("x", 73)}, 400, "password_too_long"},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				resp, body := doReq(t, "POST", pwURL(ts, u.ID), c.body, withToken("tok-alice"))
				requireErr(t, resp, body, c.status, c.code, "ru")
			})
		}
		stored, _ := f.GetUser(context.Background(), u.ID)
		if err := bcrypt.CompareHashAndPassword([]byte(stored.PasswordHash), []byte(testPassword)); err != nil {
			t.Errorf("password changed after failed attempts: %v", err)
		}
	})

	t.Run("oauth-only user sets password without current", func(t *testing.T) {
		f := newFakeAuthStore()
		u := f.addUser(model.User{Name: "OAuthOnly", Email: "oauth@example.com", Timezone: "UTC", Locale: "en", ApiToken: "tok-oauth"})
		f.addLink(u.ID, "yandex", "777", "oauth@example.com")
		ts := newAuthTestServer(t, f, testCfg(), nil)

		resp, body := doReq(t, "POST", pwURL(ts, u.ID), map[string]any{"new_password": "first-password-1"}, withToken("tok-oauth"))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, body=%s", resp.StatusCode, body)
		}
		got := decodeUser(t, body)
		if !got.HasPassword {
			t.Error("has_password = false after setting password")
		}
		if resp, body := doReq(t, "POST", ts.URL+"/api/v1/auth/login", map[string]any{"email": "oauth@example.com", "password": "first-password-1"}); resp.StatusCode != http.StatusOK {
			t.Errorf("login after setting password: %d %s", resp.StatusCode, body)
		}
	})
}

// ---------- POST /api/v1/users/{id}/oauth/{provider}/unlink ----------

func TestUnlinkOAuthHandler(t *testing.T) {
	unlinkURL := func(ts *httptest.Server, id int64, provider string) string {
		return fmt.Sprintf("%s/api/v1/users/%d/oauth/%s/unlink", ts.URL, id, provider)
	}

	t.Run("unknown provider", func(t *testing.T) {
		f := newFakeAuthStore()
		u := f.addUser(model.User{Name: "A", Email: "a@example.com", PasswordHash: pwHash(t, "password-1"), Locale: "en", ApiToken: "tok-a"})
		ts := newAuthTestServer(t, f, testCfg(), nil)
		resp, body := doReq(t, "POST", unlinkURL(ts, u.ID, "github"), nil, withToken("tok-a"))
		requireErr(t, resp, body, http.StatusBadRequest, "oauth_provider_unknown", "en")
	})

	t.Run("auth required and forbidden", func(t *testing.T) {
		f := newFakeAuthStore()
		a := f.addUser(model.User{Name: "A", Email: "a@example.com", PasswordHash: pwHash(t, "password-1"), Locale: "en", ApiToken: "tok-a"})
		f.addUser(model.User{Name: "B", Email: "b@example.com", PasswordHash: pwHash(t, "password-2"), Locale: "ru", ApiToken: "tok-b"})
		ts := newAuthTestServer(t, f, testCfg(), nil)
		resp, body := doReq(t, "POST", unlinkURL(ts, a.ID, "yandex"), nil)
		requireErr(t, resp, body, http.StatusUnauthorized, "auth_required", "")
		resp, body = doReq(t, "POST", unlinkURL(ts, a.ID, "yandex"), nil, withToken("tok-b"))
		requireErr(t, resp, body, http.StatusForbidden, "forbidden", "ru")
		resp, body = doReq(t, "POST", ts.URL+"/api/v1/users/xyz/oauth/yandex/unlink", nil, withToken("tok-a"))
		requireErr(t, resp, body, http.StatusBadRequest, "invalid_id", "")
	})

	t.Run("not linked", func(t *testing.T) {
		f := newFakeAuthStore()
		u := f.addUser(model.User{Name: "A", Email: "a@example.com", PasswordHash: pwHash(t, "password-1"), Locale: "ru", ApiToken: "tok-a"})
		ts := newAuthTestServer(t, f, testCfg(), nil)
		resp, body := doReq(t, "POST", unlinkURL(ts, u.ID, "yandex"), nil, withToken("tok-a"))
		requireErr(t, resp, body, http.StatusNotFound, "oauth_not_linked", "ru")
	})

	t.Run("last auth method is protected", func(t *testing.T) {
		f := newFakeAuthStore()
		u := f.addUser(model.User{Name: "A", Email: "a@example.com", Locale: "ru", ApiToken: "tok-a"}) // без пароля
		f.addLink(u.ID, "yandex", "111", "a@example.com")
		ts := newAuthTestServer(t, f, testCfg(), nil)
		resp, body := doReq(t, "POST", unlinkURL(ts, u.ID, "yandex"), nil, withToken("tok-a"))
		requireErr(t, resp, body, http.StatusBadRequest, "oauth_unlink_last_method", "ru")
		if f.linkCount() != 1 {
			t.Errorf("link removed despite last-method error")
		}
	})

	t.Run("last provider but password set → allowed", func(t *testing.T) {
		f := newFakeAuthStore()
		u := f.addUser(model.User{Name: "A", Email: "a@example.com", PasswordHash: pwHash(t, "password-1"), Locale: "en", ApiToken: "tok-a"})
		f.addLink(u.ID, "yandex", "111", "a@example.com")
		ts := newAuthTestServer(t, f, testCfg(), nil)
		resp, body := doReq(t, "POST", unlinkURL(ts, u.ID, "yandex"), nil, withToken("tok-a"))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, body=%s", resp.StatusCode, body)
		}
		got := decodeUser(t, body)
		if got.ID != u.ID || got.HasPassword != true || len(got.OAuthProviders) != 0 {
			t.Errorf("user = %+v, want yandex unlinked", got)
		}
		if got.ApiToken != "" {
			t.Errorf("api_token must be hidden: %q", got.ApiToken)
		}
		if f.linkCount() != 0 {
			t.Errorf("link count = %d, want 0", f.linkCount())
		}
	})

	t.Run("one of two providers can be unlinked without password", func(t *testing.T) {
		f := newFakeAuthStore()
		u := f.addUser(model.User{Name: "A", Email: "a@example.com", Locale: "en", ApiToken: "tok-a"})
		f.addLink(u.ID, "yandex", "111", "a@example.com")
		f.addLink(u.ID, "google", "222", "a@example.com")
		ts := newAuthTestServer(t, f, testCfg(), nil)
		resp, body := doReq(t, "POST", unlinkURL(ts, u.ID, "yandex"), nil, withToken("tok-a"))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, body=%s", resp.StatusCode, body)
		}
		got := decodeUser(t, body)
		if got.HasPassword || len(got.OAuthProviders) != 1 || got.OAuthProviders[0] != "google" {
			t.Errorf("user = %+v, want google kept", got)
		}
	})
}

// ---------- POST /api/v1/auth/oauth/{provider}/start ----------

func TestOAuthStartHandler(t *testing.T) {
	f := newFakeAuthStore()
	u := f.addUser(model.User{Name: "Alice", Email: "alice@example.com", PasswordHash: pwHash(t, testPassword), Locale: "ru", ApiToken: "tok-alice"})
	cfg := testCfg()
	ts := newAuthTestServer(t, f, cfg, nil)
	startURL := func(provider string) string {
		return ts.URL + "/api/v1/auth/oauth/" + provider + "/start"
	}

	t.Run("yandex login flow", func(t *testing.T) {
		resp, body := doReq(t, "POST", startURL("yandex"), map[string]any{"locale": "ru-RU"})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, body=%s", resp.StatusCode, body)
		}
		var out struct {
			Provider  string `json:"provider"`
			AuthURL   string `json:"auth_url"`
			PollToken string `json:"poll_token"`
			ExpiresIn int    `json:"expires_in"`
		}
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatalf("decode: %v (%s)", err, body)
		}
		if out.Provider != "yandex" || out.ExpiresIn != 600 {
			t.Errorf("response = %+v", out)
		}
		if len(out.PollToken) != 64 {
			t.Errorf("poll_token len = %d, want 64 hex", len(out.PollToken))
		}
		au, err := url.Parse(out.AuthURL)
		if err != nil {
			t.Fatalf("parse auth_url: %v", err)
		}
		if au.Scheme != "https" || au.Host != "oauth.yandex.ru" || au.Path != "/authorize" {
			t.Errorf("auth_url = %s", out.AuthURL)
		}
		q := au.Query()
		if q.Get("client_id") != "yandex-id" || q.Get("redirect_uri") != "https://psp.example/api/v1/auth/oauth/yandex/callback" || q.Get("response_type") != "code" {
			t.Errorf("auth_url query = %v", q)
		}
		state := q.Get("state")
		if len(state) != 43 {
			t.Errorf("state in auth_url = %q, want 43 chars", state)
		}

		fl := f.getFlow(state)
		if fl == nil {
			t.Fatalf("flow not stored for state %q", state)
		}
		if fl.Provider != "yandex" || fl.Mode != "login" || fl.Status != "pending" || fl.Locale != "ru" {
			t.Errorf("flow = %+v", fl)
		}
		if fl.LinkUserID != nil {
			t.Errorf("LinkUserID = %v, want nil", *fl.LinkUserID)
		}
		if fl.CodeVerifier != "" {
			t.Errorf("yandex CodeVerifier = %q, want empty", fl.CodeVerifier)
		}
		if fl.PollTokenHash != oauth.HashPollToken(out.PollToken) {
			t.Errorf("PollTokenHash mismatch: raw token not equal to stored hash")
		}
		if fl.PollTokenHash == out.PollToken {
			t.Errorf("poll token stored in plaintext")
		}
		if d := fl.ExpiresAt.Sub(fl.CreatedAt); d != oauth.FlowTTL {
			t.Errorf("flow TTL = %v, want %v", d, oauth.FlowTTL)
		}
		if f.deleteExpiredCount() == 0 {
			t.Error("DeleteExpiredOAuthFlows was not called")
		}
		// Секреты не должны попадать в ответ.
		for _, secret := range []string{"yandex-secret", "client_secret"} {
			if strings.Contains(string(body), secret) {
				t.Errorf("start response leaks %q: %s", secret, body)
			}
		}
	})

	t.Run("vk uses PKCE S256 and locale", func(t *testing.T) {
		resp, body := doReq(t, "POST", startURL("vk"), map[string]any{"locale": "en"})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, body=%s", resp.StatusCode, body)
		}
		var out struct {
			AuthURL   string `json:"auth_url"`
			PollToken string `json:"poll_token"`
		}
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatalf("decode: %v", err)
		}
		au, _ := url.Parse(out.AuthURL)
		if au.Host != "id.vk.ru" || au.Path != "/authorize" {
			t.Errorf("vk auth_url = %s", out.AuthURL)
		}
		q := au.Query()
		state := q.Get("state")
		fl := f.getFlow(state)
		if fl == nil {
			t.Fatalf("vk flow not stored")
		}
		if fl.Provider != "vk" || fl.Locale != "en" || fl.Mode != "login" {
			t.Errorf("vk flow = %+v", fl)
		}
		if len(fl.CodeVerifier) < 43 || len(fl.CodeVerifier) > 128 {
			t.Errorf("vk code_verifier len = %d", len(fl.CodeVerifier))
		}
		if q.Get("code_challenge") != oauth.CodeChallengeS256(fl.CodeVerifier) {
			t.Errorf("code_challenge = %q, does not match S256(code_verifier)", q.Get("code_challenge"))
		}
		if q.Get("code_challenge_method") != "S256" || q.Get("scope") != "email" || q.Get("lang_id") != "3" {
			t.Errorf("vk auth_url query = %v", q)
		}
		if q.Get("redirect_uri") != "https://psp.example/api/v1/auth/oauth/vk/callback" {
			t.Errorf("vk redirect_uri = %q", q.Get("redirect_uri"))
		}
		if q.Get("device_id") != "" {
			t.Errorf("device_id must not be generated at start: %v", q)
		}
	})

	t.Run("google flow", func(t *testing.T) {
		resp, body := doReq(t, "POST", startURL("google"), nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, body=%s", resp.StatusCode, body)
		}
		var out struct {
			AuthURL string `json:"auth_url"`
		}
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatalf("decode: %v", err)
		}
		au, _ := url.Parse(out.AuthURL)
		if au.Host != "accounts.google.com" {
			t.Errorf("google auth_url = %s", out.AuthURL)
		}
		q := au.Query()
		fl := f.getFlow(q.Get("state"))
		if fl == nil {
			t.Fatalf("google flow not stored")
		}
		if fl.Provider != "google" || fl.Mode != "login" || fl.Locale != "en" {
			t.Errorf("google flow = %+v", fl)
		}
		if q.Get("scope") != "openid email profile" || q.Get("redirect_uri") != "https://psp.example/api/v1/auth/oauth/google/callback" {
			t.Errorf("google query = %v", q)
		}
		if fl.CodeVerifier != "" {
			t.Errorf("google CodeVerifier = %q, want empty", fl.CodeVerifier)
		}
	})

	t.Run("link mode requires token", func(t *testing.T) {
		resp, body := doReq(t, "POST", startURL("yandex"), map[string]any{"mode": "link", "locale": "ru"})
		requireErr(t, resp, body, http.StatusUnauthorized, "auth_required", "ru")

		resp, body = doReq(t, "POST", startURL("yandex"), map[string]any{"mode": "link"}, withToken("bad-token"))
		requireErr(t, resp, body, http.StatusUnauthorized, "auth_required", "")

		// Без токена режим link не должен создавать flow.
		if n := f.flowCount(); n != 3 {
			t.Errorf("flow count = %d, want 3 (only earlier logins)", n)
		}
	})

	t.Run("link mode with valid token", func(t *testing.T) {
		resp, body := doReq(t, "POST", startURL("yandex"), map[string]any{"mode": "LINK", "locale": "ru"}, withToken("tok-alice"))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, body=%s", resp.StatusCode, body)
		}
		var out struct {
			AuthURL string `json:"auth_url"`
		}
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatalf("decode: %v", err)
		}
		au, _ := url.Parse(out.AuthURL)
		fl := f.getFlow(au.Query().Get("state"))
		if fl == nil {
			t.Fatalf("link flow not stored")
		}
		if fl.Mode != "link" || fl.LinkUserID == nil || *fl.LinkUserID != u.ID {
			t.Errorf("link flow = %+v, want mode=link user=%d", fl, u.ID)
		}
		if fl.Locale != "ru" {
			t.Errorf("locale = %q, want ru", fl.Locale)
		}
	})

	t.Run("X-API-Key works for link mode", func(t *testing.T) {
		resp, body := doReq(t, "POST", startURL("vk"), map[string]any{"mode": "link"}, withHeader("X-API-Key", "tok-alice"))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, body=%s", resp.StatusCode, body)
		}
		var out struct {
			AuthURL string `json:"auth_url"`
		}
		_ = json.Unmarshal(body, &out)
		au, _ := url.Parse(out.AuthURL)
		fl := f.getFlow(au.Query().Get("state"))
		if fl == nil || fl.Mode != "link" || fl.LinkUserID == nil || *fl.LinkUserID != u.ID {
			t.Errorf("flow = %+v", fl)
		}
	})

	t.Run("unknown provider / disabled provider", func(t *testing.T) {
		resp, body := doReq(t, "POST", startURL("github"), nil)
		requireErr(t, resp, body, http.StatusBadRequest, "oauth_provider_unknown", "en")

		cfgDisabled := testCfg()
		cfgDisabled.YandexClientID, cfgDisabled.YandexClientSecret = "", ""
		tsDisabled := newAuthTestServer(t, newFakeAuthStore(), cfgDisabled, nil)
		resp, body = doReq(t, "POST", tsDisabled.URL+"/api/v1/auth/oauth/yandex/start", nil, withHeader("Accept-Language", "ru"))
		requireErr(t, resp, body, http.StatusBadRequest, "oauth_provider_disabled", "ru")
	})

	t.Run("invalid json, empty body, default locale", func(t *testing.T) {
		resp, body := doReq(t, "POST", startURL("yandex"), `{bad`)
		requireErr(t, resp, body, http.StatusBadRequest, "invalid_json", "")

		resp, body = doReq(t, "POST", startURL("yandex"), nil, withHeader("Accept-Language", "ru-RU,ru;q=0.9"))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("empty body: %d %s", resp.StatusCode, body)
		}
		var out struct {
			AuthURL string `json:"auth_url"`
		}
		_ = json.Unmarshal(body, &out)
		au, _ := url.Parse(out.AuthURL)
		if fl := f.getFlow(au.Query().Get("state")); fl == nil || fl.Locale != "ru" {
			t.Errorf("flow locale = %+v, want ru from Accept-Language", fl)
		}
	})

	t.Run("store error on flow creation", func(t *testing.T) {
		fErr := newFakeAuthStore()
		fErr.createFlowErr = errors.New("db is down")
		tsErr := newAuthTestServer(t, fErr, testCfg(), nil)
		resp, body := doReq(t, "POST", tsErr.URL+"/api/v1/auth/oauth/yandex/start", map[string]any{"locale": "ru"})
		requireErr(t, resp, body, http.StatusInternalServerError, "internal", "ru")
	})
}

// ---------- GET /api/v1/auth/oauth/{provider}/callback ----------

func TestOAuthCallbackStateAndFlowErrors(t *testing.T) {
	cfg := testCfg()
	cbURL := func(ts *httptest.Server, provider string, q url.Values) string {
		return ts.URL + "/api/v1/auth/oauth/" + provider + "/callback?" + q.Encode()
	}

	t.Run("unknown state", func(t *testing.T) {
		f := newFakeAuthStore()
		ts := newAuthTestServer(t, f, cfg, nil)
		resp, body := doReq(t, "GET", cbURL(ts, "yandex", url.Values{"state": {"nope"}, "code": {"c"}}), nil, withHeader("Accept-Language", "ru"))
		requireHTML(t, resp, body, http.StatusBadRequest, "Не удалось войти", "oauth_state_invalid", `<html lang="ru">`, "Код ошибки")
		resp, body = doReq(t, "GET", ts.URL+"/api/v1/auth/oauth/yandex/callback", nil, withHeader("Accept-Language", "en"))
		requireHTML(t, resp, body, http.StatusBadRequest, "Sign-in failed", "oauth_state_invalid", `<html lang="en">`)
	})

	t.Run("provider denied", func(t *testing.T) {
		f := newFakeAuthStore()
		f.putFlow(makeFlow("st-denied", "yandex", "login", "ru", nil), "")
		ts := newAuthTestServer(t, f, cfg, nil)
		// Язык страницы — из flow (ru), несмотря на Accept-Language: en.
		resp, body := doReq(t, "GET", cbURL(ts, "yandex", url.Values{"state": {"st-denied"}, "error": {"access_denied"}}), nil, withHeader("Accept-Language", "en"))
		requireHTML(t, resp, body, http.StatusBadRequest, "Не удалось войти", "oauth_denied", "Код ошибки", `<html lang="ru">`)
		fl := f.getFlow("st-denied")
		if fl == nil || fl.Status != "error" || fl.ErrorCode != "oauth_denied" || fl.ResultUserID != nil {
			t.Errorf("flow = %+v, want status=error code=oauth_denied", fl)
		}
	})

	t.Run("?lang overrides flow locale on error page", func(t *testing.T) {
		f := newFakeAuthStore()
		f.putFlow(makeFlow("st-lang", "yandex", "login", "ru", nil), "")
		ts := newAuthTestServer(t, f, cfg, nil)
		resp, body := doReq(t, "GET", cbURL(ts, "yandex", url.Values{"state": {"st-lang"}, "error": {"access_denied"}, "lang": {"en"}}), nil)
		requireHTML(t, resp, body, http.StatusBadRequest, "Sign-in failed", "oauth_denied", `<html lang="en">`)
	})

	t.Run("expired flow", func(t *testing.T) {
		f := newFakeAuthStore()
		fl := makeFlow("st-exp", "yandex", "login", "ru", nil)
		fl.ExpiresAt = time.Now().UTC().Add(-time.Second)
		f.putFlow(fl, "")
		ts := newAuthTestServer(t, f, cfg, nil)
		resp, body := doReq(t, "GET", cbURL(ts, "yandex", url.Values{"state": {"st-exp"}, "code": {"c"}}), nil)
		requireHTML(t, resp, body, http.StatusBadRequest, "Не удалось войти", "oauth_expired")
		got := f.getFlow("st-exp")
		if got == nil || got.Status != "error" || got.ErrorCode != "oauth_expired" {
			t.Errorf("flow = %+v, want error/oauth_expired", got)
		}
	})

	t.Run("already authorized flow is idempotent", func(t *testing.T) {
		f := newFakeAuthStore()
		fl := makeFlow("st-done", "yandex", "login", "ru", nil)
		fl.Status = "authorized"
		uid := int64(42)
		fl.ResultUserID = &uid
		f.putFlow(fl, "")
		ts := newAuthTestServer(t, f, cfg, nil)
		// Провайдер вообще не настроен — обмен не должен вызываться.
		resp, body := doReq(t, "GET", cbURL(ts, "yandex", url.Values{"state": {"st-done"}, "code": {"used"}}), nil, withHeader("Accept-Language", "en"))
		requireHTML(t, resp, body, http.StatusOK, "Вход выполнен", "Вернитесь в приложение.", `<html lang="ru">`)
		if strings.Contains(string(body), `class="code"`) {
			t.Error("success page must not contain an error code")
		}
	})

	t.Run("already failed flow returns saved error without exchange", func(t *testing.T) {
		f := newFakeAuthStore()
		fl := makeFlow("st-err", "yandex", "login", "en", nil)
		fl.Status = "error"
		fl.ErrorCode = "oauth_profile_failed"
		f.putFlow(fl, "")
		ts := newAuthTestServer(t, f, cfg, nil)
		resp, body := doReq(t, "GET", cbURL(ts, "yandex", url.Values{"state": {"st-err"}, "code": {"c"}}), nil)
		requireHTML(t, resp, body, http.StatusBadRequest, "Sign-in failed", "oauth_profile_failed")
	})

	t.Run("error flow with empty code falls back to oauth_exchange_failed", func(t *testing.T) {
		f := newFakeAuthStore()
		fl := makeFlow("st-err2", "yandex", "login", "en", nil)
		fl.Status = "error"
		fl.ErrorCode = ""
		f.putFlow(fl, "")
		ts := newAuthTestServer(t, f, cfg, nil)
		resp, body := doReq(t, "GET", cbURL(ts, "yandex", url.Values{"state": {"st-err2"}, "code": {"c"}}), nil)
		requireHTML(t, resp, body, http.StatusBadRequest, "Sign-in failed", "oauth_exchange_failed")
	})

	t.Run("unknown provider in flow", func(t *testing.T) {
		f := newFakeAuthStore()
		f.putFlow(makeFlow("st-unk", "github", "login", "en", nil), "")
		ts := newAuthTestServer(t, f, cfg, nil)
		resp, body := doReq(t, "GET", cbURL(ts, "github", url.Values{"state": {"st-unk"}, "code": {"c"}}), nil)
		requireHTML(t, resp, body, http.StatusBadRequest, "Sign-in failed", "oauth_provider_unknown")
		if fl := f.getFlow("st-unk"); fl == nil || fl.Status != "error" || fl.ErrorCode != "oauth_provider_unknown" {
			t.Errorf("flow = %+v", fl)
		}
	})

	t.Run("disabled provider in flow", func(t *testing.T) {
		f := newFakeAuthStore()
		f.putFlow(makeFlow("st-dis", "yandex", "login", "en", nil), "")
		cfgDisabled := testCfg()
		cfgDisabled.YandexClientID, cfgDisabled.YandexClientSecret = "", ""
		ts := newAuthTestServer(t, f, cfgDisabled, nil)
		resp, body := doReq(t, "GET", cbURL(ts, "yandex", url.Values{"state": {"st-dis"}, "code": {"c"}}), nil)
		requireHTML(t, resp, body, http.StatusBadRequest, "Sign-in failed", "oauth_provider_disabled")
		if fl := f.getFlow("st-dis"); fl == nil || fl.Status != "error" || fl.ErrorCode != "oauth_provider_disabled" {
			t.Errorf("flow = %+v", fl)
		}
	})

	t.Run("missing code", func(t *testing.T) {
		f := newFakeAuthStore()
		f.putFlow(makeFlow("st-nocode", "yandex", "login", "en", nil), "")
		ts := newAuthTestServer(t, f, cfg, nil)
		resp, body := doReq(t, "GET", cbURL(ts, "yandex", url.Values{"state": {"st-nocode"}}), nil)
		requireHTML(t, resp, body, http.StatusBadRequest, "Sign-in failed", "oauth_exchange_failed")
		if fl := f.getFlow("st-nocode"); fl == nil || fl.Status != "error" || fl.ErrorCode != "oauth_exchange_failed" {
			t.Errorf("flow = %+v", fl)
		}
	})

	t.Run("vk without device_id", func(t *testing.T) {
		f := newFakeAuthStore()
		fl := makeFlow("st-vknodev", "vk", "login", "en", nil)
		fl.CodeVerifier = "verifier-1234567890123456789012345678901234567890"
		f.putFlow(fl, "")
		var calls atomic.Int32
		tok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			_, _ = w.Write([]byte(`{"access_token":"t"}`))
		}))
		defer tok.Close()
		svc := svcWithOverrides(cfg, oauth.ProviderVK, oauth.Endpoints{TokenURL: tok.URL})
		ts := newAuthTestServer(t, f, cfg, svc)
		resp, body := doReq(t, "GET", cbURL(ts, "vk", url.Values{"state": {"st-vknodev"}, "code": {"c"}}), nil)
		requireHTML(t, resp, body, http.StatusBadRequest, "Sign-in failed", "oauth_exchange_failed")
		if calls.Load() != 0 {
			t.Errorf("token endpoint called %d times without device_id", calls.Load())
		}
	})
}

// TestOAuthCallbackExchangeAndProfileErrors проверяет отображение ошибок
// обмена кода и загрузки профиля в коды flow.
func TestOAuthCallbackExchangeAndProfileErrors(t *testing.T) {
	cfg := testCfg()
	cbURL := func(ts *httptest.Server, provider string, q url.Values) string {
		return ts.URL + "/api/v1/auth/oauth/" + provider + "/callback?" + q.Encode()
	}

	t.Run("yandex exchange error", func(t *testing.T) {
		f := newFakeAuthStore()
		f.putFlow(makeFlow("st-ex", "yandex", "login", "en", nil), "")
		tokURL, profURL := yandexStubs(t, `{"error":"invalid_grant"}`, `{"id":1}`)
		svc := svcWithOverrides(cfg, oauth.ProviderYandex, oauth.Endpoints{TokenURL: tokURL, ProfileURL: profURL})
		ts := newAuthTestServer(t, f, cfg, svc)
		resp, body := doReq(t, "GET", cbURL(ts, "yandex", url.Values{"state": {"st-ex"}, "code": {"c"}}), nil)
		requireHTML(t, resp, body, http.StatusBadRequest, "Sign-in failed", "oauth_exchange_failed")
		if fl := f.getFlow("st-ex"); fl == nil || fl.Status != "error" || fl.ErrorCode != "oauth_exchange_failed" {
			t.Errorf("flow = %+v", fl)
		}
	})

	t.Run("yandex profile error", func(t *testing.T) {
		f := newFakeAuthStore()
		f.putFlow(makeFlow("st-prof", "yandex", "login", "en", nil), "")
		tokURL, profURL := yandexStubs(t, `{"access_token":"tok"}`, `{"login":"no-id-here"}`)
		svc := svcWithOverrides(cfg, oauth.ProviderYandex, oauth.Endpoints{TokenURL: tokURL, ProfileURL: profURL})
		ts := newAuthTestServer(t, f, cfg, svc)
		resp, body := doReq(t, "GET", cbURL(ts, "yandex", url.Values{"state": {"st-prof"}, "code": {"c"}}), nil)
		requireHTML(t, resp, body, http.StatusBadRequest, "Sign-in failed", "oauth_profile_failed")
		if fl := f.getFlow("st-prof"); fl == nil || fl.Status != "error" || fl.ErrorCode != "oauth_profile_failed" {
			t.Errorf("flow = %+v", fl)
		}
		if n := f.userCount(); n != 0 {
			t.Errorf("user created on profile failure: %d", n)
		}
	})

	t.Run("vk state mismatch in token response", func(t *testing.T) {
		f := newFakeAuthStore()
		fl := makeFlow("st-vkstate", "vk", "login", "en", nil)
		fl.CodeVerifier = "verifier-1234567890123456789012345678901234567890"
		f.putFlow(fl, "")
		var gotVerifier, gotDevice atomic.Value
		tok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = r.ParseForm()
			gotVerifier.Store(r.PostForm.Get("code_verifier"))
			gotDevice.Store(r.PostForm.Get("device_id"))
			_, _ = w.Write([]byte(`{"access_token":"t","state":"someone-elses-state"}`))
		}))
		defer tok.Close()
		svc := svcWithOverrides(cfg, oauth.ProviderVK, oauth.Endpoints{TokenURL: tok.URL})
		ts := newAuthTestServer(t, f, cfg, svc)
		resp, body := doReq(t, "GET", cbURL(ts, "vk", url.Values{"state": {"st-vkstate"}, "code": {"c"}, "device_id": {"dev-1"}}), nil)
		requireHTML(t, resp, body, http.StatusBadRequest, "Sign-in failed", "oauth_state_invalid")
		if v, _ := gotVerifier.Load().(string); v != fl.CodeVerifier {
			t.Errorf("code_verifier sent = %q, want stored %q", v, fl.CodeVerifier)
		}
		if v, _ := gotDevice.Load().(string); v != "dev-1" {
			t.Errorf("device_id sent = %q, want dev-1", v)
		}
		if fl := f.getFlow("st-vkstate"); fl == nil || fl.Status != "error" || fl.ErrorCode != "oauth_state_invalid" {
			t.Errorf("flow = %+v", fl)
		}
	})
}

// TestOAuthCallbackLoginCreatesUser — полный успешный login-flow через Yandex:
// callback создаёт пользователя, привязывает провайдера, poll отдаёт api_token.
func TestOAuthCallbackLoginCreatesUser(t *testing.T) {
	f := newFakeAuthStore()
	cfg := testCfg()
	tokURL, profURL := yandexStubs(t, `{"access_token":"ya-token"}`,
		`{"id":777,"default_email":"New.User@Example.com","real_name":"Новый Пользователь","birthday":"1990-08-01","emails":["other@example.com"]}`)
	svc := svcWithOverrides(cfg, oauth.ProviderYandex, oauth.Endpoints{TokenURL: tokURL, ProfileURL: profURL})
	ts := newAuthTestServer(t, f, cfg, svc)

	fl := makeFlow("st-new", "yandex", "login", "ru", nil)
	f.putFlow(fl, "poll-token-new")

	cb := ts.URL + "/api/v1/auth/oauth/yandex/callback?" + url.Values{"state": {"st-new"}, "code": {"auth-code"}}.Encode()
	resp, body := doReq(t, "GET", cb, nil)
	requireHTML(t, resp, body, http.StatusOK, `<html lang="ru">`, "Вход выполнен", "Вернитесь в приложение.")
	if strings.Contains(string(body), `class="code"`) {
		t.Errorf("success page contains error code block: %s", body)
	}

	// flow завершён: authorized + ResultUserID.
	done := f.getFlow("st-new")
	if done == nil || done.Status != "authorized" || done.ResultUserID == nil || done.ErrorCode != "" {
		t.Fatalf("flow = %+v, want authorized", done)
	}
	uid := *done.ResultUserID

	// Создан ровно один пользователь.
	if n := f.userCount(); n != 1 {
		t.Fatalf("user count = %d, want 1", n)
	}
	u, err := f.GetUser(context.Background(), uid)
	if err != nil {
		t.Fatalf("GetUser: %v", err)
	}
	if u.Email != "new.user@example.com" {
		t.Errorf("email = %q, want normalized", u.Email)
	}
	if u.Name != "Новый Пользователь" {
		t.Errorf("name = %q", u.Name)
	}
	if u.Locale != "ru" || u.Timezone != "UTC" {
		t.Errorf("locale/timezone = %q/%q, want ru/UTC", u.Locale, u.Timezone)
	}
	if u.LocationSet || u.Latitude != 0 || u.Longitude != 0 {
		t.Errorf("new oauth user must have no location: %+v", u)
	}
	if u.HasPassword || u.PasswordHash != "" {
		t.Errorf("new oauth user must have no password")
	}
	if len(u.OAuthProviders) != 1 || u.OAuthProviders[0] != "yandex" {
		t.Errorf("oauth_providers = %v, want [yandex]", u.OAuthProviders)
	}
	wantSign, _ := astro.SunSignAt("1990-08-01")
	if u.BirthDate == nil || *u.BirthDate != "1990-08-01" || u.SunSign != wantSign {
		t.Errorf("birth_date/sun_sign = %v/%q, want 1990-08-01/%q", u.BirthDate, u.SunSign, wantSign)
	}

	// poll возвращает пользователя + status=authorized + api_token.
	resp, body = doReq(t, "POST", ts.URL+"/api/v1/auth/oauth/poll", map[string]any{"poll_token": "poll-token-new"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("poll status = %d, body=%s", resp.StatusCode, body)
	}
	var polled struct {
		model.User
		Status string `json:"status"`
	}
	if err := json.Unmarshal(body, &polled); err != nil {
		t.Fatalf("decode poll: %v (%s)", err, body)
	}
	if polled.Status != "authorized" || polled.ID != uid || polled.Email != "new.user@example.com" {
		t.Errorf("polled = %+v", polled)
	}
	if polled.ApiToken == "" {
		t.Error("poll response missing api_token")
	}
	if strings.Contains(string(body), "password_hash") || strings.Contains(string(body), "poll_token_hash") {
		t.Errorf("poll leaks secrets: %s", body)
	}
	// api_token из poll реально работает.
	if got, err := f.GetUserByToken(context.Background(), polled.ApiToken); err != nil || got.ID != uid {
		t.Errorf("polled api_token does not authenticate: %v", err)
	}
	// Повторный callback по завершённому flow идемпотентен (200, без второго пользователя).
	resp, body = doReq(t, "GET", cb, nil)
	requireHTML(t, resp, body, http.StatusOK, "Вход выполнен")
	if n := f.userCount(); n != 1 {
		t.Errorf("user count after repeated callback = %d, want 1", n)
	}
	// Повторный poll тоже отдаёт пользователя.
	resp, body = doReq(t, "POST", ts.URL+"/api/v1/auth/oauth/poll", map[string]any{"poll_token": "poll-token-new"})
	if resp.StatusCode != http.StatusOK || decodeUser(t, body).ID != uid {
		t.Errorf("second poll: %d %s", resp.StatusCode, body)
	}
}

// TestOAuthCallbackLoginAutoLinksExistingEmail — email провайдера совпал с
// существующим аккаунтом: вход в него с авто-привязкой, без создания дубля.
func TestOAuthCallbackLoginAutoLinksExistingEmail(t *testing.T) {
	f := newFakeAuthStore()
	cfg := testCfg()
	existing := f.addUser(model.User{
		Name: "Existing", Email: "existing@example.com", PasswordHash: pwHash(t, testPassword),
		Timezone: "Europe/Moscow", Locale: "ru", Latitude: 55.75, Longitude: 37.61, LocationSet: true, ApiToken: "tok-existing",
	})
	tokURL, profURL := yandexStubs(t, `{"access_token":"ya-token"}`,
		`{"id":888,"default_email":"EXISTING@Example.com","real_name":"Другое Имя"}`)
	svc := svcWithOverrides(cfg, oauth.ProviderYandex, oauth.Endpoints{TokenURL: tokURL, ProfileURL: profURL})
	ts := newAuthTestServer(t, f, cfg, svc)
	f.putFlow(makeFlow("st-link-email", "yandex", "login", "en", nil), "poll-token-existing")

	cb := ts.URL + "/api/v1/auth/oauth/yandex/callback?" + url.Values{"state": {"st-link-email"}, "code": {"c"}}.Encode()
	resp, body := doReq(t, "GET", cb, nil)
	requireHTML(t, resp, body, http.StatusOK, "Signed in", "Return to the app.")

	if n := f.userCount(); n != 1 {
		t.Fatalf("user count = %d, want 1 (no duplicate)", n)
	}
	done := f.getFlow("st-link-email")
	if done == nil || done.Status != "authorized" || done.ResultUserID == nil || *done.ResultUserID != existing.ID {
		t.Fatalf("flow = %+v, want authorized existing=%d", done, existing.ID)
	}
	u, _ := f.GetUser(context.Background(), existing.ID)
	if len(u.OAuthProviders) != 1 || u.OAuthProviders[0] != "yandex" {
		t.Errorf("oauth_providers = %v, want [yandex]", u.OAuthProviders)
	}
	if u.Name != "Existing" {
		t.Errorf("existing user's name was overwritten: %q", u.Name)
	}

	resp, body = doReq(t, "POST", ts.URL+"/api/v1/auth/oauth/poll", map[string]any{"poll_token": "poll-token-existing"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("poll status = %d; body=%s", resp.StatusCode, body)
	}
	pu := decodeUser(t, body)
	if pu.ID != existing.ID || pu.ApiToken != "tok-existing" || !pu.HasPassword || !pu.LocationSet {
		t.Errorf("polled user = %+v", pu)
	}
	if len(pu.OAuthProviders) != 1 || pu.OAuthProviders[0] != "yandex" {
		t.Errorf("polled oauth_providers = %v", pu.OAuthProviders)
	}
}

// TestOAuthCallbackLinkMode — привязка провайдера к авторизованному
// пользователю из flow (start с mode=link).
func TestOAuthCallbackLinkMode(t *testing.T) {
	cfg := testCfg()

	t.Run("success: links provider account to flow user", func(t *testing.T) {
		f := newFakeAuthStore()
		a := f.addUser(model.User{Name: "Alice", Email: "alice@example.com", PasswordHash: pwHash(t, testPassword), Locale: "en", ApiToken: "tok-a"})
		f.addUser(model.User{Name: "Bob", Email: "bob@example.com", PasswordHash: pwHash(t, testPassword), Locale: "en", ApiToken: "tok-b"})
		tokURL, profURL := yandexStubs(t, `{"access_token":"tok"}`, `{"id":999,"default_email":"brand-new@example.com","real_name":"Brand New"}`)
		svc := svcWithOverrides(cfg, oauth.ProviderYandex, oauth.Endpoints{TokenURL: tokURL, ProfileURL: profURL})
		ts := newAuthTestServer(t, f, cfg, svc)
		linkID := a.ID
		f.putFlow(makeFlow("st-link", "yandex", "link", "ru", &linkID), "")

		cb := ts.URL + "/api/v1/auth/oauth/yandex/callback?" + url.Values{"state": {"st-link"}, "code": {"c"}}.Encode()
		resp, body := doReq(t, "GET", cb, nil)
		requireHTML(t, resp, body, http.StatusOK, "Вход выполнен")
		if n := f.userCount(); n != 2 {
			t.Errorf("user count = %d, want 2 (no new user in link mode)", n)
		}
		done := f.getFlow("st-link")
		if done == nil || done.Status != "authorized" || done.ResultUserID == nil || *done.ResultUserID != a.ID {
			t.Fatalf("flow = %+v, want authorized a=%d", done, a.ID)
		}
		u, _ := f.GetUser(context.Background(), a.ID)
		if len(u.OAuthProviders) != 1 || u.OAuthProviders[0] != "yandex" {
			t.Errorf("alice oauth_providers = %v, want [yandex]", u.OAuthProviders)
		}
		if owner, _ := f.GetUserByOAuth(context.Background(), "yandex", "999"); owner == nil || owner.ID != a.ID {
			t.Errorf("provider account owner = %+v, want alice", owner)
		}
	})

	t.Run("provider account already linked to another user", func(t *testing.T) {
		f := newFakeAuthStore()
		a := f.addUser(model.User{Name: "Alice", Email: "alice@example.com", PasswordHash: pwHash(t, testPassword), Locale: "en", ApiToken: "tok-a"})
		b := f.addUser(model.User{Name: "Bob", Email: "bob@example.com", PasswordHash: pwHash(t, testPassword), Locale: "en", ApiToken: "tok-b"})
		f.addLink(b.ID, "yandex", "999", "bob@example.com")
		tokURL, profURL := yandexStubs(t, `{"access_token":"tok"}`, `{"id":999,"default_email":"bob@example.com"}`)
		svc := svcWithOverrides(cfg, oauth.ProviderYandex, oauth.Endpoints{TokenURL: tokURL, ProfileURL: profURL})
		ts := newAuthTestServer(t, f, cfg, svc)
		linkID := a.ID
		f.putFlow(makeFlow("st-link-busy", "yandex", "link", "en", &linkID), "")

		cb := ts.URL + "/api/v1/auth/oauth/yandex/callback?" + url.Values{"state": {"st-link-busy"}, "code": {"c"}}.Encode()
		resp, body := doReq(t, "GET", cb, nil)
		requireHTML(t, resp, body, http.StatusBadRequest, "Sign-in failed", "oauth_already_linked")
		done := f.getFlow("st-link-busy")
		if done == nil || done.Status != "error" || done.ErrorCode != "oauth_already_linked" {
			t.Errorf("flow = %+v, want error/oauth_already_linked", done)
		}
		// Привязка остаётся за Bob.
		if owner, _ := f.GetUserByOAuth(context.Background(), "yandex", "999"); owner == nil || owner.ID != b.ID {
			t.Errorf("provider account owner changed: %+v", owner)
		}
		if u, _ := f.GetUser(context.Background(), a.ID); len(u.OAuthProviders) != 0 {
			t.Errorf("alice got unexpected providers: %v", u.OAuthProviders)
		}
	})

	t.Run("user already has this provider linked (different account)", func(t *testing.T) {
		f := newFakeAuthStore()
		a := f.addUser(model.User{Name: "Alice", Email: "alice@example.com", PasswordHash: pwHash(t, testPassword), Locale: "en", ApiToken: "tok-a"})
		f.addLink(a.ID, "yandex", "111", "alice@example.com")
		tokURL, profURL := yandexStubs(t, `{"access_token":"tok"}`, `{"id":222,"default_email":"alice@example.com"}`)
		svc := svcWithOverrides(cfg, oauth.ProviderYandex, oauth.Endpoints{TokenURL: tokURL, ProfileURL: profURL})
		ts := newAuthTestServer(t, f, cfg, svc)
		linkID := a.ID
		f.putFlow(makeFlow("st-link-dup", "yandex", "link", "en", &linkID), "")

		cb := ts.URL + "/api/v1/auth/oauth/yandex/callback?" + url.Values{"state": {"st-link-dup"}, "code": {"c"}}.Encode()
		resp, body := doReq(t, "GET", cb, nil)
		requireHTML(t, resp, body, http.StatusBadRequest, "Sign-in failed", "oauth_already_linked")
		if fl := f.getFlow("st-link-dup"); fl == nil || fl.Status != "error" || fl.ErrorCode != "oauth_already_linked" {
			t.Errorf("flow = %+v", fl)
		}
		// Старая привязка (111) не тронута, новая (222) не появилась.
		if owner, _ := f.GetUserByOAuth(context.Background(), "yandex", "111"); owner == nil || owner.ID != a.ID {
			t.Errorf("original link lost")
		}
		if owner, _ := f.GetUserByOAuth(context.Background(), "yandex", "222"); owner != nil {
			t.Errorf("new link appeared: %+v", owner)
		}
	})
}

// TestOAuthCallbackRaceEmailTaken — гонка: email заняли между GetUserByEmail и
// CreateUserWithAuth. Callback должен перечитать пользователя и привязать
// провайдера, а не упасть.
func TestOAuthCallbackRaceEmailTaken(t *testing.T) {
	cfg := testCfg()
	tokURL, profURL := yandexStubs(t, `{"access_token":"tok"}`, `{"id":555,"default_email":"race@example.com","real_name":"Racer"}`)
	svc := svcWithOverrides(cfg, oauth.ProviderYandex, oauth.Endpoints{TokenURL: tokURL, ProfileURL: profURL})

	t.Run("email taken between lookup and insert", func(t *testing.T) {
		f := newFakeAuthStore()
		var racer *model.User
		f.createUserHook = func(email string) {
			if normalizeEmail(email) == "race@example.com" && racer == nil {
				racer = f.addUser(model.User{Name: "Racer", Email: "race@example.com", PasswordHash: pwHash(t, testPassword), Locale: "en"})
			}
		}
		ts := newAuthTestServer(t, f, cfg, svc)
		f.putFlow(makeFlow("st-race", "yandex", "login", "en", nil), "poll-race")

		cb := ts.URL + "/api/v1/auth/oauth/yandex/callback?" + url.Values{"state": {"st-race"}, "code": {"c"}}.Encode()
		resp, body := doReq(t, "GET", cb, nil)
		requireHTML(t, resp, body, http.StatusOK, "Signed in")
		if n := f.userCount(); n != 1 {
			t.Fatalf("user count = %d, want 1", n)
		}
		done := f.getFlow("st-race")
		if done == nil || done.Status != "authorized" || done.ResultUserID == nil || racer == nil || *done.ResultUserID != racer.ID {
			t.Fatalf("flow = %+v, racer=%v", done, racer)
		}
		if owner, _ := f.GetUserByOAuth(context.Background(), "yandex", "555"); owner == nil || owner.ID != racer.ID {
			t.Errorf("provider not linked to racer: %+v", owner)
		}
	})

	t.Run("parallel callback linked provider account first", func(t *testing.T) {
		f := newFakeAuthStore()
		var owner *model.User
		f.createUserHook = func(email string) {
			if normalizeEmail(email) == "race2@example.com" && owner == nil {
				owner = f.addUser(model.User{Name: "Owner", Email: "race2@example.com", PasswordHash: pwHash(t, testPassword), Locale: "en"})
				f.addLink(owner.ID, "yandex", "556", "race2@example.com")
			}
		}
		ts := newAuthTestServer(t, f, cfg, svc)
		f.putFlow(makeFlow("st-race2", "yandex", "login", "en", nil), "")

		// Профиль должен вернуть id=556 — подменим профиль-заглушку через отдельный сервис.
		tokURL2, profURL2 := yandexStubs(t, `{"access_token":"tok2"}`, `{"id":556,"default_email":"race2@example.com","real_name":"Racer2"}`)
		svc2 := svcWithOverrides(cfg, oauth.ProviderYandex, oauth.Endpoints{TokenURL: tokURL2, ProfileURL: profURL2})
		ts = newAuthTestServer(t, f, cfg, svc2)

		cb := ts.URL + "/api/v1/auth/oauth/yandex/callback?" + url.Values{"state": {"st-race2"}, "code": {"c"}}.Encode()
		resp, body := doReq(t, "GET", cb, nil)
		requireHTML(t, resp, body, http.StatusOK, "Signed in")
		if n := f.userCount(); n != 1 {
			t.Fatalf("user count = %d, want 1 (orphan must not be created)", n)
		}
		done := f.getFlow("st-race2")
		if done == nil || done.Status != "authorized" || done.ResultUserID == nil || owner == nil || *done.ResultUserID != owner.ID {
			t.Fatalf("flow = %+v, owner=%v", done, owner)
		}
	})
}

// TestOAuthCallbackVKSuccess — полный VK-flow: code_verifier из flow уходит
// в обмен, device_id — из callback-запроса, профиль берётся из user_info.
func TestOAuthCallbackVKSuccess(t *testing.T) {
	f := newFakeAuthStore()
	cfg := testCfg()
	var gotForm url.Values
	var formMu sync.Mutex
	tok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		formMu.Lock()
		gotForm = r.PostForm
		formMu.Unlock()
		_, _ = w.Write([]byte(`{"access_token":"vk-token","state":"st-vk-ok"}`))
	}))
	defer tok.Close()
	prof := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.PostForm.Get("access_token") != "vk-token" {
			http.Error(w, "bad token", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"user":{"user_id":"424242","first_name":"Пётр","last_name":"Иванов","email":"petr@example.com","birthday":"15.03.1988"}}`))
	}))
	defer prof.Close()
	svc := svcWithOverrides(cfg, oauth.ProviderVK, oauth.Endpoints{TokenURL: tok.URL, ProfileURL: prof.URL})
	ts := newAuthTestServer(t, f, cfg, svc)

	fl := makeFlow("st-vk-ok", "vk", "login", "ru", nil)
	fl.CodeVerifier = "the-stored-code-verifier-1234567890-abcdefghijkl"
	f.putFlow(fl, "poll-vk")

	cb := ts.URL + "/api/v1/auth/oauth/vk/callback?" + url.Values{"state": {"st-vk-ok"}, "code": {"vk-code"}, "device_id": {"device-xyz"}}.Encode()
	resp, body := doReq(t, "GET", cb, nil)
	requireHTML(t, resp, body, http.StatusOK, "Вход выполнен")

	formMu.Lock()
	form := gotForm
	formMu.Unlock()
	if form.Get("code_verifier") != fl.CodeVerifier {
		t.Errorf("code_verifier = %q, want %q", form.Get("code_verifier"), fl.CodeVerifier)
	}
	if form.Get("device_id") != "device-xyz" || form.Get("code") != "vk-code" || form.Get("state") != "st-vk-ok" {
		t.Errorf("vk token form = %v", form)
	}

	done := f.getFlow("st-vk-ok")
	if done == nil || done.Status != "authorized" || done.ResultUserID == nil {
		t.Fatalf("flow = %+v", done)
	}
	u, _ := f.GetUser(context.Background(), *done.ResultUserID)
	if u.Email != "petr@example.com" || u.Name != "Пётр Иванов" {
		t.Errorf("user = %+v", u)
	}
	if u.BirthDate == nil || *u.BirthDate != "1988-03-15" {
		t.Errorf("birth_date = %v, want 1988-03-15 (from DD.MM.YYYY)", u.BirthDate)
	}
	if u.SunSign == "" {
		t.Error("sun_sign is empty for VK user with birthday")
	}

	resp, body = doReq(t, "POST", ts.URL+"/api/v1/auth/oauth/poll", map[string]any{"poll_token": "poll-vk"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("poll status = %d, body=%s", resp.StatusCode, body)
	}
	if u := decodeUser(t, body); u.ID != *done.ResultUserID || u.ApiToken == "" {
		t.Errorf("polled user = %+v", u)
	}
}

// ---------- POST /api/v1/auth/oauth/poll ----------

func TestOAuthPollHandler(t *testing.T) {
	cfg := testCfg()

	t.Run("invalid json and unknown token", func(t *testing.T) {
		f := newFakeAuthStore()
		ts := newAuthTestServer(t, f, cfg, nil)
		resp, body := doReq(t, "POST", ts.URL+"/api/v1/auth/oauth/poll", `{bad`)
		requireErr(t, resp, body, http.StatusBadRequest, "invalid_json", "")

		resp, body = doReq(t, "POST", ts.URL+"/api/v1/auth/oauth/poll", map[string]any{"poll_token": "unknown-token"})
		requireErr(t, resp, body, http.StatusNotFound, "oauth_flow_not_found", "en")

		resp, body = doReq(t, "POST", ts.URL+"/api/v1/auth/oauth/poll", map[string]any{"poll_token": ""})
		requireErr(t, resp, body, http.StatusNotFound, "oauth_flow_not_found", "")
	})

	t.Run("pending", func(t *testing.T) {
		f := newFakeAuthStore()
		ts := newAuthTestServer(t, f, cfg, nil)
		f.putFlow(makeFlow("st-p", "yandex", "login", "ru", nil), "poll-pending")
		resp, body := doReq(t, "POST", ts.URL+"/api/v1/auth/oauth/poll", map[string]any{"poll_token": "poll-pending"})
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("status = %d, want 202; body=%s", resp.StatusCode, body)
		}
		m := decodeMap(t, body)
		if m["status"] != "pending" {
			t.Errorf("body = %v, want status=pending only", m)
		}
		if len(m) != 1 {
			t.Errorf("pending response has extra fields: %v", m)
		}
	})

	t.Run("authorized returns user and api_token", func(t *testing.T) {
		f := newFakeAuthStore()
		u := f.addUser(model.User{Name: "Alice", Email: "alice@example.com", PasswordHash: pwHash(t, testPassword), Timezone: "UTC", Locale: "ru", LocationSet: true, Latitude: 55.75, Longitude: 37.61, ApiToken: "tok-alice"})
		f.addLink(u.ID, "yandex", "111", "alice@example.com")
		fl := makeFlow("st-auth", "yandex", "login", "ru", nil)
		fl.Status = "authorized"
		fl.ResultUserID = &u.ID
		f.putFlow(fl, "poll-auth")
		ts := newAuthTestServer(t, f, cfg, nil)

		resp, body := doReq(t, "POST", ts.URL+"/api/v1/auth/oauth/poll", map[string]any{"poll_token": "poll-auth"})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, body=%s", resp.StatusCode, body)
		}
		var out struct {
			model.User
			Status string `json:"status"`
		}
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatalf("decode: %v (%s)", err, body)
		}
		if out.Status != "authorized" || out.ID != u.ID || out.Email != "alice@example.com" || out.ApiToken != "tok-alice" {
			t.Errorf("response = %+v", out)
		}
		if !out.HasPassword || !out.LocationSet || out.Latitude != 55.75 || out.Longitude != 37.61 {
			t.Errorf("user fields = %+v", out)
		}
		if len(out.OAuthProviders) != 1 || out.OAuthProviders[0] != "yandex" {
			t.Errorf("oauth_providers = %v", out.OAuthProviders)
		}
		if strings.Contains(string(body), "password_hash") {
			t.Errorf("poll leaks password_hash: %s", body)
		}
	})

	t.Run("error is returned as localized error envelope", func(t *testing.T) {
		f := newFakeAuthStore()
		fl := makeFlow("st-err", "yandex", "login", "ru", nil)
		fl.Status = "error"
		fl.ErrorCode = "oauth_denied"
		f.putFlow(fl, "poll-err")
		ts := newAuthTestServer(t, f, cfg, nil)

		// Локаль flow (ru) важнее Accept-Language: en.
		resp, body := doReq(t, "POST", ts.URL+"/api/v1/auth/oauth/poll", map[string]any{"poll_token": "poll-err"}, withHeader("Accept-Language", "en"))
		requireErr(t, resp, body, http.StatusBadRequest, "oauth_denied", "ru")

		// ?lang=en переопределяет язык сообщения, код остаётся тем же.
		resp, body = doReq(t, "POST", ts.URL+"/api/v1/auth/oauth/poll?lang=en", map[string]any{"poll_token": "poll-err"})
		requireErr(t, resp, body, http.StatusBadRequest, "oauth_denied", "en")
	})

	t.Run("error flow with empty code defaults to oauth_exchange_failed", func(t *testing.T) {
		f := newFakeAuthStore()
		fl := makeFlow("st-err0", "yandex", "login", "en", nil)
		fl.Status = "error"
		fl.ErrorCode = ""
		f.putFlow(fl, "poll-err0")
		ts := newAuthTestServer(t, f, cfg, nil)
		resp, body := doReq(t, "POST", ts.URL+"/api/v1/auth/oauth/poll", map[string]any{"poll_token": "poll-err0"})
		requireErr(t, resp, body, http.StatusBadRequest, "oauth_exchange_failed", "en")
	})

	t.Run("expired flow returns 410 and is deleted", func(t *testing.T) {
		f := newFakeAuthStore()
		fl := makeFlow("st-old", "yandex", "login", "ru", nil)
		fl.ExpiresAt = time.Now().UTC().Add(-time.Second)
		f.putFlow(fl, "poll-old")
		ts := newAuthTestServer(t, f, cfg, nil)

		resp, body := doReq(t, "POST", ts.URL+"/api/v1/auth/oauth/poll", map[string]any{"poll_token": "poll-old"})
		requireErr(t, resp, body, http.StatusGone, "oauth_expired", "ru")
		if fl := f.getFlow("st-old"); fl != nil {
			t.Errorf("expired flow was not deleted: %+v", fl)
		}
		// Повторный poll — уже 404: flow удалён.
		resp, body = doReq(t, "POST", ts.URL+"/api/v1/auth/oauth/poll", map[string]any{"poll_token": "poll-old"})
		requireErr(t, resp, body, http.StatusNotFound, "oauth_flow_not_found", "")
	})

	t.Run("authorized flow without result user id", func(t *testing.T) {
		f := newFakeAuthStore()
		fl := makeFlow("st-broken", "yandex", "login", "en", nil)
		fl.Status = "authorized"
		fl.ResultUserID = nil
		f.putFlow(fl, "poll-broken")
		ts := newAuthTestServer(t, f, cfg, nil)
		resp, body := doReq(t, "POST", ts.URL+"/api/v1/auth/oauth/poll", map[string]any{"poll_token": "poll-broken"})
		requireErr(t, resp, body, http.StatusBadRequest, "oauth_exchange_failed", "en")
	})

	t.Run("authorized flow whose user was deleted", func(t *testing.T) {
		f := newFakeAuthStore()
		missingID := int64(9999)
		fl := makeFlow("st-gone", "yandex", "login", "en", nil)
		fl.Status = "authorized"
		fl.ResultUserID = &missingID
		f.putFlow(fl, "poll-gone")
		ts := newAuthTestServer(t, f, cfg, nil)
		resp, body := doReq(t, "POST", ts.URL+"/api/v1/auth/oauth/poll", map[string]any{"poll_token": "poll-gone"})
		requireErr(t, resp, body, http.StatusNotFound, "oauth_flow_not_found", "en")
	})
}

// ---------- маршруты ----------

// TestAuthRoutesRegistered — проверяет, что Routes() действительно
// зарегистрировал все новые auth-маршруты и они не конфликтуют с users/{id}.
func TestAuthRoutesRegistered(t *testing.T) {
	f := newFakeAuthStore()
	u := f.addUser(model.User{Name: "Alice", Email: "alice@example.com", PasswordHash: pwHash(t, testPassword), Locale: "en", ApiToken: "tok-alice"})
	f.addLink(u.ID, "yandex", "111", "alice@example.com")
	ts := newAuthTestServer(t, f, testCfg(), nil)

	checks := []struct {
		name   string
		method string
		path   string
		body   any
		opts   []reqOpt
		status int
	}{
		{"providers", "GET", "/api/v1/auth/providers", nil, nil, 200},
		{"register invalid", "POST", "/api/v1/auth/register", `{`, nil, 400},
		{"login invalid", "POST", "/api/v1/auth/login", `{`, nil, 400},
		{"oauth poll unknown", "POST", "/api/v1/auth/oauth/poll", map[string]any{"poll_token": "nope"}, nil, 404},
		{"oauth start unknown provider", "POST", "/api/v1/auth/oauth/nope/start", nil, nil, 400},
		{"oauth callback unknown state", "GET", "/api/v1/auth/oauth/yandex/callback?state=nope", nil, nil, 400},
		{"password requires auth", "POST", fmt.Sprintf("/api/v1/users/%d/password", u.ID), map[string]any{"new_password": "12345678"}, nil, 401},
		{"unlink requires auth", "POST", fmt.Sprintf("/api/v1/users/%d/oauth/yandex/unlink", u.ID), nil, nil, 401},
		{"unlink with token reaches handler", "POST", fmt.Sprintf("/api/v1/users/%d/oauth/yandex/unlink", u.ID), nil, []reqOpt{withToken("tok-alice")}, 200},
	}
	for _, c := range checks {
		t.Run(c.name, func(t *testing.T) {
			resp, body := doReq(t, c.method, ts.URL+c.path, c.body, c.opts...)
			if resp.StatusCode != c.status {
				t.Errorf("status = %d, want %d; body=%s", resp.StatusCode, c.status, body)
			}
		})
	}

	// Существующий маршрут GET /users/{id} не сломан новыми паттернами
	// (но в этом тесте нет store — ожидаем, что маршрут найден, а не 404/405;
	// authUser падает на GetUserByToken через фейк → 401 для чужого токена).
	resp, body := doReq(t, "GET", fmt.Sprintf("%s/api/v1/users/%d", ts.URL, u.ID), nil, withHeader("X-API-Key", "tok-alice"))
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		t.Errorf("GET /users/{id} route broken: %d %s", resp.StatusCode, body)
	}
}
