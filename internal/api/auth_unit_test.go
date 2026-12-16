package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"psp/internal/config"
	"psp/internal/i18n"
	"psp/internal/oauth"
	"psp/internal/store"
)

// auth_unit_test.go — тесты чистых функций auth-слоя: валидаторы, HTML,
// poll-логика, локализация, сборка OAuth-сервиса. Без БД и сети.

func TestNormalizeEmail(t *testing.T) {
	cases := map[string]string{
		"  Foo@EXAMPLE.com ":  "foo@example.com",
		"USER@Example.COM":    "user@example.com",
		"a@b.co":              "a@b.co",
		"\t\n x@y.zz \r\n":    "x@y.zz",
		"":                    "",
		"   ":                 "",
		"Иван@Пример.РФ":      "иван@пример.рф",
		"MiXeD+tag@Sub.Host":  "mixed+tag@sub.host",
		"already@lower.case ": "already@lower.case",
	}
	for in, want := range cases {
		if got := normalizeEmail(in); got != want {
			t.Errorf("normalizeEmail(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestValidEmail(t *testing.T) {
	longLocal := strings.Repeat("a", 65) + "@example.com"
	longTotal := strings.Repeat("a", 250) + "@b.com" // > 254
	valid := []string{
		"user@example.com",
		"USER@EXAMPLE.COM",
		"  user@example.com  ",
		"a.b+c_d-e@sub.domain.example.co",
		"x@y.zz",
		"first.last@mail.example.ru",
		"123@456.789",
	}
	for _, e := range valid {
		if !validEmail(e) {
			t.Errorf("validEmail(%q) = false, want true", e)
		}
	}
	invalid := []string{
		"",
		"   ",
		"no-at-sign",
		"@example.com",
		"user@",
		"user@localhost",
		"a@@b.com",
		"a@b@c.com",
		".a@b.com",
		"a.@b.com",
		"a..b@c.com",
		"a@.b.com",
		"a@b..com",
		"a@b.com.",
		"a b@c.com",
		"a@b c.com",
		"a@b.com\x00",
		"a@b.com\x7f",
		"a\tb@c.com",
		longLocal,
		longTotal,
	}
	for _, e := range invalid {
		if validEmail(e) {
			t.Errorf("validEmail(%q) = true, want false", e)
		}
	}
}

func TestPasswordError(t *testing.T) {
	cases := []struct {
		name string
		pw   string
		want string
	}{
		{"empty", "", "password_too_short"},
		{"7 bytes", "1234567", "password_too_short"},
		{"exactly 8", "12345678", ""},
		{"typical", "correct horse battery", ""},
		{"exactly 72", strings.Repeat("a", 72), ""},
		{"73 bytes", strings.Repeat("a", 73), "password_too_long"},
		{"4 cyrillic = 8 bytes", "абвг", ""},
		{"3 cyrillic = 6 bytes", "абв", "password_too_short"},
		{"37 cyrillic = 74 bytes", strings.Repeat("я", 37), "password_too_long"},
		{"36 cyrillic = 72 bytes", strings.Repeat("я", 36), ""},
		{"spaces count", "        ", ""}, // bcrypt считает байты, не «непробельные» символы
	}
	for _, c := range cases {
		if got := passwordError(c.pw); got != c.want {
			t.Errorf("%s: passwordError(%q) = %q, want %q", c.name, c.pw, got, c.want)
		}
	}
}

func TestEmailLocalPart(t *testing.T) {
	cases := map[string]string{
		" John.Doe@Example.com ": "john.doe",
		"a@b.co":                 "a",
		"no-at":                  "no-at",
		"":                       "",
		"@example.com":           "@example.com",
	}
	for in, want := range cases {
		if got := emailLocalPart(in); got != want {
			t.Errorf("emailLocalPart(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRequestLocale(t *testing.T) {
	cases := []struct {
		explicit string
		accept   string
		want     string
	}{
		{"ru", "", "ru"},
		{"RU", "", "ru"},
		{"ru-RU", "", "ru"},
		{"en", "ru", "en"},
		{"de", "", "en"}, // неподдерживаемый → en (i18n.Get)
		{"", "ru-RU,ru;q=0.9,en;q=0.8", "ru"},
		{"", "en-US,en;q=0.9", "en"},
		{"", "", "en"},
		{"", "de-DE,fr;q=0.5", "en"},
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", nil)
		if c.accept != "" {
			r.Header.Set("Accept-Language", c.accept)
		}
		if got := requestLocale(r, c.explicit); got != c.want {
			t.Errorf("requestLocale(explicit=%q, accept=%q) = %q, want %q", c.explicit, c.accept, got, c.want)
		}
	}
}

func TestPollFlowState(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	flow := func(status string, expires time.Time) *store.OAuthFlow {
		return &store.OAuthFlow{Status: status, ExpiresAt: expires}
	}
	cases := []struct {
		name string
		flow *store.OAuthFlow
		want pollState
	}{
		{"pending fresh", flow("pending", now.Add(time.Minute)), pollPending},
		{"pending at exact expiry (not yet after)", flow("pending", now), pollPending},
		{"pending expired", flow("pending", now.Add(-time.Second)), pollExpired},
		{"authorized fresh", flow("authorized", now.Add(time.Minute)), pollAuthorized},
		{"authorized expired", flow("authorized", now.Add(-time.Second)), pollExpired},
		{"error fresh", flow("error", now.Add(time.Minute)), pollError},
		{"error expired", flow("error", now.Add(-time.Second)), pollExpired},
		{"empty status", flow("", now.Add(time.Minute)), pollPending},
		{"unknown status", flow("weird", now.Add(time.Minute)), pollPending},
	}
	for _, c := range cases {
		if got := pollFlowState(c.flow, now); got != c.want {
			t.Errorf("%s: pollFlowState = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestDummyPasswordHashIsValidBcrypt(t *testing.T) {
	cost, err := bcrypt.Cost([]byte(dummyPasswordHash))
	if err != nil {
		t.Fatalf("dummyPasswordHash is not a valid bcrypt hash: %v", err)
	}
	if cost != bcryptCost {
		t.Errorf("dummy hash cost = %d, want %d", cost, bcryptCost)
	}
	// Любой пароль должен давать обычный mismatch, а не ошибку формата.
	err = bcrypt.CompareHashAndPassword([]byte(dummyPasswordHash), []byte("some-password"))
	if !errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
		t.Errorf("CompareHashAndPassword(dummy, ...) = %v, want ErrMismatchedHashAndPassword", err)
	}
}

func TestTokenFrom(t *testing.T) {
	cases := []struct {
		name   string
		bearer string
		apiKey string
		want   string
	}{
		{"bearer", "Bearer abc", "", "abc"},
		{"bearer case-insensitive", "bEaReR abc", "", "abc"},
		{"bearer trimmed", "Bearer   abc  ", "", "abc"},
		{"api key", "", "xyz", "xyz"},
		{"api key trimmed", "", "  xyz ", "xyz"},
		{"bearer priority", "Bearer b", "k", "b"},
		{"empty", "", "", ""},
		{"bare bearer", "Bearer ", "k", "k"},
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		if c.bearer != "" {
			r.Header.Set("Authorization", c.bearer)
		}
		if c.apiKey != "" {
			r.Header.Set("X-API-Key", c.apiKey)
		}
		if got := tokenFrom(r); got != c.want {
			t.Errorf("%s: tokenFrom = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestOAuthPageTexts(t *testing.T) {
	title, heading, body, errPrefix := oauthPageText("ru")
	if title != "PSP — вход" || heading != "Вход выполнен" || body != "Вернитесь в приложение." || errPrefix != "Код ошибки" {
		t.Errorf("ru page texts = %q / %q / %q / %q", title, heading, body, errPrefix)
	}
	title, heading, body, errPrefix = oauthPageText("en")
	if title != "PSP — sign in" || heading != "Signed in" || body != "Return to the app." || errPrefix != "Error code" {
		t.Errorf("en page texts = %q / %q / %q / %q", title, heading, body, errPrefix)
	}
	// Неизвестный язык → en.
	title, heading, _, _ = oauthPageText("de")
	if title != "PSP — sign in" || heading != "Signed in" {
		t.Errorf("unknown lang fallback = %q / %q", title, heading)
	}

	et, eh, eb := oauthErrorPageText("ru")
	if et != "PSP — вход не выполнен" || eh != "Не удалось войти" || eb != "Вернитесь в приложение и попробуйте снова." {
		t.Errorf("ru error texts = %q / %q / %q", et, eh, eb)
	}
	et, eh, eb = oauthErrorPageText("en")
	if et != "PSP — sign-in failed" || eh != "Sign-in failed" || eb != "Return to the app and try again." {
		t.Errorf("en error texts = %q / %q / %q", et, eh, eb)
	}
	et, eh, _ = oauthErrorPageText("fr")
	if et != "PSP — sign-in failed" || eh != "Sign-in failed" {
		t.Errorf("unknown lang error fallback = %q / %q", et, eh)
	}
}

func TestOAuthResultHTML(t *testing.T) {
	// Успех (ru).
	okRu := oauthResultHTML("ru", true, "")
	for _, want := range []string{
		`<html lang="ru">`,
		`<meta charset="utf-8">`,
		`<title>PSP — вход</title>`,
		`Вход выполнен`,
		`Вернитесь в приложение.`,
		`&#10003;`,
	} {
		if !strings.Contains(okRu, want) {
			t.Errorf("ok ru HTML missing %q", want)
		}
	}
	if strings.Contains(okRu, `class="code"`) || strings.Contains(okRu, "Код ошибки") {
		t.Error("ok HTML must not contain error code block")
	}

	// Успех (en, неизвестный язык → en).
	for _, lang := range []string{"en", "de", "", "en-US"} {
		h := oauthResultHTML(lang, true, "")
		if !strings.Contains(h, `Signed in`) || !strings.Contains(h, `<html lang="en">`) {
			t.Errorf("ok HTML lang=%q not English: %s", lang, h)
		}
	}

	// Ошибка (en): код показывается, префикс и заголовок — из error-текстов.
	errEn := oauthResultHTML("en", false, "oauth_denied")
	for _, want := range []string{
		`<html lang="en">`,
		`<title>PSP — sign-in failed</title>`,
		`Sign-in failed`,
		`Return to the app and try again.`,
		`<p class="code">Error code: <code>oauth_denied</code></p>`,
		`&#10005;`,
	} {
		if !strings.Contains(errEn, want) {
			t.Errorf("error en HTML missing %q", want)
		}
	}

	// Ошибка (ru, регистр/локаль ru-RU): русские тексты.
	errRu := oauthResultHTML("ru-RU", false, "email_taken")
	for _, want := range []string{
		`<html lang="ru">`,
		`Не удалось войти`,
		`Код ошибки: <code>email_taken</code>`,
		`Вернитесь в приложение и попробуйте снова.`,
	} {
		if !strings.Contains(errRu, want) {
			t.Errorf("error ru HTML missing %q", want)
		}
	}

	// Код ошибки экранируется (нельзя внедрить HTML/скрипт).
	evil := oauthResultHTML("en", false, `"><script>alert('x')</script>`)
	if strings.Contains(evil, "<script>") || strings.Contains(evil, `"><script`) {
		t.Errorf("error code is not escaped: %s", evil)
	}
	if !strings.Contains(evil, "&lt;script&gt;") && !strings.Contains(evil, "&#34;&gt;&lt;script&gt;") {
		t.Errorf("escaped error code missing: %s", evil)
	}

	// Пустой код ошибки: блок кода не выводится.
	noCode := oauthResultHTML("en", false, "   ")
	if strings.Contains(noCode, `class="code"`) {
		t.Error("empty error code must not render code block")
	}

	// Никаких внешних ресурсов и скриптов (контракт 4.3).
	for _, page := range []string{okRu, errEn, errRu} {
		low := strings.ToLower(page)
		for _, banned := range []string{"http://", "https://", "<script", "<link", "<img", "<iframe", "@import", "url(", "src="} {
			if strings.Contains(low, banned) {
				t.Errorf("HTML contains banned external/script construct %q", banned)
			}
		}
		if !strings.Contains(page, `<meta name="viewport"`) {
			t.Error("HTML missing mobile viewport meta")
		}
	}
}

func TestWriteHTMLHeaders(t *testing.T) {
	rec := httptest.NewRecorder()
	writeHTML(rec, http.StatusBadRequest, "<html></html>")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q", cc)
	}
	if x := rec.Header().Get("X-Content-Type-Options"); x != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q", x)
	}
	if rec.Body.String() != "<html></html>" {
		t.Errorf("body = %q", rec.Body.String())
	}
}

// TestAuthErrorCodesLocalized — все новые коды ошибок есть в ru и en
// каталогах и не отдаются «как есть» (fallback = сам код).
func TestAuthErrorCodesLocalized(t *testing.T) {
	codes := []string{
		"email_invalid", "password_too_short", "password_too_long", "email_taken",
		"invalid_credentials", "invalid_current_password", "password_required",
		"oauth_provider_unknown", "oauth_provider_disabled", "oauth_state_invalid",
		"oauth_denied", "oauth_exchange_failed", "oauth_profile_failed",
		"oauth_already_linked", "oauth_not_linked", "oauth_unlink_last_method",
		"oauth_flow_not_found", "oauth_expired", "auth_required", "internal",
	}
	for _, code := range codes {
		for _, lang := range []string{"en", "ru"} {
			msg := i18n.Message(lang, code)
			if msg == "" || msg == code {
				t.Errorf("i18n.Message(%q, %q) = %q — перевод отсутствует", lang, code, msg)
			}
		}
		en := i18n.Message("en", code)
		ru := i18n.Message("ru", code)
		if en == ru {
			t.Errorf("code %q: en and ru messages are identical (%q)", code, en)
		}
	}
	// Тексты HTML-страниц непустые в обоих языках (проверяются в TestOAuthPageTexts).
}

func TestOAuthEnabledProvidersAndService(t *testing.T) {
	// Без oauth-сервиса — nil (main.go напечатает «none enabled»).
	if got := (&Server{}).OAuthEnabledProviders(); got != nil {
		t.Errorf("OAuthEnabledProviders() without service = %v, want nil", got)
	}

	// Ничего не настроено.
	empty := &Server{cfg: config.Config{}}
	empty.oauth = newOAuthService(empty.cfg)
	if got := empty.OAuthEnabledProviders(); len(got) != 0 {
		t.Errorf("no creds → enabled = %v, want empty", got)
	}

	// Настроены yandex (id+secret) и vk (только id); google без secret — выключен.
	cfg := config.Config{
		PublicURL:          "https://psp.example/",
		YandexClientID:     "yid",
		YandexClientSecret: "ysec",
		VKClientID:         "vid",
		GoogleClientID:     "gid",
	}
	svc := newOAuthService(cfg)
	s := &Server{cfg: cfg, oauth: svc}
	if got := s.OAuthEnabledProviders(); len(got) != 2 || got[0] != oauth.ProviderYandex || got[1] != oauth.ProviderVK {
		t.Errorf("enabled = %v, want [yandex vk]", got)
	}
	// Redirect URI строится из PSP_PUBLIC_URL (слэш в конце не удваивается).
	if u := svc.Provider(oauth.ProviderYandex).AuthorizeURL("st", "", "ru"); !strings.Contains(u, "redirect_uri=https%3A%2F%2Fpsp.example%2Fapi%2Fv1%2Fauth%2Foauth%2Fyandex%2Fcallback") {
		t.Errorf("yandex redirect_uri wrong in %s", u)
	}
	if u := svc.Provider(oauth.ProviderVK).AuthorizeURL("st", "ch", "en"); !strings.Contains(u, "redirect_uri=https%3A%2F%2Fpsp.example%2Fapi%2Fv1%2Fauth%2Foauth%2Fvk%2Fcallback") {
		t.Errorf("vk redirect_uri wrong in %s", u)
	}
}
