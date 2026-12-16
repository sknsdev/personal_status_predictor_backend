// Package oauth — OAuth-провайдеры PSP (Yandex ID, VK ID, Google) и
// криптографические помощники flow: state, poll_token, PKCE S256.
//
// Пакет не зависит от HTTP-слоя и БД: провайдеры умеют строить
// authorize-URL, менять code на токен и получать профиль. Endpoint'ы
// можно подменить (Endpoints/ServiceOptions.Overrides) — это используется
// в unit-тестах через httptest.Server.
package oauth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Идентификаторы провайдеров (они же — значения в БД и JSON).
const (
	ProviderYandex = "yandex"
	ProviderVK     = "vk"
	ProviderGoogle = "google"
)

// DefaultPublicURL — публичный адрес backend по умолчанию (для redirect_uri).
const DefaultPublicURL = "https://psp.fq3.ru"

// DefaultHTTPTimeout — таймаут HTTP-клиента провайдеров, если не задан.
const DefaultHTTPTimeout = 15 * time.Second

// FlowTTL — время жизни OAuth-flow (10 минут).
const FlowTTL = 10 * time.Minute

// providerOrder — фиксированный порядок провайдеров в /auth/providers.
var providerOrder = []string{ProviderYandex, ProviderVK, ProviderGoogle}

// Ошибки обмена/профиля; оборачиваются через %w, чтобы HTTP-слой мог
// различить причину (например, несовпадение state у VK).
var (
	// ErrExchange — сеть/провайдер/некорректный ответ при обмене code на токен.
	ErrExchange = errors.New("oauth exchange failed")
	// ErrProfile — сеть/провайдер/некорректный ответ при получении профиля.
	ErrProfile = errors.New("oauth profile failed")
	// ErrState — state, возвращённый провайдером, не совпал с ожидаемым.
	ErrState = errors.New("oauth state mismatch")
	// ErrUnknownProvider — идентификатор провайдера не из yandex/vk/google.
	ErrUnknownProvider = errors.New("unknown oauth provider")
	// ErrNotConfigured — провайдер выключен (не заданы client_id/secret).
	ErrNotConfigured = errors.New("oauth provider not configured")
)

// Info — элемент ответа GET /api/v1/auth/providers.
type Info struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Enabled bool   `json:"enabled"`
}

// Endpoints — URL'ы провайдера. Пустые поля заменяются production-значениями.
type Endpoints struct {
	AuthorizeURL string
	TokenURL     string
	ProfileURL   string
}

// Provider — сконфигурированный OAuth-провайдер.
type Provider struct {
	ID           string
	Label        string
	ClientID     string
	ClientSecret string
	RedirectURI  string
	Endpoints    Endpoints
	Client       *http.Client
}

// ServiceOptions — настройки набора провайдеров (из config.Config).
type ServiceOptions struct {
	PublicURL          string
	HTTPTimeout        time.Duration
	YandexClientID     string
	YandexClientSecret string
	VKClientID         string
	VKClientSecret     string
	GoogleClientID     string
	GoogleClientSecret string
	// Overrides — подмена endpoint'ов по id провайдера (тесты).
	Overrides map[string]Endpoints
	// HTTPClient — готовый клиент (тесты); если nil, создаётся с HTTPTimeout.
	HTTPClient *http.Client
}

// Service — упорядоченный набор провайдеров.
type Service struct {
	providers map[string]*Provider
	order     []string
}

// Label возвращает человекочитаемое имя провайдера.
func Label(provider string) string {
	switch provider {
	case ProviderYandex:
		return "Yandex"
	case ProviderVK:
		return "VK ID"
	case ProviderGoogle:
		return "Google"
	default:
		return provider
	}
}

// Known сообщает, известен ли идентификатор провайдера.
func Known(provider string) bool {
	switch provider {
	case ProviderYandex, ProviderVK, ProviderGoogle:
		return true
	default:
		return false
	}
}

// Enabled сообщает, включён ли провайдер: Yandex/Google требуют client_id
// и client_secret, VK — достаточно client_id (secret опционален).
func Enabled(provider, clientID, clientSecret string) bool {
	switch provider {
	case ProviderVK:
		return clientID != ""
	case ProviderYandex, ProviderGoogle:
		return clientID != "" && clientSecret != ""
	default:
		return false
	}
}

// RedirectURI строит redirect_uri для callback'а провайдера.
func RedirectURI(publicURL, provider string) string {
	base := strings.TrimRight(publicURL, "/")
	if base == "" {
		base = DefaultPublicURL
	}
	return base + "/api/v1/auth/oauth/" + provider + "/callback"
}

func defaultEndpoints(provider string) Endpoints {
	switch provider {
	case ProviderYandex:
		return Endpoints{
			AuthorizeURL: "https://oauth.yandex.ru/authorize",
			TokenURL:     "https://oauth.yandex.ru/token",
			ProfileURL:   "https://login.yandex.ru/info",
		}
	case ProviderVK:
		return Endpoints{
			AuthorizeURL: "https://id.vk.ru/authorize",
			TokenURL:     "https://id.vk.ru/oauth2/auth",
			ProfileURL:   "https://id.vk.ru/oauth2/user_info",
		}
	case ProviderGoogle:
		return Endpoints{
			AuthorizeURL: "https://accounts.google.com/o/oauth2/v2/auth",
			TokenURL:     "https://oauth2.googleapis.com/token",
			ProfileURL:   "https://openidconnect.googleapis.com/v1/userinfo",
		}
	default:
		return Endpoints{}
	}
}

func mergeEndpoints(base, override Endpoints) Endpoints {
	if override.AuthorizeURL != "" {
		base.AuthorizeURL = override.AuthorizeURL
	}
	if override.TokenURL != "" {
		base.TokenURL = override.TokenURL
	}
	if override.ProfileURL != "" {
		base.ProfileURL = override.ProfileURL
	}
	return base
}

// NewService собирает провайдеров из настроек. Все три провайдера присутствуют
// в списке всегда (с Enabled=false, если не настроены), порядок фиксирован.
func NewService(opts ServiceOptions) *Service {
	timeout := opts.HTTPTimeout
	if timeout <= 0 {
		timeout = DefaultHTTPTimeout
	}
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: timeout}
	}
	publicURL := opts.PublicURL
	if publicURL == "" {
		publicURL = DefaultPublicURL
	}
	creds := map[string][2]string{
		ProviderYandex: {opts.YandexClientID, opts.YandexClientSecret},
		ProviderVK:     {opts.VKClientID, opts.VKClientSecret},
		ProviderGoogle: {opts.GoogleClientID, opts.GoogleClientSecret},
	}
	svc := &Service{
		providers: make(map[string]*Provider, len(providerOrder)),
		order:     append([]string(nil), providerOrder...),
	}
	for _, id := range providerOrder {
		ep := defaultEndpoints(id)
		if ov, ok := opts.Overrides[id]; ok {
			ep = mergeEndpoints(ep, ov)
		}
		svc.providers[id] = &Provider{
			ID:           id,
			Label:        Label(id),
			ClientID:     creds[id][0],
			ClientSecret: creds[id][1],
			RedirectURI:  RedirectURI(publicURL, id),
			Endpoints:    ep,
			Client:       client,
		}
	}
	return svc
}

// Provider возвращает провайдера по id (nil, если id неизвестен).
func (s *Service) Provider(id string) *Provider {
	if s == nil {
		return nil
	}
	return s.providers[id]
}

// Infos — список провайдеров в фиксированном порядке yandex, vk, google.
func (s *Service) Infos() []Info {
	out := make([]Info, 0, len(providerOrder))
	for _, id := range providerOrder {
		p := s.providers[id]
		enabled := p != nil && Enabled(id, p.ClientID, p.ClientSecret)
		out = append(out, Info{ID: id, Label: Label(id), Enabled: enabled})
	}
	return out
}

// EnabledIDs — id включённых провайдеров (для стартового лога).
func (s *Service) EnabledIDs() []string {
	out := make([]string, 0, len(providerOrder))
	for _, info := range s.Infos() {
		if info.Enabled {
			out = append(out, info.ID)
		}
	}
	return out
}

// Enabled сообщает, включён ли провайдер в этом сервисе.
func (p *Provider) Enabled() bool {
	return p != nil && Enabled(p.ID, p.ClientID, p.ClientSecret)
}

// AuthorizeURL строит URL авторизации провайдера.
// Для VK добавляет PKCE S256 (code_challenge) и scope=email; для Google —
// scope openid email profile, prompt=select_account, access_type=online.
func (p *Provider) AuthorizeURL(state, codeChallenge, locale string) string {
	q := make([]string, 0, 10)
	add := func(k, v string) {
		if v != "" {
			q = append(q, k+"="+url.QueryEscape(v))
		}
	}
	add("response_type", "code")
	add("client_id", p.ClientID)
	add("redirect_uri", p.RedirectURI)
	add("state", state)
	switch p.ID {
	case ProviderVK:
		add("code_challenge", codeChallenge)
		add("code_challenge_method", "S256")
		add("scope", "email")
		if locale == "ru" {
			add("lang_id", "0")
		} else {
			add("lang_id", "3")
		}
	case ProviderGoogle:
		add("scope", "openid email profile")
		add("prompt", "select_account")
		add("access_type", "online")
	}
	u := p.Endpoints.AuthorizeURL
	sep := "?"
	if strings.Contains(u, "?") {
		sep = "&"
	}
	return u + sep + strings.Join(q, "&")
}

// --- Криптографические помощники flow ---

// randomBytes читает n случайных байт из crypto/rand.
func randomBytes(n int) ([]byte, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return nil, fmt.Errorf("crypto/rand: %w", err)
	}
	return b, nil
}

// GenerateState — случайный state: 32 байта → base64url без padding
// (43 символа из [A-Za-z0-9_-]).
func GenerateState() (string, error) {
	b, err := randomBytes(32)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// GeneratePollToken — случайный poll_token: 32 байта → hex (64 символа).
// В БД хранится только HashPollToken(pollToken).
func GeneratePollToken() (string, error) {
	b, err := randomBytes(32)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// HashPollToken — SHA-256 от poll_token в hex (то, что хранится в БД).
func HashPollToken(pollToken string) string {
	sum := sha256.Sum256([]byte(pollToken))
	return hex.EncodeToString(sum[:])
}

// NewPKCE — пара code_verifier/code_challenge (S256) для VK ID.
// verifier: 48 байт → base64url (64 символа, [A-Za-z0-9_-]{43,128}).
func NewPKCE() (verifier, challenge string, err error) {
	b, err := randomBytes(48)
	if err != nil {
		return "", "", err
	}
	verifier = base64.RawURLEncoding.EncodeToString(b)
	return verifier, CodeChallengeS256(verifier), nil
}

// CodeChallengeS256 — BASE64URL(SHA256(verifier)) без padding.
func CodeChallengeS256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
