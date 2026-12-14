# Bonusly

Платформа лояльности на Telegram-ботах: мастер-бот создаёт заведениям
собственные боты с программой лояльности (баллы за визиты + магазин наград).

## Стек

Go 1.27 · telebot v3 · chi · pgx v5 + sqlc · goose · AES-GCM · Vue 3 (Mini App, CDN)

## Быстрый старт

```bash
cp .env.example .env          # заполни MASTER_BOT_TOKEN и остальные значения
make key                      # сгенерируй TOKEN_ENC_KEY и вставь в .env
docker compose -f deploy/docker-compose.yml up -d postgres  # только БД
make run
```

Healthcheck: `curl http://localhost:8080/healthz`

## Разработка

```bash
make sqlc   # перегенерировать код БД после правки internal/db/queries
make test   # тесты с race detector
make vet    # go vet
```

Архитектура и продуктовые решения: [docs/](docs/)
Задачи до завершения MVP и протокол ручного тестирования: [docs/tasks/](docs/tasks/)

## Деплой

Продакшн — Docker Compose + Caddy на VPS в РФ, SOCKS5 для Telegram API поверх
WireGuard, бэкапы и healthcheck по cron: [docs/05-deploy.md](docs/05-deploy.md).

Перед первым запуском Mini App скачай библиотеки фронта (нужна сеть):

```bash
make vendor
```
