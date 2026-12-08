#!/usr/bin/env bash
# Бэкап PostgreSQL для Personal Status Predictor.
# Запуск: ./scripts/backup.sh [файл-конфиг env]  (по умолчанию .env)
# Cron-пример (ежедневно в 4:00):
#   0 4 * * * cd /opt/psp && ./scripts/backup.sh >> /var/log/psp-backup.log 2>&1
set -euo pipefail

ENV_FILE="${1:-.env}"
BACKUP_DIR="${PSP_BACKUP_DIR:-./backups}"
KEEP_DAYS="${PSP_BACKUP_KEEP_DAYS:-30}"

# креды по умолчанию — как в docker-compose
DB_URL="${PSP_DB_URL:-postgres://psp:psp@localhost:5432/psp?sslmode=disable}"

# .env может переопределить PSP_DB_URL
if [ -f "$ENV_FILE" ]; then
  # shellcheck disable=SC1090
  set -a; . "$ENV_FILE"; set +a
fi

mkdir -p "$BACKUP_DIR"
STAMP="$(date +%Y%m%d-%H%M%S)"
OUT="$BACKUP_DIR/psp-$STAMP.dump"

echo "[$(date -Is)] pg_dump -> $OUT"
pg_dump "$PSP_DB_URL" -Fc -f "$OUT"
echo "[$(date -Is)] done: $(du -h "$OUT" | cut -f1)"

# ротация
find "$BACKUP_DIR" -name 'psp-*.dump' -mtime "+$KEEP_DAYS" -delete
echo "[$(date -Is)] rotated (keep $KEEP_DAYS days)"
