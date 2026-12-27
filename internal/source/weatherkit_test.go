package source

import (
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"psp/internal/config"
	"psp/internal/model"
)

func TestWeatherKitCoalescesCurrentAndForecastInSameCell(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	var quota, requests atomic.Int32
	s := &weatherKitSource{
		cfg:   config.WeatherKit{TeamID: "test-team", MonthlyLimit: 475000, TTL: time.Minute},
		items: make(map[string]*list.Element), inflight: make(chan struct{}, 4),
		reserve: func(_ context.Context, scope string, _ time.Time, limit int) (bool, error) {
			if scope != "test-team" || limit != 475000 {
				t.Error("reservation scope or limit was lost")
			}
			quota.Add(1)
			return true, nil
		},
		fetch: func(_ context.Context, lat, lon float64, zone, country string, _ time.Time) (*weatherKitResponse, error) {
			if lat != 55.75 || lon != 37.6 || zone != loc.String() || country != "RU" {
				t.Errorf("unexpected representative point %.2f %.2f, %s %s", lat, lon, zone, country)
			}
			requests.Add(1)
			return &weatherKitResponse{}, nil
		},
	}
	var group sync.WaitGroup
	for i := range 24 {
		group.Go(func() {
			b, err := s.load(t.Context(), 55.751+float64(i)/10000, 37.61, loc, i%2 == 0)
			if err != nil || b == nil {
				t.Errorf("load = %v, %v", b, err)
			}
		})
	}
	group.Wait()
	if quota.Load() != 1 || requests.Load() != 1 {
		t.Fatalf("got %d quota reservations and %d Apple calls", quota.Load(), requests.Load())
	}
}

func TestWeatherKitQuotaAndRateLimitProtectOtherCells(t *testing.T) {
	for _, status := range []int{0, http.StatusTooManyRequests} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			reservations, requests := 0, 0
			s := &weatherKitSource{
				cfg:   config.WeatherKit{TTL: time.Minute},
				items: make(map[string]*list.Element), inflight: make(chan struct{}, 4),
				reserve: func(context.Context, string, time.Time, int) (bool, error) {
					reservations++
					return status != 0, nil
				},
				fetch: func(context.Context, float64, float64, string, string, time.Time) (*weatherKitResponse, error) {
					requests++
					return nil, &weatherKitHTTPError{StatusCode: status, RetryAfter: time.Now().Add(time.Hour)}
				},
			}
			if _, err := s.load(t.Context(), 1, 1, time.UTC, true); err == nil {
				t.Fatal("expected quota or upstream error")
			}
			if b, err := s.load(t.Context(), 2, 2, time.UTC, true); b != nil || err != nil {
				t.Fatalf("cooldown load = %v, %v", b, err)
			}
			want := 0
			if status != 0 {
				want = 1
				if s.retry.Before(time.Now().Add(59 * time.Minute)) {
					t.Fatal("cooldown must respect Retry-After")
				}
			}
			if reservations != 1 || requests != want {
				t.Fatalf("got %d reservations, %d upstream calls", reservations, requests)
			}
		})
	}
}

func TestWeatherKitSkipsExpiredOptionalData(t *testing.T) {
	now := time.Now().UTC()
	raw := json.RawMessage(`{"metadata":{"expireTime":"` + now.Add(-time.Second).Format(time.RFC3339Nano) + `"}}`)
	if data := optionalWeatherKitDataset(raw, now, now.Add(-time.Minute), 10*time.Minute); data != nil {
		t.Fatalf("expired optional data escaped cache: %s", data)
	}
}

func TestWeatherKitFeedsLiveAndFallbackForecastWithOneCall(t *testing.T) {
	a := NewAggregator(config.Config{
		HTTPTimeout: time.Second, ForecastTTL: time.Hour, GridStep: 0.05, ClimateTTL: time.Hour,
		AQTTL: time.Hour, GlobalTTL: time.Hour, WeatherTTL: time.Hour,
	})
	a.client.http.Transport = weatherTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "air-quality-api.open-meteo.com" {
			return jsonResponse(map[string]any{"timezone": "UTC"})
		}
		return nil, errors.New("unavailable")
	})
	var calls atomic.Int32
	a.weatherKit = &weatherKitSource{
		cfg:   config.WeatherKit{TTL: time.Hour},
		items: make(map[string]*list.Element), inflight: make(chan struct{}, 4),
		reserve: func(context.Context, string, time.Time, int) (bool, error) { return true, nil },
		fetch: func(_ context.Context, _, _ float64, _, _ string, now time.Time) (*weatherKitResponse, error) {
			calls.Add(1)
			day := now.UTC().Truncate(24 * time.Hour)
			temp, feels, pressure := 18.0, 17.0, 1013.0
			result := &weatherKitResponse{
				CurrentWeather: &weatherKitCurrentWeather{AsOf: now, Temperature: &temp, TemperatureApparent: &feels, Pressure: &pressure},
				ForecastDaily:  &weatherKitDailyForecast{},
				ForecastHourly: &weatherKitHourlyForecast{},
			}
			for i := 0; i <= 7; i++ {
				start := day.AddDate(0, 0, i)
				sunrise, sunset := start.Add(7*time.Hour), start.Add(19*time.Hour)
				result.ForecastDaily.Days = append(result.ForecastDaily.Days, weatherKitDay{
					ForecastStart: start, TemperatureMin: &feels, TemperatureMax: &temp, Sunrise: &sunrise, Sunset: &sunset,
				})
				for h := range 24 {
					result.ForecastHourly.Hours = append(result.ForecastHourly.Hours, weatherKitHour{
						ForecastStart: start.Add(time.Duration(h) * time.Hour), Temperature: &temp, TemperatureApparent: &feels, Pressure: &pressure,
					})
				}
			}
			return result, nil
		},
	}
	conds := &model.Conditions{Location: &model.Location{Latitude: 1, Longitude: 2, Timezone: "UTC"}}
	if !a.EnrichWeatherKit(t.Context(), conds, "") || conds.DayIndex == nil || conds.Weather.WeatherModel != weatherKitModel {
		t.Fatalf("Apple weather not used for live index: %+v", conds)
	}
	f, week, planning, err := a.WeeklyForecastWithPlanning(t.Context(), 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if f.DayIndex == nil || f.WeatherModel != weatherKitModel || f.WeatherKitAttribution == nil ||
		week[6].DayIndex == nil || planning.Source != weatherKitModel || planning.WeatherKitAttribution == nil {
		t.Fatalf("Apple weather not used across forecast and planning: %+v, %+v, %+v", f, week, planning)
	}
	if calls.Load() != 1 {
		t.Fatalf("conditions, forecast and planning used %d Apple requests", calls.Load())
	}
}
