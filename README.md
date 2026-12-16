# Personal Status Predictor (PSP)

Высокопроизводительный backend на Go, который по геолокации пользователя собирает
все природные условия, способные влиять на самочувствие: погоду (включая тренд
давления), качество воздуха и пыльцу, космическую погоду (геомагнитика,
солнечный рентген, протонные потоки), сейсмичность, пожары, замеры с реальных
станций и климатические нормы месяца. На их основе считается **индекс качества
дня (0–100)**. Пользователь оценивает своё самочувствие (0–100) — и по
накопленной истории «условия ↔ самочувствие» backend **предсказывает, как
пользователь будет чувствовать себя завтра**.

Каталог всех рассмотренных источников данных (включая не вошедшие в MVP):
[natural_conditions_sources.md](natural_conditions_sources.md).

## Архитектура

```
cmd/server/main.go        — точка входа: конфиг, миграции, агрегатор, прогрев, digest,
                            retention, graceful shutdown
internal/config           — конфигурация из переменных окружения (PSP_*), .env-загрузчик
internal/model            — доменные структуры (Weather, AirQuality, SpaceWeather, Seismic, ...)
internal/i18n             — локализация: каталоги en/ru, Accept-Language-неготиация
internal/cache            — generic TTL-кэш с singleflight + метрики hit/miss
internal/metrics          — Prometheus-коллекторы: HTTP, источники, кэши, снапшоты, digest
internal/source           — клиенты внешних источников + реестр:
    source.go             — runtimeSource: pointSource[V] / globalSource[V] — добавление
                            источника = fetch + apply + строка в реестре NewAggregator
    openmeteo.go          — погода Open-Meteo (current+hourly+daily, тренд давления за 3 ч)
    openmeteo_aq.go       — качество воздуха и пыльца (Open-Meteo AQ / CAMS)
    spaceweather.go       — ИПГ Росгидромет + NOAA SWPC Kp + 3-day Kp-прогноз SWPC
    usgs.go               — землетрясения USGS (глобальный фид, фильтр по радиусу)
    firms.go              — активные пожары NASA FIRMS (VIIRS N20 + SNPP, дедуп, FRP)
    openaq.go             — замеры AQ с ближайшей живой станции OpenAQ
    forecast.go           — прогноз на завтра (daily Open-Meteo + AQ)
    climate.go            — климатические нормы месяца (Open-Meteo Archive, ERA5)
    backfill.go           — историческая погода за N прошедших дней (past_days)
    aggregator.go         — реестр источников, параллельный fan-out, кэши, TimezoneAt
internal/wellbeing        — домен самочувствия:
    index.go              — индекс качества дня (климат-нормы, объяснимые факторы)
    predict.go            — ridge-регрессия + hold-out валидация + личный профиль факторов
internal/store            — PostgreSQL (pgx/v5): пользователи, снимки, оценки, токены,
                            дайджест-состояние, retention; миграции (embed)
internal/api              — HTTP API, разбитый по ресурсам:
    server.go/errors.go   — роутинг, middleware (log/cors/rate-limit), локализованные ошибки
    auth.go               — Bearer/X-API-Key токены пользователей, изоляция 403
    users.go/conditions.go/ratings.go — хендлеры ресурсов
    i18n.go               — GET /api/v1/i18n (каталог для клиентов)
    snapshot.go           — фоновый снапшотинг с пулом воркеров + метрики
    digest.go             — утренний дайджест: местное время → webhook
    backfill.go           — заполнение истории за прошедшие дни
    notify.go/profile.go/export.go — настройки уведомлений, личные триггеры, экспорт данных
migrations/               — схема БД (001–004: users/observations, ratings, locale,
                            api_token/notify/webhook/индексы)
docker-compose.yml        — PostgreSQL 17 (+ сервис app)
Dockerfile                — multi-stage сборка сервера
.github/workflows/ci.yml  — CI: vet + test на каждый push
scripts/backup.sh         — бэкап БД (pg_dump)
```

Ключевые решения:
- **Реестр источников**: новый источник — это функция `fetch` + функция `apply`
  (что положить в `model.Conditions`) + одна строка в реестре `NewAggregator`.
  Источники не знают друг о друге, агрегатор не знает их типов (generic).
- **Аутентификация**: при создании пользователь получает `api_token`
  (32 hex). Все маршруты `/users/{id}/...` требуют `Authorization: Bearer <token>`
  (или `X-API-Key`); токен даёт доступ только к своим данным — чужой id → `403`.
  Токен виден ровно в двух местах: ответ `POST /users` и `POST /users/{id}/token/reset`.
  Публичными остаются только координатные запросы (`lat`+`lon`), `/healthz`,
  `/metrics`, `/api/v1/i18n` — их защищает только rate limit.
- **Климатические нормы**: индекс штрафует не абсолютные значения («давление
  ниже 1013», «мороз ниже −5 °C»), а **отклонения от местной сезонной нормы**
  (многолетний ERA5-архив Open-Meteo, ~10 лет того же месяца). Декабрь в
  Сингапуре и Рейкьявике измеряется каждой своей нормой; без нормы индекс
  честно откатывается на абсолютные пороги.
- **Локализация**: у пользователя есть `locale` (`en`/`ru`, при создании
  нормализуется: `ru-RU` → `ru`, неизвестное → `en`). Ошибки API приходят
  машинным кодом + сообщением на языке пользователя (`?lang=` → `user.locale` →
  `Accept-Language`); клиент без своей локали берёт каталог из `GET /api/v1/i18n`.
  Идентификаторы факторов и уровней уверенности стабильны — тексты только в каталоге.
- **Местный день**: дневная уникальность оценок считается в таймзоне
  пользователя (`rated_on` в его локальном календаре), а не по UTC — пользователь
  в Токио и пользователь в Нью-Йорке никогда не делят один день. Дайджест тоже
  стреляет по местному утру.
- **Честная валидация модели**: при ≥12 оценках качество регрессии меряется
  hold-out'ом по времени (последние k оценок не участвуют в обучении) — `r2`
  и `mae` в ответе `forecast` относятся к данным, которые модель не видела.
- Отказ одного источника не рушит ответ: ошибка попадает в поле `errors`
  соответствующего блока.
- Погода и качество воздуха кэшируются по узлам сетки (~5.5 км), космическая
  погода и сейсмика — глобально: соседние пользователи получают данные почти
  мгновенно (тёплый ответ ~4 мс).
- Singleflight: при одновременных запросах в один узел сети внешний источник
  вызывается один раз.
- Снимки в историю дедуплицируются интервалом `PSP_SNAPSHOT_INTERVAL`;
  фоновый снапшотинг идёт пулом из `PSP_SNAPSHOT_WORKERS` горутин — толпа
  пользователей в одном городе сходится в один запрос благодаря сетке кэша.
- **Rate limiting + CORS**: token bucket на токен/IP (`PSP_RATE_RPS`), CORS
  для браузерных клиентов, OPTIONS preflight → 204.

## Публичные адреса

| Что | Адрес |
|---|---|
| Backend API (боевой) | `https://psp.fq3.ru` (только HTTPS) |
| Админ-панель | `https://adminpsp.fq3.ru` |
| Локальный запуск | `http://localhost:8080` |

Публичные домены обслуживает HTTPS-реверс-прокси: `https://psp.fq3.ru` → backend
`:8080`, `https://adminpsp.fq3.ru` → админка `:8081`. Клиент и телеграм-бот по
умолчанию обращаются к `https://psp.fq3.ru`; для локальной разработки
переопределяйте `PSP_API_URL=http://localhost:8080` (бот/админка) и
`--dart-define=PSP_API_BASE_URL=http://localhost:8080` (Flutter-клиент).

## Запуск

Требуется Go 1.23+ и Docker.

```bash
# 1) Поднять PostgreSQL
docker compose up -d db

# 2) (опционально) переопределить конфиг — см. .env.example

# 3) Запустить сервер
go run ./cmd/server
# или собрать бинарник:
go build -o bin/psp ./cmd/server && ./bin/psp
```

Полный стек одной командой (PostgreSQL + сервер):

```bash
docker compose up -d --build
```

Сервер читает `.env` из рабочей папки (пример — `.env.example`), слушает `:8080`,
применяет миграции автоматически при старте.

## Конфигурация (env)

| Переменная | По умолчанию | Описание |
|---|---|---|
| `PSP_HTTP_ADDR` | `:8080` | адрес HTTP-сервера |
| `PSP_DB_URL` | `postgres://psp:psp@localhost:5432/psp?sslmode=disable` | строка подключения PostgreSQL |
| `PSP_HTTP_TIMEOUT` | `15s` | таймаут запросов к внешним источникам |
| `PSP_WEATHER_TTL` | `10m` | TTL кэша погоды на узел сетки |
| `PSP_AQ_TTL` | `30m` | TTL кэша качества воздуха |
| `PSP_GLOBAL_TTL` | `15m` | TTL глобальных кэшей (ИПГ/Kp/USGS) |
| `PSP_GRID_STEP` | `0.05` | шаг сетки кэша координат (~5.5 км) |
| `PSP_SNAPSHOT_INTERVAL` | `15m` | минимальный интервал записи снимков в историю |
| `PSP_SEISMIC_RADIUS_KM` | `1000` | радиус поиска землетрясений |
| `PSP_SEISMIC_LIMIT` | `10` | максимум событий в ответе |
| `PSP_FORECAST_TTL` | `30m` | TTL кэша прогноза «завтра» на узел сетки |
| `PSP_FIRMS_KEY` | пусто | ключ NASA FIRMS; пусто = без блока пожаров |
| `PSP_FIRE_RADIUS_KM` | `500` | радиус отбора пожаров |
| `PSP_FIRE_LIMIT` | `20` | максимум очагов в ответе |
| `PSP_FIRE_TTL` | `30m` | TTL кэша пожаров |
| `PSP_OPENAQ_KEY` | пусто | ключ OpenAQ; пусто = без станционного AQ |
| `PSP_OPENAQ_RADIUS_M` | `25000` | радиус поиска станции, м |
| `PSP_SNAPSHOT_POLL` | `5m` | период фонового снапшотинга |
| `PSP_SNAPSHOT_WORKERS` | `8` | параллельность фонового снапшотинга |
| `PSP_RATE_RPS` | `5` | rate limit: запросов в секунду на токен/IP |
| `PSP_RATE_BURST` | `20` | rate limit: размер всплеска |
| `PSP_RETENTION_DAYS` | `0` (выкл.) | хранение снапшотов: удалять старше N дней снапшоты без оценок |
| `PSP_CLIMATE_TTL` | `24h` | TTL кэша климатических норм (точка × месяц) |
| `PSP_CLIMATE_YEARS` | `10` | сколько лет архива усреднять для нормы месяца |
| `PSP_DIGEST_TICK` | `1m` | период проверки «кому пора отправить дайджест» |
| `PSP_BACKFILL_MAX_DAYS` | `92` | максимум дней backfill (лимит Open-Meteo past_days) |
| `PSP_PPROF_ADDR` | пусто (выкл.) | отдельный порт `net/http/pprof` (`/debug/pprof/*`) для профилирования |
| `PSP_PUBLIC_URL` | `https://psp.fq3.ru` | публичный адрес backend для OAuth `redirect_uri` (без хвостового `/`) |
| `PSP_YANDEX_CLIENT_ID`, `PSP_YANDEX_CLIENT_SECRET` | пусто | Yandex ID OAuth; провайдер включён, если заданы оба |
| `PSP_VK_CLIENT_ID`, `PSP_VK_CLIENT_SECRET` | пусто | VK ID (id.vk.ru) OAuth; включён при заданном `client_id`, `secret` опционален |
| `PSP_GOOGLE_CLIENT_ID`, `PSP_GOOGLE_CLIENT_SECRET` | пусто | Google OAuth; провайдер включён, если заданы оба |

## API

### Аутентификация

`POST /api/v1/users` возвращает пользователя вместе с `api_token`. Дальше все
маршруты с `{id}` требуют заголовок:

```
Authorization: Bearer <api_token>     # или
X-API-Key: <api_token>
```

Чужой `id` → `403 forbidden` (сообщение на локали владельца токена), свой —
`200` (и `api_token` в ответах пользователей больше не светится).
Потерянный токен: `POST /api/v1/users/{id}/token/reset` (требует текущий
токен, возвращает новый).

### Вход по email/паролю и OAuth

Кроме legacy-регистрации по координатам (`POST /api/v1/users`), доступны:

- `POST /api/v1/auth/register` — регистрация по email + паролю (bcrypt, 8..72
  байта); координаты, имя, `locale`, `birth_date` опциональны. В ответе —
  пользователь с `api_token`.
- `POST /api/v1/auth/login` — вход по email/паролю; неверные данные →
  `401 invalid_credentials` (для несуществующего email выполняется фиктивное
  bcrypt-сравнение).
- OAuth (Yandex ID / VK ID / Google) с опросом без deep-link:
  `GET /api/v1/auth/providers`, `POST /api/v1/auth/oauth/{provider}/start`
  (режимы `login`/`link`), `GET /api/v1/auth/oauth/{provider}/callback`
  (HTML-страница для браузера), `POST /api/v1/auth/oauth/poll`.
- `POST /api/v1/users/{id}/password` — задать/сменить пароль;
  `POST /api/v1/users/{id}/oauth/{provider}/unlink` — отвязать провайдера
  (нельзя отвязать последний способ входа → `400 oauth_unlink_last_method`).

Пользователь, зарегистрированный по email/OAuth без координат, получает
`location_set=false` (`latitude`/`longitude` = 0). Координатные эндпоинты
(`/conditions?user_id=`, `/day-index?user_id=`, `/users/{id}/forecast`,
`/users/{id}/backfill`, а также админские `/admin/users/{id}/backfill`,
`/snapshot`, `/conditions`, `/forecast`) для него отвечают
`400 location_required`, пока локация не задана через
`PATCH /api/v1/users/{id}` с `latitude`+`longitude`. Фоновые снапшоты и
утренние дайджесты таких пользователей пропускают. `GET/PATCH /users/{id}`,
`/history`, `/ratings`, `/profile`, `/export`, `/horoscope` работают.
Публичные запросы `/conditions?lat=&lon=` и `/day-index?lat=&lon=` работают
как раньше.

Для OAuth зарегистрируйте redirect URI у провайдеров:
`{PSP_PUBLIC_URL}/api/v1/auth/oauth/yandex/callback`,
`{PSP_PUBLIC_URL}/api/v1/auth/oauth/vk/callback`,
`{PSP_PUBLIC_URL}/api/v1/auth/oauth/google/callback`.
Провайдер включается заданием `PSP_<PROVIDER>_CLIENT_ID`/`_CLIENT_SECRET`
(VK — достаточно `client_id`); при старте сервер пишет в лог список
включённых провайдеров (без секретов).

### `GET /healthz`
Проверка живости (`status: ok`; при недоступной БД — `503 degraded`).

### `GET /metrics`
Prometheus-метрики: `psp_http_requests_total` / `psp_http_duration_seconds`
(по нормализованным маршрутам), `psp_source_fetches_total` (успех/ошибка по
источникам), `psp_cache_lookups_total` (hit/miss по кэшам), `psp_snapshot_pass_seconds`
и `psp_snapshot_users`, `psp_digest_sent_total`.

Для живой отладки под нагрузкой — Go-профилировщик на отдельном порту
(`PSP_PPROF_ADDR`, по умолчанию выключен): `go tool pprof http://<host>:6060/debug/pprof/profile?seconds=30`.

### `POST /api/v1/users`
```bash
curl -X POST http://127.0.0.1:8080/api/v1/users \
  -H 'Content-Type: application/json' \
  -d '{"name":"Иван","latitude":55.7558,"longitude":37.6173,"locale":"ru","birth_date":"1990-08-01"}'
```

`locale` опционален (`en`/`ru`; принимаются и полные теги: `ru-RU` → `ru`,
неизвестное → `en`). Таймзона определяется по координатам автоматически.
`birth_date` опционален (`YYYY-MM-DD`) — по нему вычисляется солнечный
знак (`sun_sign` в ответе). В ответе — `api_token`: сохранить, второй раз
он не показывается.

### `GET /api/v1/i18n` (или `?lang=ru`)
Каталог локализации: список поддержанных языков + тексты кодов ошибок,
подписи факторов индекса, признаков профиля и уровней уверенности. Язык
выбирается из `?lang=`, иначе из `Accept-Language`. Клиент рендерит
сообщения сам — сервер не хранит тексты в ответах домена, только стабильные
идентификаторы.

### `GET /api/v1/users/{id}` · `PATCH /api/v1/users/{id}`
`PATCH` принимает частичное обновление: `{"latitude":56.9587,"longitude":24.1058}`
(переехал — данные автоматически «переезжают» вместе с пользователем),
`{"locale":"ru"}`, `{"name": "..."}`, `{"birth_date":"1990-08-01"}` (знак
пересчитается; пустая строка — очистить, `null` — не трогать).
Требует токен (см. выше).

### `GET /api/v1/conditions?user_id=1`
### `GET /api/v1/conditions?lat=55.7558&lon=37.6173`
Сводка природных условий. `user_id` — требует токен; `lat`+`lon` — публично
(только rate limit). Пример ответа (сокращён):

```json
{
  "location": {"latitude": 55.7558, "longitude": 37.6173, "timezone": "Europe/Moscow"},
  "fetched_at": "2026-12-07T21:46:29Z",
  "weather": {
    "temperature_c": -1.3, "apparent_temperature_c": -5,
    "surface_pressure_hpa": 998.4, "pressure_msl_hpa": 1016.1,
    "pressure_trend_3h_hpa": -2.1,
    "humidity_pct": 87, "wind_speed_kmh": 7.4, "wind_gusts_kmh": 19.4,
    "cloud_cover_pct": 99, "uv_index": 0,
    "sunrise": "2026-12-08T08:45", "sunset": "2026-12-08T15:57",
    "daylight_seconds": 25914.88
  },
  "air_quality": {"pm2_5": 25.1, "pm10": 34.1, "european_aqi": 56,
                  "ozone": 6, "nitrogen_dioxide": 53, "pollen": {}},
  "climate": {"month": 12, "years": 10, "normal_temp_c": -3.9, "normal_pressure_hpa": 999.3},
  "space_weather": {
    "ipg": {"xray": {"description": "низкая"},
            "magnetic": {"kp": 3, "description": "неустойчивое"},
            "particles": {"description": "невозмущенная"}},
    "kp_latest": {"time": "2026-12-07T21:42:00", "kp": 0}
  },
  "seismic": {"events": []}
}
```

Блок `climate` — сезонная норма текущего месяца для этой точки (ERA5-архив):
индекс качества дня ниже меряет отклонения от неё. При запросе по `user_id`
ответ автоматически сохраняется в историю (не чаще `PSP_SNAPSHOT_INTERVAL`).

### `GET /api/v1/day-index?user_id=1` (или `?lat=..&lon=..`)
Индекс качества дня — легковесный ответ только со скором и разбором штрафов:

```json
{
  "location": {"latitude": 55.7558, "longitude": 37.6173, "timezone": "Europe/Moscow"},
  "day_index": {
    "score": 79.7,
    "factors": [
      {"name": "pressure_trend", "delta": -4.4},
      {"name": "air_quality", "delta": -9.8},
      {"name": "short_daylight", "delta": -0.8}
    ]
  }
}
```

Тот же `day_index` включён в ответ `/api/v1/conditions`. Индекс — объяснимая
эвристика: 100 минус штрафы за каждый фактор (отклонение давления от местной
нормы, перепад за часы, аномальные мороз/жара против сезонной нормы,
сухость/влажность, ветер, UV, короткий световой день, осадки, AQI, PM2.5,
пыльца, геомагнитная буря Kp, солнечный рентген, сильные землетрясения рядом,
дым от пожаров) — у каждого штрафа свой потолок, видно, из чего складывается итог.

### `POST /api/v1/users/{id}/ratings`
Самооценка самочувствия 0–100 (одна на день, повторная перезаписывает):

```bash
curl -X POST http://127.0.0.1:8080/api/v1/users/1/ratings \
  -H 'Content-Type: application/json' \
  -H 'Authorization: Bearer <api_token>' \
  -d '{"value":80,"note":"нормальный день"}'
```

Опционально `rated_at` (RFC3339) — оценка днём задним числом. Каждая оценка
автоматически соединяется с ближайшим снапшотом условий (±24 ч) — получается
обучающая пара «условия → самочувствие». День оценки считается в **таймзоне
пользователя**: повторная оценка за тот же местный день перезаписывает
предыдущую (upsert), а полуночь по UTC не разрывает его вечернюю оценку.

### `GET /api/v1/users/{id}/ratings?limit=100`
История самооценок.

### `GET /api/v1/users/{id}/forecast`
Предсказание самочувствия на завтра. Прогноз условий — Open-Meteo (daily + AQ
на завтра), Kp — официальный 3-day forecast NOAA SWPC (`kp_source: "forecast"`,
при недоступности — персистентность текущего). Цепочка методов — чем больше
оценок, тем личнее модель:

| Оценок | Метод | Как считаем |
|---|---|---|
| 0 | `index_only` | прогноз = завтрашний индекс дня (пользователь ≈ «средний человек») |
| 1–4 | `index_shift` | средняя оценка пользователя ± сдвиг индекса «завтра vs оценённые дни» |
| ≥5 | `ridge_regression` | личная ridge-модель на признаках условий (индекс, температура, давление, осадки, ветер, UV, световой день, AQI, PM2.5, пыльца, Kp) |

```json
{
  "prediction": {"value": 81, "confidence": "low", "method": "index_shift",
                 "range_low": 66, "range_high": 96},
  "model": {"samples": 1, "mean_rating": 80},
  "tomorrow": {
    "temp_min_c": 0.1, "temp_max_c": 3.4,
    "pressure_msl_min_hpa": 1006.8, "pressure_msl_max_hpa": 1009,
    "european_aqi": 28.5, "pm2_5": 9.2, "pollen_sum": 0,
    "kp_assumed": 1.67, "kp_source": "forecast",
    "day_index": {"score": 96.7, "factors": [...]}
  }
}
```

`confidence` растёт с числом оценок и качеством подгонки. При ≥12 оценках
модель валидируется hold-out'ом по времени: в `model` приходят `r2` (на
отложенных оценках) и `mae`; `high` требует ≥14 оценок, R² ≥ 0.2 и MAE ≤ 12.
В `model.weights` — вклад каждого признака.

### `POST /api/v1/users/{id}/backfill?days=30`
Заполнение истории задним числом: Open-Meteo `past_days` (до
`PSP_BACKFILL_MAX_DAYS`, по умолчанию 92) — для каждого ещё не покрытого
локального дня пишется снапшот с погодой, AQ и посчитанным индексом (по
климат-норме того месяца). Уже покрытые дни пропускаются (повторный вызов
пишет 0). Вместе с оценками задним числом (`rated_at`) это позволяет собрать
≥30 обучающих пар за один вечер, не дожидаясь месяцев снапшотов.

### `GET /api/v1/users/{id}/profile`
Личные триггеры самочувствия: топ-факторы по весам ridge-модели
(`impact` = |вес| × разброс признака в истории), подписи — из i18n-каталога
на локали пользователя. Требует ≥5 оценок (`profile_low_data` иначе).

### `POST /api/v1/users/{id}/notify`
Включить утренний дайджест: `{"hour": 8, "webhook_url": "https://..."}`.
`hour` — местный час отправки (0–23), `webhook_url` — http(s)-адрес.
Пустые поля выключают соответствующую настройку.

### Утренний дайджест
Сервер каждые `PSP_DIGEST_TICK` проверяет всех пользователей с включённым
`notify_hour` + `webhook_url`: как только местное время перешагнуло час
отправки и за сегодня дайджест ещё не уходил — POST на webhook:

```json
{
  "type": "morning_digest",
  "user_id": 3,
  "local_date": "2026-12-08",
  "language": "ru",
  "day_index": {"score": 82.9, "factors": [{"id": "air_quality", "label": "качество воздуха", "delta": -11.3}]},
  "prompt": "Как вы себя чувствовали вчера? Оцените день от 0 до 100."
}
```

Успех (2xx) фиксируется в БД (`last_digest_on`) и метрике; неудача —
повтор на следующем тике. Дайджест одновременно напоминает оценить вчера —
для обучающих пар.

### `GET /api/v1/users/{id}/export?format=json|csv`
Экспорт собственных данных (оценки + соединённые снимки условий): JSON для
машин, CSV с заголовком `rated_on,value,note,rated_at,conditions` для таблиц.
Неизвестный формат → `400 export_bad_format`.

### `GET /api/v1/users/{id}/history?from=...&to=...&limit=100`
История сохранённых снимков условий (диапазон в RFC3339, `limit` ≤ 1000) —
материал для анализа «самочувствие ↔ природные условия».

### `GET /api/v1/horoscope?sign=leo` (или `?user_id=N`)
Текст ежедневного гороскопа из внешнего источника
([freehoroscopeapi.com](https://freehoroscopeapi.com/), без ключа).
`?sign=` — публично; `?user_id=N` — по солнечному знаку пользователя
(требует его токен; без `birth_date` — 400 `horoscope_no_birth_date`).
Позиции планет сюда не ходят — они считаются локально (см. «Астрология»).

### Админ-API `/api/v1/admin/*`
Включается непустым `PSP_ADMIN_TOKEN`; авторизация — заголовок
`X-Admin-Token: <token>` (или `Authorization: Bearer <token>`). Пустой
`PSP_ADMIN_TOKEN` = маршруты не существуют вовсе. Сравнение токена —
constant-time. Токены пользователей админ-API не показывает (кроме
перевыпуска — того же правила, что и для самих пользователей).

| Маршрут | Что делает |
|---|---|
| `GET /api/v1/admin/stats` | счётчики инстанса: пользователи, снапшоты, оценки, последний снапшот |
| `GET /api/v1/admin/users` | все пользователи + агрегаты (число оценок, последний снапшот/оценка), без токенов |
| `GET /api/v1/admin/users/{id}` | карточка одного пользователя с агрегатами |
| `DELETE /api/v1/admin/users/{id}` | удаление пользователя (наблюдения и оценки — каскадом) |
| `POST /api/v1/admin/users/{id}/token/reset` | перевыпуск токена пользователя (новый показывается один раз) |
| `POST /api/v1/admin/users/{id}/notify` | настройки дайджеста (тело как у пользовательского маршрута) |
| `POST /api/v1/admin/users/{id}/backfill?days=N` | заполнение истории (то же ядро, что у пользователя) |
| `POST /api/v1/admin/users/{id}/snapshot` | принудительный снапшот сейчас (без дедупликации по интервалу) |
| `GET /api/v1/admin/users/{id}/conditions` | живые условия пользователя (только чтение) |
| `GET /api/v1/admin/users/{id}/ratings` · `/history` · `/forecast` | те же данные, что видит сам пользователь |
| `POST /api/v1/admin/snapshot` | принудительный проход снапшоттера по всем (`written` записано) |
| `POST /api/v1/admin/prune?days=N` | retention вручную: удалить снапшоты старше N дней без оценок рядом (`N` по умолчанию = `PSP_RETENTION_DAYS`) |

Браузерная админка — отдельный проект
[personal_status_predictor_admin](../personal_status_predictor_admin) (порт 8081):
хранит `PSP_ADMIN_TOKEN` у себя и проксирует запросы, так что токен не
попадает в браузер.

## Источники данных

| Блок | Источник | Ключ |
|---|---|---|
| Погода | [Open-Meteo Forecast](https://open-meteo.com/) | не нужен |
| Качество воздуха, пыльца (модель) | [Open-Meteo Air Quality](https://open-meteo.com/en/docs/air-quality-api) (CAMS) | не нужен |
| Климатические нормы месяца | [Open-Meteo Archive](https://open-meteo.com/en/docs/historical-weather-api) (ERA5) | не нужен |
| Геомагнитика, рентген, протоны | [ИПГ Росгидромет](http://ipg.geospace.ru/) | не нужен |
| Kp-индекс и его 3-дневный прогноз | [NOAA SWPC](https://services.swpc.noaa.gov/products/) | не нужен |
| Землетрясения | [USGS](https://earthquake.usgs.gov/) | не нужен |
| Пожары (VIIRS N20 + SNPP, дедуп, FRP) | [NASA FIRMS](https://firms.modaps.eosdis.nasa.gov/) | `PSP_FIRMS_KEY` (бесплатный MAP_KEY) |
| Замеры AQ с реальных станций | [OpenAQ v3](https://openaq.org/) | `PSP_OPENAQ_KEY` (бесплатный) |

Базовые источники (погода, AQ-модель, климат, космическая погода, сейсмика)
бесплатны и работают без API-ключей. Пожары и станционный AQ — опциональные:
без ключей соответствующие блоки просто отсутствуют в ответе. Станционный AQ
ищет ближайшую **живую** станцию (замеры не старше 48 ч) в радиусе
`PSP_OPENAQ_RADIUS_M`; моделируемые значения Open-Meteo остаются в
`air_quality`, инструментальные уходят в `station_aq` — это позволяет
сверять «модель vs реальность».

Дым от пожаров участвует в индексе качества дня: очаги в пределах ~400 км
штрафуются по близости (ближние тяжелее), а очаг, находящийся **наветренно**
при ветре > 5 км/ч, считается в полтора раза значимее подветренного (фактор
`smoke`, до −15).

## Астрология

Астро-раздел отвечает на вопрос «влияет ли гороскоп на самочувствие?» так же,
как остальные датчики: данные → признаки личной модели → проверка гипотезы
на оценках пользователя.

**Позиции планет считаются локально** (пакет `internal/astro`): VSOP87B
(файлы эфемерид IMCCE вшиты в бинарник, 4.5 МБ) + алгоритмы Меёса для
Солнца, Луны и Плутона. Без внешних API, сетевых задержек и лимитов —
одинаковый расчёт для «сейчас», «завтра» и любого дня истории (backfill).
Точность сверена с JPL Horizons: Солнце/Луна — расхождение ≤0.01°,
планеты — ≤0.05° (geometric vs apparent), Плутон ~0.3° (гл. 36 Меёса —
на знаки и ретроградность не влияет).

Блок `astro` в каждом `Conditions` и в прогнозе `tomorrow.astro`:

| Поле | Что это |
|---|---|
| `sun_sign`, `moon_sign` | тропические знаки Солнца/Луны |
| `moon_illumination`, `moon_age_days`, `moon_phase` | фаза Луны (8 фаз) |
| `bodies[]` | долготы/знаки Mercury..Pluto + флаг `retro` |
| `retro_count` | сколько планет ретроградно |
| `aspects[]`, `aspect_count`, `stress_aspects` | мажорные аспекты (орбис 6°); stress = квадраты + оппозиции |

ML-признаки личной модели: `moon_illum`, `retro_count`, `aspects`,
`stress_aspects` — видны в `GET /users/{id}/profile` и `model.weights`
прогноза. Веса покажут, есть ли у конкретного человека корреляция
самочувствия с фазой Луны или ретроградным Меркурием.

Солнечный знак пользователя: `birth_date` при регистрации/PATCH →
`sun_sign` (хранится, `SunSignAt` — видимая долгота Солнца на полдень UTC).

Тексты гороскопов — внешний источник (freehoroscopeapi.com, без ключа,
`GET /api/v1/horoscope`) — нужны для сверки «предсказание vs реальная
оценка». Разведка источников астроданных — `astrology_sources.md`.

## Личный индекс дня

Обычный `day_index` одинаков для всех пользователей одной точки — погода,
воздух и геомагнитика не знают, кто их смотрит. Блок `personal` делает
индекс персональным: он появляется в `GET /conditions?user_id=…` и
`GET /day-index?user_id=…`, если у пользователя заполнен `birth_date`.

Механика (всё считается локально, той же эфемеридой VSOP87B):

1. **Натальное Солнце** — видимая долгота Солнца на полдень UTC даты
   рождения (`sun_sign`, `sun_longitude`).
2. **Транзиты к натальному Солнцу** — текущие Солнце, Луна и планеты
   снапшота `astro` проецируются на натальную точку: ближайший из
   мажорных аспектов (соединение, секстиль, квадрат, трин, оппозиция)
   с орбисом ≤6° попадает в `aspects[]` (b = "Sun").
3. **Гармония Луны** — стихия текущего знака Луны против стихии
   натального знака: одинаковая стихия или комплементарная пара
   (огонь+воздух, земля+вода) → `moon_harmony: "harmonious"`,
   остальные комбинации → `"tense"`.
4. **Дельта** — объяснимое смещение базового индекса: гармоничные
   транзиты (соединение/секстиль/трин) +2 каждый (потолок +6),
   квадраты и оппозиции −3 каждый (потолок −9), гармония/напряжение
   Луны ±3; сумма клэмпится в [−12, +8].
5. **personal_day_index** = clamp(day_index + delta, 0..100) — личная
   оценка дня; сам `day_index` не меняется.

Пример: Марс в точном квадрате к натальному Солнцу одного пользователя
и в трине к натальному Солнцу другого при одинаковой погоде даст
`delta` −6 и +5 — два разных `personal_day_index` на одной точке.
Ошибки персонализации (неточная дата рождения) не ломают ответ —
блок просто опускается.

## Периодический снапшотинг

Раньше снимки условий писались только когда пользователь сам запрашивал
`/conditions`. Теперь сервер каждые `PSP_SNAPSHOT_POLL` (по умолчанию 5 минут)
проверяет всех пользователей из БД и записывает свежий снимок каждому, чей
последний снимок старше `PSP_SNAPSHOT_INTERVAL`. Сбор идёт пулом из
`PSP_SNAPSHOT_WORKERS` горутин, а сетка кэша дедуплицирует соседние точки:
пользователи одного города сходятся в один запрос к источникам. История для
ML накапливается автоматически, даже если никто не открывает приложение.
Длительность прохода и число записей видны в `/metrics`
(`psp_snapshot_pass_seconds`, `psp_snapshot_users`).

## Retention

`PSP_RETENTION_DAYS > 0` включает очистку: раз в сутки удаляются снапшоты
старше N дней, **рядом с которыми нет ни одной оценки** (±24 ч) — история
самочувствия неприкосновенна, а «холостые» снимки не копятся бесконечно.
Бэкап: `scripts/backup.sh` (pg_dump по расписанию через cron).

## Расширение

**Добавить источник данных** (пример: новый API качества воды):
1. структура ответа — в `internal/model`;
2. `fetch(ctx, client, lat, lon)` — в новом файле `internal/source/<name>.go`;
3. `apply` — что положить в `model.Conditions`;
4. одна строка в реестре `NewAggregator` (`newPointSource` для координатных
   источников, `newGlobalSource` для глобальных) — кэш, fan-out, метрики и
   прогрев подключатся автоматически.

**Добавить язык**: каталог в `internal/i18n/i18n.go` (messages/factors/features/confidence),
язык появляется в `GET /api/v1/i18n` и в `locale` пользователей автоматически.

**Добавить фактор индекса**: веса и потолок — в `internal/wellbeing/index.go`,
стабильный идентификатор + подписи во все каталоги `internal/i18n`.

## CI и деплой

- `.github/workflows/ci.yml`: на каждый push — `go vet ./...` + `go test ./...`.
- `Dockerfile`: multi-stage (golang:1.27-alpine → alpine), бинарник ~15 МБ.
- `docker compose up -d --build` поднимает полный стек: PostgreSQL 17 +
  сервер (сервис `app`, читает переменные из окружения compose).

## Документация и генерация клиентов

- **`GET /openapi.yaml`** — полная OpenAPI 3.1-спецификация (embedded в бинарь,
  источник истины: `internal/api/openapi.yaml`). Все маршруты, схемы запросов и
  ответов, коды ошибок, примеры; валидность спецификации проверяется тестом
  `TestOpenAPISpecIsValidYAML` в CI.
- **`GET /docs`** — интерактивный Swagger UI для этой спецификации.
- Генерация клиентов одним шагом через
  [openapi-generator](https://openapi-generator.tech/docs/installation):

```bash
# TypeScript-клиент для фронтенда
openapi-generator-cli generate -i http://localhost:8080/openapi.yaml \
  -g typescript-axios -o ./client-ts

# Python-клиент для анализа данных / скриптов
openapi-generator-cli generate -i http://localhost:8080/openapi.yaml \
  -g python -o ./client-py
```

GraphQL не используется намеренно: API точечный и хорошо кэшируемый,
вложенной агрегации на клиенте не нужно.

## Замеры

- Холодный запрос (4 базовых источника параллельно): ~330 мс; с включёнными
  FIRMS/OpenAQ — до ~1.5 с (FIRMS отдаёт CSV на весь bbox)
- Тёплый запрос (из кэша): ~4 мс
- Соседняя точка (глобальные кэши уже прогреты): ~100 мс
- Снапшот-проход и hit-rate кэшей — в `/metrics`
