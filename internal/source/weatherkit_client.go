package source

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	weatherKitBaseURL               = "https://weatherkit.apple.com/api/v1/weather"
	weatherKitLanguage              = "en"
	weatherKitDataSets              = "currentWeather,forecastDaily,forecastHourly,forecastNextHour,weatherAlerts"
	weatherKitDataSetsWithoutAlerts = "currentWeather,forecastDaily,forecastHourly,forecastNextHour"
	weatherKitTokenTTL              = time.Hour
	weatherKitTokenRefreshMargin    = 5 * time.Minute
	weatherKitMaxBodyBytes          = 8 << 20
)

// weatherKitHTTPError describes a non-200 Apple WeatherKit response.
// It intentionally carries no response body or credentials.
type weatherKitHTTPError struct {
	StatusCode int
	RetryAfter time.Time
}

func (e *weatherKitHTTPError) Error() string {
	if e == nil {
		return "weatherkit: HTTP error"
	}
	return fmt.Sprintf("weatherkit: HTTP %d", e.StatusCode)
}

type weatherKitClient struct {
	http      *http.Client
	baseURL   string
	teamID    string
	serviceID string
	keyID     string
	key       *ecdsa.PrivateKey

	tokenMu      sync.Mutex
	token        string
	tokenExpires time.Time
}

// newWeatherKitClient loads the WeatherKit signing key and prepares an HTTP
// client that never follows redirects (so the bearer token is not forwarded).
func newWeatherKitClient(c *Client, teamID, serviceID, keyID, keyPath string) (*weatherKitClient, error) {
	if c == nil || c.http == nil {
		return nil, errors.New("weatherkit: HTTP client is required")
	}
	teamID = strings.TrimSpace(teamID)
	serviceID = strings.TrimSpace(serviceID)
	keyID = strings.TrimSpace(keyID)
	keyPath = strings.TrimSpace(keyPath)
	if teamID == "" || serviceID == "" || keyID == "" || keyPath == "" {
		return nil, errors.New("weatherkit: team ID, service ID, key ID and key file are required")
	}
	key, err := loadWeatherKitKey(keyPath)
	if err != nil {
		return nil, err
	}
	hc := &http.Client{
		Timeout:   c.http.Timeout,
		Transport: c.http.Transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return &weatherKitClient{
		http:      hc,
		baseURL:   weatherKitBaseURL,
		teamID:    teamID,
		serviceID: serviceID,
		keyID:     keyID,
		key:       key,
	}, nil
}

func loadWeatherKitKey(path string) (*ecdsa.PrivateKey, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("weatherkit: read private key: %w", err)
	}
	rest := data
	var lastErr error
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type == "EC PARAMETERS" {
			continue
		}
		var parsed any
		if block.Type == "EC PRIVATE KEY" {
			parsed, lastErr = x509.ParseECPrivateKey(block.Bytes)
		} else {
			parsed, lastErr = x509.ParsePKCS8PrivateKey(block.Bytes)
			if lastErr != nil {
				if ec, secErr := x509.ParseECPrivateKey(block.Bytes); secErr == nil {
					parsed, lastErr = ec, nil
				}
			}
		}
		if lastErr != nil {
			continue
		}
		key, ok := parsed.(*ecdsa.PrivateKey)
		if !ok || key.D == nil || key.Curve != elliptic.P256() {
			return nil, errors.New("weatherkit: private key must be a P-256 ECDSA key")
		}
		return key, nil
	}
	if lastErr != nil {
		return nil, errors.New("weatherkit: invalid private key")
	}
	return nil, errors.New("weatherkit: private key is not PEM encoded")
}

func (w *weatherKitClient) bearerToken(now time.Time) (string, error) {
	if now.IsZero() {
		now = time.Now()
	}
	now = now.UTC()
	w.tokenMu.Lock()
	defer w.tokenMu.Unlock()
	if w.token != "" && now.Before(w.tokenExpires.Add(-weatherKitTokenRefreshMargin)) {
		return w.token, nil
	}
	token, expires, err := w.signBearerToken(now)
	if err != nil {
		return "", err
	}
	w.token = token
	w.tokenExpires = expires
	return token, nil
}

func (w *weatherKitClient) invalidateToken(token string) {
	w.tokenMu.Lock()
	defer w.tokenMu.Unlock()
	if w.token == token {
		w.token = ""
		w.tokenExpires = time.Time{}
	}
}

func (w *weatherKitClient) signBearerToken(now time.Time) (string, time.Time, error) {
	iat := now.UTC().Unix()
	exp := iat + int64(weatherKitTokenTTL/time.Second)
	header := struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
		ID  string `json:"id"`
	}{
		Alg: "ES256",
		Kid: w.keyID,
		ID:  w.teamID + "." + w.serviceID,
	}
	claims := struct {
		Iss string `json:"iss"`
		Iat int64  `json:"iat"`
		Exp int64  `json:"exp"`
		Sub string `json:"sub"`
	}{
		Iss: w.teamID,
		Iat: iat,
		Exp: exp,
		Sub: w.serviceID,
	}
	headerJSON, err := json.Marshal(header)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("weatherkit: encode token header: %w", err)
	}
	claimsJSON, err := json.Marshal(claims)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("weatherkit: encode token claims: %w", err)
	}
	signingInput := base64.RawURLEncoding.EncodeToString(headerJSON) + "." +
		base64.RawURLEncoding.EncodeToString(claimsJSON)
	digest := sha256.Sum256([]byte(signingInput))
	r, s, err := ecdsa.Sign(rand.Reader, w.key, digest[:])
	if err != nil {
		return "", time.Time{}, fmt.Errorf("weatherkit: sign token: %w", err)
	}
	size := (w.key.Curve.Params().BitSize + 7) / 8
	sig := make([]byte, size*2)
	r.FillBytes(sig[:size])
	s.FillBytes(sig[size:])
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), time.Unix(exp, 0).UTC(), nil
}

// fetch performs exactly one WeatherKit request. It never retries 401/429 or
// follows redirects, and returns a typed error with status/Retry-After.
func (w *weatherKitClient) fetch(ctx context.Context, lat, lon float64, timezone, country string, now time.Time) (*weatherKitResponse, error) {
	if w == nil || w.http == nil || w.key == nil {
		return nil, errors.New("weatherkit: client is not configured")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if math.IsNaN(lat) || math.IsInf(lat, 0) || lat < -90 || lat > 90 {
		return nil, errors.New("weatherkit: invalid latitude")
	}
	if math.IsNaN(lon) || math.IsInf(lon, 0) || lon < -180 || lon > 180 {
		return nil, errors.New("weatherkit: invalid longitude")
	}
	timezone = strings.TrimSpace(timezone)
	if timezone == "" || timezone == "Local" {
		return nil, errors.New("weatherkit: timezone is required")
	}
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return nil, errors.New("weatherkit: invalid timezone")
	}
	if now.IsZero() {
		now = time.Now()
	}
	nowUTC := now.UTC()

	localNow := now.In(loc)
	todayStart := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, loc)
	hourlyStart := todayStart.AddDate(0, 0, -2)
	hourlyEnd := todayStart.AddDate(0, 0, 8)
	dailyStart := todayStart
	dailyEnd := todayStart.AddDate(0, 0, 10)

	token, err := w.bearerToken(nowUTC)
	if err != nil {
		return nil, err
	}

	base := strings.TrimRight(w.baseURL, "/")
	if base == "" {
		base = weatherKitBaseURL
	}
	endpoint := fmt.Sprintf("%s/%s/%s/%s", base, weatherKitLanguage, fnum(lat), fnum(lon))
	query := url.Values{}
	query.Set("timezone", timezone)
	if cc := strings.ToUpper(strings.TrimSpace(country)); cc != "" {
		query.Set("dataSets", weatherKitDataSets)
		query.Set("countryCode", cc)
	} else {
		query.Set("dataSets", weatherKitDataSetsWithoutAlerts)
	}
	query.Set("hourlyStart", formatWeatherKitTime(hourlyStart))
	query.Set("hourlyEnd", formatWeatherKitTime(hourlyEnd))
	query.Set("dailyStart", formatWeatherKitTime(dailyStart))
	query.Set("dailyEnd", formatWeatherKitTime(dailyEnd))
	endpoint += "?" + query.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, errors.New("weatherkit: invalid request URL")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "personal-status-predictor/1.0")

	resp, err := w.http.Do(req)
	if err != nil {
		if requestErr, ok := err.(*url.Error); ok {
			err = requestErr.Err
		}
		return nil, fmt.Errorf("weatherkit request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		if resp.StatusCode == http.StatusUnauthorized {
			w.invalidateToken(token)
		}
		return nil, &weatherKitHTTPError{
			StatusCode: resp.StatusCode,
			RetryAfter: parseWeatherKitRetryAfter(resp.Header.Get("Retry-After"), nowUTC),
		}
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, weatherKitMaxBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("weatherkit: read response: %w", err)
	}
	if len(body) > weatherKitMaxBodyBytes {
		return nil, errors.New("weatherkit: response too large")
	}
	var out weatherKitResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("weatherkit: decode response: %w", err)
	}
	return &out, nil
}

func formatWeatherKitTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

func parseWeatherKitRetryAfter(value string, now time.Time) time.Time {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}
	}
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		if seconds < 0 || seconds > int64(math.MaxInt64)/int64(time.Second) {
			return time.Time{}
		}
		return now.Add(time.Duration(seconds) * time.Second)
	}
	if t, err := http.ParseTime(value); err == nil {
		return t.UTC()
	}
	return time.Time{}
}
