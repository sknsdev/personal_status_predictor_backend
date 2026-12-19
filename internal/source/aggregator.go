package source

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"psp/internal/astro"
	"psp/internal/cache"
	"psp/internal/config"
	"psp/internal/metrics"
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
	scales  *globalSource[*model.NOAAScales]

	weather *pointSource[*model.Weather] // тот же экземпляр, что в sources — для TimezoneAt
	kpCache *cache.TTL[*model.KpIndex]   // общий кэш: космическая погода + прогноз на завтра
	climate *climateSource               // сезонные нормы (кэш по ячейке + месяц)

	kpForecastCache *cache.TTL[kpForecast] // прогнозный Kp SWPC по дате
	forecastCache   *cache.TTL[*model.ForecastDay]
	horoscopeCache  *cache.TTL[*model.Horoscope]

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
		kpCache:         cache.Named[*model.KpIndex]("kp", cfg.GlobalTTL),
		kpForecastCache: cache.Named[kpForecast]("kp_forecast", cfg.GlobalTTL),
		forecastCache:   cache.Named[*model.ForecastDay]("forecast", cfg.ForecastTTL),
		horoscopeCache:  cache.Named[*model.Horoscope]("horoscope", cfg.GlobalTTL),
		climate:         &climateSource{cache: cache.Named[*model.ClimateNormals]("climate", cfg.ClimateTTL), years: cfg.ClimateYears},
		gridStep:        cfg.GridStep,
		seismicRadiusKm: cfg.SeismicRadiusKm,
		seismicLimit:    cfg.SeismicLimit,
		fireRadiusKm:    cfg.FireRadiusKm,
		fireLimit:       cfg.FireLimit,
		openaqRadiusM:   cfg.OpenAQRadiusM,
	}
	a.scales = scalesSource(cfg.GlobalTTL)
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
		a.scales,
		fluxSource(cfg.GlobalTTL, true), fluxSource(cfg.GlobalTTL, false), flareSource(cfg.GlobalTTL),
		newPointSource("air_quality", cfg.AQTTL,
			func(ctx context.Context, c *Client, lat, lon float64) (*model.AirQuality, error) {
				return c.FetchAirQuality(ctx, lat, lon)
			},
			func(m *model.Conditions, aq *model.AirQuality) { m.AirQuality = aq },
		),
		&spaceWeatherSource{
			ipgCache: cache.Named[*model.IPGStatus]("ipg", cfg.GlobalTTL),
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
		a.climate,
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
	// Астроблок — локальный детерминированный счёт (без внешних API),
	// поэтому не участвует в fan-out и не может «отказать».
	conds.Astro = astro.Compute(time.Now().UTC())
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

// climateKey — ключ кэша сезонных норм: ячейка сетки + месяц.
func (a *Aggregator) climateKey(lat, lon float64, month time.Month) string {
	return a.gridKey(lat, lon) + "|" + fmt.Sprintf("%02d", int(month))
}

// climateFor — сезонная норма для точки на месяц (nil = нет данных).
func (a *Aggregator) climateFor(ctx context.Context, lat, lon float64, month time.Month) *model.ClimateNormals {
	v, err := a.climate.cache.GetOrFetch(ctx, a.climateKey(lat, lon, month), func(ctx context.Context) (*model.ClimateNormals, error) {
		val, ferr := a.client.FetchClimateNormals(ctx, lat, lon, a.climate.years, month)
		metrics.ObserveSource("climate", ferr)
		if ferr != nil {
			return nil, nil
		}
		return val, nil
	})
	if err != nil {
		return nil
	}
	return v
}

// Интервал местных суток с учётом переходов на летнее время.
func (a *Aggregator) kpForDay(ctx context.Context, date, zone string) (kpForecast, error) {
	return a.kpForecastCache.GetOrFetch(ctx, "kpfc:"+date+"|"+zone, func(ctx context.Context) (kpForecast, error) {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			return kpForecast{}, err
		}
		from, err := time.ParseInLocation(time.DateOnly, date, loc)
		if err != nil {
			return kpForecast{}, err
		}
		kp, err := a.client.fetchKpWindow(ctx, from, from.AddDate(0, 0, 1))
		metrics.ObserveSource("kp_forecast", err)
		return kp, err
	})
}

// Forecast — сводка условий на завтра для точки (кэш по ячейке сетки).
// Погодный прогноз обязателен; отказ качества воздуха не ломает прогноз.
// Kp на завтра — прогноз SWPC (3-day forecast), fallback — персистентность.
func (a *Aggregator) Forecast(ctx context.Context, lat, lon float64) (*model.ForecastDay, error) {
	key := a.gridKey(lat, lon)
	return a.forecastCache.GetOrFetch(ctx, key, func(ctx context.Context) (*model.ForecastDay, error) {
		var (
			wg           sync.WaitGroup
			wf           *model.ForecastWeather
			alternatives []*model.ForecastWeather
			aqf          *model.AQForecast
			errW         error
			errA         error
		)
		var scales *model.NOAAScales
		if a.scales != nil {
			wg.Go(func() {
				scales, _ = a.scales.load(ctx, a, lat, lon)
			})
		}
		wg.Add(2)
		go func() { defer wg.Done(); wf, alternatives, errW = a.client.weatherForecasts(ctx, lat, lon) }()
		go func() { defer wg.Done(); aqf, errA = a.client.FetchAQForecast(ctx, lat, lon) }()
		wg.Wait()
		if errW != nil {
			return nil, errW
		}
		if errA != nil || (aqf != nil && aqf.Date != wf.Date) {
			aqf = nil
		}
		f := &model.ForecastDay{ForecastWeather: wf, AQForecast: aqf}
		if scales != nil {
			f.SpaceForecast = scales.Outlook
		}

		// Kp завтра: прогноз SWPC, при отказе — текущее значение
		if wf != nil {
			if kp, kerr := a.kpForDay(ctx, wf.Date, wf.Timezone); kerr == nil {
				f.KpAssumed = math.Round(kp.mean*100) / 100
				f.StormLevel = &kp.storm
				f.KpSource = "forecast"
			}
		}
		if f.KpSource == "" {
			if kp, kerr := a.kpCache.GetOrFetch(ctx, "kp", func(ctx context.Context) (*model.KpIndex, error) {
				k, ferr := a.client.FetchKp(ctx)
				metrics.ObserveSource("kp", ferr)
				return k, ferr
			}); kerr == nil && kp != nil {
				f.KpAssumed = kp.Kp
			}
			f.KpSource = "persisted"
		}

		// индекс завтра — с сезонной нормой точки, если она уже известна
		var climate *model.ClimateNormals
		if wf != nil {
			if day, derr := time.Parse("2006-01-02", wf.Date); derr == nil {
				climate = a.climateFor(ctx, lat, lon, day.Month())
			}
		}
		f.DayIndex = wellbeing.ForecastDayIndex(f, climate)
		compareModels(f, alternatives, climate)
		// астроблок завтра — полдень прогнозного дня (масштаб солнечной
		// геометрии на день, знаки/ретро не меняются в течение суток)
		if wf != nil {
			if day, derr := time.Parse("2006-01-02", wf.Date); derr == nil {
				f.Astro = astro.Compute(time.Date(day.Year(), day.Month(), day.Day(), 12, 0, 0, 0, time.UTC))
			}
		}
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

// FetchPastDays — прошедшие дни погоды (backfill истории) — см. backfill.go.
func (a *Aggregator) FetchPastDays(ctx context.Context, lat, lon float64, days int) ([]DayWeather, error) {
	return a.client.FetchPastDays(ctx, lat, lon, days)
}

// FetchPastAQDays — прошедшие дни качества воздуха (backfill истории).
func (a *Aggregator) FetchPastAQDays(ctx context.Context, lat, lon float64, days int) ([]DayAQ, error) {
	return a.client.FetchPastAQDays(ctx, lat, lon, days)
}
