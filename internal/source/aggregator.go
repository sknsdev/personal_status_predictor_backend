package source

import (
	"context"
	"math"
	"sync"
	"time"

	"psp/internal/cache"
	"psp/internal/config"
	"psp/internal/model"
	"psp/internal/wellbeing"
)

// Aggregator — конкурентный сбор природных условий для точки.
// Местные данные (погода, воздух) кэшируются по ячейке сетки,
// глобальные (геомагнитика, сейсмика) — одним значением на всех.
type Aggregator struct {
	client *Client

	weatherCache *cache.TTL[*model.Weather]
	aqCache      *cache.TTL[*model.AirQuality]
	forecastCache *cache.TTL[*model.ForecastDay]
	ipgCache     *cache.TTL[*model.IPGStatus]
	kpCache      *cache.TTL[*model.KpIndex]
	quakeCache   *cache.TTL[[]Quake]

	gridStep        float64
	seismicRadiusKm float64
	seismicLimit    int
}

func NewAggregator(cfg config.Config) *Aggregator {
	return &Aggregator{
		client:          NewClient(cfg.HTTPTimeout),
		weatherCache:    cache.New[*model.Weather](cfg.WeatherTTL),
		aqCache:         cache.New[*model.AirQuality](cfg.AQTTL),
		forecastCache:   cache.New[*model.ForecastDay](cfg.ForecastTTL),
		ipgCache:        cache.New[*model.IPGStatus](cfg.GlobalTTL),
		kpCache:         cache.New[*model.KpIndex](cfg.GlobalTTL),
		quakeCache:      cache.New[[]Quake](cfg.GlobalTTL),
		gridStep:        cfg.GridStep,
		seismicRadiusKm: cfg.SeismicRadiusKm,
		seismicLimit:    cfg.SeismicLimit,
	}
}

// gridKey — ключ кэша: координата, округлённая к шагу сетки.
func (a *Aggregator) gridKey(lat, lon float64) string {
	lat = math.Round(lat/a.gridStep) * a.gridStep
	lon = math.Round(lon/a.gridStep) * a.gridStep
	return fnum(lat) + "," + fnum(lon)
}

// Conditions — параллельный fan-out ко всем источникам.
// Каждый источник независим: его отказ записывается в Errors,
// остальные данные возвращаются. Контекст отменяет всё разом.
func (a *Aggregator) Conditions(ctx context.Context, lat, lon float64) *model.Conditions {
	conds := &model.Conditions{
		Location:  &model.Location{Latitude: lat, Longitude: lon},
		FetchedAt: time.Now().UTC(),
		Errors:    map[string]string{},
	}
	var mu sync.Mutex // защищает conds.Errors
	var wg sync.WaitGroup

	fail := func(name string, err error) {
		mu.Lock()
		conds.Errors[name] = err.Error()
		mu.Unlock()
	}

	key := a.gridKey(lat, lon)

	wg.Add(1)
	go func() {
		defer wg.Done()
		w, err := a.weatherCache.GetOrFetch(ctx, key, func(ctx context.Context) (*model.Weather, error) {
			return a.client.FetchWeather(ctx, lat, lon)
		})
		if err != nil {
			fail("weather", err)
			return
		}
		conds.Weather = w
		conds.Location.Timezone = w.Timezone
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		aq, err := a.aqCache.GetOrFetch(ctx, key, func(ctx context.Context) (*model.AirQuality, error) {
			return a.client.FetchAirQuality(ctx, lat, lon)
		})
		if err != nil {
			fail("air_quality", err)
			return
		}
		conds.AirQuality = aq
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		ipg, err1 := a.ipgCache.GetOrFetch(ctx, "ipg", a.client.FetchIPG)
		kp, err2 := a.kpCache.GetOrFetch(ctx, "kp", a.client.FetchKp)
		if err1 != nil && err2 != nil {
			fail("space_weather", err2)
			return
		}
		sw := &model.SpaceWeather{IPG: ipg, KpLatest: kp}
		conds.SpaceWeather = sw
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		quakes, err := a.quakeCache.GetOrFetch(ctx, "usgs_day", a.client.FetchQuakes)
		if err != nil {
			fail("seismic", err)
			return
		}
		conds.Seismic = &model.Seismic{
			FetchedAt: time.Now().UTC(),
			Events:    filterQuakes(quakes, lat, lon, a.seismicRadiusKm, a.seismicLimit),
		}
	}()

	wg.Wait()
	if len(conds.Errors) == 0 {
		conds.Errors = nil
	}
	conds.DayIndex = wellbeing.DayQualityIndex(conds)
	return conds
}

// Forecast — сводка условий на завтра для точки (кэш по ячейке сетки).
// Погодный прогноз обязателен; отказ качества воздуха не ломает прогноз.
// Kp на завтра — персистентность текущего значения (лучшей оценки нет).
func (a *Aggregator) Forecast(ctx context.Context, lat, lon float64) (*model.ForecastDay, error) {
	key := a.gridKey(lat, lon)
	return a.forecastCache.GetOrFetch(ctx, key, func(ctx context.Context) (*model.ForecastDay, error) {
		var (
			wg        sync.WaitGroup
			wf        *model.ForecastWeather
			aqf       *model.AQForecast
			errW      error
			errA      error
		)
		wg.Add(2)
		go func() { defer wg.Done(); wf, errW = a.client.FetchWeatherForecast(ctx, lat, lon) }()
		go func() { defer wg.Done(); aqf, errA = a.client.FetchAQForecast(ctx, lat, lon) }()
		wg.Wait()
		if errW != nil {
			return nil, errW
		}
		f := &model.ForecastDay{ForecastWeather: wf, AQForecast: aqf}
		if errA != nil {
			// воздух недоступен — прогноз без него, вклад фактора 0
			_ = errA
		}
		if kp, kerr := a.kpCache.GetOrFetch(ctx, "kp", a.client.FetchKp); kerr == nil && kp != nil {
			f.KpAssumed = kp.Kp
		}
		f.DayIndex = wellbeing.ForecastDayIndex(f)
		return f, nil
	})
}

// WarmGlobal — прогрев глобальных кэшей (геомагнитика, сейсмика) при старте.
func (a *Aggregator) WarmGlobal(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for _, f := range []func() {
		func() { _, _ = a.ipgCache.GetOrFetch(ctx, "ipg", a.client.FetchIPG) },
		func() { _, _ = a.kpCache.GetOrFetch(ctx, "kp", a.client.FetchKp) },
		func() { _, _ = a.quakeCache.GetOrFetch(ctx, "usgs_day", a.client.FetchQuakes) },
	} {
		f := f
		wg.Add(1)
		go func() { defer wg.Done(); f() }()
	}
	wg.Wait()
}
