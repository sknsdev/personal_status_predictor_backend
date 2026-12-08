# Источники данных для астрологического раздела

Каталог проверен живыми HTTP-запросами 2026-12-08 (координаты Москвы 55.75/37.62), если не указано иное.
Легенда: ✅ работает без ключа · 🔑 работает, нужен ключ/регистрация · ❌ проверено — недоступно из этой сети или мертво.

---

## 1. Эфемериды и позиции планет

Точная астрономия — то, что нужно для детерминированных ML-признаков (долготы Солнца→Плутона, знак Луны, аспекты).

| Источник | Статус | Что даёт |
|---|---|---|
| **JPL Horizons REST API** — `https://ssd.jpl.nasa.gov/api/horizons.api?format=json&COMMAND='499'&EPHEM_TYPE=OBSERVER&CENTER='500@399'&START_TIME=...&STOP_TIME=...&STEP_SIZE='1d'&QUANTITIES='1'` | ✅ | Официальная эфемерида NASA. Проверено: 200, 7 КБ JSON. `COMMAND='499'` = Марс, `CENTER='500@399'` = геоцентрик. Без ключа. Минус: ответ — текст эфемериды внутри JSON, его надо парсить; для 10 тел — 10 запросов (лучше локальный счёт). |
| **AstronomyAPI** — astronomyapi.com | 🔑 | Позиции планет/звёзд,natal charts. Бесплатная self-serve регистрация (app id + secret, Basic auth), отдельной страницы цен нет. |
| **Prokerala Astrology API v2** — `client-api.prokerala.com/spec/astrology.v2.yaml` | 🔑 | OpenAPI-спека; OAuth client_id/secret. Планетные позиции, panchang, kundli. Есть бесплатный тир. |
| **USNO Astronomical Applications API** — aa.usno.navy.mil | ❌ | Фазы Луны, сидерическое время. Хост не резолвится из этой сети (DNS). Сервис жив глобально, но для бэкенда на этой машине непригоден. |
| **api.visibleplanets.xyz** | ❌ | Видимые планеты (alt/az). DNS не резолвится. |

## 2. Фазы Луны

| Источник | Статус | Что даёт |
|---|---|---|
| **icalendar37.net Lunar API** — `https://icalendar37.net/lunar/api/?lang=ru&month=12&year=2026&tz=3` | ✅ | Календарь фаз Луны на месяц, русские названия фаз, учитывает TZ. Проверено: 200, рабочие данные. |
| **api.farmsense.net** (MoonPhases API) | ❌ | DNS не резолвится из этой сети. |

## 3. Ретроградности планет

| Источник | Статус | Что даёт |
|---|---|---|
| **cazimi.live** — `https://cazimi.live/api/v1/retrogrades?planet=venus&start=...&end=...` | ✅ | Проверено: 200, события `preShadow / stationRetrograde / cazimi / stationDirect / postShadow` с точным UTC. Данные посчитаны Skyfield+DE421. |
| **Zenodo-датасет cazimi** (doi 10.5281/zenodo.24011806) | ✅ | Статические JSON: `mercury-1900-2050.json` (193.8 КБ, 476 циклов) + `retrogrades.json` 2024–2030 (21.4 КБ). Можно скачать в репо — ретро-флаги без внешних вызовов вообще. |
| **Локальный счёт** (см. §6) | ✅ | Ретроградность = геоцентрическая долгота планеты убывает: сравнить долготу(t−12h) > долгота(t) > долгота(t+12h). Полностью детерминированно. |

## 4. Гороскопные тексты («предсказание» для сверки с самооценкой)

| Источник | Статус | Что даёт |
|---|---|---|
| **freehoroscopeapi.com** — `https://freehoroscopeapi.com/api/v1/get-horoscope/daily?sign=leo` | ✅ | Проверено: 200 `{"data":{date,period,sign,horoscope}}`. Daily/weekly/monthly, БЕЗ ключа. ВАЖНО: параметр `sign=`, не `zodiac=` (400). OpenAPI 3.0 спека на `/openapi.json` (~110 путей, в т.ч. ведические). |
| **aztro** — POST `https://aztro.sameerkumar.website` {sign, day=today/tomorrow/yesterday} | ✅ (по документации) | «Free and open API. Needs no authentication» (github.com/Get-Tech-Solutions/aztro). Возвращает mood/lucky color/lucky number/description. Живьём в этой сессии не проверял. |
| **horoscope-api.herokuapp.com** | ❌ | 402 Payment Required — упал в платный. |

## 5. Ведическая астрология (Jyotish) — опционально

| Источник | Статус | Что даёт |
|---|---|---|
| **freehoroscopeapi.com** Vedic-пути (`/api/v1/vedic/...`) | ✅ | Panchang, dasha, shadbala, натальные карты, SVG-карты — без ключа. |
| **Prokerala** | 🔑 | Panchang, kundli — через OAuth. |
| **api.vedicastroserver.com** | ❌ | DNS не резолвится из этой сети. |

## 6. Локальный счёт на Go — рекомендованный стек для ML-фич

Лучший вариант для бэкенда: без внешних API, детерминированно, работает офлайн, одинаково для истории и прогноза.

| Библиотека | Статус | Комментарий |
|---|---|---|
| **github.com/soniakeys/meeus** (MIT) | ✅ | Чистый Go, алгоритмы Меёса («Astronomical Algorithms»): гл. 32–36 VSOP87 планеты, 47–49 Луна (координаты/фазы/освещённость), 63 затмения. Проект тихий, но точный и полный. |
| **github.com/Bugs5382/go-astronomy** v1.2.0 | ✅ | Активный наследник soniakeys/meeus: VSOP87 + Меёс, «ported directly», планетные позиции с light-time/apparent place. |
| **github.com/jnflint/meeus** v3 | ✅ | Полный VSOP87 (данные скачиваются). |
| **github.com/tejzpr/go-swisseph** | 🔑 (CGO) | Swiss Ephemeris — профессиональная точность (астрологический стандарт). Минусы: нужен C-компилятор + файлы эфемерид `sepl_18.se1`/`semo_18.se1` (1800–2400). Для продакшена — идеал, для быстрого старта — тяжеловато. |
| WASM: `@fusionstrings/swisseph-wasm` | — | Swiss Ephemeris 2.10.03 в браузере/Node/Deno. |

Питон-альтернативы (референс для кросс-проверки): **Skyfield** (JPL DE), **pyswisseph**, **flatlib**, **kerykeion**.

## 7. MCP-обёртки (для DSH / Claude-подобных агентов)

- **chuk-mcp-celestial** (npm) — USNO данные + Skyfield (но USNO из этой сети недоступен — см. §1).
- **astromansion** (npm) — клиент платного AstroMansion API.

---

## Рекомендуемый стек для раздела «Астрология»

1. **Позиции планет + фазы Луны**: локальный счёт через `Bugs5382/go-astronomy` (или `soniakeys/meeus`) — долготы Солнца→Плутона, знак и фаза Луны, аспекты, ретро-флаги. Без внешних вызовов, одинаково считает и прошлое (обучение), и будущее (прогноз). Кросс-сверка с JPL Horizons (✅ доступен).
2. **Ретроградности**: скачать статический `retrogrades.json` с Zenodo (2024–2030) или считать локально; живой API cazimi.live — как проверочный/резервный.
3. **Гороскопные тексты**: `freehoroscopeapi.com` (без ключа, daily/weekly/monthly) — как «предсказание» для сверки настроения пользователя с его знаком.
4. **Для ML**: астро-признаки — освещённость Луны (0–1), фаза (дни от новолуния), знак Луны, число ретроградных планет, флаги per-planet, число мажорных аспектов к натальным точкам (нужна дата рождения — поля в `users` сейчас нет).

## Что нужно в бэкенде для полной проверки гипотезы

- Поле `birth_date` у пользователя → солнечный знак + натальные долготы планет.
- Таблица/кэш астро-данных дня: для каждой даты — лунные метрики + ретро-флаги (считаются мгновенно локально).
- Обучающие признаки: как в `wellbeing.Predict`, добавить астро-колонки; честный hold-out уже реализован.
