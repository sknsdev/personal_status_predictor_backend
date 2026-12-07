# Personal Status Predictor (PSP)

Высокопроизводительный backend на Go, который по геолокации пользователя собирает
все природные условия, способные влиять на самочувствие: погоду (включая тренд
давления), качество воздуха и пыльцу, космическую погоду (геомагнитика,
солнечный рентген, протонные потоки) и сейсмичность. Каждый запрос по `user_id`
автоматически пишет снимок условий в историю — сырьё для будущих корреляций с
самочувствием.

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
    aggregator.go         — параллельный сбор 4 источников + кэширование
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

### `GET /api/v1/users/{id}/history?from=...&to=...&limit=100`
История сохранённых снимков условий (диапазон в RFC3339, `limit` ≤ 1000) —
материал для анализа «самочувствие ↔ природные условия».

## Источники данных (MVP)

| Блок | Источник | Ключ |
|---|---|---|
| Погода | [Open-Meteo Forecast](https://open-meteo.com/) | не нужен |
| Качество воздуха, пыльца | [Open-Meteo Air Quality](https://open-meteo.com/en/docs/air-quality-api) (CAMS) | не нужен |
| Геомагнитика, рентген, протоны | [ИПГ Росгидромет](http://ipg.geospace.ru/) | не нужен |
| Kp-индекс | [NOAA SWPC](https://services.swpc.noaa.gov/json/) | не нужен |
| Землетрясения | [USGS](https://earthquake.usgs.gov/) | не нужен |

Все источники бесплатны и работают без API-ключей.

## Замеры

- Холодный запрос (все 4 источника параллельно): ~330 мс
- Тёплый запрос (из кэша): ~4 мс
- Соседняя точка (глобальные кэши уже прогреты): ~100 мс
