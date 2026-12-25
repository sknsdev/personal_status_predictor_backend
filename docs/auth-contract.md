# Контракт: регистрация и авторизация PSP (email/password + OAuth)

Статус: **согласовано, реализуется**. Этот документ — источник истины для backend и Flutter-клиента.
Цель: пользователь может создать аккаунт и войти по email+паролю или через OAuth (Yandex ID, VK ID, Google),
а существующие пользователи (API-токен без email) продолжают работать.

## 1. Общие принципы

- Аутентификация защищённых эндпоинтов (`/api/v1/users/{id}...`) не меняется: `Authorization: Bearer <api_token>`
  или `X-API-Key`. После email-логина, регистрации или OAuth сервер возвращает тот же персональный `api_token`,
  который клиент сохраняет как сессию. «Выход» — клиентский (удалить токен локально); серверный сброс — `POST /users/{id}/token/reset`.
- Ошибки — существующий конверт `{"error":{"code":"...","message":"..."}}`, сообщения локализованы (en/ru) через каталог i18n.
- Пользователь без локации допустим: `location_set=false`. Все существующие эндпоинты, требующие координаты
  (`/conditions?user_id=`, `/day-index?user_id=`, `/users/{id}/forecast`, `/users/{id}/backfill`, `/users/{id}/profile`? — нет, profile работает),
  при `location_set=false` возвращают `400 {"error":{"code":"location_required",...}}`. Фоновые снапшот/дайджест/rollup
  пропускают пользователей без локации. `GET /users/{id}`, `PATCH /users/{id}`, `GET /users/{id}/history`, `/ratings`, `/export`, `/horoscope` работают.
- `PATCH /api/v1/users/{id}` с `latitude` + `longitude` устанавливает/меняет локацию и пересчитывает `timezone` (как и раньше).
  Очистка локации не требуется.
- Legacy `POST /api/v1/users` (анонимная регистрация с координатами) сохраняется без изменений поведения и остаётся публичным.
- Rate limiting: существующий `rateMW` (per token / per IP). Отдельного lockout по email нет.
- Telegram-бот не хранит основной `api_token`: по одноразовому коду (`POST /users/{id}/telegram/link-code` → бот вызывает `POST /telegram/redeem`) он получает ограниченный токен сессии. Такой токен работает как Bearer для данных владельца, но не допускается к смене пароля, `token/reset` и OAuth link/unlink; `ResetToken` и отвязка из приложения отзывают сессии бота.

## 2. Модель пользователя (JSON)

```json
{
  "id": 12,
  "name": "Иван",
  "email": "ivan@example.com",
  "latitude": 55.7558,
  "longitude": 37.6173,
  "location_set": true,
  "timezone": "Europe/Moscow",
  "locale": "ru",
  "has_password": true,
  "oauth_providers": ["yandex", "google"],
  "api_token": "…только в ответах register/login/oauth poll/token reset/legacy create…",
  "notify_hour": 8,
  "webhook_url": null,
  "birth_date": "1990-01-01",
  "sun_sign": "capricorn",
  "created_at": "2026-01-01T00:00:00Z",
  "updated_at": "2026-01-01T00:00:00Z"
}
```

- `email` — опускается (`omitempty`), если не задан. Хранится в нижнем регистре, уникален (partial unique index).
- `has_password` — `true`, если задан password_hash.
- `oauth_providers` — отсортированный список привязанных провайдеров (`yandex`/`vk`/`google`); опускается, если пуст.
- `location_set` — `false` у новых пользователей без координат; тогда `latitude`/`longitude` = `0` (клиент обязан смотреть на `location_set`).
- `api_token` — как и раньше, только при создании/логине/oauth-поллинге/сбросе токена; `hideToken` в остальных ответах.
- `name` всегда непустой: при email-регистрации без имени = часть email до `@`; при OAuth = имя из профиля провайдера, иначе email local-part, иначе `"User"`.

## 3. Миграция БД (007_auth.sql)

```sql
ALTER TABLE users ALTER COLUMN latitude DROP NOT NULL;
ALTER TABLE users ALTER COLUMN longitude DROP NOT NULL;
ALTER TABLE users ADD COLUMN IF NOT EXISTS email TEXT;
ALTER TABLE users ADD COLUMN IF NOT EXISTS password_hash TEXT;
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_email ON users (email) WHERE email IS NOT NULL;

CREATE TABLE IF NOT EXISTS user_oauth (
    provider         TEXT NOT NULL,
    provider_user_id TEXT NOT NULL,
    user_id          BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    email            TEXT,
    linked_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (provider, provider_user_id)
);
CREATE INDEX IF NOT EXISTS idx_user_oauth_user ON user_oauth (user_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_user_oauth_user_provider ON user_oauth (user_id, provider);

CREATE TABLE IF NOT EXISTS oauth_flows (
    state            TEXT PRIMARY KEY,
    poll_token_hash  TEXT NOT NULL UNIQUE,
    provider         TEXT NOT NULL,
    mode             TEXT NOT NULL DEFAULT 'login',      -- login | link
    link_user_id     BIGINT REFERENCES users(id) ON DELETE CASCADE,
    locale           TEXT NOT NULL DEFAULT 'en',
    code_verifier    TEXT NOT NULL DEFAULT '',
    status           TEXT NOT NULL DEFAULT 'pending',   -- pending | authorized | error
    result_user_id   BIGINT REFERENCES users(id) ON DELETE CASCADE,
    error_code       TEXT NOT NULL DEFAULT '',
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at       TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_oauth_flows_expires ON oauth_flows (expires_at);
```

`userCols` расширяется: `email` (`COALESCE(email,'')`), `has_password` (`password_hash IS NOT NULL`),
`location_set` (`latitude IS NOT NULL`), `oauth_providers` (подзапрос `array_agg(provider ORDER BY provider)` из `user_oauth`),
а `latitude`/`longitude` читаются как `COALESCE(latitude,0)`/`COALESCE(longitude,0)` (в model — по-прежнему `float64`).
Существующие пользователи: `location_set=true`, `has_password=false`, `email` пуст.

## 4. Auth-эндпоинты

### 4.1 `GET /api/v1/auth/providers` (публичный)
```json
{"providers":[
  {"id":"yandex","label":"Yandex","enabled":true},
  {"id":"vk","label":"VK ID","enabled":false},
  {"id":"google","label":"Google","enabled":false}
]}
```
Порядок фиксирован: yandex, vk, google. `enabled=true` только если заданы client_id и client_secret (для VK достаточно client_id; secret опционален).

### 4.2 `POST /api/v1/auth/register`
Тело: `{"email":"ivan@example.com","password":"secret123","name":"Иван","locale":"ru","latitude":55.75,"longitude":37.62,"birth_date":"1990-01-01"}`
(все поля кроме email/password опциональны; latitude и longitude — только парой).
Валидация:
- `email_invalid` 400 — пустой/невалидный/длиннее 254;
- `password_too_short` 400 — меньше 8 символов (в байтах/рунах — считаем длину строки в байтах UTF-8);
- `password_too_long` 400 — больше 72 байт (лимит bcrypt);
- `email_taken` 409 — email уже занят (учитывать гонку: unique violation → email_taken);
- `invalid_coords` 400 — координаты вне диапазона или задана только одна;
- `birth_date_invalid` 400 — как в legacy createUser.
Успех: `201` — объект пользователя (раздел 2) **с `api_token`**. `location_set` = были ли координаты. `timezone` из координат или `UTC`. `locale` из запроса или `Accept-Language`, нормализуется (`i18n.Get`). `sun_sign` вычисляется из `birth_date`.
Пароль хешируется bcrypt (cost 10).

### 4.3 `POST /api/v1/auth/login`
Тело: `{"email":"...","password":"..."}`.
Успех: `200` — объект пользователя с `api_token` (тот же, что для сессии). Ошибка: `401 invalid_credentials` (одинаково для несуществующего email и неверного пароля; для несуществующего email всё равно выполнять bcrypt-сравнение с фиктивным хешем). Пользователь без пароля (только OAuth) → тоже `401 invalid_credentials`.

### 4.4 OAuth (Yandex, VK ID, Google) — flow с опросом (работает на web/desktop/mobile без deep-link)

1. `POST /api/v1/auth/oauth/{provider}/start`
   Тело (опционально): `{"mode":"login","locale":"ru"}`. `mode` по умолчанию `login`.
   - `mode=link`: требуется действующий Bearer-токен пользователя (`authUser`-подобная проверка; нет/неверен → `401 auth_required`). Привязка идёт к владельцу токена. Лимит: 5 активных flow на пользователя? не обязательно.
   - Неизвестный provider → `400 oauth_provider_unknown`; выключенный → `400 oauth_provider_disabled`.
   - Сервер создаёт state (32+ случайных символа hex/base64url), poll_token (32 случайных байта hex, в БД хранится только SHA-256), code_verifier (PKCE, 43–128 символов, для VK), пишет flow с `expires_at = now()+10min`, удаляя попутно просроченные.
   - Ответ `200`: `{"provider":"yandex","auth_url":"https://...","poll_token":"...","expires_in":600}`.
   - `auth_url` — URL авторизации провайдера с `redirect_uri = {PSP_PUBLIC_URL}/api/v1/auth/oauth/{provider}/callback`, `state`.
2. Клиент открывает `auth_url` в системном браузере (вкладке) и опрашивает poll.
3. `GET /api/v1/auth/oauth/{provider}/callback?code=...&state=...[&device_id=...]` (публичный, браузер)
   - Находит flow по `state`. Неизвестный/просроченный state → HTML-страница ошибки (400).
   - Если пришёл `error` (пользователь отказал) → flow `status=error, error_code=oauth_denied`, HTML-страница ошибки.
   - Обмен `code` на токен и получение профиля (HTTP-клиент с таймаутом `cfg.HTTPTimeout`, ~15 с). Ошибки сети/провайдера → flow `error_code=oauth_exchange_failed`/`oauth_profile_failed`.
   - Определение пользователя:
     - есть `user_oauth(provider, provider_user_id)` → этот пользователь;
     - иначе `mode=link`: привязать к `link_user_id` (если у пользователя уже есть этот provider — `oauth_already_linked`; если provider-аккаунт уже привязан к другому — `oauth_already_linked`);
     - иначе `login`: если у провайдера есть email и он совпадает с `users.email` (без учёта регистра) — привязать provider к этому пользователю и войти в него (авто-линковка по email провайдера); иначе создать нового пользователя: `email`, `name` (см. раздел 2), `locale` = locale из flow (иначе `Accept-Language`), локация не задана, пароль не задан; вставить `user_oauth`.
   - Flow → `status=authorized, result_user_id=<id>`.
   - Ответ: HTML `text/html; charset=utf-8`, 200 (или 400 при ошибке state/flow), страница на языке flow (`ru`/`en`), мобильно-дружелюбная, без внешних ресурсов/скриптов: успех — «Вход выполнен. Вернитесь в приложение.» / «Signed in. Return to the app.», ошибка — «Не удалось войти. Вернитесь в приложение и попробуйте снова.» / «Sign-in failed. Return to the app and try again.». Дополнительно можно показать код ошибки мелким текстом.
4. `POST /api/v1/auth/oauth/poll`
   Тело: `{"poll_token":"..."}`.
   - flow не найден → `404 oauth_flow_not_found`; истёк → `410 oauth_expired` (и удалить/пометить).
   - `pending` → `202 {"status":"pending"}`.
   - `authorized` → `200` — объект пользователя (раздел 2) **с `api_token`** + дополнительно `"status":"authorized"` (верхнеуровневое поле; клиент парсит как user + api_token).
   - `error` → `400` с конвертом ошибки (`oauth_denied`, `oauth_already_linked`, `oauth_exchange_failed`, `oauth_profile_failed`, …).
   - Flow остаётся доступным для повторного poll до истечения TTL (идемпотентно).

### 4.5 Управление способами входа (защищённые, требуют Bearer владельца)
- `POST /api/v1/users/{id}/password`
  Тело: `{"current_password":"...","new_password":"..."}`.
  - Если `has_password=true`: `current_password` обязателен и должен совпадать, иначе `400 invalid_current_password` (не 401!).
  - Если `has_password=false` (OAuth-пользователь): `current_password` игнорируется/может отсутствовать — задаёт пароль.
  - Валидация `new_password`: `password_required` (пусто), `password_too_short`, `password_too_long`.
  - Ответ `200` — пользователь (без токена), `has_password=true`.
- `POST /api/v1/users/{id}/oauth/{provider}/unlink`
  - Провайдер не привязан → `404 oauth_not_linked`; неизвестный provider → `400 oauth_provider_unknown`.
  - Если после отвязки у пользователя не останется ни одного способа входа (нет пароля и это последний провайдер) → `400 oauth_unlink_last_method`.
  - Ответ `200` — пользователь (без токена).
- `GET /api/v1/users/{id}` уже отдаёт `email`, `has_password`, `oauth_providers` — этого достаточно для UI настроек.

## 5. Конфигурация (env, префикс PSP_)

- `PSP_PUBLIC_URL` — публичный адрес backend для redirect_uri, по умолчанию `https://psp.fq3.ru` (без хвостового `/`).
- `PSP_YANDEX_CLIENT_ID`, `PSP_YANDEX_CLIENT_SECRET`
- `PSP_VK_CLIENT_ID`, `PSP_VK_CLIENT_SECRET` (secret опционален; если задан — передаётся в обмене)
- `PSP_GOOGLE_CLIENT_ID`, `PSP_GOOGLE_CLIENT_SECRET`
Провайдер включён, если заданы id и secret (VK: достаточно id). Добавить в `.env.example`, `deploy/.env.example`, README; при старте логировать, какие провайдеры включены.

Redirect URI, которые нужно зарегистрировать у провайдеров:
`{PSP_PUBLIC_URL}/api/v1/auth/oauth/yandex/callback`, `.../vk/callback`, `.../google/callback`.

## 6. Провайдеры (детали протокола)

### Yandex ID
- Authorize: `https://oauth.yandex.ru/authorize?response_type=code&client_id={id}&redirect_uri={uri}&state={state}`
- Token: `POST https://oauth.yandex.ru/token`, `application/x-www-form-urlencoded`: `grant_type=authorization_code`, `code`, `client_id`, `client_secret`, `redirect_uri`. Ответ: `access_token`.
- Profile: `GET https://login.yandex.ru/info?format=json`, заголовок `Authorization: OAuth {access_token}`.
  Поля: `id` (строка/число → строкой), `login`, `default_email` (fallback `emails[0]`), `real_name`/`display_name`, `first_name`, `last_name`, `birthday` (если YYYY-MM-DD — можно брать).
- Callback params: `code`, `state`.

### VK ID (id.vk.ru)
- Authorize: `https://id.vk.ru/authorize?response_type=code&client_id={id}&redirect_uri={uri}&state={state}&code_challenge={BASE64URL(SHA256(code_verifier)) без padding}&code_challenge_method=S256&scope=email&lang_id={0|3}` (0 — рус, 3 — англ; можно не передавать).
- Callback params: `code`, `state`, `device_id` (обязателен для обмена).
- Token: `POST https://id.vk.ru/oauth2/auth`, form: `grant_type=authorization_code`, `code`, `code_verifier`, `client_id`, `device_id`, `redirect_uri`, `state` (+ `client_secret`, если задан). Ответ: `access_token`, `user_id`, `state` (проверить state).
- Profile: `POST https://id.vk.ru/oauth2/user_info`, form: `access_token`, `client_id`. Ответ: `{"user":{"user_id":"...","first_name":"...","last_name":"...","email":"...","birthday":"DD.MM.YYYY",...}}`. Email может отсутствовать.
- `state` — случайная строка `[A-Za-z0-9_-]{32,}`; `code_verifier` `[A-Za-z0-9_-]{43,128}`.

### Google
- Authorize: `https://accounts.google.com/o/oauth2/v2/auth?response_type=code&client_id={id}&redirect_uri={uri}&scope=openid%20email%20profile&state={state}&prompt=select_account&access_type=online`
- Token: `POST https://oauth2.googleapis.com/token`, form: `grant_type=authorization_code`, `code`, `client_id`, `client_secret`, `redirect_uri`.
- Profile: `GET https://openidconnect.googleapis.com/v1/userinfo`, `Authorization: Bearer {token}`: `sub`, `email`, `email_verified`, `name`, `given_name`, `family_name`, `picture`.
- Callback params: `code`, `state`.

Провайдеры должны позволять подмену endpoint'ов в тестах (httptest) — например, конструктор принимает базовые URL или `ProviderConfig`.

## 7. Коды ошибок (добавить в i18n en/ru)

`email_invalid`, `password_too_short`, `password_too_long`, `password_required`, `email_taken`, `invalid_credentials`,
`invalid_current_password`, `oauth_provider_unknown`, `oauth_provider_disabled`, `oauth_flow_not_found`, `oauth_expired`,
`oauth_state_invalid`, `oauth_denied`, `oauth_exchange_failed`, `oauth_profile_failed`, `oauth_already_linked`,
`oauth_not_linked`, `oauth_unlink_last_method`, `location_required`.

## 8. Flutter-клиент (UX)

- Онбординг: welcome → «Войти» / «Создать аккаунт» → экран входа/регистрации.
  - Вход: email + пароль, кнопки OAuth только для `enabled`-провайдеров из `/auth/providers`, ссылка «Войти по API-токену» (сохранить legacy-форму ID+токен).
  - Регистрация: email + пароль (+ имя опционально), кнопки OAuth; после успеха — если `location_set=false`, шаг выбора локации (переиспользовать UI из register wizard) → `PATCH /users/{id}` с координатами; можно «Позже».
  - OAuth-поток: `start` → открыть `auth_url` в системном браузере (url_launcher, `LaunchMode.externalApplication`) → опрос `poll` каждые ~2 с (таймаут ~5 мин, кнопка отмены) → `authorized` → сохранить сессию как при регистрации; `error` → понятное сообщение.
  - Пользователь без локации: `AppController.loadAll` не должен валиться; экраны Today/Personal показывают карточку-приглашение указать локацию (кнопка ведёт в настройки локации / шаг локации).
- Настройки: новый раздел «Аккаунт» — email, смена/установка пароля, привязанные провайдеры с кнопками «Привязать»/«Отвязать»; выход остаётся в «Опасной зоне». Существующий раздел API-токена сохраняется.
- Все строки — в `l10n` (en/ru) и `fallback_catalog`; ошибки по кодам из раздела 7.
