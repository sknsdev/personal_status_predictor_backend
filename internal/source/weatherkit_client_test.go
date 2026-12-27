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
	"io"
	"math"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	wkTestTeamID    = "ABCDE12345"
	wkTestServiceID = "com.example.weatherkit"
	wkTestKeyID     = "FGHIJ67890"
)

func writeWeatherKitTestKey(t *testing.T, key *ecdsa.PrivateKey, pkcs8 bool) string {
	t.Helper()
	var der []byte
	var blockType string
	var err error
	if pkcs8 {
		der, err = x509.MarshalPKCS8PrivateKey(key)
		blockType = "PRIVATE KEY"
	} else {
		der, err = x509.MarshalECPrivateKey(key)
		blockType = "EC PRIVATE KEY"
	}
	if err != nil {
		t.Fatalf("marshal test key: %v", err)
	}
	path := filepath.Join(t.TempDir(), "AuthKey.p8")
	data := pem.EncodeToMemory(&pem.Block{Type: blockType, Bytes: der})
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write test key: %v", err)
	}
	return path
}

func newWeatherKitTestClient(t *testing.T, baseURL string) (*weatherKitClient, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}
	path := writeWeatherKitTestKey(t, key, true)
	base, err := newWeatherKitClient(NewClient(5*time.Second), wkTestTeamID, wkTestServiceID, wkTestKeyID, path)
	if err != nil {
		t.Fatalf("newWeatherKitClient: %v", err)
	}
	base.baseURL = baseURL
	return base, key
}

func parseWeatherKitQueryTime(t *testing.T, q url.Values, key string) time.Time {
	t.Helper()
	value := q.Get(key)
	if value == "" {
		t.Fatalf("query %s is missing", key)
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatalf("query %s=%q: %v", key, value, err)
	}
	return parsed
}

func TestNewWeatherKitClientValidation(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	goodPath := writeWeatherKitTestKey(t, key, true)
	sec1Path := writeWeatherKitTestKey(t, key, false)

	badPEM := filepath.Join(t.TempDir(), "bad.p8")
	marker := "TOP_SECRET_KEY_MATERIAL"
	if err := os.WriteFile(badPEM, []byte("-----BEGIN PRIVATE KEY-----\n"+marker+"\n-----END PRIVATE KEY-----\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	wrongCurvePath := writeWeatherKitTestKey(t, p384, true)

	cases := []struct {
		name    string
		client  *Client
		teamID  string
		service string
		keyID   string
		path    string
	}{
		{"nil client", nil, wkTestTeamID, wkTestServiceID, wkTestKeyID, goodPath},
		{"client without http", &Client{}, wkTestTeamID, wkTestServiceID, wkTestKeyID, goodPath},
		{"missing team", NewClient(time.Second), "", wkTestServiceID, wkTestKeyID, goodPath},
		{"missing service", NewClient(time.Second), wkTestTeamID, " ", wkTestKeyID, goodPath},
		{"missing key id", NewClient(time.Second), wkTestTeamID, wkTestServiceID, "", goodPath},
		{"missing key path", NewClient(time.Second), wkTestTeamID, wkTestServiceID, wkTestKeyID, ""},
		{"missing file", NewClient(time.Second), wkTestTeamID, wkTestServiceID, wkTestKeyID, filepath.Join(t.TempDir(), "absent.p8")},
		{"bad pem", NewClient(time.Second), wkTestTeamID, wkTestServiceID, wkTestKeyID, badPEM},
		{"wrong curve", NewClient(time.Second), wkTestTeamID, wkTestServiceID, wkTestKeyID, wrongCurvePath},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client, err := newWeatherKitClient(tc.client, tc.teamID, tc.service, tc.keyID, tc.path)
			if err == nil || client != nil {
				t.Fatalf("expected constructor error, got client=%v err=%v", client, err)
			}
			if strings.Contains(err.Error(), marker) {
				t.Fatalf("error leaked key material: %v", err)
			}
		})
	}

	for name, path := range map[string]string{"pkcs8": goodPath, "sec1": sec1Path} {
		t.Run(name, func(t *testing.T) {
			client, err := newWeatherKitClient(NewClient(time.Second), wkTestTeamID, wkTestServiceID, wkTestKeyID, path)
			if err != nil {
				t.Fatalf("newWeatherKitClient: %v", err)
			}
			if client == nil || client.key == nil || client.http == nil {
				t.Fatalf("client is incomplete: %+v", client)
			}
			if client.http.CheckRedirect == nil {
				t.Fatal("redirect policy is not configured")
			}
		})
	}
}

func TestWeatherKitFetchRequestAndAuth(t *testing.T) {
	fixedNow := time.Date(2026, 1, 15, 12, 34, 56, 0, time.UTC)
	var (
		gotPath   string
		gotQuery  url.Values
		gotAuth   string
		gotAccept string
		hits      atomic.Int32
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		gotPath = r.URL.Path
		gotQuery = r.URL.Query()
		gotAuth = r.Header.Get("Authorization")
		gotAccept = r.Header.Get("Accept")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"currentWeather":{}}`)
	}))
	defer srv.Close()

	client, key := newWeatherKitTestClient(t, srv.URL+"/api/v1/weather")
	resp, err := client.fetch(context.Background(), 55.7558, 37.6173, "Europe/Moscow", "ru", fixedNow)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if resp == nil {
		t.Fatal("response is nil")
	}
	if hits.Load() != 1 {
		t.Fatalf("requests = %d, want 1", hits.Load())
	}
	if gotPath != "/api/v1/weather/en/55.7558/37.6173" {
		t.Fatalf("path = %q", gotPath)
	}
	if gotAccept != "application/json" {
		t.Fatalf("Accept = %q", gotAccept)
	}
	if got := gotQuery.Get("dataSets"); got != "currentWeather,forecastDaily,forecastHourly,forecastNextHour,weatherAlerts" {
		t.Fatalf("dataSets = %q", got)
	}
	if got := gotQuery.Get("timezone"); got != "Europe/Moscow" {
		t.Fatalf("timezone = %q", got)
	}
	if got := gotQuery.Get("countryCode"); got != "RU" {
		t.Fatalf("countryCode = %q", got)
	}

	loc, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	localNow := fixedNow.In(loc)
	today := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, loc)
	checks := []struct {
		param string
		want  time.Time
	}{
		{"hourlyStart", today.AddDate(0, 0, -2)},
		{"hourlyEnd", today.AddDate(0, 0, 8)},
		{"dailyStart", today},
		{"dailyEnd", today.AddDate(0, 0, 10)},
	}
	for _, check := range checks {
		got := parseWeatherKitQueryTime(t, gotQuery, check.param)
		if !got.Equal(check.want) {
			t.Fatalf("%s = %s, want %s", check.param, got.Format(time.RFC3339), check.want.UTC().Format(time.RFC3339))
		}
		if !strings.HasSuffix(gotQuery.Get(check.param), "Z") {
			t.Fatalf("%s is not an absolute UTC instant: %q", check.param, gotQuery.Get(check.param))
		}
	}

	if !strings.HasPrefix(gotAuth, "Bearer ") {
		t.Fatalf("Authorization = %q", gotAuth)
	}
	token := strings.TrimPrefix(gotAuth, "Bearer ")
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("JWT has %d parts", len(parts))
	}
	headerJSON, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatalf("decode header: %v", err)
	}
	var header map[string]any
	if err := json.Unmarshal(headerJSON, &header); err != nil {
		t.Fatalf("unmarshal header: %v", err)
	}
	if len(header) != 3 || header["alg"] != "ES256" || header["kid"] != wkTestKeyID ||
		header["id"] != wkTestTeamID+"."+wkTestServiceID {
		t.Fatalf("unexpected JWT header: %#v", header)
	}
	claimsJSON, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode claims: %v", err)
	}
	var claims struct {
		Iss string `json:"iss"`
		Iat int64  `json:"iat"`
		Exp int64  `json:"exp"`
		Sub string `json:"sub"`
	}
	if err := json.Unmarshal(claimsJSON, &claims); err != nil {
		t.Fatalf("unmarshal claims: %v", err)
	}
	if claims.Iss != wkTestTeamID || claims.Sub != wkTestServiceID ||
		claims.Iat != fixedNow.Unix() || claims.Exp != fixedNow.Unix()+int64(weatherKitTokenTTL/time.Second) {
		t.Fatalf("unexpected JWT claims: %+v", claims)
	}
	var claimMap map[string]any
	if err := json.Unmarshal(claimsJSON, &claimMap); err != nil {
		t.Fatal(err)
	}
	if len(claimMap) != 4 {
		t.Fatalf("unexpected extra claims: %#v", claimMap)
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatalf("decode signature: %v", err)
	}
	if len(sig) != 64 {
		t.Fatalf("ES256 signature length = %d, want 64", len(sig))
	}
	r := new(big.Int).SetBytes(sig[:32])
	s := new(big.Int).SetBytes(sig[32:])
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(&key.PublicKey, digest[:], r, s) {
		t.Fatal("JWT signature did not verify")
	}
}

func TestWeatherKitFetchOmitsCountryWhenUnset(t *testing.T) {
	var query url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.Query()
		_, _ = io.WriteString(w, `{}`)
	}))
	defer srv.Close()

	client, _ := newWeatherKitTestClient(t, srv.URL)
	if _, err := client.fetch(context.Background(), 10, 20, "UTC", "", time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if _, ok := query["countryCode"]; ok {
		t.Fatalf("countryCode should be omitted, got %q", query.Get("countryCode"))
	}
	if got := query.Get("dataSets"); got != weatherKitDataSetsWithoutAlerts {
		t.Fatalf("dataSets = %q, want %q", got, weatherKitDataSetsWithoutAlerts)
	}
	if strings.Contains(query.Get("dataSets"), "weatherAlerts") {
		t.Fatalf("weatherAlerts requested without countryCode: %q", query.Get("dataSets"))
	}
}

func TestWeatherKitBearerTokenCache(t *testing.T) {
	fixedNow := time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)
	var tokens []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokens = append(tokens, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		_, _ = io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	client, _ := newWeatherKitTestClient(t, srv.URL)

	call := func(now time.Time) {
		t.Helper()
		if _, err := client.fetch(context.Background(), 10, 20, "UTC", "US", now); err != nil {
			t.Fatalf("fetch at %s: %v", now, err)
		}
	}
	call(fixedNow)
	call(fixedNow.Add(30 * time.Minute))
	if len(tokens) != 2 || tokens[0] == "" || tokens[0] != tokens[1] {
		t.Fatalf("token was not reused before refresh window")
	}
	call(fixedNow.Add(56 * time.Minute)) // inside the 5-minute refresh margin
	if len(tokens) != 3 || tokens[2] == "" || tokens[2] == tokens[0] {
		t.Fatalf("token was not refreshed before expiry")
	}
	claimsJSON, err := base64.RawURLEncoding.DecodeString(strings.Split(tokens[2], ".")[1])
	if err != nil {
		t.Fatalf("decode claims: %v", err)
	}
	var claims struct {
		Iat int64 `json:"iat"`
		Exp int64 `json:"exp"`
	}
	if err := json.Unmarshal(claimsJSON, &claims); err != nil {
		t.Fatal(err)
	}
	wantIat := fixedNow.Add(56 * time.Minute).Unix()
	if claims.Iat != wantIat || claims.Exp != wantIat+int64(weatherKitTokenTTL/time.Second) {
		t.Fatalf("refreshed claims = %+v", claims)
	}
}

func TestWeatherKitUnauthorizedInvalidatesTokenWithoutRetry(t *testing.T) {
	fixedNow := time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)
	var hits atomic.Int32
	var tokens []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		tokens = append(tokens, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if n == 1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	client, _ := newWeatherKitTestClient(t, srv.URL)

	if _, err := client.fetch(context.Background(), 10, 20, "UTC", "US", fixedNow); err == nil {
		t.Fatal("expected unauthorized error")
	}
	if hits.Load() != 1 {
		t.Fatalf("401 was retried automatically: hits=%d", hits.Load())
	}
	if _, err := client.fetch(context.Background(), 10, 20, "UTC", "US", fixedNow); err != nil {
		t.Fatalf("second fetch: %v", err)
	}
	if hits.Load() != 2 || tokens[0] == "" || tokens[0] == tokens[1] {
		t.Fatalf("token was not invalidated after 401")
	}
}

func TestWeatherKitFetchHalfHourDSTDates(t *testing.T) {
	const zone = "Australia/Adelaide"
	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatal(err)
	}
	// 2026-04-05 is the DST fall-back day in Adelaide (UTC+10:30 -> UTC+9:30).
	now := time.Date(2026, 4, 5, 2, 30, 0, 0, time.UTC)
	var query url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.Query()
		_, _ = io.WriteString(w, `{}`)
	}))
	defer srv.Close()

	client, _ := newWeatherKitTestClient(t, srv.URL)
	if _, err := client.fetch(context.Background(), -34.9285, 138.6007, zone, "", now); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	localNow := now.In(loc)
	today := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, loc)
	if !parseWeatherKitQueryTime(t, query, "hourlyStart").Equal(today.AddDate(0, 0, -2)) {
		t.Fatalf("hourlyStart = %q", query.Get("hourlyStart"))
	}
	if !parseWeatherKitQueryTime(t, query, "hourlyEnd").Equal(today.AddDate(0, 0, 8)) {
		t.Fatalf("hourlyEnd = %q", query.Get("hourlyEnd"))
	}
	if !parseWeatherKitQueryTime(t, query, "dailyEnd").Equal(today.AddDate(0, 0, 10)) {
		t.Fatalf("dailyEnd = %q", query.Get("dailyEnd"))
	}
	if !strings.HasSuffix(query.Get("hourlyStart"), ":30:00Z") &&
		!strings.HasSuffix(query.Get("hourlyStart"), ":00:00Z") {
		t.Fatalf("hourlyStart = %q", query.Get("hourlyStart"))
	}
}

func TestWeatherKitFetchInvalidInputsDoNotRequest(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	client, _ := newWeatherKitTestClient(t, srv.URL)
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

	cases := []struct {
		name     string
		lat, lon float64
		timezone string
	}{
		{"latitude high", 90.1, 0, "UTC"},
		{"latitude low", -90.1, 0, "UTC"},
		{"latitude nan", math.NaN(), 0, "UTC"},
		{"longitude high", 0, 180.1, "UTC"},
		{"longitude low", 0, -180.1, "UTC"},
		{"longitude inf", 0, math.Inf(1), "UTC"},
		{"empty timezone", 0, 0, ""},
		{"local timezone", 0, 0, "Local"},
		{"unknown timezone", 0, 0, "Mars/Olympus"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := client.fetch(context.Background(), tc.lat, tc.lon, tc.timezone, "US", now)
			if err == nil || resp != nil {
				t.Fatalf("expected error, got resp=%v err=%v", resp, err)
			}
		})
	}
	if hits.Load() != 0 {
		t.Fatalf("invalid inputs made %d requests", hits.Load())
	}
}

func TestWeatherKitFetchDoesNotFollowRedirects(t *testing.T) {
	var targetHits, redirectHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		_, _ = io.WriteString(w, `{}`)
	}))
	defer target.Close()
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectHits.Add(1)
		http.Redirect(w, r, target.URL+"/stolen", http.StatusFound)
	}))
	defer redirector.Close()

	client, _ := newWeatherKitTestClient(t, redirector.URL)
	_, err := client.fetch(context.Background(), 10, 20, "UTC", "", time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC))
	var httpErr *weatherKitHTTPError
	if !errors.As(err, &httpErr) {
		t.Fatalf("expected weatherKitHTTPError, got %T: %v", err, err)
	}
	if httpErr.StatusCode != http.StatusFound {
		t.Fatalf("status = %d, want %d", httpErr.StatusCode, http.StatusFound)
	}
	if redirectHits.Load() != 1 || targetHits.Load() != 0 {
		t.Fatalf("redirect hits=%d target hits=%d", redirectHits.Load(), targetHits.Load())
	}
}

func TestWeatherKitFetchHTTPErrorRetryAfterAndNoRetry(t *testing.T) {
	now := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	cases := []struct {
		name        string
		status      int
		retryHeader string
		wantRetry   time.Time
	}{
		{"unauthorized", http.StatusUnauthorized, "", time.Time{}},
		{"rate limited seconds", http.StatusTooManyRequests, "120", now.Add(120 * time.Second)},
		{"rate limited http date", http.StatusTooManyRequests, now.Add(90 * time.Second).Format(http.TimeFormat), now.Add(90 * time.Second)},
		{"server error date", http.StatusServiceUnavailable, now.Add(3 * time.Minute).Format(http.TimeFormat), now.Add(3 * time.Minute)},
		{"bad retry header", http.StatusTooManyRequests, "later", time.Time{}},
		{"negative retry header", http.StatusTooManyRequests, "-1", time.Time{}},
		{"zero retry header", http.StatusTooManyRequests, "0", now},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			const bodyMarker = "RESPONSE_BODY_MUST_NOT_LEAK"
			var hits atomic.Int32
			var authSeen string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				authSeen = r.Header.Get("Authorization")
				if tc.retryHeader != "" {
					w.Header().Set("Retry-After", tc.retryHeader)
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, bodyMarker)
			}))
			defer srv.Close()

			client, _ := newWeatherKitTestClient(t, srv.URL)
			resp, err := client.fetch(context.Background(), 10, 20, "UTC", "", now)
			if resp != nil || err == nil {
				t.Fatalf("expected only error, got resp=%v err=%v", resp, err)
			}
			if hits.Load() != 1 {
				t.Fatalf("requests = %d, want 1 (no retry)", hits.Load())
			}
			var httpErr *weatherKitHTTPError
			if !errors.As(err, &httpErr) {
				t.Fatalf("expected weatherKitHTTPError, got %T: %v", err, err)
			}
			if httpErr.StatusCode != tc.status {
				t.Fatalf("StatusCode = %d, want %d", httpErr.StatusCode, tc.status)
			}
			if !httpErr.RetryAfter.Equal(tc.wantRetry) {
				t.Fatalf("RetryAfter = %s, want %s", httpErr.RetryAfter, tc.wantRetry)
			}
			msg := err.Error()
			if !strings.Contains(msg, strconv.Itoa(tc.status)) {
				t.Fatalf("error string does not expose status: %q", msg)
			}
			for _, secret := range []string{bodyMarker, authSeen, strings.TrimPrefix(authSeen, "Bearer ")} {
				if secret != "" && strings.Contains(msg, secret) {
					t.Fatalf("error leaked secret %q: %q", secret, msg)
				}
			}
		})
	}
}

func TestWeatherKitFetchUnmarshalsAppleFixture(t *testing.T) {
	const fixture = `{
		"currentWeather": {
			"metadata": {
				"latitude": 55.75,
				"longitude": 37.62,
				"language": "en",
				"timezone": "Europe/Moscow",
				"expireTime": "2026-01-15T13:40:00Z",
				"readTime": "2026-01-15T12:35:00Z",
				"sourceType": "modelData",
				"attributionURL": "https://weatherkit.apple.com/legal-attribution.html"
			},
			"asOf": "2026-01-15T12:35:00Z",
			"cloudCover": 0.25,
			"conditionCode": "PartlyCloudy",
			"daylight": true,
			"humidity": 0.6,
			"precipitationIntensity": 0,
			"pressure": 1015.2,
			"pressureTrend": "steady",
			"temperature": -4.5,
			"temperatureApparent": -7.1,
			"temperatureDewPoint": -8.2,
			"uvIndex": 0.4,
			"visibility": 16093.4,
			"windDirection": 240,
			"windGust": 7.2,
			"windSpeed": 4.1
		},
		"forecastHourly": {
			"metadata": {
				"expireTime": "2026-01-15T13:40:00Z",
				"readTime": "2026-01-15T12:35:00Z",
				"timezone": "Europe/Moscow"
			},
			"hours": [{
				"forecastStart": "2026-01-15T12:00:00Z",
				"cloudCover": 0.25,
				"conditionCode": "PartlyCloudy",
				"daylight": true,
				"humidity": 0.6,
				"precipitationAmount": 0,
				"precipitationChance": 0.1,
				"pressure": 1015.2,
				"temperature": -4.5,
				"temperatureApparent": -7.1,
				"uvIndex": 0.4,
				"visibility": 16093.4,
				"windDirection": 240,
				"windGust": 7.2,
				"windSpeed": 4.1
			}]
		},
		"forecastDaily": {
			"metadata": {
				"expireTime": "2026-01-15T13:40:00Z",
				"readTime": "2026-01-15T12:35:00Z",
				"timezone": "Europe/Moscow"
			},
			"days": [{
				"forecastStart": "2026-01-15T21:00:00Z",
				"forecastEnd": "2026-01-16T21:00:00Z",
				"conditionCode": "PartlyCloudy",
				"maxUvIndex": 1,
				"sunrise": "2026-01-15T05:50:00Z",
				"sunset": "2026-01-15T13:25:00Z",
				"temperatureMax": -2.1,
				"temperatureMin": -7.4,
				"pressureMax": 1018.2,
				"pressureMin": 1012.1,
				"humidityAvg": 0.68,
				"windSpeedMax": 9.4,
				"precipitationAmount": 0.4
			}]
		},
		"forecastNextHour": {
			"metadata": {"expireTime": "2026-01-15T13:40:00Z"},
			"summary": []
		},
		"weatherAlerts": {
			"metadata": {"expireTime": "2026-01-15T13:10:00Z"},
			"alerts": []
		}
	}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, fixture)
	}))
	defer srv.Close()
	client, _ := newWeatherKitTestClient(t, srv.URL)
	resp, err := client.fetch(context.Background(), 55.75, 37.62, "Europe/Moscow", "RU", time.Date(2026, 1, 15, 12, 35, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("fetch fixture: %v", err)
	}
	if resp == nil || resp.CurrentWeather == nil || resp.ForecastHourly == nil || resp.ForecastDaily == nil {
		t.Fatalf("fixture datasets were not unmarshaled: %+v", resp)
	}
	wantExpiry := time.Date(2026, 1, 15, 13, 40, 0, 0, time.UTC)
	if !resp.CurrentWeather.Metadata.ExpireTime.Equal(wantExpiry) {
		t.Fatalf("expireTime = %s, want %s", resp.CurrentWeather.Metadata.ExpireTime, wantExpiry)
	}
	if resp.CurrentWeather.Temperature == nil || *resp.CurrentWeather.Temperature != -4.5 {
		t.Fatalf("temperature = %v", resp.CurrentWeather.Temperature)
	}
	if len(resp.ForecastNextHour) == 0 || len(resp.WeatherAlerts) == 0 {
		t.Fatal("optional raw datasets were not preserved")
	}
}

func TestWeatherKitFetchDecodeErrorDoesNotLeakBody(t *testing.T) {
	const bodyMarker = "DECODED_BODY_SECRET"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"broken":`+bodyMarker)
	}))
	defer srv.Close()
	client, _ := newWeatherKitTestClient(t, srv.URL)
	_, err := client.fetch(context.Background(), 10, 20, "UTC", "", time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC))
	if err == nil {
		t.Fatal("expected decode error")
	}
	if strings.Contains(err.Error(), bodyMarker) {
		t.Fatalf("decode error leaked response body: %v", err)
	}
}
