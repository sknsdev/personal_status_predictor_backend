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

// Aggregator — тонкий fan-out по реестру источников (a.sources).
// Сам не знает ни одного API: каждый источник инкапсулирует свой URL,
// TTL и применение результата (см. pointSource / globalSource /
// spaceWeatherSource). Отказ одного источника не рушит ответ —
// ошибка уходит в Conditions.Errors под именем источника.
type Aggregator struct {
	client  *Client
	sources []runtimeSource

	weather *pointSource[*model.Weather] // тот же экземпляр, что в sources — для TimezoneAt
	kpCache *cache.TTL[*model.KpIndex]   // общий кэш: космическая погода + прогноз на завтра

	forecastCache *cache.TTL[*model.ForecastDay]

	gridStep        float64
	seismicRadiusKm float64
	seismicLimit    int
	fireRadiusKm    float64
	fireLimit       int
	openaqRadiusM   int
}

// NewAggregator — реестр источников. Новый источник = одна строка здесь:
// newPointSource (местный, кэш по ячейке сетки) или newGlobalSource
// (один ответ на весь мир). Опциональные источники регистрируются
// только при наличии ключа.
func NewAggregator(cfg config.Config) *Aggregator {
	a := &Aggregator{
		client:          NewClient(cfg.HTTPTimeout),
		kpCache:         cache.New[*model.KpIndex](cfg.GlobalTTL),
		forecastCache:   cache.New[*model.ForecastDay](cfg.ForecastTTL),
		gridStep:        cfg.GridStep,
		seismicRadiusKm: cfg.SeismicRadiusKm,
		seismicLimit:    cfg.SeismicLimit,
		fireRadiusKm:    cfg.FireRadiusKm,
		fireLimit:       cfg.FireLimit,
		openaqRadiusM:   cfg.OpenAQRadiusM,
	}
	a.client.firmsKey = cfg.FIRMSKey
	a.client.openaqKey = cfg.OpenAQKey

	a.weather = newPointSource("weather", cfg.WeatherTTL,
		func(ctx context.Context, c *Client, lat, lon float64) (*model.Weather, error) {
			return c.FetchWeather(ctx, lat, lon)
		},
		func(m *model.Conditions, w *model.Weather) {
			m.Weather = w
			if w != nil {
				m.Location.Timezone = w.Timezone // IANA-зона точки, из ответа Open-Meteo
			}
		},
	)

	a.sources = []runtimeSource{
		a.weather,
		newPointSource("air_quality", cfg.AQTTL,
			func(ctx context.Context, c *Client, lat, lon float64) (*model.AirQuality, error) {
				return c.FetchAirQuality(ctx, lat, lon)
			},
			func(m *model.Conditions, aq *model.AirQuality) { m.AirQuality = aq },
		),
		&spaceWeatherSource{
			ipgCache: cache.New[*model.IPGStatus](cfg.GlobalTTL),
			kpCache:  a.kpCache,
		},
		newGlobalSource("seismic", cfg.GlobalTTL,
			func(ctx context.Context, c *Client, _, _ float64) ([]Quake, error) {
				return c.FetchQuakes(ctx)
			},
			func(m *model.Conditions, quakes []Quake, lat, lon float64) {
				m.Seismic = &model.Seismic{
					FetchedAt: time.Now().UTC(),
					Events:    filterQuakes(quakes, lat, lon, a.seismicRadiusKm, a.seismicLimit),
				}
			},
		),
	}

	// опциональные источники — включаются наличием API-ключа
	if cfg.FIRMSKey != "" {
		a.sources = append(a.sources, newPointSource("fires", cfg.FireTTL,
			func(ctx context.Context, c *Client, lat, lon float64) (*model.Fires, error) {
				return c.FetchFires(ctx, lat, lon, a.fireRadiusKm, a.fireLimit)
			},
			func(m *model.Conditions, f *model.Fires) { m.Fires = f },
		))
	}
	if cfg.OpenAQKey != "" {
		a.sources = append(a.sources, newPointSource("station_aq", cfg.AQTTL,
			func(ctx context.Context, c *Client, lat, lon float64) (*model.StationAQ, error) {
				return c.FetchStationAQ(ctx, lat, lon, a.openaqRadiusM)
			},
			func(m *model.Conditions, st *model.StationAQ) { m.StationAQ = st }, // nil = свежих станций нет — не ошибка
		))
	}
	return a
}

// gridKey — ключ кэша: координата, округлённая к шагу сетки.
func (a *Aggregator) gridKey(lat, lon float64) string {
	lat = math.Round(lat/a.gridStep) * a.gridStep
	lon = math.Round(lon/a.gridStep) * a.gridStep
	return fnum(lat) + "," + fnum(lon)
}

// Conditions — параллельный fan-out по всем источникам реестра.
// Каждый источник независим: его отказ записывается в Errors,
// остальное отдаётся. Контекст отменяет всё разом.
func (a *Aggregator) Conditions(ctx context.Context, lat, lon float64) *model.Conditions {
	conds := &model.Conditions{
		Location:  &model.Location{Latitude: lat, Longitude: lon},
		FetchedAt: time.Now().UTC(),
	}
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		applies []func(*model.Conditions)
		errs    map[string]string
	)
	for _, src := range a.sources {
		wg.Add(1)
		go func(src runtimeSource) {
			defer wg.Done()
			apply, err := src.run(ctx, a, lat, lon)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if errs == nil {
					errs = make(map[string]string, 1)
				}
				errs[src.name()] = err.Error()
				return
			}
			applies = append(applies, apply)
		}(src)
	}
	wg.Wait()

	for _, apply := range applies {
		apply(conds)
	}
	conds.Errors = errs // nil, если ошибок не было
	conds.DayIndex = wellbeing.DayQualityIndex(conds)
	return conds
}

// TimezoneAt — часовой пояс точки (IANA) из ответа погоды.
// Сетка кэша делает повторные вызовы дешёвыми; при недоступности
// источника возвращается "UTC".
func (a *Aggregator) TimezoneAt(ctx context.Context, lat, lon float64) string {
	w, err := a.weather.cache.GetOrFetch(ctx, a.gridKey(lat, lon), func(ctx context.Context) (*model.Weather, error) {
		return a.weather.fetch(ctx, a.client, lat, lon)
	})
	if err != nil || w == nil || w.Timezone == "" {
		return "UTC"
	}
	return w.Timezone
}

// Forecast — сводка условий на завтра для точки (кэш по ячейке сетки).
// Погодный прогноз обязателен; отказ качества воздуха не ломает прогноз.
// Kp на завтра — персистентность текущего значения (лучшей оценки нет).
func (a *Aggregator) Forecast(ctx context.Context, lat, lon float64) (*model.ForecastDay, error) {
	key := a.gridKey(lat, lon)
	return a.forecastCache.GetOrFetch(ctx, key, func(ctx context.Context) (*model.ForecastDay, error) {
		var (
			wg   sync.WaitGroup
			wf   *model.ForecastWeather
			aqf  *model.AQForecast
			errW error
			errA error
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

// WarmGlobal — прогрев глобальных кэшей источников при старте
// (геомагнитика, сейсмика). Местные кэши прогреваются запросами.
func (a *Aggregator) WarmGlobal(ctx context.Context) {
	var wg sync.WaitGroup
	for _, src := range a.sources {
		wg.Add(1)
		go func(src runtimeSource) {
			defer wg.Done()
			src.warm(ctx, a)
		}(src)
	}
	wg.Wait()
}
