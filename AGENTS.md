# AGENTS.md — карта контекста PSP

> Назначение файла: за 5–10 минут ввести нового агента (или человека) в проект без чтения всего кода.
> Карта актуальна для кода с миграциями 001–016. Если правите код, обновляйте затронутые разделы.
> Контракты API описаны в `internal/api/openapi.yaml`, формулы и примеры запросов в `README.md`.

## 1. Что за проект

**Personal Status Predictor (PSP)** — Go-бэкенд: по координатам собирает природные условия
(погода, воздух/пыльца, космическая погода, сейсмика, пожары, климат-нормы), считает
**индекс качества дня 0–100**, принимает самооценки самочувствия 0–100 и прогнозирует
самочувствие на завтра и неделю вперёд, включая персональные ML-поправки.
Дополнительно: дневник симптомов с поиском триггеров, астрономический справочный блок,
email/пароль и OAuth-вход, привязка Telegram-бота, официальные предупреждения CAP,
почасовые окна для планирования, архив выданных прогнозов, админ-API, утренний вебхук-дайджест.

- Модуль: `module psp`, `go.mod` требует Go 1.27.4. CI читает версию из `go.mod`, образ сборки использует Go 1.27.
- Зависимости: `pgx/v5` (пул, сырой SQL, без ORM), `prometheus/client_golang`,
  `golang.org/x/crypto` (bcrypt), `x/sync/singleflight`, `x/time/rate`, `soniakeys/meeus/v3` + VSOP87B.
- Продакшен: `https://psp.fq3.ru` (backend), админка и Telegram-бот — **отдельные репозитории**
  (`../personal_status_predictor_admin`, `..._telegram`), Flutter-клиент — тоже снаружи.
- Внешние ключи не обязательны: базовые источники бесплатны; `PSP_FIRMS_KEY` и `PSP_OPENAQ_KEY`
  включают пожары и станционный воздух; OAuth-провайдеры включаются своими client id/secret.

## 2. Быстрый старт и проверки

```bash
docker compose up -d db          # PostgreSQL 17 на localhost:5432 (psp/psp/psp)
go run ./cmd/server              # миграции применятся сами, сервер на :8080
go build -o bin/psp ./cmd/server

go test ./...                    # без PSP_TEST_DB_URL пропускает интеграционные тесты
go vet ./...
```

Живые/интеграционные тесты (по умолчанию выключены):

```bash
PSP_TEST_DB_URL=postgres://psp:psp@localhost:5432/psp?sslmode=disable go test ./internal/store ./internal/api
PSP_TEST_LIVE_SOLAR=1  go test -count=1 -v ./internal/source -run Solar
PSP_TEST_LIVE_MODELS=1 go test -count=1 -v ./internal/source -run TestLiveModels
PSP_CROSSCHECK=1       go test -count=1 -v ./internal/astro -run TestCrossCheckPrint
```

Отладка: `PSP_PPROF_ADDR=:6060` → `go tool pprof http://localhost:6060/debug/pprof/profile?seconds=30`;
метрики Prometheus — `GET /metrics`; Swagger UI — `GET /docs`, спецификация — `GET /openapi.yaml`.

## 3. Карта репозитория

| Путь | Что внутри | Ключевые файлы |
|---|---|---|
| `cmd/server/main.go` | сборка зависимостей и запуск фоновых задач | конфиг → store.Connect → Migrate → NewAggregator → WarmGlobal → snapshotter/digest/rollup/retention/pprof → HTTP |
| `internal/config` | env-конфиг `PSP_*` + парсер `.env` | `config.go`, `weatherkit.go`, `.env.example` |
| `internal/model` | доменные JSON-структуры и их теги | `model.go` (Conditions, Weather, ForecastDay, DayIndex, Personal…), `solar.go`, `symptoms.go` |
| `internal/source` | клиенты внешних API, кэш-обёртки, агрегатор, прогноз, backfill | `aggregator.go`, `source.go`, `http.go`, `openmeteo.go`, `forecast*.go`, `weather_models.go`, `official_alerts.go`, `solar.go`, `spaceweather.go` |
| `internal/cache` | generic TTL-кэш: singleflight, negative backoff, метрики | `cache.go` |
| `internal/metrics` | Prometheus-коллекторы HTTP/источников/кэшей/снапшотов/дайджеста | `metrics.go` |
| `internal/wellbeing` | индекс дня, климат-нормы для ML, ridge-прогноз, residual-ML, replay, проверка архива прогнозов | `index.go`, `dayagg.go`, `norms.go`, `predict.go`, `residual.go`, `replay.go`, `issued_replay.go` |
| `internal/features` | дневные признаки из сырых снапшотов (для sensitivity/personalpredict/health) | `history.go` |
| `internal/sensitivity` | статистический поиск связей «признак → оценка/симптом» | `profile.go` |
| `internal/personalpredict` | персональный прогноз по выбранным факторам (hold-out) | `predict.go` |
| `internal/health` | дневник симптомов: каталог, триггеры, пояснения | `diary.go`, `insights.go` |
| `internal/astro` | офлайн-эфемериды VSOP87B, знаки, Луна, аспекты, натальные транзиты | `astro.go`, `personal.go`, `data/VSOP87B.*` (~4.5 МБ, embed) |
| `internal/oauth` | Yandex ID / VK ID / Google: URL, обмен кода, профиль | `oauth.go`, `providers.go` |
| `internal/i18n` | каталоги en/ru: сообщения ошибок, подписи факторов индекса и `personal.ml_factors`/признаков/уверенности | `i18n.go` |
| `internal/store` | PostgreSQL: пользователи, токены, наблюдения, оценки и ревизии, дневник, OAuth, Telegram-сессии, архив прогнозов, rollup, миграции | `store.go`, `auth.go`, `telegram.go`, `forecast_archive.go`, `admin_users.go`, `feature_history.go`, `observation_rollup.go`, `digest.go`, `migrations/` |
| `internal/api` | HTTP-слой: роутинг, middleware, хендлеры, фон, OpenAPI | `server.go`, `auth*.go`, `telegram.go`, `conditions.go`, `forecast_audit.go`, `sensitivity.go`, `personal_ml.go`, `snapshot.go`, `digest.go`, `rollup.go`, `openapi.yaml` |
| `docs/` | контракт auth/OAuth | `auth-contract.md` (источник истины по auth), `oauth-setup.md` |
| `deploy/` | прод-стек Docker: db+server+admin+bot за внешним TLS-прокси, `bootstrap.sh` | `docker-compose.yml`, `README.md` |
| `scripts/` | бэкап и SQL-проверка индекса | `backup.sh`, `check_day_index.sql` |
| `.github/workflows/ci.yml` | `go vet` + `go test` + `go build` на push/PR | PostgreSQL 17 для интеграционных тестов |

## 4. Поток данных (главное)

```
внешние API ──► internal/source: [кэш по сетке] fetch + apply, fan-out
                    │
                    ▼
            model.Conditions ──► astro.Compute(now) ──► wellbeing.DayQualityIndex
                    │                                            │
   /conditions, /day-index, snapshotter                          ▼
                    │                                  observations.payload (JSONB)
                    ▼
   POST /ratings ──► ratings (одна запись на целевой rated_for; rated_on — день ввода,
                    │        received_at/first_received_at; ревизии в rating_revisions; request_id)
                    │                    │
                    │                    ├─(фон, 1ч)─► day_conditions (дневной rollup)
                    │                    │                 └─► TrainingResiduals ─► нормы/ResidualModel ─► ML-поправка к индексу
                    │                    └─► TrainingSamples (последний снимок дня, подача по first_received_at) ─► wellbeing.Predict (ridge) ─► prediction
                    │
                    └─► features.FeatureHistory (сырые observations по локальным часам, ≤730 дн)
                                  ├─► sensitivity.Analyze ─► /sensitivity-profile, /triggers, health-insights
                                  ├─► personalpredict.Predict ─► personal_prediction (в /forecast)
                                  └─► health.Detect ─► триггеры симптомов

   /forecast ──► forecast_archive (первый выданный прогноз за местный день выпуска)
                    └─► wellbeing.IssuedReplay ─► issued_replay (сравнение с фактическими оценками)
```

Три **разных** набора признаков — не путать:
1. `wellbeing/predict.go` — 16 жёстко закодированных признаков последнего снимка дня (обучение на `TrainingSamples`, прогноз через `FeaturesFromForecast`).
2. `internal/features` — ~60+ словарных ключей из почасовых снапшотов (`FeatureHistory`), используются `sensitivity`, `personalpredict`, `health`.
3. `wellbeing/norms.go` — `PersonalFeatures` расширяет 12 признаков `NormFeatures` восемью признаками за прошлые сутки и три дня. Пропуски дополнительных признаков обозначаются NaN.

## 5. Подсистемы

### 5.1 HTTP API (`internal/api`)

- Роутер — стандартный `http.ServeMux` с паттернами Go 1.22 (`"GET /api/v1/users/{id}"`), все маршруты в `Server.Routes()` (`server.go`). ~60 маршрутов; админ-блок регистрируется только при непустом `PSP_ADMIN_TOKEN`.
- Цепочка middleware: `recoverMW(logMW(corsMW(rateMW(mux))))`. CORS `*`, `OPTIONS` → 204 до rate limit. Лимит действует на токен или IP в пределах процесса. До 10 000 клиентов имеют свои token bucket. При заполнении новые ключи используют общий резервный bucket. Ответ 429 `rate_limited` включает `Retry-After` при положительных RPS и burst.
- Ошибки всегда конвертом `{"error":{"code":"...","message":"..."}}` (`errors.go`). Язык: `?lang=` → `user.locale` → `Accept-Language` → `en` (`langOf`); `rateMW`/`recoverMW` смотрят только `Accept-Language`. Помощники: `fail`, `failUser`, `failLocale`, `hideToken`.
- Группы маршрутов (детали и статусы — в `server.go`, `openapi.yaml`, README):
  - публично: `GET /healthz`, `/metrics`, `/openapi.yaml`, `/docs`, `/api/v1/i18n`, `/api/v1/config`, `POST /api/v1/users` (legacy), `GET /api/v1/auth/providers`, `POST /api/v1/auth/{register,login}`, `POST /api/v1/auth/oauth/{provider}/start` (для `mode=link` нужен Bearer), `GET /api/v1/auth/oauth/{provider}/callback`, `POST /api/v1/auth/oauth/poll`, `POST /api/v1/telegram/redeem`, `GET /api/v1/planning-windows`, `GET /api/v1/conditions|day-index|horoscope` (по `lat&lon`/`sign`);
  - пользователь (`Authorization: Bearer <api_token>` или `X-API-Key`, чужой id → 403): `users/{id}` GET/PATCH, `token/reset` (только основной токен), `password` (только основной), `oauth/{provider}/unlink` (только основной), `telegram` GET, `telegram/link-code`, `telegram/unlink`, `history`, `feature-history`, `sensitivity-profile`, `symptoms*`, `triggers`, `health-insights`, `ratings` GET/POST, `forecast`, `profile`, `export`, `notify`, `backfill`, `conditions?user_id=`, `day-index?user_id=`;
  - админ (`X-Admin-Token` или Bearer, constant-time): `admin/info|stats|users*|snapshot|prune` — полный список в `admin.go`, `admin_users.go`.
- Тела JSON: ≤1 МиБ (`MaxBytesReader`), симптом-чеклист ≤8 КиБ + `DisallowUnknownFields`. Лимиты `days` 1..730 (feature/sensitivity/symptoms), backfill 1..`PSP_BACKFILL_MAX_DAYS` (92), `limit` 1..1000, prune 1..3650.
- Кэши в API: `featureHistoryCache` (per-user, TTL 5 мин, до 8 записей, сброс при оценке/backfill), `mlCache` (TTL 5 мин), `dbHealth` (5 с). `Cache-Control: private, no-store` на рейтингах/симптомах/feature-history/sensitivity.
- `POST /users` и `POST /auth/register` → 201 с `api_token` (единственный показ); `login`/`poll` → тот же токен; `token/reset` → новый. Везде остальное токен скрыт (`hideToken`, админ-вью без токена).
- `GET /api/v1/conditions|day-index` для пользователя пишет снапшот в историю через `maybeSnapshot`, если прошло ≥ `PSP_SNAPSHOT_INTERVAL` (в payload попадает уже personal-блок).
- `internal/api/openapi.yaml` встроен в `/openapi.yaml`. Тесты проверяют YAML и совпадение путей и HTTP-методов с регистрациями в `Server.Routes()`.

### 5.2 Аутентификация и пользователь

- `model.User`: `location_set` = есть координаты; у OAuth/email-пользователей без координат `false`, `latitude/longitude=0`, координатные эндпоинты → 400 `location_required`; фон пропускает таких. `PATCH /users/{id}` координатами (только парой) задаёт локацию и пересчитывает `timezone` через `agg.TimezoneAt`.
- Новые токены состоят из 32 hex-символов, старые могут быть UUID. Поиск идёт по `users.api_token` или по SHA-256 ограниченного токена из `telegram_sessions`. `tokenFrom` сначала читает Bearer со значением, иначе читает `X-API-Key`. `authUser` различает 401 `auth_required` и 403 `forbidden`; `authPrimaryUser` дополнительно запрещает Telegram-сессии сброс основного токена, смену пароля и отвязку OAuth.
- Telegram-привязка: `POST /users/{id}/telegram/link-code` создаёт одноразовый код на 10 минут (в БД только SHA-256); `POST /telegram/redeem` меняет его на ограниченный токен сессии; `GET /users/{id}/telegram` — статус; `POST /users/{id}/telegram/unlink` из приложения отзывает все сессии и коды, из бота — только свою сессию. `ResetToken` также удаляет коды и сессии Telegram (`telegram.go`, `013_telegram_links.sql`).
- Email/пароль: `email` нормализуется (trim+lower, частичный unique index); bcrypt cost 10, пароль 8..72 байта; `authLogin` всегда тратит bcrypt (dummy-хеш) и отвечает единым 401 `invalid_credentials`; `changePassword` при `has_password` требует `current_password` (400 `invalid_current_password`), OAuth-пользователь задаёт пароль без него.
- OAuth (Yandex ID, VK ID, Google), подробности в `docs/auth-contract.md` и `docs/oauth-setup.md`:
  - провайдер включён: Yandex/Google — id+secret, VK — достаточно `client_id`; `GET /auth/providers` всегда показывает все три с `enabled`;
  - flow: `start` создаёт `oauth_flows` (`state` PK, `poll_token_hash`=SHA-256, `code_verifier` PKCE для VK, TTL 10 мин) → браузер идёт на `auth_url` → `callback` обменивает код, тянет профиль, помечает flow `authorized|error`, отдаёт простую HTML-страницу (ru/en, без скриптов) → клиент опрашивает `poll` (202 pending / 200 user+`api_token`+`status:"authorized"` / 400 error / 404 / 410 expired);
  - привязка: существующая `user_oauth(provider, provider_user_id)` → вход; `mode=link` → привязка к владельцу Bearer; `login` с совпавшим email (Google — только при `email_verified=true`) → авто-привязка; иначе новый пользователь без локации и пароля;
  - `unlink` запрещает остаться без способа входа (400 `oauth_unlink_last_method`); повторный `poll` идемпотентен до истечения TTL; `DeleteExpiredOAuthFlows` вызывается на старте нового flow.

### 5.3 Источники, агрегатор, кэш (`internal/source`, `internal/cache`)

- Паттерн: `runtimeSource` (`name/run/warm`) + дженерики `pointSource[V]` (`newPointSource`, ключ = ячейка сетки `gridKey`, TTL) и `globalSource[V]` (`newGlobalSource`, ключ = имя, `apply` получает lat/lon для фильтрации). Реестр — `NewAggregator(cfg)`; `Conditions(ctx, lat, lon)` делает параллельный fan-out, затем последовательно применяет `apply` к `model.Conditions`, потом `astro.Compute(now)` и `wellbeing.DayQualityIndex`. Ошибка источника → `Conditions.Errors[name]`, остальные блоки живут.
- Кэш `cache.TTL[V]`: singleflight на ключ, `GetOrRefresh(key, valid, refresh)`, при ошибке сохраняет прошлое значение и ставит negative backoff `min(ttl, 1m)` (повторный вызов в это окно возвращает ошибку), `LastValue` — только для явного fallback (`noaa_scales`). `valid(V)` инвалидирует раньше TTL (погода до местной полуночи, GOES 30 мин, NOAA scales 1 ч). Эвикции/лимита размера нет; всё в памяти процесса.
- Источники (имя = ключ в `Errors`, имя кэша и метрика):
  - `weather` (Open-Meteo `v1/forecast`, point, `PSP_WEATHER_TTL` 25m; fallback моделей `best_match → ecmwf_ifs → icon_global`);
  - `air_quality` (Open-Meteo Air Quality/CAMS; point, `PSP_AQ_TTL` 30m; текущие + `AirMeans`/`PollenPeaks` за день; виды пыльцы `alder/birch/grass/ragweed/mugwort/olive`, нулевой/отсутствующий вид не выдумывается);
  - `station_aq` (OpenAQ v3, только с `PSP_OPENAQ_KEY`; ближайшая живая станция ≤48 ч в радиусе; без станций — `(nil,nil)`, не ошибка);
  - `fires` (NASA FIRMS VIIRS N20 + SNPP, только с `PSP_FIRMS_KEY`; CSV, дедуп, `Fire` с расстоянием/FRP/координатами; падение любого спутника валит источник);
  - `seismic` (USGS M4.5+ all_day, global, фильтр радиуса/лимит);
  - `climate` (Open-Meteo Archive ERA5, отдельный кэш `grid|MM`, `PSP_CLIMATE_TTL` 24h; ошибка → `Climate=nil`, не в `Errors`);
  - `noaa_scales` (SWPC noaa-scales.json, global; `Outlook` на 3 дня; stale-fallback ≤1 ч);
  - `goes_xray`, `goes_protons`, `goes_flares` (SWPC GOES primary→secondary, 24ч окна, свежесть ≤30 мин, вспышки за 7 дней);
  - `space_weather` (ИПГ Росгидромет + NOAA Kp latest; частичный отказ допустим, ошибка только если упали оба);
  - `official_alerts` (CAP-лента Росгидромета через Meteoinfo Atom → CAP 1.2 XML, global-кэш; фильтр по координатам circle/polygon, активные не истёкшие предупреждения; ошибка ленты → `Errors["official_alerts"]`);
  - `horoscope` (freehoroscopeapi.com, отдельный кэш по `sign|UTC-дата`); `point`/`global` TTL — `PSP_GLOBAL_TTL` 25m.
- Прогноз (`forecast.go`, `weather_models.go`, `forecast_week.go`):
  - 3 модели параллельно (`weatherModels = [best_match, ecmwf_ifs, icon_global]`; альтернативам таймаут 4 с). Выбор `selectForecast`: первая «сопоставимая» модель в этом порядке (`comparableForecast`: есть Exposure/Apparent, PressureKnown, DaylightKnown, PressureMin/Max>0); иначе первая непустая. `compareModels` пересчитывает индекс альтернатив с теми же AQ/Kp/storm/climate и подменой UV/Fog из базовой; `ModelScores` и `ModelSpread = max−min` (при >1 оценке); учитываются только модели после выбранной и с тем же `Coverage`.
  - `tomorrow` — `ForecastDay`: погода выбранной модели + `AQForecast` (до 7 дат) + Kp из SWPC `predicted` 3-часовых строк на местные сутки (`kp_source:"forecast"`, средневзвешенный `kp_assumed`, `geomagnetic_storm_g` = максимум G). Для завтра при отсутствии окна — persist текущего Kp (`kp_source:"persisted"`, шторм на завтра не переносится) + `space_forecast` (NOAA Outlook).
  - `week` — 7 местных дат (tomorrow..+6), `WeeklyForecastDay{day_index, model_range, plan, stale, updated_at, personal_day_index}`; `personal_day_index` считается для показанного индекса (`plan.day_index` или `day_index`) по детальному прогнозу даты (`WeeklyForecastDetailsWithPlanning`). `plan` — первый пригодный индекс/диапазон за дату до следующего местного дня. Если новая оценка хуже старой (нет данных, ниже Coverage, потеряна сопоставимость/AQ-входов/шторма), старая запись приоритетнее до 6 ч (`stale:true`); валидность всего недельного кэша тоже ≤6 ч и до полуночи. `airForecastDays` отдаёт максимум 7 дат.
  - `previous_days` — позавчера и вчера по местному календарю (от старого к новому) с последним пригодным `day_index` из снимка/дневной сводки и `personal_day_index` по текущей модели (`api/personal_week.go`); при отсутствии данных даты всё равно возвращаются.
  - `planning_windows` — до трёх 2–4-часовых окон для прогулки/проветривания на 24–48 ч по почасовым рядам выбранной модели (07:00–22:00 местного времени, score 0–100 по ощущаемой температуре, ветру/порывам, осадкам, УФ, облачности; пропуски не считаются нулями). Есть в `/forecast` и публичном `GET /api/v1/planning-windows?lat&lon|user_id`; каждое окно содержит `start/end/hours/score/reasons/cautions/missing/metrics`, конверт — `generated_at/timezone/source/data_quality`.
  - Климат для индекса прогноза — по месяцу целевой даты (`climateFor`), мемо на запрос.
- Backfill: `FetchPastDays` (`past_days=min(days+2, 92)`, синтетический дневной `Weather` + `Exposure`), `FetchPastAQDays`; не кэшируются. Климат-норма месяца — один запрос архива за `ClimateYears` лет (диапазон с 1 января, фильтр по месяцу, средние округляются до 0.1; `pressure_msl_mean`).
- Apple WeatherKit (`weatherkit*.go`, опционально через `PSP_WEATHERKIT_*`): ES256 JWT из ключа `.p8`, один запрос на текущую погоду, почасовой и дневной прогноз, поминутные осадки и региональные предупреждения. Общий кэш условий и прогнозов по сетке 0,05° и IANA-поясу, ограниченный LRU и сроками Apple. `Store.ReserveWeatherKitCall` и миграция 016 учитывают попытки в PostgreSQL по Team ID, UTC-месяцу и часу. `EnrichWeatherKit` применяется после записи снимка в пользовательских `/conditions` и `/day-index`; индекс Apple выбирается при покрытии не хуже исходного. `apple_weatherkit` участвует в сравнении прогнозных моделей и резервирует прогноз/почасовые окна при пропусках Open-Meteo. Исходные данные Apple не пишутся в наблюдения, архив и backfill; пользователю передаётся атрибуция.
- `HTTP-клиент`: один `http.Client{Timeout: PSP_HTTP_TIMEOUT}`; только 200 OK, тело ≤8 МиБ, без ретраев; таймаутится каждый запрос.

### 5.4 Индекс качества дня (`internal/wellbeing/index.go`, `dayagg.go`)

- Вход: `Conditions` (live) или `ForecastDay` (прогноз). Выход `*model.DayIndex`: `score` 0–100, `band`, `coverage` 0–100, `components` (остаток группы в %, 0..100), `factors[] {name, delta≤0}`, `data_quality {status: complete|partial|limited, missing: [...]}`. `data_quality` не меняет score: `complete` при всех шести группах, `limited` при `coverage<50`, иначе `partial`; `missing` — id отсутствующих групп в стабильном порядке. `nil`, если нет ни погоды, ни воздуха, ни риска дыма.
- Старт 100, штрафы `pen` округляются до 0.1 и не могут превысить лимит группы; факторы и Score согласованы (`score = clamp(100 + Σ delta)`). Шесть групп (`group`): `thermal` 25, `pressure` 20, `light` 15, `air` 15, `weather` 15, `stability` 10. `coverage` = сумма весов только известных групп; неизвестная группа не штрафует и не входит в coverage.
- Факторы (id стабильны; подписи в i18n): thermal — `cold`, `heat`, `warm_night`, `dry_air`, `humid_air`; pressure — `pressure_deviation`, `pressure_trend` (максимум из окон 3/6/12/24 ч через `Exposure.Pressure`, пороги 2/4/7/10 гПа; при `PressureKnown` мгновенный тренд обнуляется); light — `short_daylight`, `low_sun` (иначе `cloud_cover`), `uv`; air — `air_quality`, `pm2_5`, `pollen`, `smoke`; weather — `wind`, `gusts`, `precipitation`, `rain_hours`, `fog`, `damp_wind`; stability — `temperature_change`, `persistent_load`. Вне групп: `extreme_load` (поднимает суммарный штраф до `min(100, max(...))`, не в coverage/components) и `geomagnetic_kp` (штраф = G 1..5, не в coverage).
- Климат: при наличии `Climate.NormalPressure>0` давление сравнивается с местной нормой (иначе 1013.0), температура получает штраф за отклонение от `NormalTempC` за пределами ±6°C; без климата — абсолютные пороги (16/24°C) и 1013.0.
- Band: единая `wellbeing.BandForScore`, общие нижние границы включительно: `0 extreme`, `10 very_poor`, `20 poor`, `30 adverse`, `40 fair`, `45 normal`, `55 good`, `70 very_good`, `85 excellent` (50 — `normal`). Персональные оценки остаются числами, клиент классифицирует их по тем же границам. Индекс и план прогноза всегда рассчитываются этой функцией (план хранится в process-local кэше вместе с рассчитанным индексом); при выдаче старых снимков (`/history`, `/export`, `previous_days`) `band` пересчитывается из `score` без перезаписи истории и архива.
- Storm G: live `ObservedStorm`: явный `Scales.Magnetic` (0..5) → `KpLatest` (0..9, `StormFromKp`: 5..9 → kp−4) → `IPG.Magnetic.Kp` → 0. Прогноз: `StormLevel` (максимум по пересекающим местные сутки 3-часовым predicted-строкам SWPC, в т.ч. `noaa_scale` G0..G5); если `KpSource != "forecast"` (persisted) — 0.
- Дым: `fireRisk` 0..1 из `Fires.Fires` в радиусе 400 км (`1−d/400`), очаг наветренный (азимут от точки к очагу в пределах ±60° от направления ветра, ветер >5 км/ч) ×1.5, сумма капается 5; в `ForecastDayIndex` дым не считается.
- `dayagg.go`: `AggFromConditions`/`AggFromForecastDay` → `DayAgg` (для норм и rollup): предпочтение дневным агрегатам (`TempMin/Max`, `PressureMin/Max`, `PrecipSum`, `WindMax`, `UVMax`, `HumidityMean`, `DayEAQI`, `DayPM25`, `DayPollenMax`) с fallback на мгновенные поля; `Forecast` без `HumidityMean` → 50. `Exposure` в live/прогнозе считается из почасовых рядов (`source/exposure.go`: apparent, night, sunshine, cloud, rain_hours, fog_hours, pressure_changes, temp_change, prior_stress).
- Конвенция: `0` в погоде/AQ = «нет данных» (кроме явных `*float64`-указателей и `daylight_known`). `AirMeans` ключ отсутствует, если не было измерений; измеренный 0 валиден. `DaylightKnown` отличает полярную ночь от пропуска.
- Тесты-якоря: `TestFactorAccounting`, `TestForecastAndLiveIndexAgreeOnDailyAggregates`, `TestGeomagneticAdjustment`, `TestSmokeFactor*`, `physical_test.go` (сценарии, покрытие 100, совет: не ломать равенство live/forecast на дневных агрегатах).

### 5.5 Прогноз и персональная ML

Пять разных механизмов; в `/forecast` собираются вместе в `forecastCore` (`api/conditions.go`):

1. **`wellbeing.Predict`** (`predict.go`) — базовый прогноз самочувствия:
   - 16 признаков (`FeatureNames`): bias, day_index/20, temp_mean/15, pressure, precip/2, wind/20, uv/5, daylight/6, eaqi/50, pm25/30, pollen/100, kp/5, temp_change/10, rain_hours/8, gusts/50, pressure_trend/5.
   - Для прогноза учитываются оценки, поданные до целевого местного дня. `n=0` → `index_only` (индекс завтра, confidence `very_low`), `1..11` → `index_shift` (средняя оценка + сдвиг индекса, `low`). При `n≥12` ridge (λ=2) проверяется на последних `min(5, n/4)` датах. Обучающая часть требует минимум 5 оценок, поданных раньше первой проверочной даты. При нехватке таких оценок или R² ≤0 используется `index_shift`.
   - В ответе `model`: `samples`, `mean_rating`, `r2`, `mae`, `holdout`, `weights`; при n>0. `confidence`: `medium` (±11) по умолчанию, `high` (±7) при n≥14, R²≥0.2, MAE≤12.
   - `model.historical_replay` (`Replay`, `replay.go`): ретро-проверка по последним 30 оценкам (только уже поданные до даты оценки, train≥5), метрики mae/bias/bad_day_recall/bad_day_above_75/direction_accuracy/relative_gain и `meets_targets`.
   - При `week[0].stale`, `Coverage<80` или `ModelSpread≥10` уверенность ограничивается `very_low` **после** `applySensitivity` (персональный метод не может её повысить), причины пишутся в `prediction.confidence_reasons`: `stale_forecast`, `low_coverage`, `model_spread`, `personal_model`. Ridge и residual используют Kp целевого дня либо нейтральное значение 2. Словарь `features.Forecast` при отсутствии прогноза Kp опускает ключ. `NormFeatures` подставляет 50% при отсутствии влажности.
   - `issued_replay` (`wellbeing/issued_replay.go`, `api/forecast_audit.go`): `forecastCore` при пользовательском `/forecast` (не админском) сохраняет первый за местный день выпуска снимок в `forecast_archive` (целевая дата, горизонт, алгоритм `forecast-v1`, метод, prediction/range, day_index, coverage, model_spread, stale, weather_model, payload с features). `IssuedReplay` берёт для каждой цели прогноз минимального горизонта ≥1, сопоставляет с фактической оценкой и считает MAE/bias/interval_hit_rate/mean_baseline_mae/last_baseline_mae/direction_accuracy/low_day_recall; baseline использует только оценки с `first_received_at < issued_at` и `rated_for < target`.
2. **`personalpredict.Predict`** (`personalpredict/predict.go`, вызывается `applySensitivity` в `api/sensitivity.go`) — персональный прогноз по факторам:
   - нужны ≥48 оценённых дней; train≥36, validation≥12 и ≥75% покрытия validation; факторы берутся из `sensitivity.Analyze(train)` с `reliable=true` (до 6), с проверкой наличия значения на целевую дату; линейная модель на `[x, x>threshold]` с ridge (λ=4); должна побить лучший из baseline (среднее, сдвиг, наклон по индексу; опционально legacy-baseline на тех же датах) на `max(1, 5%)` MAE.
   - при успехе перезаписывает `prediction`: `method="sensitivity_regression"`, `confidence="low"`, range = `±max(15, ceil(1.5*MAE))`. `personal_prediction` присутствует всегда (с `reason`: `validated` / `no_reliable_factors` / `insufficient_history` / `insufficient_validation` / `no_validation_gain` / `uncertain_forecast` / `invalid_estimate` и т.п.).
3. **`wellbeing.ResidualModel`** (`residual.go` + `norms.go`, `api/personal_ml.go`) — поправка к индексу дня (`personal.personal_day_index`):
   - пары из `TrainingResiduals` (оценка + `day_conditions` с `day_index`, `n_obs≥4`), цель — `rating − day_index`; 12 признаков `NormFeatures` (bias, pressure_dev_user, pressure_trend, temp_dev_climate, humidity_dev, uv, wind, precip, pm25_dev, eaqi_dev, pollen_dev, kp_dev); нормы `BuildNorms` по последним ≤30 дням `day_conditions` (медианы давления/pm25/pollen, климатическая норма температуры; режимы давления `personal|blended|climate|default`).
   - Только завершённые местные дни. Для индекса и признаков берётся один последний снимок с погодой и индексом, при отсутствии — rollup. Начиная с 8 пар проверяются до 20 дат по очереди. Для каждой нужны ≥6 предыдущих оценок, полученных до неё по `received_at`. Ridge требует ≥6 проверенных дат, положительного R² относительно среднего остатка на прошлом и выигрыша MAE >10% у обеих базовых оценок. Доверие зависит от размера истории, R² и числа проверок. Для OffsetOnly нужны ≥2 проверки, |offset|≥3 и выигрыш >15% у исходного индекса.
   - `applyML`: `delta` ограничен `[−dayIndex, 100−dayIndex]`, `personal_day_index = clamp(dayIndex + delta)`, в ответе `ml_delta`, `ml_samples`, `ml_confidence`, `norm_mode`.
   - После ≥4 проверок модель личного уровня и чувствительности к индексу может заменить постоянный сдвиг при выигрыше MAE >15% у обоих ориентиров. Веса зависят от давности оценки (7/30/90 дней). Вклады признаков выдаются в `ml_factors`.
   - Миграция 014 добавляет четыре необязательные оценки дневника (0–100), 015 сохраняет максимальное отклонение личного индекса от первой выдачи. Метрики доступны в `issued_replay.personal_audit`.
4. **`sensitivity.Analyze`** (`sensitivity/profile.go`) — статистика связей по `features.Day`:
   - нужно ≥36 дат; split 70/30; для каждого признака и лага 0..3 подбираются 3 порога-квартили по train; эффект = разность средних (выше порога минус ниже/равно); p — знаковый тест по 4-дневным блокам; поправка Бонферрони ×12 (3 порога × 4 лага), затем BH по всем признакам; `reliable` = q≤0.05, стабильность направления, validation-эффект ≥1 и направление совпадает, прирост MAE ≥0.5 на train, |effect|≥2.
   - validation: нужны ≥8 тестовых дней и ≥3 в каждой группе; block-bootstrap интервал (500 ресэмплов 4-дневных блоков, ≥10 блоков и ≥475 валидных); сортировка reliable → prediction_gain → feature. Используется в `/sensitivity-profile`, `personalpredict`, `health`.
5. **`health`** (`diary.go`, `insights.go`): триггеры = тот же `sensitivity.Analyze` по симптомам; минимум 36 дней с дневником, ≥6 дней с симптомом и ≥6 без; `family_p = min(1, adjusted_p × 15)` (поправка на 15 исходов: wellbeing + 14 симптомов), порог ≤0.05; `worse_when` (`above`/`at_or_below`), `above_days`, `other_days`, `above_mean`, `other_mean`. `health-insights` переводит в текст. Обстоятельства сохраняются, но в анализе не участвуют.

### 5.6 Дневник симптомов

- Каталог (`health/diary.go`): симптомы — `headache, sleepiness, weakness, dizziness, nasal_congestion, sneezing, watery_eyes, itchy_eyes, breathlessness, insomnia, blood_pressure_changes, irritability, joint_pain, brain_fog`; обстоятельства — `poor_sleep, stress, illness, antihistamines, physical_exertion`.
- Хранение: `symptom_diary(user_id, local_day)` PK, `symptoms TEXT[]`, `circumstances TEXT[]`, `consent_at`. Пустой `symptoms: []` = «симптомов нет»; пропущенный день в частоту не входит. `consent: true` обязателен. `POST /ratings` с `checklist` пишет оценку и дневник одной транзакцией; `PUT /symptoms/{date}` не меняет оценку. Окно 730 дней; `DELETE /symptoms/{date}` / `DELETE /symptoms` (без query).
- Симптомы не входят в обычный экспорт/админ-ответы/прогноз; удаляются каскадом с пользователем.

### 5.7 Астрология (`internal/astro`)

- Полностью офлайн. При первой загрузке `astro` распаковывает VSOP87B во временный каталог, считывает коэффициенты в память и удаляет каталог. Алгоритмы из `meeus/v3`, Плутон из `meeus/pluto`. Сверено с JPL Horizons (Солнце/Луна ≤0.01°, планеты ≤0.05°, Плутон ~0.3°).
- `Compute(t)` → `model.Astro`: `sun_sign`, `moon_sign`, `moon_illumination`, `moon_age_days`, `moon_phase` (8 фаз), `bodies[]` (Mercury..Pluto, геоцентрические долготы/знаки/`retro`), `retro_count`, `aspects[]` (мажорные: conjunction 0°, sextile 60°, square 90°, trine 120°, opposition 180°; орбис 6°), `aspect_count`, `stress_aspects` (квадраты+оппозиции).
- Блок `astro` есть в `Conditions` (live, `time.Now().UTC()`) и в каждом `ForecastDay` (полдень местной даты); при backfill считается на локальный полдень.
- `PersonalFor(birthDate, dayIndex, astro)` (`personal.go`): `sun_sign` по дате рождения (`SunSignAt`), транзитные мажорные аспекты текущих тел (Солнце/Луна/планеты) к натальному Солнцу (`PersonalAspect`), `moon_harmony` (та же/совместимая стихия знаков Луны и натального Солнца: harmonious/tense), `personal_day_index` (изначально = index, ML перезаписывает).
- **Астро не влияет на физический индекс и ML-модели** (это проверяется тестом `physical_test.go`). В `features.Accumulator` из астро попадает только `moon_illumination`; `features.Forecast` астро-ключей не содержит, поэтому `personalpredict` астро-фактор на завтра прочитать не может. Геомагнитный штраф — отдельно, из космической погоды.
- Внешний текстовый гороскоп (`GET /horoscope`) — отдельный источник `source/horoscope.go`, к астро-расчёту отношения не имеет.

### 5.8 Хранилище, миграции, фоновые задачи

- **Миграции**. `Store.Migrate` выполняет новые встроенные SQL-файлы по имени в одной транзакции с advisory lock. `psp_schema_migrations` хранит применённые файлы. При первом запуске с журналом старые идемпотентные миграции выполняются один раз.
- **Таблицы**:
  - `users` (id, name, latitude/longitude nullable с 007, timezone, locale, created/updated, api_token unique, notify_hour, webhook_url, last_digest_on, last_digest_at, birth_date, sun_sign, email partial-unique, password_hash);
  - `observations` (user_id FK CASCADE, latitude/longitude, observed_at, payload JSONB = `model.Conditions`); индексы `(user_id, observed_at DESC)` и `(observed_at)`;
  - `ratings` (user_id, value 0..100, note, rated_at, `rated_on` = местный день ввода, `rated_for` = целевой местный день; `received_at`/`first_received_at` — серверное время последнего/первого получения; unique `(user_id, rated_for)`); `rating_revisions` (архив предыдущих версий; триггер `ratings_archive_revision` пишет OLD при изменении `received_at`; legacy-дубли при миграции 011 получают `legacy_id`); `rating_requests` (`(user_id, request_id)` → `rating_id`, идемпотентность офлайн-повторов);
  - `forecast_archive` (user_id, target_date, issued_on, issued_at, horizon_days, algorithm_version, method, predicted, confidence, range_low/high, day_index, coverage, model_spread, stale, weather_model, payload JSONB; unique `(user_id, target_date, issued_on, algorithm_version)` — первый выданный за день прогноз);
  - `telegram_link_codes` (user_id PK, code_hash BYTEA unique, expires_at), `telegram_sessions` (user_id PK, token_hash BYTEA unique) — миграция 013;
  - `day_conditions` — дневной rollup по `(user_id, local_day)`: средние/min/max температуры и давления, влажность, UV/ветер/осадки max, AQI/PM2.5/пыльца, `kp_max`, `n_obs`, `daylight_h`, `day_index INT NULL`; retention её не трогает;
  - `user_oauth` (`PK(provider, provider_user_id)`, unique `(user_id, provider)`), `oauth_flows` (state PK, poll_token_hash, provider/mode/locale/code_verifier/status/result_user_id/error_code, expires_at);
  - `symptom_diary`, `observation_rollup_pending` и `digest_deliveries` используют ключ `(user_id, local_day)`.
- Обычный и админский PATCH меняют переданные поля одним `UPDATE`. Для даты рождения, email и настроек дайджеста контролируйте разницу между отсутствием поля и явной очисткой.
- `store.FeatureHistory` (`feature_history.go`): SQL `DISTINCT ON (hour)` — последний снапшот на каждый занятый местный час, дни по таймзоне пользователя, до 730 дней; в Go накапливается `features.Accumulator`.
- **Фон** (все на `snapCtx`, отменяются при SIGINT/SIGTERM, `srv.Shutdown` 10 с; `_ "time/tzdata"` в `main.go` обязателен):
  - **Snapshotter** (`snapshot.go`) запускается при старте и каждые `PSP_SNAPSHOT_POLL` (5 мин), параллелизм `PSP_SNAPSHOT_WORKERS` (8). `InsertObservationIfDue` блокирует строку пользователя и проверяет `PSP_SNAPSHOT_INTERVAL` перед записью. Его используют фоновый и HTTP-снапшотинг. Ручной принудительный снимок одного пользователя обходит интервал. Метрики `psp_snapshot_*`.
  - **Digest** (`digest.go`, `webhook.go`) проверяет локальный час каждые `PSP_DIGEST_TICK` (1 мин). `ClaimDigest` резервирует попытку в БД на пользователя и дату. Максимум 5 попыток в день с паузами 1, 5, 25 и 125 мин. Успех 2xx записывается через `MarkDigest`. Transport соединяется напрямую с проверенным публичным IP, отключает прокси и редиректы. POST содержит `Idempotency-Key`. Метрика `psp_digest_sent_total{result}`.
  - **Daily rollup** (`rollup.go`) обрабатывает постоянную очередь `observation_rollup_pending` при старте и каждый час. Триггер ставит в очередь местную дату нового снимка. `RollupPendingDay` сохраняет результат `aggregateDay` и снимает дату с очереди одной транзакцией. Первая миграция очереди добавляет даты существующих снимков.
  - **Backfill по API** (`api/backfill.go`) открывает только непокрытые местные даты, вызывает `FetchPastDays` и `FetchPastAQDays`, пишет один снимок на дату и сбрасывает `featureCache`. При ошибке AQ возвращается `aq_partial`. Вставка добавляет дату в очередь rollup.
  - **Retention** запускается после первого прохода rollup и затем ежедневно при `PSP_RETENTION_DAYS>0`. Удаляет снимки за старые местные дни только после агрегации. Сохраняет дни в очереди, пять последних местных дат, дни оценок и дневника с тремя предшествующими датами, а также снимки в пределах ±6 ч от подачи оценки для экспорта. Ручной маршрут `POST /admin/prune?days=N`.
  - `WarmGlobal` (горутина, таймаут 45 с) греет глобальные кэши; pprof-сервер — отдельный порт.

## 6. Инварианты, которые нельзя ломать

1. **Местные дни и таймзоны.** `rated_for` — целевой местный день (одна редактируемая оценка на него), `rated_on` — местный день ввода, `first_received_at`/`received_at` — серверное время получения (в UTC; для даты подачи в обучении переводится в `users.timezone`). `day_conditions.local_day`, окна `days`, час дайджеста, отбор снимков, группы `features`, даты симптомов и `forecast_archive.target_date/issued_on` используют `users.timezone`. В Go для календаря есть `userLocation` и `dayInLocation`, в SQL — `psp_observation_timezone` с запасным UTC для старых невалидных значений. Сохраняйте валидацию при записи и импорт `time/tzdata` для Alpine.
2. **Токен — только одноразовый показ.** `api_token` допустим в ответах: `POST /users`, `POST /auth/register`, `POST /auth/login`, `POST /auth/oauth/poll`, `token/reset` (и admin-эквиваленты), `POST /admin/users`; в остальных — `hideToken`/без поля. Чужой `{id}` → 403, неверный/пустой токен → 401. Ограниченный токен Telegram-сессии (выдаётся только `POST /telegram/redeem`) принимается как Bearer для данных владельца, но не для `token/reset`, `password`, OAuth link/unlink; `ResetToken` и `telegram/unlink` из приложения отзывают все Telegram-сессии. Одноразовые коды/токены сессий в БД хранятся только как SHA-256.
3. **`location_set=false`** у email/OAuth-пользователей без координат: координатные эндпоинты → 400 `location_required`, фон пропускает, но `GET/PATCH /users/{id}`, `history`, `ratings`, `profile`, `export`, `horoscope` работают.
4. **Ошибки — только конвертом** `{"error":{"code","message"}}`; новые коды добавлять в оба каталога `i18n` (`Messages`). Неизвестный код отдаётся как текст кода.
5. **Индекс:** `score = clamp(100 + Σ delta)`, факторы ≤0 и округлены до 0.1; сумма штрафов групп ≤100; `coverage` — только веса известных групп; `data_quality.missing` перечисляет отсутствующие группы, `status` зависит от полноты и не меняет score; `extreme_load` и `geomagnetic_kp` не входят в `components`/`coverage`; астрология не влияет на индекс. `band` всегда выводится из `score` через `wellbeing.BandForScore` при расчёте индекса/плана и при выдаче старых снимков (`/history`, `/export`, `previous_days`); сырой снимок без валидного числового `score` (`null`, отсутствует, не число) не переписывается; историю и архив не переписывать. Изменение весов/формул — только с обновлением тестов `wellbeing` и пересчётом `day_conditions` (см. долг).
   **Уверенность:** ограничение `very_low` при `stale/coverage<80/model_spread≥10` применяется после персонального метода; `applySensitivityWithContext(..., uncertain=true)` возвращает `uncertain_forecast`, чтобы `sensitivity_regression` не повысил уверенность устаревшего прогноза.
6. **Live и forecast на одних дневных агрегатах должны совпадать** (`TestForecastAndLiveIndexAgreeOnDailyAggregates`); при добавлении полей следите за обоими путями (`DayQualityIndex` и `ForecastDayIndex`) и за `AggFromConditions`/`AggFromForecastDay`.
7. **Пропуски в признаках.** Словарь `features` опускает неизвестный признак, фиксированные векторы используют числовое значение. При изменении поля проверяйте `wellbeing/predict.go`, `features/history.go`, `wellbeing/norms.go`, rollup и тесты.
8. **Честная валидация ML:** ridge-прогноз не применяется, если hold-out R²≤0; residual — если не лучше baseline'ов; `personalpredict` — без ≥12 validation-дней, ≥75% покрытия и выигрыша MAE; `sensitivity.reliable` — только при q≤0.05 и выполненных порогах. Не ослабляйте гейты без явного запроса.
9. **Источник не роняет запрос:** ошибка идёт в `Conditions.Errors[name]`; `Conditions` не должен оставаться частично неинициализированным (ленивый `spaceBlock(m)`). Имя источника = ключ ошибки/кэша/метрики — должно быть уникальным.
10. **Кэш по сетке:** ключ = округление координат к `PSP_GRID_STEP`; один ответ на ячейку. Не помещайте в кэшируемое значение ничего персонального (координаты точные — только в `Location` запроса; таймзона ячейки может быть от лидера).
11. **Применённые миграции фиксируются по имени.** Для изменения схемы добавляйте новый файл. Для новых таблиц с `user_id` используйте `ON DELETE CASCADE`. Снимки пишутся как JSONB с проверкой интервала или покрытой даты при вставке. Оценки: `(user_id, rated_for)` уникален, старые дубли при миграции 011 архивируются в `rating_revisions`; повтор с тем же `request_id` идемпотентен и не меняет запись; `received_at` меняется только сервером и архивирует предыдущую версию триггером. `forecast_archive` пишет только пользовательский `/forecast` (админский просмотр не создаёт выдачу).
12. **Фон работает на отменяемом контексте.** `RunSnapshotter`, `RunDigest` и `RunObservationMaintenance` работают в горутинах и продолжают обработку при отдельных ошибках пользователей.

## 7. Рецепты изменений («куда идти»)

- **Новый источник данных**: структура в `internal/model`; файл `internal/source/<name>.go` с `fetch` + `apply`; регистрация в `NewAggregator` одной строкой (`newPointSource`/`newGlobalSource` или свой `runtimeSource` для особых случаев); env — в `config.go` + `.env.example`; если параметр влияет на индекс — обновите `wellbeing/index.go`, `dayagg.go`, rollup, features и тесты. Опциональный источник регистрируйте только при наличии ключа и всё равно проверяйте ключ в `fetch`.
- **Новый фактор индекса**: вес/потолок и `pen` в `wellbeing/index.go`; стабильный id + подписи во все каталоги `internal/i18n` (`factors`), тест полноты каталога; при дневном факторе — `DayAgg`/`AggFrom*`/rollup/exposure.
- **Новая ошибка**: код в `Messages` (en и ru) в `i18n.go`; проверьте, что хендлер отвечает правильным статусом; по возможности добавьте в тесты полноты.
- **Новый язык**: каталог в `internal/i18n` + обновить `Supported()` (сейчас жёстко `["en","ru"]`); отдельно перевести `internal/health` (каталог симптомов), `oauth_html.go` (свои строки), подписи факторов/признаков; проверить `TestFactorCatalogCompleteness`.
- **Новый HTTP-маршрут**: зарегистрировать в `Server.Routes()` (admin — внутри `if AdminToken != ""`); авторизация `authUser`/`adminAuth`; ответ без токена (`hideToken` / admin-view); ошибки `failUser`/`fail`; обновить `internal/api/openapi.yaml` и тесты в `internal/api/*_test.go`.
- **Новая миграция**: следующий номер в `internal/store/migrations/`. Проверьте обновление существующей БД и запуск с чистой схемой через `PSP_TEST_DB_URL`.
- **Новая погодная модель/поле прогноза**: `weatherModels` (индекс 0 обязан быть `best_match`), ID Open-Meteo, `selectForecast`/`comparableForecast`/`compareModels`; при новом поле — все три источника (live, forecast, backfill) и `Hourly.day`.
- **Изменение ML**: базовый прогноз — `wellbeing/predict.go`; поправка к индексу — `residual.go` + `norms.go`; персональные факторы — `personalpredict`; статистика — `sensitivity`; проверка выданных прогнозов — `wellbeing/issued_replay.go` + `api/forecast_audit.go`; обязательно прогон соответствующих тестов и проверка гейтов из §6.
- **Новое поле в оценки/офлайн**: обновите `RatingInput`/`Rating` в `openapi.yaml`, `postRating`, `UpsertRatingWithDiaryRequest` (идемпотентность `request_id`, `rating_revisions`), SQL `TrainingSamples`/`FeatureHistory`/`ExportPairs` и тесты с PostgreSQL.
- **Новая фоновая задача**: запуск в `main.go` на `snapCtx`, уважение контекста, логи + метрики, идемпотентность при рестарте (rollup/snapshot).

## 8. Ограничения эксплуатации и проверки

- После изменения формул дневной агрегации нужны доступные сырые снимки и повторная постановка затронутых дат в `observation_rollup_pending`. Даты с удалённым сырьём сохраняют прежние агрегаты. Число обработанных дат видно в логах.
- После таймаута webhook или ошибки фиксации доставки POST может повториться с тем же `Idempotency-Key`. Получатель должен использовать ключ для дедупликации.
- Историческая проверка самочувствия использует наблюдавшиеся условия. Для проверки точности погодного прогноза нужны сохранённые прогнозы накануне.
- Лимит HTTP-запросов действует в пределах процесса. Тесты админских маршрутов, которым нужно конкретное `s.store`, используют PostgreSQL.
- Для дампа в прод-стеке запустите `bash personal_status_predictor/scripts/backup.sh --compose` из каталога стека. См. `deploy/README.md`.

## 9. Конфигурация (сжато)

Полный список и дефолты — `internal/config/config.go`, корневой `.env.example` (все 35), прод — `deploy/.env.example`. Значимые:

- Сервер: `PSP_HTTP_ADDR=:8080`, `PSP_DB_URL=postgres://psp:psp@localhost:5432/psp?sslmode=disable`, `PSP_PPROF_ADDR` (пусто), `PSP_ADMIN_TOKEN` (пусто = админ-API выключен).
- Внешние API: `PSP_HTTP_TIMEOUT=15s`, `PSP_GRID_STEP=0.05`, `PSP_WEATHER_TTL=25m`, `PSP_AQ_TTL=30m`, `PSP_GLOBAL_TTL=25m`, `PSP_FORECAST_TTL=30m`, `PSP_CLIMATE_TTL=24h`, `PSP_CLIMATE_YEARS=10`.
- Опциональные источники/лимиты: `PSP_FIRMS_KEY` (+ `PSP_FIRE_RADIUS_KM=500`, `PSP_FIRE_LIMIT=20`, `PSP_FIRE_TTL=30m`), `PSP_OPENAQ_KEY` (+ `PSP_OPENAQ_RADIUS_M=25000`), `PSP_SEISMIC_RADIUS_KM=1000`, `PSP_SEISMIC_LIMIT=10`, `PSP_BACKFILL_MAX_DAYS=92`.
- Фон: `PSP_SNAPSHOT_INTERVAL=15m`, `PSP_SNAPSHOT_POLL=5m`, `PSP_SNAPSHOT_WORKERS=8`, `PSP_RETENTION_DAYS=0` (выкл.), `PSP_DIGEST_TICK=1m`.
- Лимиты: `PSP_RATE_RPS=5`, `PSP_RATE_BURST=20`.
- OAuth: `PSP_PUBLIC_URL=https://psp.fq3.ru`, `PSP_YANDEX_CLIENT_ID/_SECRET`, `PSP_GOOGLE_CLIENT_ID/_SECRET`, `PSP_VK_CLIENT_ID` (+ необязательный `_SECRET`). Redirect URI: `{PSP_PUBLIC_URL}/api/v1/auth/oauth/{yandex|vk|google}/callback`.
- `.env` читается из рабочего каталога при старте; переменные окружения имеют приоритет; парсер простой (нет `export`, inline-комментариев, многострочных значений); при ошибке парсинга числа/длительности молча берётся дефолт.

## 10. Тесты и отладка

- Обычный прогон: `go test ./...`; точечно: `go test ./internal/wellbeing ./internal/source ./internal/api`, `go test ./internal/wellbeing -run 'Test(FactorAccounting|GeomagneticAdjustment|ForecastAndLiveIndexAgreeOnDailyAggregates)'`.
- Пакеты с тестами: `internal/{api,astro,cache,features,health,i18n,oauth,personalpredict,sensitivity,source,store,wellbeing}`; `cmd/server`, `config`, `metrics`, `model` — без тестов.
- Фикстуры/паттерны: `wellbeing/index_test.go` (`mkConditions`, `factor`), `physical_test.go` (сценарии + запрет влияния астро), `wellbeing/quality_replay_test.go` (`data_quality` + `IssuedReplay`), `store/rating_target_test.go` (целевые даты/ревизии/идемпотентность/архив/Telegram-сессии), `api/rating_archive_test.go` (интеграция рейтингов, экспорта, replay и Telegram API), `api/auth_handlers_test.go` (fakeAuthStore + httptest для OAuth), `api/symptoms_test.go` (реальный store), `source/forecast_week_test.go`, `api/openapi_test.go`.
- Живые проверки: см. §2 (`PSP_TEST_LIVE_SOLAR`, `PSP_TEST_LIVE_MODELS`, `PSP_CROSSCHECK`, `PSP_TEST_DB_URL`). SQL-проверка связи индекса с самочувствием: `scripts/check_day_index.sql` (MAE индекса против baseline по прошлым дням; требует ≥4 наблюдений в дне и ≥5 ранее оценённых дней).
- Метрики: `psp_http_requests_total`, `psp_http_duration_seconds`, `psp_source_fetches_total{source,result}`, `psp_cache_lookups_total{name,hit}`, `psp_cache_backoff_total{name}`, `psp_snapshot_*`, `psp_digest_sent_total{result}`.
- Полезные ориентиры в коде: `cmd/server/main.go` (порядок запуска), `internal/api/server.go` (`Routes`), `internal/source/aggregator.go` (`NewAggregator`, `Conditions`), `internal/wellbeing/index.go` (`coreIndex`), `internal/store/store.go` (`Migrate`, `TrainingSamples`), `internal/api/conditions.go` (`forecastCore`).
