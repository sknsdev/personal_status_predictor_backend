#!/usr/bin/env bash
# Автоматический деплой полного стека PSP (db + server + admin + bot) на
# чистый сервер Ubuntu/Debian. Запускать под root (или sudo).
#
# Перед запуском создайте ~/psp/.env по шаблону deploy/.env.example
# (или скопируйте готовый продакшн-.env — см. README.md, раздел «Установка»).
#
# Повторный запуск безопасен: репозитории обновляются (git pull),
# .env не перезаписывается, стек пересобирается только при изменениях.

set -euo pipefail

PSP_DIR="${PSP_DIR:-$HOME/psp}"
REPO_BASE="https://github.com/sknsdev"

# 1. Docker (если ещё не установлен)
if ! command -v docker >/dev/null 2>&1; then
  echo "==> Установка Docker..."
  curl -fsSL https://get.docker.com | sh
fi
if ! docker compose version >/dev/null 2>&1; then
  echo "ОШИБКА: docker compose недоступен (нужен Docker 23+ / compose v2)." >&2
  exit 1
fi

# 2. Каталог стека и репозитории
mkdir -p "$PSP_DIR"
cd "$PSP_DIR"

clone_or_pull() { # $1=url $2=dir
  if [ -d "$2/.git" ]; then
    echo "==> git pull $2"
    git -C "$2" pull --ff-only
  else
    echo "==> git clone $2"
    git clone "$1" "$2"
  fi
}

clone_or_pull "$REPO_BASE/personal_status_predictor_backend.git"          personal_status_predictor
clone_or_pull "$REPO_BASE/personal_status_predictor_admin.git"            personal_status_predictor_admin
clone_or_pull "$REPO_BASE/personal_status_predictor_telegram.git"         personal_status_predictor_telegram

# 3. Стек и секреты
cp personal_status_predictor/deploy/docker-compose.yml .
if [ ! -f .env ]; then
  cp personal_status_predictor/deploy/.env.example .env
  echo "ОШИБКА: $PSP_DIR/.env только что создан из шаблона и пуст." >&2
  echo "Заполните секреты (nano $PSP_DIR/.env) и запустите скрипт снова." >&2
  exit 1
fi

# 4. Сборка и запуск
echo "==> docker compose up -d --build (первая сборка ~2-4 мин на 1 vCPU)"
docker compose up -d --build

# 5. Фаервол (не страшно, если ufw нет)
ufw allow 8081/tcp >/dev/null 2>&1 || true

# 6. Проверка
echo "==> Статус контейнеров:"
docker compose ps
echo
echo "==> Ждём healthz бэкенда (до ~60 с)..."
for i in $(seq 1 30); do
  if [ "$(docker inspect -f '{{.State.Health.Status}}' psp-server 2>/dev/null)" = "healthy" ]; then
    echo "OK: psp-server healthy"
    break
  fi
  sleep 2
done
docker compose logs --tail=5 server || true
docker compose logs --tail=5 bot    || true

echo
echo "ГОТОВО. Админка: https://adminpsp.fq3.ru (резерв: http://<IP-сервера>:8081), backend: https://psp.fq3.ru."
echo "Логи: docker compose logs -f <db|server|admin|bot> (в каталоге $PSP_DIR)"
