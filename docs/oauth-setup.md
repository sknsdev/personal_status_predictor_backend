# Как включить OAuth-вход (Yandex ID, VK ID, Google)

Backend и клиент поддерживают OAuth через `Yandex ID`, `VK ID` и `Google`. Провайдер включается,
только когда в `.env` заданы его `CLIENT_ID`/`CLIENT_SECRET`; до этого кнопка провайдера
на экране входа не показывается (но `GET /api/v1/auth/providers` отдаёт его с `enabled:false`).

Единый redirect URI для всех провайдеров (подставьте свой `PSP_PUBLIC_URL`):

```
https://psp.fq3.ru/api/v1/auth/oauth/yandex/callback
https://psp.fq3.ru/api/v1/auth/oauth/vk/callback
https://psp.fq3.ru/api/v1/auth/oauth/google/callback
```

После добавления ключей в `~/psp/.env` на сервере:

```bash
cd ~/psp && docker compose up -d server
curl -s https://psp.fq3.ru/api/v1/auth/providers
```

В ответе у нужного провайдера должно быть `"enabled":true`.

## Yandex ID

1. Откройте https://oauth.yandex.ru/client/new (или «Яндекс OAuth» → «Создать приложение»).
2. Платформа: **Веб-сервисы**. Redirect URI: `https://psp.fq3.ru/api/v1/auth/oauth/yandex/callback`.
3. Доступы (права): **«Доступ к email»** (`login:email`) и **«Доступ к логину, имени и фамилии»** (`login:info`)
   — без них профиль не вернёт email/имя.
4. Скопируйте **ClientID** и **Client secret** в `.env`:
   ```
   PSP_YANDEX_CLIENT_ID=...
   PSP_YANDEX_CLIENT_SECRET=...
   ```
   (на сервере `~/psp/.env`; локально — `deploy/.env`).

## VK ID

1. Откройте https://id.vk.ru/ (кабинет VK ID) → «Создать приложение» → тип **Веб**.
2. Redirect URI: `https://psp.fq3.ru/api/v1/auth/oauth/vk/callback`.
3. В `.env`:
   ```
   PSP_VK_CLIENT_ID=...
   PSP_VK_CLIENT_SECRET=...   # необязательно, но VK может выдать; если есть — укажите
   ```
4. VK ID использует PKCE (`S256`) и `device_id` из callback — backend уже это поддерживает.

## Google

1. Google Cloud Console → APIs & Services → **OAuth consent screen** (тип External, заполните
   название приложения, email поддержки, домен; в тестовом режиме добавьте тестовых пользователей).
2. Credentials → **Create credentials → OAuth client ID → Web application**.
   Authorized redirect URI: `https://psp.fq3.ru/api/v1/auth/oauth/google/callback`.
3. В `.env`:
   ```
   PSP_GOOGLE_CLIENT_ID=...
   PSP_GOOGLE_CLIENT_SECRET=...
   ```

## Проверка живьём

1. В приложении: экран входа → кнопка провайдера → откроется системный браузер с согласием.
2. После согласия браузер покажет страницу «Вход выполнен. Вернитесь в приложение.»
   (или «Не удалось войти…» с кодом ошибки).
3. Клиент опрашивает `POST /api/v1/auth/oauth/poll` и при статусе `authorized` сохраняет сессию.
4. Новый OAuth-пользователь создаётся без локации (`location_set=false`): клиент предложит указать
   локацию; пока она не задана, погодные экраны показывают приглашение, а API для координат
   возвращает `400 location_required`.

Если нужно проверить backend вручную без приложения:

```bash
# 1) start — возьмите auth_url и poll_token
curl -s -X POST https://psp.fq3.ru/api/v1/auth/oauth/yandex/start \
  -H 'Content-Type: application/json' -d '{"locale":"ru"}'
# 2) откройте auth_url в браузере, войдите, дождитесь страницы «Вход выполнен»
# 3) опросите poll (пока status=pending — 202; после согласия — 200 с api_token)
curl -s -i -X POST https://psp.fq3.ru/api/v1/auth/oauth/poll \
  -H 'Content-Type: application/json' -d '{"poll_token":"..."}'
```

## Безопасность

- `state` одноразовый, живёт 10 минут; `poll_token` хранится в БД только как SHA-256.
- `code_verifier` для VK ID хранится в flow и не покидает сервер.
- Пароли — bcrypt (cost 10), минимум 8 и максимум 72 байта.
- Авто-привязка OAuth-провайдера к существующему аккаунту идёт по email профиля
  (Google — только при `email_verified=true`). Если у пользователя email не подтверждён
  провайдером, создаётся отдельный аккаунт.
- Отвязать последний способ входа нельзя (`oauth_unlink_last_method`).
