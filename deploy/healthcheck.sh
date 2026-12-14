#!/usr/bin/env bash
# Checks the public health endpoints and messages the operator through the
# master bot when the service is down, then once more when it recovers.
# While it is down, the alert repeats at most once per ALERT_EVERY seconds.
# Meant for cron:  */5 * * * * /opt/bonusly/deploy/healthcheck.sh
#
# Required environment (read from the repository .env unless set already):
#   HEALTHCHECK_URL      public base URL, e.g. https://bonusly.example.com
#   MASTER_BOT_TOKEN     the master bot token
#   PLATFORM_ADMIN_TG_ID Telegram id of the operator
# Optional: TG_PROXY (socks5://…), STATE_FILE, ALERT_EVERY
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
# shellcheck disable=SC1091
[ -f .env ] && { set -a; . ./.env; set +a; }

: "${MASTER_BOT_TOKEN:?MASTER_BOT_TOKEN is required}"
: "${PLATFORM_ADMIN_TG_ID:?PLATFORM_ADMIN_TG_ID is required}"
HEALTHCHECK_URL="${HEALTHCHECK_URL:-$WEBHOOK_BASE_URL}"
: "${HEALTHCHECK_URL:?set HEALTHCHECK_URL or WEBHOOK_BASE_URL}"
HEALTHCHECK_URL="${HEALTHCHECK_URL%/}"

STATE_FILE="${STATE_FILE:-/var/lib/bonusly/health.state}"
ALERT_EVERY="${ALERT_EVERY:-3600}"

CURL=(curl -sS --max-time 20)
[ -n "${TG_PROXY:-}" ] && CURL+=(--proxy "$TG_PROXY")

# alert sends one plain-text line to the operator; secrets never get printed.
alert() {
  local payload
  payload="$(printf '{"chat_id":%s,"text":"%s"}' "$PLATFORM_ADMIN_TG_ID" "$1")"
  "${CURL[@]}" -fsS -X POST "https://api.telegram.org/bot${MASTER_BOT_TOKEN}/sendMessage" \
    -H 'Content-Type: application/json' -d "$payload" >/dev/null
}

failed=""
for path in /healthz /readyz; do
  "${CURL[@]}" -fsS "$HEALTHCHECK_URL$path" >/dev/null || failed="$failed $path"
done

mkdir -p "$(dirname "$STATE_FILE")"
last=0
[ -f "$STATE_FILE" ] && last="$(tr -dc '0-9' < "$STATE_FILE" || true)"
now=$(date +%s)

if [ -n "$failed" ]; then
  if [ -z "$last" ] || [ "$last" = "0" ] || [ $((now - last)) -ge "$ALERT_EVERY" ]; then
    alert "Bonusly: сервис недоступен (не отвечает:$failed). $HEALTHCHECK_URL"
    echo "$now" > "$STATE_FILE"
  fi
  exit 1
fi

if [ -n "$last" ] && [ "$last" != "0" ]; then
  alert "Bonusly: сервис восстановился. $HEALTHCHECK_URL"
fi
echo 0 > "$STATE_FILE"
