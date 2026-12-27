package source

import (
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"psp/internal/config"
	"psp/internal/metrics"
	"psp/internal/model"
	"psp/internal/wellbeing"
)

const (
	weatherKitModel     = model.WeatherKitModel
	weatherKitCacheSize = 768
)

var errWeatherKitDeferred = errors.New("WeatherKit request deferred")

type weatherKitReservation func(context.Context, string, time.Time, int) (bool, error)

type weatherKitBundle struct {
	response      *weatherKitResponse
	fetched       time.Time
	currentUntil  time.Time
	forecastUntil time.Time
	liveOnce      sync.Once
	live          *model.Weather
}

func makeWeatherKitBundle(response *weatherKitResponse, fetched time.Time, ttl time.Duration) *weatherKitBundle {
	forecastUntil := fetched.Add(ttl)
	if daily := response.ForecastDaily; daily != nil && !daily.Metadata.ExpireTime.IsZero() {
		forecastUntil = earlierWeatherKitExpiry(forecastUntil, daily.Metadata.ExpireTime)
	}
	if hourly := response.ForecastHourly; hourly != nil && !hourly.Metadata.ExpireTime.IsZero() {
		forecastUntil = earlierWeatherKitExpiry(forecastUntil, hourly.Metadata.ExpireTime)
	}
	currentUntil := forecastUntil
	if current := response.CurrentWeather; current != nil && !current.Metadata.ExpireTime.IsZero() {
		currentUntil = earlierWeatherKitExpiry(currentUntil, current.Metadata.ExpireTime)
	}
	return &weatherKitBundle{response: response, fetched: fetched, currentUntil: currentUntil, forecastUntil: forecastUntil}
}

func earlierWeatherKitExpiry(left, right time.Time) time.Time {
	if left.IsZero() || right.Before(left) {
		return right
	}
	return left
}

func (b *weatherKitBundle) liveData(now time.Time, loc *time.Location) *model.WeatherKitConditions {
	b.liveOnce.Do(func() {
		b.live, _ = b.response.weather(b.fetched, loc.String())
	})
	weather := b.live
	if weather != nil && !now.Before(weather.DayEndsAt) {
		weather, _ = b.response.weather(now, loc.String())
	}
	data := &model.WeatherKitConditions{
		Attribution:   appleAttribution(),
		Weather:       weather,
		NextHour:      optionalWeatherKitDataset(b.response.ForecastNextHour, now, b.fetched, 10*time.Minute),
		WeatherAlerts: optionalWeatherKitDataset(b.response.WeatherAlerts, now, b.fetched, 15*time.Minute),
	}
	if cur := b.response.CurrentWeather; weather != nil && cur != nil {
		data.ConditionCode = cur.ConditionCode
		data.Daylight = cur.Daylight
		data.DewPointC = cur.TemperatureDewPoint
		data.VisibilityM = cur.Visibility
		data.PrecipIntensity = cur.PrecipitationIntensity
		data.PressureTrend = cur.PressureTrend
	}
	return data
}

type weatherKitCacheEntry struct {
	key    string
	bundle *weatherKitBundle
	retry  time.Time
}

type weatherKitSource struct {
	fetch    func(context.Context, float64, float64, string, string, time.Time) (*weatherKitResponse, error)
	cfg      config.WeatherKit
	reserve  weatherKitReservation
	inflight chan struct{}
	flights  singleflight.Group

	mu     sync.Mutex
	items  map[string]*list.Element
	recent list.List
	retry  time.Time
}

func (a *Aggregator) EnableWeatherKit(cfg config.WeatherKit, reserve weatherKitReservation) error {
	if !cfg.Enabled() {
		return nil
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	if reserve == nil {
		return errors.New("WeatherKit requires a shared quota store")
	}
	client, err := newWeatherKitClient(a.client, cfg.TeamID, cfg.ServiceID, cfg.KeyID, cfg.KeyFile)
	if err != nil {
		return err
	}
	cfg.CountryCode = strings.ToUpper(cfg.CountryCode)
	a.weatherKit = &weatherKitSource{
		fetch: client.fetch, reserve: reserve, cfg: cfg,
		items: make(map[string]*list.Element), inflight: make(chan struct{}, 4),
	}
	return nil
}

func appleAttribution() *model.WeatherKitAttribution {
	const assets = "https://weatherkit.apple.com/assets/branding/en/"
	return &model.WeatherKitAttribution{
		Name: "Weather", LegalURL: "https://developer.apple.com/weatherkit/data-source-attribution/",
		MarkLightURL: assets + "Apple_Weather_blk_en_2X_090122.png",
		MarkDarkURL:  assets + "Apple_Weather_wht_en_2X_090122.png",
		Modified:     true,
	}
}

func (s *weatherKitSource) load(ctx context.Context, lat, lon float64, loc *time.Location, current bool) (*weatherKitBundle, error) {
	if s == nil || loc == nil {
		return nil, nil
	}
	if _, err := time.LoadLocation(loc.String()); err != nil || loc.String() == "Local" {
		return nil, nil
	}
	// A fixed 0.05° grid makes the representative point independent of the
	// first caller. The local zone is part of the key for daily rollups.
	lat = math.Round(lat*20) / 20
	lon = math.Round(lon*20) / 20
	if lat == 0 {
		lat = 0 // canonicalize negative zero
	}
	if lon == 0 {
		lon = 0
	}
	if lon == 180 {
		lon = -180
	}
	key := strconv.FormatFloat(lat, 'f', 2, 64) + "," + strconv.FormatFloat(lon, 'f', 2, 64) + "|" + loc.String()
	if b, retry := s.cached(key, time.Now(), current); b != nil || retry {
		metrics.ObserveCache(weatherKitModel, b != nil)
		return b, nil
	}
	metrics.ObserveCache(weatherKitModel, false)
	result := s.flights.DoChan(key, func() (any, error) {
		now := time.Now()
		if b, retry := s.cached(key, now, current); b != nil || retry {
			return b, nil
		}
		select {
		case s.inflight <- struct{}{}:
			defer func() { <-s.inflight }()
		default:
			return (*weatherKitBundle)(nil), nil
		}
		// Completing a shared fetch benefits other callers if the first
		// disconnects. Bound the total reservation and upstream latency.
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
		defer cancel()
		reserved, err := s.reserve(fetchCtx, s.cfg.TeamID, now, s.cfg.MonthlyLimit)
		if err != nil || !reserved {
			s.deferUntil(now.Add(time.Minute))
			metrics.ObserveSource("weatherkit_quota", errWeatherKitDeferred)
			return nil, errWeatherKitDeferred
		}
		country := weatherKitCountries[loc.String()]
		if s.cfg.CountryCode != "" {
			country = s.cfg.CountryCode
		}
		response, err := s.fetch(fetchCtx, lat, lon, loc.String(), country, now)
		metrics.ObserveSource(weatherKitModel, err)
		if err != nil {
			s.onError(key, now, err)
			return nil, err
		}
		fetched := time.Now()
		bundle := makeWeatherKitBundle(response, fetched, s.cfg.TTL)
		s.remember(key, bundle, now.Add(time.Minute))
		until := bundle.forecastUntil
		if bundle.currentUntil.After(until) {
			until = bundle.currentUntil
		}
		time.AfterFunc(time.Until(until), func() { s.expire(key, fetched) })
		return bundle, nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case done := <-result:
		if done.Err != nil {
			// A forecast tab can still use its unexpired forecast when a
			// concurrent refresh for current conditions fails.
			if b, _ := s.cached(key, time.Now(), current); b != nil {
				return b, nil
			}
			return nil, done.Err
		}
		if b, _ := s.cached(key, time.Now(), current); b != nil {
			return b, nil
		}
		return nil, nil
	}
}

func (s *weatherKitSource) cached(key string, now time.Time, current bool) (*weatherKitBundle, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if element := s.items[key]; element != nil {
		s.recent.MoveToFront(element)
		entry := element.Value.(*weatherKitCacheEntry)
		if b := entry.bundle; b != nil {
			until := b.forecastUntil
			if current {
				until = b.currentUntil
			}
			if now.Before(until) {
				return b, false
			}
			if !now.Before(b.forecastUntil) && !now.Before(b.currentUntil) {
				entry.bundle = nil
			}
		}
		if now.Before(entry.retry) {
			return nil, true
		}
	}
	return nil, now.Before(s.retry)
}

func (s *weatherKitSource) remember(key string, bundle *weatherKitBundle, retry time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if element := s.items[key]; element != nil {
		entry := element.Value.(*weatherKitCacheEntry)
		if bundle != nil {
			entry.bundle = bundle
		}
		entry.retry = retry
		s.recent.MoveToFront(element)
		return
	}
	s.items[key] = s.recent.PushFront(&weatherKitCacheEntry{key: key, bundle: bundle, retry: retry})
	if s.recent.Len() > weatherKitCacheSize {
		last := s.recent.Back()
		delete(s.items, last.Value.(*weatherKitCacheEntry).key)
		s.recent.Remove(last)
	}
}

func (s *weatherKitSource) expire(key string, fetched time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if element := s.items[key]; element != nil {
		entry := element.Value.(*weatherKitCacheEntry)
		if entry.bundle != nil && entry.bundle.fetched.Equal(fetched) {
			entry.bundle = nil
		}
	}
}

func (s *weatherKitSource) deferUntil(until time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if until.After(s.retry) {
		s.retry = until
	}
}

func (s *weatherKitSource) onError(key string, now time.Time, err error) {
	s.remember(key, nil, now.Add(time.Minute))
	var status *weatherKitHTTPError
	if !errors.As(err, &status) {
		return
	}
	switch {
	case status.StatusCode == 401 || status.StatusCode == 403:
		s.deferUntil(now.Add(15 * time.Minute))
	case status.StatusCode == 429:
		s.deferUntil(now.Add(5 * time.Minute))
		s.deferUntil(status.RetryAfter)
	case status.StatusCode >= 500:
		s.deferUntil(now.Add(time.Minute))
		s.deferUntil(status.RetryAfter)
	}
}

func optionalWeatherKitDataset(raw json.RawMessage, now, fetched time.Time, maxAge time.Duration) json.RawMessage {
	var dataset struct {
		Metadata struct {
			ExpireTime time.Time `json:"expireTime"`
		} `json:"metadata"`
	}
	if len(raw) == 0 || string(raw) == "null" || json.Unmarshal(raw, &dataset) != nil {
		return nil
	}
	if !now.Before(fetched.Add(maxAge)) || (!dataset.Metadata.ExpireTime.IsZero() && !now.Before(dataset.Metadata.ExpireTime)) {
		return nil
	}
	return raw
}

// EnrichWeatherKit applies Apple weather to an interactive response after
// the normal observation has been persisted by the caller.
func (a *Aggregator) EnrichWeatherKit(ctx context.Context, conds *model.Conditions, fallbackZone string) bool {
	if a.weatherKit == nil {
		return false
	}
	zone := conds.Location.Timezone
	if zone == "" && conds.AirQuality != nil {
		zone = conds.AirQuality.Timezone
	}
	if zone == "" {
		zone = fallbackZone
	}
	if zone == "" {
		pos := conds.Location
		if previous := a.forecastCache.LastValue(a.gridKey(pos.Latitude, pos.Longitude)); previous != nil {
			zone = previous.timezone
		}
	}
	if zone == "" {
		return false
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return false
	}
	pos := conds.Location
	bundle, err := a.weatherKit.load(ctx, pos.Latitude, pos.Longitude, loc, true)
	if err != nil {
		if conds.Errors == nil {
			conds.Errors = make(map[string]string)
		}
		conds.Errors[weatherKitModel] = "Apple Weather temporarily unavailable"
	}
	if bundle == nil {
		return false
	}
	now := time.Now()
	data := bundle.liveData(now, loc)
	if data.Weather == nil && data.NextHour == nil && data.WeatherAlerts == nil {
		return false
	}
	conds.WeatherKit = data
	if data.Weather == nil {
		return false
	}
	candidate := *conds
	candidate.Weather = data.Weather
	data.DayIndex = wellbeing.DayQualityIndex(&candidate)
	if data.DayIndex == nil || (conds.DayIndex != nil && data.DayIndex.Coverage < conds.DayIndex.Coverage) {
		return false
	}
	location := *pos
	location.Timezone = zone
	conds.Location = &location
	conds.Weather = data.Weather
	conds.DayIndex = data.DayIndex
	conds.Personal = nil
	return true
}
