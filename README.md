# Personal Status Predictor (PSP)

Высокопроизводительный backend на Go, который по геолокации пользователя собирает
все природные условия, способные влиять на самочувствие: погоду (включая тренд
давления), качество воздуха и пыльцу, космическую погоду (геомагнитика,
солнечный рентген, протонные потоки) и сейсмичность. На их основе считается
**индекс качества дня (0–100)**. Пользователь оценивает своё самочувствие
(0–100) — и по накопленной истории «условия ↔ самочувствие» backend
**предсказывает, как пользователь будет чувствовать себя завтра**.

Каталог всех рассмотренных источников данных (включая не вошедшие в MVP):
[natural_conditions_sources.md](natural_conditions_sources.md).

## Архитектура

```
cmd/server/main.go        — точка входа: конфиг, миграции, агрегатор, прогрев, graceful shutdown
internal/config           — конфигурация из переменных окружения (PSP_*)
internal/model            — доменные структуры (Weather, AirQuality, SpaceWeather, Seismic, ...)
internal/cache            — generic TTL-кэш с singleflight (защита от cache stampede)
internal/source           — клиенты внешних источников:
    openmeteo.go          — погода Open-Meteo (current+hourly+daily, тренд давления за 3 ч)
    openmeteo_aq.go       — качество воздуха и пыльца (Open-Meteo AQ / CAMS)
    spaceweather.go       — ИПГ Росгидромет + NOAA SWPC Kp
    usgs.go              — землетрясения USGS (глобальный фид, фильтр по радиусу)
    forecast.go           — прогноз на завтра (daily Open-Meteo + AQ)
    aggregator.go         — параллельный сбор 4 источников + кэширование
internal/wellbeing        — домен самочувствия:
    index.go              — индекс качества дня (объяснимая эвристика, разбор по факторам)
    predict.go            — ridge-регрессия по личной истории + деградация при малом числе оценок
internal/store            — PostgreSQL (pgx/v5): пользователи, снимки условий
internal/api              — HTTP API (net/http, маршруты /api/v1/*)
migrations/001_init.sql   — схема БД
docker-compose.yml        — PostgreSQL 17
```

Ключевые решения:
- Отказ одного источника не рушит ответ: ошибка попадает в поле `errors` соответствующего блока.
- Погода и качество воздуха кэшируются по узлам сетки (~5.5 км), космическая
  погода и сейсмика — глобально: соседние пользователи получают данные почти
  мгновенно (тёплый ответ ~4 мс).
- Singleflight: при одновременных запросах в один узел сети внешний источник
  вызывается один раз.
- Снимки в историю дедуплицируются интервалом `PSP_SNAPSHOT_INTERVAL`.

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

Сервер слушает `:8080`, применяет миграции автоматически при старте.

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

## API

### `GET /healthz`
Проверка живости.

### `POST /api/v1/users`
```bash
curl -X POST http://127.0.0.1:8080/api/v1/users \
  -H 'Content-Type: application/json' \
  -d '{"name":"Иван","latitude":55.7558,"longitude":37.6173}'
```

### `GET /api/v1/users/{id}` · `PATCH /api/v1/users/{id}`
`PATCH` принимает частичное обновление: `{"latitude":56.9587,"longitude":24.1058}`
(переехал — данные автоматически «переезжают» вместе с пользователем).

### `GET /api/v1/conditions?user_id=1`
### `GET /api/v1/conditions?lat=55.7558&lon=37.6173`
Сводка природных условий. Обязателен либо `user_id`, либо пара `lat`+`lon`.
Пример ответа (сокращён):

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
  "space_weather": {
    "ipg": {"xray": {"description": "низкая"},
            "magnetic": {"kp": 3, "description": "неустойчивое"},
            "particles": {"description": "невозмущенная"}},
    "kp_latest": {"time": "2026-12-07T21:42:00", "kp": 0}
  },
  "seismic": {"events": []}
}
```

При запросе по `user_id` ответ автоматически сохраняется в историю (не чаще
`PSP_SNAPSHOT_INTERVAL`).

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
эвристика: 100 минус штрафы за каждый фактор (отклонение давления от 1013 гПа,
перепад за часы, мороз/жара, сухость/влажность, ветер, UV, короткий световой
день, осадки, AQI, PM2.5, пыльца, геомагнитная буря Kp, солнечный рентген,
сильные землетрясения рядом) — у каждого штрафа свой потолок, видно, из чего
складывается итог.

### `POST /api/v1/users/{id}/ratings`
Самооценка самочувствия 0–100 (одна на день, повторная перезаписывает):

```bash
curl -X POST http://127.0.0.1:8080/api/v1/users/1/ratings \
  -H 'Content-Type: application/json' \
  -d '{"value":80,"note":"нормальный день"}'
```

Опционально `rated_at` (RFC3339) — оценка днём задним числом. Каждая оценка
автоматически соединяется с ближайшим снапшотом условий (±24 ч) — получается
обучающая пара «условия → самочувствие».

### `GET /api/v1/users/{id}/ratings?limit=100`
История самооценок.

### `GET /api/v1/users/{id}/forecast`
Предсказание самочувствия на завтра. Прогноз условий берётся из Open-Meteo
(daily + AQ на завтра), Kp — персистентность текущего. Цепочка методов —
чем больше оценок, тем личнее модель:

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
    "kp_assumed": 1.33, "day_index": {"score": 96.7, "factors": [...]}
  }
}
```

`confidence` растёт с числом оценок и качеством подгонки (`high` при ≥14
оценках и R² ≥ 0.25). В `model.weights` — вклад каждого признака.

### `GET /api/v1/users/{id}/history?from=...&to=...&limit=100`
История сохранённых снимков условий (диапазон в RFC3339, `limit` ≤ 1000) —
материал для анализа «самочувствие ↔ природные условия».

## Источники данных

| Блок | Источник | Ключ |
|---|---|---|
| Погода | [Open-Meteo Forecast](https://open-meteo.com/) | не нужен |
| Качество воздуха, пыльца (модель) | [Open-Meteo Air Quality](https://open-meteo.com/en/docs/air-quality-api) (CAMS) | не нужен |
| Геомагнитика, рентген, протоны | [ИПГ Росгидромет](http://ipg.geospace.ru/) | не нужен |
| Kp-индекс | [NOAA SWPC](https://services.swpc.noaa.gov/json/) | не нужен |
| Землетрясения | [USGS](https://earthquake.usgs.gov/) | не нужен |
| Пожары (VIIRS N20 + SNPP, дедуп, FRP) | [NASA FIRMS](https://firms.modaps.eosdis.nasa.gov/) | `PSP_FIRMS_KEY` (бесплатный MAP_KEY) |
| Замеры AQ с реальных станций | [OpenAQ v3](https://openaq.org/) | `PSP_OPENAQ_KEY` (бесплатный) |

Базовые источники (погода, AQ-модель, космическая погода, сейсмика) бесплатны и работают
без API-ключей. Пожары и станционный AQ — опциональные: без ключей соответствующие блоки
просто отсутствуют в ответе. Станционный AQ ищет ближайшую **живую** станцию (замеры
не старше 48 ч) в радиусе `PSP_OPENAQ_RADIUS_M`; моделируемые значения Open-Meteo
остаются в `air_quality`, инструментальные уходят в `station_aq` — это позволяет
сверять «модель vs реальность».

Дым от пожаров участвует в индексе качества дня: очаги в пределах ~400 км штрафуются
по близости (ближние тяжелее), а очаг, находящийся **наветренно** при ветре > 5 км/ч,
считается в полтора раза значимее подветренного (фактор `smoke`, до −15).

## Периодический снапшотинг

Раньше снимки условий писались только когда пользователь сам запрашивал
`/conditions`. Теперь сервер каждые `PSP_SNAPSHOT_POLL` (по умолчанию 5 минут)
проверяет всех пользователей из БД и записывает свежий снимок каждому, чей
последний снимок старше `PSP_SNAPSHOT_INTERVAL`. История для ML накапливается
автоматически, даже если никто не открывает приложение.

## Замеры

- Холодный запрос (4 базовых источника параллельно): ~330 мс; с включёнными
  FIRMS/OpenAQ — до ~1.5 с (FIRMS отдаёт CSV на весь bbox)
- Тёплый запрос (из кэша): ~4 мс
- Соседняя точка (глобальные кэши уже прогреты): ~100 мс
