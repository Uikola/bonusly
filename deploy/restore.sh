#!/usr/bin/env bash
# Restores the Bonusly database from a backup made by backup.sh.
# DANGER: replaces everything in the database. Asks for confirmation
# unless the second argument is --yes.
#
#   deploy/restore.sh /var/backups/bonusly/bonusly_2026-12-14_03-15.sql.gz [--yes]
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

FILE="${1:-}"
MODE="${2:-}"
if [ -z "$FILE" ] || [ ! -f "$FILE" ]; then
  echo "usage: $0 <backup.sql.gz> [--yes]" >&2
  exit 2
fi
if [ "$MODE" != "--yes" ]; then
  read -r -p "Restore $FILE over the current database? All data will be replaced. Type 'yes': " answer
  [ "$answer" = "yes" ] || exit 1
fi

COMPOSE=(docker compose -f deploy/docker-compose.yml)
"${COMPOSE[@]}" stop app

"${COMPOSE[@]}" exec -T postgres psql -U bonusly -d postgres -v ON_ERROR_STOP=1 -q \
  -c "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = 'bonusly' AND pid <> pg_backend_pid();" \
  -c "DROP DATABASE IF EXISTS bonusly;" \
  -c "CREATE DATABASE bonusly OWNER bonusly;"
gunzip -c "$FILE" | "${COMPOSE[@]}" exec -T postgres psql -U bonusly -d bonusly -v ON_ERROR_STOP=1 -q

"${COMPOSE[@]}" up -d app
echo "restored from $FILE"
