# Деплой полного стека PSP (Docker)

## Раскладка

```
~/psp/
  docker-compose.yml            # deploy/docker-compose.yml из репо бэкенда
  .env                          # секреты (из deploy/.env.example)
  personal_status_predictor/          # клон ..._backend.git
  personal_status_predictor_admin/    # клон ..._admin.git
  personal_status_predictor_telegram/ # клон ..._telegram.git
```

Публичные адреса (HTTPS-реверс-прокси перед стеком):

- backend API — `https://psp.fq3.ru` (→ `server:8080`);
- админка — `https://adminpsp.fq3.ru` (→ `admin:8081`, вход по паролю;
  за реверс-прокси cookie получает `Secure` автоматически).

В compose наружу проброшена **только админка :8081**. Бэкенд (`:8080`) и
PostgreSQL (`:5432`) не публикуются: бот и админка ходят в бэкенд по
внутренней сети compose (`http://server:8080`).

## Установка (Ubuntu/Debian)

```bash
# 1. Docker (если ещё нет)
curl -fsSL https://get.docker.com | sh

# 2. Каталог стека и репозитории
mkdir -p ~/psp && cd ~/psp
git clone https://github.com/sknsdev/personal_status_predictor_backend.git personal_status_predictor
git clone https://github.com/sknsdev/personal_status_predictor_admin.git    personal_status_predictor_admin
git clone https://github.com/sknsdev/personal_status_predictor_telegram.git personal_status_predictor_telegram

# 3. Стек и секреты
cp personal_status_predictor/deploy/docker-compose.yml .
cp personal_status_predictor/deploy/.env.example .env
nano .env   # POSTGRES_PASSWORD, PSP_ADMIN_TOKEN, PSP_ADMIN_PASSWORD, PSP_BOT_TOKEN, ключи FIRMS/OpenAQ

# 4. Сборка и запуск (образы соберутся на сервере, ~2–4 мин на 1 vCPU)
docker compose up -d --build
```

## Проверка

```bash
docker compose ps                 # все healthy/running
docker compose logs -f server     # «listening :8080», кэши прогреты
docker compose logs -f bot        # «authorized as @..._bot»
curl -s http://localhost:8081/    # 303 на /login — админка жива
curl -s https://psp.fq3.ru/healthz  # {"status":"ok"} — публичный backend жив
```

Панель: `https://adminpsp.fq3.ru` → вход по `PSP_ADMIN_PASSWORD`. Backend для
клиентов и бота: `https://psp.fq3.ru` (только HTTPS). Прямой доступ по IP
`http://31.76.57.13:8081` остаётся резервным (только HTTP; порт 8081 должен
быть открыт: `ufw allow 8081/tcp`).

## Обновление

```bash
cd ~/psp
for d in personal_status_predictor personal_status_predictor_admin personal_status_predictor_telegram; do
  (cd $d && git pull)
done
docker compose up -d --build
```

## Эксплуатация

- `restart: unless-stopped` — всё поднимается само после ребута сервера
  (убедитесь, что демон Docker включен в systemd: он включён по умолчанию).
- Логи: `docker compose logs -f <db|server|admin|bot>`
- Из каталога стека запустите `bash personal_status_predictor/scripts/backup.sh --compose`. Скрипт пишет архивы `pg_dump -Fc` в `./backups` и хранит их 30 дней по умолчанию. Каталог и срок можно задать переменными `PSP_BACKUP_DIR` и `PSP_BACKUP_KEEP_DAYS`.
- Состояние бота (привязки чатов) — в volume `psp_botstate`.
- Ресурсы: ~250–350 МБ RAM на весь стек, образы по 15–30 МБ.
