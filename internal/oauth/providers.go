package oauth

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// maxBodyBytes — предел чтения ответа провайдера (защита от огромных тел).
const maxBodyBytes = 1 << 20

// ExchangeResult — нормализованный ответ token-endpoint'а.
type ExchangeResult struct {
	AccessToken string
	// UserID — id пользователя у провайдера, если его вернул token-endpoint
	// (VK ID возвращает user_id; для остальных заполняется из профиля).
	UserID string
	// State — state, эхом возвращённый провайдером (VK ID).
	State string
}

// Profile — нормализованный профиль пользователя у провайдера.
type Profile struct {
	ProviderUserID string
	Email          string
	Name           string
	// Birthday — дата рождения в формате YYYY-MM-DD, если провайдер её отдал
	// и она корректна; иначе пусто.
	Birthday string
}

// flexString принимает JSON-строку или число (id/user_id у провайдеров
// бывают и тем, и другим) и хранит как строку.
type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		*f = ""
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*f = flexString(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*f = flexString(n.String())
	return nil
}

func (p *Provider) httpClient() *http.Client {
	if p.Client != nil {
		return p.Client
	}
	return &http.Client{Timeout: DefaultHTTPTimeout}
}

// do выполняет запрос и читает ограниченное тело. Ошибки не содержат тело
// ответа (там могут быть токены) — только статус и OAuth-код ошибки.
func (p *Provider) do(req *http.Request) ([]byte, error) {
	resp, err := p.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		code := providerErrorCode(body)
		if code != "" {
			return nil, fmt.Errorf("provider status %d (error %q)", resp.StatusCode, code)
		}
		return nil, fmt.Errorf("provider status %d", resp.StatusCode)
	}
	return body, nil
}

// providerErrorCode вытаскивает безопасный код ошибки OAuth-ответа
// ({"error":"..."} или {"error":{"error_code":"..."}} для VK).
func providerErrorCode(body []byte) string {
	var e struct {
		Error any `json:"error"`
	}
	if json.Unmarshal(body, &e) != nil || e.Error == nil {
		return ""
	}
	switch v := e.Error.(type) {
	case string:
		return v
	case map[string]any:
		if s, ok := v["error_code"].(string); ok {
			return s
		}
		if s, ok := v["error"].(string); ok {
			return s
		}
	}
	return ""
}

func (p *Provider) postForm(ctx context.Context, endpoint string, form url.Values) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	return p.do(req)
}

func (p *Provider) getJSON(ctx context.Context, endpoint, headerKey, headerVal string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	if headerKey != "" {
		req.Header.Set(headerKey, headerVal)
	}
	req.Header.Set("Accept", "application/json")
	return p.do(req)
}

// Exchange меняет authorization code на access_token.
// codeVerifier/deviceID/state используются VK ID; expectedState — для
// проверки эха state в ответе VK (несовпадение → ErrState).
func (p *Provider) Exchange(ctx context.Context, code, codeVerifier, deviceID, expectedState string) (*ExchangeResult, error) {
	if code == "" {
		return nil, fmt.Errorf("%w: empty code", ErrExchange)
	}
	switch p.ID {
	case ProviderYandex:
		return p.exchangeYandex(ctx, code)
	case ProviderVK:
		return p.exchangeVK(ctx, code, codeVerifier, deviceID, expectedState)
	case ProviderGoogle:
		return p.exchangeGoogle(ctx, code)
	default:
		return nil, fmt.Errorf("%w: %v", ErrExchange, ErrUnknownProvider)
	}
}

func (p *Provider) exchangeYandex(ctx context.Context, code string) (*ExchangeResult, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("client_id", p.ClientID)
	form.Set("client_secret", p.ClientSecret)
	form.Set("redirect_uri", p.RedirectURI)
	body, err := p.postForm(ctx, p.Endpoints.TokenURL, form)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrExchange, err)
	}
	var resp struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("%w: decode token response: %v", ErrExchange, err)
	}
	if resp.AccessToken == "" {
		return nil, fmt.Errorf("%w: no access_token (error %q)", ErrExchange, resp.Error)
	}
	return &ExchangeResult{AccessToken: resp.AccessToken}, nil
}

func (p *Provider) exchangeVK(ctx context.Context, code, codeVerifier, deviceID, expectedState string) (*ExchangeResult, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("code_verifier", codeVerifier)
	form.Set("client_id", p.ClientID)
	form.Set("device_id", deviceID)
	form.Set("redirect_uri", p.RedirectURI)
	form.Set("state", expectedState)
	if p.ClientSecret != "" {
		form.Set("client_secret", p.ClientSecret)
	}
	body, err := p.postForm(ctx, p.Endpoints.TokenURL, form)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrExchange, err)
	}
	var resp struct {
		AccessToken string     `json:"access_token"`
		UserID      flexString `json:"user_id"`
		State       string     `json:"state"`
		Error       string     `json:"error"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("%w: decode token response: %v", ErrExchange, err)
	}
	if resp.AccessToken == "" {
		return nil, fmt.Errorf("%w: no access_token (error %q)", ErrExchange, resp.Error)
	}
	// VK ID обязан вернуть тот же state, что ушёл в authorize/обмен.
	if resp.State != expectedState {
		return nil, fmt.Errorf("%w: token response state mismatch", ErrState)
	}
	return &ExchangeResult{AccessToken: resp.AccessToken, UserID: string(resp.UserID), State: resp.State}, nil
}

func (p *Provider) exchangeGoogle(ctx context.Context, code string) (*ExchangeResult, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("client_id", p.ClientID)
	form.Set("client_secret", p.ClientSecret)
	form.Set("redirect_uri", p.RedirectURI)
	body, err := p.postForm(ctx, p.Endpoints.TokenURL, form)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrExchange, err)
	}
	var resp struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("%w: decode token response: %v", ErrExchange, err)
	}
	if resp.AccessToken == "" {
		return nil, fmt.Errorf("%w: no access_token (error %q)", ErrExchange, resp.Error)
	}
	return &ExchangeResult{AccessToken: resp.AccessToken}, nil
}

// FetchProfile получает профиль пользователя по access_token.
func (p *Provider) FetchProfile(ctx context.Context, accessToken string) (*Profile, error) {
	if accessToken == "" {
		return nil, fmt.Errorf("%w: empty access token", ErrProfile)
	}
	switch p.ID {
	case ProviderYandex:
		return p.profileYandex(ctx, accessToken)
	case ProviderVK:
		return p.profileVK(ctx, accessToken)
	case ProviderGoogle:
		return p.profileGoogle(ctx, accessToken)
	default:
		return nil, fmt.Errorf("%w: %v", ErrProfile, ErrUnknownProvider)
	}
}

// firstNonEmpty — первая непустая строка после TrimSpace.
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// fullName склеивает имя и фамилию; пустые части пропускаются.
func fullName(first, last string) string {
	return strings.TrimSpace(strings.Join([]string{strings.TrimSpace(first), strings.TrimSpace(last)}, " "))
}

// normalizeDate переводит дату из формата провайдера в YYYY-MM-DD.
// Поддерживаются YYYY-MM-DD и DD.MM.YYYY; некорректная дата → "".
func normalizeDate(s, layout string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	t, err := time.Parse(layout, s)
	if err != nil {
		return ""
	}
	return t.Format("2006-01-02")
}

func (p *Provider) profileYandex(ctx context.Context, accessToken string) (*Profile, error) {
	endpoint := p.Endpoints.ProfileURL
	if u, err := url.Parse(endpoint); err == nil {
		q := u.Query()
		q.Set("format", "json")
		u.RawQuery = q.Encode()
		endpoint = u.String()
	}
	body, err := p.getJSON(ctx, endpoint, "Authorization", "OAuth "+accessToken)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProfile, err)
	}
	var resp struct {
		ID           flexString `json:"id"`
		Login        string     `json:"login"`
		DefaultEmail string     `json:"default_email"`
		Emails       []string   `json:"emails"`
		RealName     string     `json:"real_name"`
		DisplayName  string     `json:"display_name"`
		FirstName    string     `json:"first_name"`
		LastName     string     `json:"last_name"`
		Birthday     string     `json:"birthday"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("%w: decode profile: %v", ErrProfile, err)
	}
	id := strings.TrimSpace(string(resp.ID))
	if id == "" {
		return nil, fmt.Errorf("%w: profile has no id", ErrProfile)
	}
	email := strings.TrimSpace(resp.DefaultEmail)
	if email == "" {
		for _, e := range resp.Emails {
			if s := strings.TrimSpace(e); s != "" {
				email = s
				break
			}
		}
	}
	name := firstNonEmpty(
		resp.RealName,
		resp.DisplayName,
		fullName(resp.FirstName, resp.LastName),
		resp.FirstName,
		resp.LastName,
		resp.Login,
	)
	return &Profile{
		ProviderUserID: id,
		Email:          email,
		Name:           name,
		Birthday:       normalizeDate(resp.Birthday, "2006-01-02"),
	}, nil
}

func (p *Provider) profileVK(ctx context.Context, accessToken string) (*Profile, error) {
	form := url.Values{}
	form.Set("access_token", accessToken)
	form.Set("client_id", p.ClientID)
	body, err := p.postForm(ctx, p.Endpoints.ProfileURL, form)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProfile, err)
	}
	var resp struct {
		User struct {
			UserID    flexString `json:"user_id"`
			FirstName string     `json:"first_name"`
			LastName  string     `json:"last_name"`
			Email     string     `json:"email"`
			Birthday  string     `json:"birthday"`
		} `json:"user"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("%w: decode profile: %v", ErrProfile, err)
	}
	if resp.Error != "" {
		return nil, fmt.Errorf("%w: provider error %q", ErrProfile, resp.Error)
	}
	id := strings.TrimSpace(string(resp.User.UserID))
	if id == "" {
		return nil, fmt.Errorf("%w: profile has no user_id", ErrProfile)
	}
	return &Profile{
		ProviderUserID: id,
		Email:          strings.TrimSpace(resp.User.Email),
		Name:           fullName(resp.User.FirstName, resp.User.LastName),
		Birthday:       normalizeDate(resp.User.Birthday, "02.01.2006"),
	}, nil
}

func (p *Provider) profileGoogle(ctx context.Context, accessToken string) (*Profile, error) {
	body, err := p.getJSON(ctx, p.Endpoints.ProfileURL, "Authorization", "Bearer "+accessToken)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProfile, err)
	}
	var resp struct {
		Sub           flexString `json:"sub"`
		Email         string     `json:"email"`
		EmailVerified *bool      `json:"email_verified"`
		Name          string     `json:"name"`
		GivenName     string     `json:"given_name"`
		FamilyName    string     `json:"family_name"`
		Error         string     `json:"error"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("%w: decode profile: %v", ErrProfile, err)
	}
	if resp.Error != "" {
		return nil, fmt.Errorf("%w: provider error %q", ErrProfile, resp.Error)
	}
	id := strings.TrimSpace(string(resp.Sub))
	if id == "" {
		return nil, fmt.Errorf("%w: profile has no sub", ErrProfile)
	}
	email := strings.TrimSpace(resp.Email)
	// Неподтверждённый Google email не используем ни для авто-линковки,
	// ни для создания аккаунта: иначе возможен захват чужого аккаунта.
	if resp.EmailVerified != nil && !*resp.EmailVerified {
		email = ""
	}
	name := firstNonEmpty(
		resp.Name,
		fullName(resp.GivenName, resp.FamilyName),
		resp.GivenName,
		resp.FamilyName,
	)
	return &Profile{
		ProviderUserID: id,
		Email:          email,
		Name:           name,
	}, nil
}
