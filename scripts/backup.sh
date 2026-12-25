#!/usr/bin/env bash
# Бэкап PostgreSQL для Personal Status Predictor.
# Запуск: bash scripts/backup.sh [--compose] [env-файл]
# Cron-пример (ежедневно в 4:00):
#   0 4 * * * cd /opt/psp && bash scripts/backup.sh >> /var/log/psp-backup.log 2>&1
set -euo pipefail
umask 077

COMPOSE=false
if [[ "${1:-}" == "--compose" ]]; then
  COMPOSE=true
  shift
fi
ENV_FILE="${1:-.env}"

if [[ "$COMPOSE" == false && -f "$ENV_FILE" ]]; then
  # shellcheck disable=SC1090
  set -a; . "$ENV_FILE"; set +a
fi

BACKUP_DIR="${PSP_BACKUP_DIR:-./backups}"
KEEP_DAYS="${PSP_BACKUP_KEEP_DAYS:-30}"
DB_URL="${PSP_DB_URL:-postgres://psp:psp@localhost:5432/psp?sslmode=disable}"

mkdir -p "$BACKUP_DIR"
STAMP="$(date +%Y%m%d-%H%M%S)"
OUT="$BACKUP_DIR/psp-$STAMP.dump"
TEMP_OUT="$(mktemp "$BACKUP_DIR/.psp-$STAMP.XXXXXX")"
trap 'rm -f -- "$TEMP_OUT"' EXIT

echo "[$(date -Is)] pg_dump -> $OUT"
if [[ "$COMPOSE" == true ]]; then
  compose=(docker compose)
  if [[ -f "$ENV_FILE" ]]; then
    compose+=(--env-file "$ENV_FILE")
  fi
  "${compose[@]}" exec -T --interactive=false db pg_dump -U psp -d psp -Fc > "$TEMP_OUT"
else
  pg_dump "$DB_URL" -Fc -f "$TEMP_OUT"
fi
mv -- "$TEMP_OUT" "$OUT"
echo "[$(date -Is)] done: $(du -h "$OUT" | cut -f1)"

# ротация
find "$BACKUP_DIR" -name 'psp-*.dump' -mtime "+$KEEP_DAYS" -delete
echo "[$(date -Is)] rotated (keep $KEEP_DAYS days)"
