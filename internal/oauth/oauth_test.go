package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

// --- helpers: state / poll_token / PKCE ---

func TestGenerateStateAndPollToken(t *testing.T) {
	state, err := GenerateState()
	if err != nil {
		t.Fatalf("GenerateState: %v", err)
	}
	// 32 случайных байта → base64url без padding = 43 символа [A-Za-z0-9_-].
	if len(state) != 43 {
		t.Fatalf("state len = %d, want 43 (%q)", len(state), state)
	}
	if !regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`).MatchString(state) {
		t.Fatalf("state has invalid chars: %q", state)
	}
	state2, err := GenerateState()
	if err != nil {
		t.Fatalf("GenerateState #2: %v", err)
	}
	if state == state2 {
		t.Fatalf("two states are equal: %q", state)
	}

	poll, err := GeneratePollToken()
	if err != nil {
		t.Fatalf("GeneratePollToken: %v", err)
	}
	if len(poll) != 64 {
		t.Fatalf("poll_token len = %d, want 64 (%q)", len(poll), poll)
	}
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(poll) {
		t.Fatalf("poll_token is not lowercase hex: %q", poll)
	}
	poll2, err := GeneratePollToken()
	if err != nil {
		t.Fatalf("GeneratePollToken #2: %v", err)
	}
	if poll == poll2 {
		t.Fatalf("two poll tokens are equal: %q", poll)
	}
}

func TestHashPollToken(t *testing.T) {
	// SHA-256("abc") — известное значение; в БД хранится hex, не сырой токен.
	if got, want := HashPollToken("abc"), "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"; got != want {
		t.Fatalf("HashPollToken(abc) = %q, want %q", got, want)
	}
	if HashPollToken("abc") == "abc" {
		t.Fatal("HashPollToken must not return the raw token")
	}
	if HashPollToken("abc") == HashPollToken("abd") {
		t.Fatal("HashPollToken collision for different tokens")
	}
}

func TestPKCE(t *testing.T) {
	verifier, challenge, err := NewPKCE()
	if err != nil {
		t.Fatalf("NewPKCE: %v", err)
	}
	// verifier: 48 байт → base64url = 64 символа, допустимый диапазон 43..128.
	if len(verifier) < 43 || len(verifier) > 128 {
		t.Fatalf("code_verifier len = %d, want 43..128", len(verifier))
	}
	if !regexp.MustCompile(`^[A-Za-z0-9_-]+$`).MatchString(verifier) {
		t.Fatalf("code_verifier has invalid chars: %q", verifier)
	}
	if len(challenge) != 43 || strings.Contains(challenge, "=") {
		t.Fatalf("code_challenge = %q, want 43 chars base64url without padding", challenge)
	}
	if challenge != CodeChallengeS256(verifier) {
		t.Fatalf("challenge != S256(verifier)")
	}
	// Известный вектор RFC 7636: verifier "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk".
	if got, want := CodeChallengeS256("dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"), "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"; got != want {
		t.Fatalf("CodeChallengeS256 RFC vector = %q, want %q", got, want)
	}
	v2, _, err := NewPKCE()
	if err != nil {
		t.Fatalf("NewPKCE #2: %v", err)
	}
	if verifier == v2 {
		t.Fatal("two verifiers are equal")
	}
}

func TestRedirectURI(t *testing.T) {
	cases := []struct {
		public string
		want   string
	}{
		{"https://psp.fq3.ru", "https://psp.fq3.ru/api/v1/auth/oauth/yandex/callback"},
		{"https://psp.fq3.ru/", "https://psp.fq3.ru/api/v1/auth/oauth/yandex/callback"},
		{"http://localhost:8080", "http://localhost:8080/api/v1/auth/oauth/yandex/callback"},
		{"", "https://psp.fq3.ru/api/v1/auth/oauth/yandex/callback"},
	}
	for _, c := range cases {
		if got := RedirectURI(c.public, ProviderYandex); got != c.want {
			t.Errorf("RedirectURI(%q) = %q, want %q", c.public, got, c.want)
		}
	}
	if got := RedirectURI("https://x.test", ProviderVK); got != "https://x.test/api/v1/auth/oauth/vk/callback" {
		t.Errorf("VK redirect = %q", got)
	}
}

func TestServiceInfosAndEnabled(t *testing.T) {
	// Ничего не настроено: все три провайдера в фиксированном порядке, enabled=false.
	svc := NewService(ServiceOptions{})
	infos := svc.Infos()
	if len(infos) != 3 {
		t.Fatalf("Infos len = %d, want 3", len(infos))
	}
	wantOrder := []string{ProviderYandex, ProviderVK, ProviderGoogle}
	for i, want := range wantOrder {
		if infos[i].ID != want {
			t.Errorf("infos[%d].ID = %q, want %q", i, infos[i].ID, want)
		}
		if infos[i].Enabled {
			t.Errorf("infos[%d].Enabled = true, want false", i)
		}
	}
	if infos[0].Label != "Yandex" || infos[1].Label != "VK ID" || infos[2].Label != "Google" {
		t.Errorf("labels unexpected: %+v", infos)
	}
	if got := svc.EnabledIDs(); len(got) != 0 {
		t.Errorf("EnabledIDs = %v, want empty", got)
	}
	if svc.Provider("github") != nil {
		t.Error("Provider(github) != nil")
	}

	// Yandex/Google требуют и id, и secret; VK — достаточно id.
	svc = NewService(ServiceOptions{
		YandexClientID: "yid", YandexClientSecret: "ysec",
		VKClientID:     "vid",
		GoogleClientID: "gid", // без секрета → выключен
	})
	if !svc.Provider(ProviderYandex).Enabled() || !svc.Provider(ProviderVK).Enabled() {
		t.Error("yandex/vk should be enabled")
	}
	if svc.Provider(ProviderGoogle).Enabled() {
		t.Error("google without secret should be disabled")
	}
	if got := svc.EnabledIDs(); len(got) != 2 || got[0] != ProviderYandex || got[1] != ProviderVK {
		t.Errorf("EnabledIDs = %v, want [yandex vk]", got)
	}
	// Yandex без секрета — выключен.
	if Enabled(ProviderYandex, "id", "") {
		t.Error("yandex with empty secret must be disabled")
	}
	if !Enabled(ProviderVK, "id", "") {
		t.Error("vk with id only must be enabled")
	}
	if Enabled("unknown", "id", "sec") || Enabled(ProviderGoogle, "", "sec") {
		t.Error("unknown/google-without-id must be disabled")
	}
}

func TestAuthorizeURL(t *testing.T) {
	svc := NewService(ServiceOptions{
		PublicURL:          "https://psp.example",
		YandexClientID:     "yandex-id",
		YandexClientSecret: "yandex-secret",
		VKClientID:         "vk-id",
		VKClientSecret:     "vk-secret",
		GoogleClientID:     "google-id",
		GoogleClientSecret: "google-secret",
	})
	state := "STATE123"
	verifier, challenge, _ := NewPKCE()

	// Yandex
	raw := svc.Provider(ProviderYandex).AuthorizeURL(state, challenge, "ru")
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("yandex auth url parse: %v", err)
	}
	if u.Scheme != "https" || u.Host != "oauth.yandex.ru" || u.Path != "/authorize" {
		t.Errorf("yandex auth url unexpected: %s", raw)
	}
	q := u.Query()
	checks := map[string]string{
		"response_type": "code",
		"client_id":     "yandex-id",
		"redirect_uri":  "https://psp.example/api/v1/auth/oauth/yandex/callback",
		"state":         state,
	}
	for k, want := range checks {
		if q.Get(k) != want {
			t.Errorf("yandex %s = %q, want %q", k, q.Get(k), want)
		}
	}
	if q.Get("code_challenge") != "" {
		t.Error("yandex must not send PKCE params")
	}

	// VK: PKCE S256, scope=email, lang_id (0 для ru, 3 для en).
	for _, tc := range []struct {
		locale string
		langID string
	}{{"ru", "0"}, {"en", "3"}, {"", "3"}} {
		raw = svc.Provider(ProviderVK).AuthorizeURL(state, challenge, tc.locale)
		u, err = url.Parse(raw)
		if err != nil {
			t.Fatalf("vk auth url parse: %v", err)
		}
		if u.Host != "id.vk.ru" || u.Path != "/authorize" {
			t.Errorf("vk auth url unexpected: %s", raw)
		}
		q = u.Query()
		if q.Get("client_id") != "vk-id" || q.Get("redirect_uri") != "https://psp.example/api/v1/auth/oauth/vk/callback" || q.Get("state") != state {
			t.Errorf("vk base params wrong: %s", raw)
		}
		if q.Get("response_type") != "code" || q.Get("scope") != "email" {
			t.Errorf("vk response_type/scope wrong: %s", raw)
		}
		if q.Get("code_challenge") != challenge || q.Get("code_challenge") != CodeChallengeS256(verifier) {
			t.Errorf("vk code_challenge = %q, want %q", q.Get("code_challenge"), challenge)
		}
		if q.Get("code_challenge_method") != "S256" {
			t.Errorf("vk code_challenge_method = %q, want S256", q.Get("code_challenge_method"))
		}
		if q.Get("lang_id") != tc.langID {
			t.Errorf("vk lang_id(%q) = %q, want %q", tc.locale, q.Get("lang_id"), tc.langID)
		}
	}
	// VK без challenge не должен отдавать пустой code_challenge.
	raw = svc.Provider(ProviderVK).AuthorizeURL(state, "", "ru")
	if q := mustQuery(t, raw); q.Get("code_challenge") != "" || q.Get("code_challenge_method") != "S256" {
		t.Errorf("vk without challenge: %s", raw)
	}

	// Google: scope openid email profile, prompt=select_account, access_type=online.
	raw = svc.Provider(ProviderGoogle).AuthorizeURL(state, "", "ru")
	u, err = url.Parse(raw)
	if err != nil {
		t.Fatalf("google auth url parse: %v", err)
	}
	if u.Host != "accounts.google.com" || u.Path != "/o/oauth2/v2/auth" {
		t.Errorf("google auth url unexpected: %s", raw)
	}
	q = u.Query()
	if q.Get("client_id") != "google-id" || q.Get("redirect_uri") != "https://psp.example/api/v1/auth/oauth/google/callback" || q.Get("state") != state || q.Get("response_type") != "code" {
		t.Errorf("google base params wrong: %s", raw)
	}
	if q.Get("scope") != "openid email profile" {
		t.Errorf("google scope = %q", q.Get("scope"))
	}
	if q.Get("prompt") != "select_account" || q.Get("access_type") != "online" {
		t.Errorf("google prompt/access_type wrong: %s", raw)
	}
}

func mustQuery(t *testing.T, raw string) url.Values {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse url %q: %v", raw, err)
	}
	return u.Query()
}

// --- Yandex ID: exchange + profile ---

func TestYandexExchangeAndProfile(t *testing.T) {
	var tokenForm url.Values
	var profileAuth string
	var profileFormat string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			if r.Method != http.MethodPost {
				t.Errorf("token method = %s, want POST", r.Method)
			}
			if ct := r.Header.Get("Content-Type"); ct != "application/x-www-form-urlencoded" {
				t.Errorf("token Content-Type = %q", ct)
			}
			if err := r.ParseForm(); err != nil {
				t.Errorf("ParseForm: %v", err)
			}
			tokenForm = r.PostForm
			_, _ = w.Write([]byte(`{"access_token":"ya-token","token_type":"bearer"}`))
		case "/info":
			if r.Method != http.MethodGet {
				t.Errorf("profile method = %s, want GET", r.Method)
			}
			profileAuth = r.Header.Get("Authorization")
			profileFormat = r.URL.Query().Get("format")
			_, _ = w.Write([]byte(`{"id":12345,"login":"ivan","default_email":"","emails":["fallback@example.com","other@example.com"],"real_name":"Иван Петров","birthday":"1990-08-01"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	p := NewService(ServiceOptions{
		PublicURL:          "https://psp.example",
		YandexClientID:     "yid",
		YandexClientSecret: "ysec",
		Overrides: map[string]Endpoints{
			ProviderYandex: {TokenURL: srv.URL + "/token", ProfileURL: srv.URL + "/info"},
		},
		HTTPClient: srv.Client(),
	}).Provider(ProviderYandex)

	ex, err := p.Exchange(context.Background(), "auth-code", "", "", "")
	if err != nil {
		t.Fatalf("Exchange: %v", err)
	}
	if ex.AccessToken != "ya-token" {
		t.Errorf("access_token = %q", ex.AccessToken)
	}
	wantForm := map[string]string{
		"grant_type":    "authorization_code",
		"code":          "auth-code",
		"client_id":     "yid",
		"client_secret": "ysec",
		"redirect_uri":  "https://psp.example/api/v1/auth/oauth/yandex/callback",
	}
	for k, want := range wantForm {
		if got := tokenForm.Get(k); got != want {
			t.Errorf("yandex token form %s = %q, want %q", k, got, want)
		}
	}

	prof, err := p.FetchProfile(context.Background(), "ya-token")
	if err != nil {
		t.Fatalf("FetchProfile: %v", err)
	}
	if profileAuth != "OAuth ya-token" {
		t.Errorf("yandex profile Authorization = %q, want %q", profileAuth, "OAuth ya-token")
	}
	if profileFormat != "json" {
		t.Errorf("yandex profile format = %q, want json", profileFormat)
	}
	if prof.ProviderUserID != "12345" {
		t.Errorf("ProviderUserID = %q, want 12345 (number → string)", prof.ProviderUserID)
	}
	if prof.Email != "fallback@example.com" {
		t.Errorf("Email = %q, want emails[0] fallback", prof.Email)
	}
	if prof.Name != "Иван Петров" {
		t.Errorf("Name = %q, want real_name", prof.Name)
	}
	if prof.Birthday != "1990-08-01" {
		t.Errorf("Birthday = %q", prof.Birthday)
	}
}

func TestYandexProfileDefaultEmailAndNameFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"777","login":"loginname","default_email":"first@example.com","emails":["second@example.com"],"first_name":"Anna","last_name":"Smith","birthday":"not-a-date"}`))
	}))
	defer srv.Close()
	p := NewService(ServiceOptions{
		YandexClientID: "yid", YandexClientSecret: "ysec",
		Overrides:  map[string]Endpoints{ProviderYandex: {ProfileURL: srv.URL}},
		HTTPClient: srv.Client(),
	}).Provider(ProviderYandex)

	prof, err := p.FetchProfile(context.Background(), "tok")
	if err != nil {
		t.Fatalf("FetchProfile: %v", err)
	}
	if prof.ProviderUserID != "777" || prof.Email != "first@example.com" {
		t.Errorf("profile = %+v", prof)
	}
	if prof.Name != "Anna Smith" {
		t.Errorf("Name = %q, want first+last", prof.Name)
	}
	if prof.Birthday != "" {
		t.Errorf("invalid birthday must be dropped, got %q", prof.Birthday)
	}
}

func TestYandexErrors(t *testing.T) {
	// token endpoint вернул OAuth-ошибку без access_token.
	badToken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"code expired"}`))
	}))
	defer badToken.Close()
	p := NewService(ServiceOptions{
		YandexClientID: "yid", YandexClientSecret: "ysec",
		Overrides:  map[string]Endpoints{ProviderYandex: {TokenURL: badToken.URL}},
		HTTPClient: badToken.Client(),
	}).Provider(ProviderYandex)
	if _, err := p.Exchange(context.Background(), "code", "", "", ""); !errors.Is(err, ErrExchange) {
		t.Errorf("Exchange error = %v, want ErrExchange", err)
	}

	// Профиль без id → ErrProfile.
	noID := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"login":"noid"}`))
	}))
	defer noID.Close()
	p = NewService(ServiceOptions{
		YandexClientID: "yid", YandexClientSecret: "ysec",
		Overrides:  map[string]Endpoints{ProviderYandex: {ProfileURL: noID.URL}},
		HTTPClient: noID.Client(),
	}).Provider(ProviderYandex)
	if _, err := p.FetchProfile(context.Background(), "tok"); !errors.Is(err, ErrProfile) {
		t.Errorf("FetchProfile error = %v, want ErrProfile", err)
	}

	// HTTP 500 → ErrExchange.
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer broken.Close()
	p = NewService(ServiceOptions{
		YandexClientID: "yid", YandexClientSecret: "ysec",
		Overrides:  map[string]Endpoints{ProviderYandex: {TokenURL: broken.URL}},
		HTTPClient: broken.Client(),
	}).Provider(ProviderYandex)
	if _, err := p.Exchange(context.Background(), "code", "", "", ""); !errors.Is(err, ErrExchange) {
		t.Errorf("Exchange(500) error = %v, want ErrExchange", err)
	}

	// Пустой code не уходит в сеть.
	if _, err := p.Exchange(context.Background(), "", "", "", ""); !errors.Is(err, ErrExchange) {
		t.Errorf("Exchange(empty code) error = %v, want ErrExchange", err)
	}
	if _, err := p.FetchProfile(context.Background(), ""); !errors.Is(err, ErrProfile) {
		t.Errorf("FetchProfile(empty token) error = %v, want ErrProfile", err)
	}
}

// --- VK ID: PKCE exchange, state echo check, profile ---

func TestVKExchangeAndProfile(t *testing.T) {
	var tokenForm url.Values
	var profileForm url.Values
	var tokenCalls, profileCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth":
			tokenCalls++
			if r.Method != http.MethodPost {
				t.Errorf("vk token method = %s", r.Method)
			}
			_ = r.ParseForm()
			tokenForm = r.PostForm
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "vk-token",
				"user_id":      424242, // числом — flexString должен привести к строке
				"state":        "expected-state",
			})
		case "/user_info":
			profileCalls++
			if r.Method != http.MethodPost {
				t.Errorf("vk profile method = %s, want POST", r.Method)
			}
			_ = r.ParseForm()
			profileForm = r.PostForm
			_, _ = w.Write([]byte(`{"user":{"user_id":"424242","first_name":"Пётр","last_name":"Иванов","email":"petr@example.com","birthday":"15.03.1988"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	p := NewService(ServiceOptions{
		PublicURL:      "https://psp.example",
		VKClientID:     "vk-client",
		VKClientSecret: "vk-secret",
		Overrides: map[string]Endpoints{
			ProviderVK: {TokenURL: srv.URL + "/auth", ProfileURL: srv.URL + "/user_info"},
		},
		HTTPClient: srv.Client(),
	}).Provider(ProviderVK)

	verifier, _, _ := NewPKCE()
	ex, err := p.Exchange(context.Background(), "vk-code", verifier, "device-1", "expected-state")
	if err != nil {
		t.Fatalf("VK Exchange: %v", err)
	}
	if ex.AccessToken != "vk-token" || ex.UserID != "424242" || ex.State != "expected-state" {
		t.Errorf("exchange result = %+v", ex)
	}
	wantForm := map[string]string{
		"grant_type":    "authorization_code",
		"code":          "vk-code",
		"code_verifier": verifier,
		"client_id":     "vk-client",
		"device_id":     "device-1",
		"redirect_uri":  "https://psp.example/api/v1/auth/oauth/vk/callback",
		"state":         "expected-state",
		"client_secret": "vk-secret",
	}
	for k, want := range wantForm {
		if got := tokenForm.Get(k); got != want {
			t.Errorf("vk token form %s = %q, want %q", k, got, want)
		}
	}

	prof, err := p.FetchProfile(context.Background(), "vk-token")
	if err != nil {
		t.Fatalf("VK FetchProfile: %v", err)
	}
	if profileForm.Get("access_token") != "vk-token" || profileForm.Get("client_id") != "vk-client" {
		t.Errorf("vk profile form = %v", profileForm)
	}
	if prof.ProviderUserID != "424242" || prof.Email != "petr@example.com" ||
		prof.Name != "Пётр Иванов" || prof.Birthday != "1988-03-15" {
		t.Errorf("vk profile = %+v", prof)
	}
	if tokenCalls != 1 || profileCalls != 1 {
		t.Errorf("calls: token=%d profile=%d, want 1/1", tokenCalls, profileCalls)
	}
}

func TestVKStateMismatchAndNoSecret(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if _, ok := r.PostForm["client_secret"]; ok {
			t.Error("client_secret must not be sent when empty")
		}
		_, _ = w.Write([]byte(`{"access_token":"t","state":"other-state"}`))
	}))
	defer srv.Close()
	p := NewService(ServiceOptions{
		VKClientID: "vk-client",
		Overrides:  map[string]Endpoints{ProviderVK: {TokenURL: srv.URL}},
		HTTPClient: srv.Client(),
	}).Provider(ProviderVK)
	_, err := p.Exchange(context.Background(), "code", "verifier", "dev", "expected-state")
	if !errors.Is(err, ErrState) {
		t.Fatalf("state mismatch error = %v, want ErrState", err)
	}
}

func TestVKProfileNoEmail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"user":{"user_id":99,"first_name":"Only","last_name":""}}`))
	}))
	defer srv.Close()
	p := NewService(ServiceOptions{
		VKClientID: "vk-client",
		Overrides:  map[string]Endpoints{ProviderVK: {ProfileURL: srv.URL}},
		HTTPClient: srv.Client(),
	}).Provider(ProviderVK)
	prof, err := p.FetchProfile(context.Background(), "tok")
	if err != nil {
		t.Fatalf("FetchProfile: %v", err)
	}
	if prof.ProviderUserID != "99" || prof.Email != "" || prof.Name != "Only" {
		t.Errorf("profile = %+v, want no email and name Only", prof)
	}
}

// --- Google: openidconnect userinfo ---

func TestGoogleExchangeAndProfile(t *testing.T) {
	var tokenForm url.Values
	var authHeader string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			_ = r.ParseForm()
			tokenForm = r.PostForm
			_, _ = w.Write([]byte(`{"access_token":"goog-token","id_token":"ignored"}`))
		case "/userinfo":
			authHeader = r.Header.Get("Authorization")
			_, _ = w.Write([]byte(`{"sub":"1098765","email":"anna@gmail.com","email_verified":true,"name":"Anna Lee","given_name":"Anna","family_name":"Lee"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	p := NewService(ServiceOptions{
		PublicURL:          "https://psp.example",
		GoogleClientID:     "gid",
		GoogleClientSecret: "gsec",
		Overrides: map[string]Endpoints{
			ProviderGoogle: {TokenURL: srv.URL + "/token", ProfileURL: srv.URL + "/userinfo"},
		},
		HTTPClient: srv.Client(),
	}).Provider(ProviderGoogle)

	ex, err := p.Exchange(context.Background(), "g-code", "", "", "")
	if err != nil {
		t.Fatalf("Google Exchange: %v", err)
	}
	if ex.AccessToken != "goog-token" {
		t.Errorf("access_token = %q", ex.AccessToken)
	}
	wantForm := map[string]string{
		"grant_type":    "authorization_code",
		"code":          "g-code",
		"client_id":     "gid",
		"client_secret": "gsec",
		"redirect_uri":  "https://psp.example/api/v1/auth/oauth/google/callback",
	}
	for k, want := range wantForm {
		if got := tokenForm.Get(k); got != want {
			t.Errorf("google token form %s = %q, want %q", k, got, want)
		}
	}

	prof, err := p.FetchProfile(context.Background(), "goog-token")
	if err != nil {
		t.Fatalf("Google FetchProfile: %v", err)
	}
	if authHeader != "Bearer goog-token" {
		t.Errorf("google profile Authorization = %q, want Bearer", authHeader)
	}
	if prof.ProviderUserID != "1098765" || prof.Email != "anna@gmail.com" || prof.Name != "Anna Lee" {
		t.Errorf("google profile = %+v", prof)
	}
}

func TestGoogleUnverifiedEmailDropped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"sub":"1","email":"unverified@example.com","email_verified":false,"given_name":"Bob","family_name":"Doe"}`))
	}))
	defer srv.Close()
	p := NewService(ServiceOptions{
		GoogleClientID: "gid", GoogleClientSecret: "gsec",
		Overrides:  map[string]Endpoints{ProviderGoogle: {ProfileURL: srv.URL}},
		HTTPClient: srv.Client(),
	}).Provider(ProviderGoogle)
	prof, err := p.FetchProfile(context.Background(), "tok")
	if err != nil {
		t.Fatalf("FetchProfile: %v", err)
	}
	// Неподтверждённый email нельзя использовать для авто-линковки/создания аккаунта.
	if prof.Email != "" {
		t.Errorf("unverified email must be dropped, got %q", prof.Email)
	}
	if prof.ProviderUserID != "1" || prof.Name != "Bob Doe" {
		t.Errorf("profile = %+v", prof)
	}

	// email_verified отсутствует → email считаем пригодным (как раньше).
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"sub":"2","email":"ok@example.com","name":"Ok"}`))
	}))
	defer srv2.Close()
	p = NewService(ServiceOptions{
		GoogleClientID: "gid", GoogleClientSecret: "gsec",
		Overrides:  map[string]Endpoints{ProviderGoogle: {ProfileURL: srv2.URL}},
		HTTPClient: srv2.Client(),
	}).Provider(ProviderGoogle)
	prof, err = p.FetchProfile(context.Background(), "tok")
	if err != nil {
		t.Fatalf("FetchProfile: %v", err)
	}
	if prof.Email != "ok@example.com" {
		t.Errorf("Email = %q, want ok@example.com", prof.Email)
	}
}

func TestGoogleErrors(t *testing.T) {
	// userinfo вернул ошибку в теле.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"error":"invalid_token"}`))
	}))
	defer srv.Close()
	p := NewService(ServiceOptions{
		GoogleClientID: "gid", GoogleClientSecret: "gsec",
		Overrides:  map[string]Endpoints{ProviderGoogle: {ProfileURL: srv.URL}},
		HTTPClient: srv.Client(),
	}).Provider(ProviderGoogle)
	if _, err := p.FetchProfile(context.Background(), "tok"); !errors.Is(err, ErrProfile) {
		t.Errorf("FetchProfile error = %v, want ErrProfile", err)
	}

	// sub отсутствует.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"email":"x@example.com"}`))
	}))
	defer srv2.Close()
	p = NewService(ServiceOptions{
		GoogleClientID: "gid", GoogleClientSecret: "gsec",
		Overrides:  map[string]Endpoints{ProviderGoogle: {ProfileURL: srv2.URL}},
		HTTPClient: srv2.Client(),
	}).Provider(ProviderGoogle)
	if _, err := p.FetchProfile(context.Background(), "tok"); !errors.Is(err, ErrProfile) {
		t.Errorf("FetchProfile(no sub) error = %v, want ErrProfile", err)
	}
}

func TestUnknownProviderMethods(t *testing.T) {
	p := &Provider{ID: "github"}
	if _, err := p.Exchange(context.Background(), "code", "", "", ""); !errors.Is(err, ErrExchange) {
		t.Errorf("unknown Exchange error = %v", err)
	}
	if _, err := p.FetchProfile(context.Background(), "tok"); !errors.Is(err, ErrProfile) {
		t.Errorf("unknown FetchProfile error = %v", err)
	}
}

// TestProviderTimeout — HTTP-клиент провайдера уважает таймаут и не виснет.
func TestProviderTimeout(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Держим запрос дольше клиентского таймаута, но не бесконечно,
		// чтобы httptest.Server.Close() не ждал вечно.
		select {
		case <-r.Context().Done():
		case <-time.After(500 * time.Millisecond):
		}
	}))
	defer slow.Close()
	svc := NewService(ServiceOptions{
		YandexClientID: "yid", YandexClientSecret: "ysec",
		HTTPTimeout: 50 * 1e6, // 50ms
		Overrides:   map[string]Endpoints{ProviderYandex: {TokenURL: slow.URL}},
		HTTPClient:  slow.Client(),
	})
	_ = svc
	// Используем клиент сервера, но с собственным таймаутом.
	p := &Provider{
		ID:           ProviderYandex,
		ClientID:     "yid",
		ClientSecret: "ysec",
		RedirectURI:  "https://psp.example/cb",
		Endpoints:    Endpoints{TokenURL: slow.URL},
		Client:       &http.Client{Timeout: 60 * 1e6},
	}
	if _, err := p.Exchange(context.Background(), "code", "", "", ""); !errors.Is(err, ErrExchange) {
		t.Errorf("timeout Exchange error = %v, want ErrExchange", err)
	}
}
