#!/usr/bin/env bash
# Backs up the Bonusly database into BACKUP_DIR and keeps KEEP_DAYS of history.
# Meant for cron:  15 3 * * * /opt/bonusly/deploy/backup.sh
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

BACKUP_DIR="${BACKUP_DIR:-/var/backups/bonusly}"
KEEP_DAYS="${KEEP_DAYS:-14}"
COMPOSE=(docker compose -f deploy/docker-compose.yml)

mkdir -p "$BACKUP_DIR"
FILE="$BACKUP_DIR/bonusly_$(date +%Y-%m-%d_%H-%M).sql.gz"

"${COMPOSE[@]}" exec -T postgres \
  pg_dump -U bonusly --no-owner --no-privileges bonusly | gzip -9 > "$FILE.tmp"

if [ ! -s "$FILE.tmp" ]; then
  echo "backup failed: the dump is empty" >&2
  rm -f "$FILE.tmp"
  exit 1
fi
mv "$FILE.tmp" "$FILE"
find "$BACKUP_DIR" -name 'bonusly_*.sql.gz' -mtime +"$KEEP_DAYS" -delete

echo "backup written: $FILE ($(du -h "$FILE" | cut -f1))"
