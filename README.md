# Bonusly

Платформа лояльности на Telegram-ботах: мастер-бот создаёт заведениям
собственные боты с программой лояльности (баллы за визиты + магазин наград).

## Как это устроено

| Сущность      | Что делает                                                                        |
|---------------|-----------------------------------------------------------------------------------|
| Мастер-бот    | Онбординг владельцев: оферта → токен из BotFather → название → первые награды; `/pay` |
| Боты заведений | Чат клиента: карта с QR, каталог, покупка наград; команды сотрудника: скан, `/add`, `/redeem`, `/join` |
| Mini App      | Панель владельца (каталог, сотрудники, статистика, подписка) и сканер сотрудника — `/panel` в боте заведения |

Клиент показывает QR сотруднику, сотрудник сканирует его камерой телефона —
балл начисляется сам. Подписка: 14 дней триала, затем 990 ₽ в месяц за бот.

## Стек

Go 1.27 · telebot v3 · chi · pgx v5 + sqlc · goose · AES-GCM · Vue 3 (Mini App, без сборки)

## Быстрый старт

```bash
cp .env.example .env          # заполни MASTER_BOT_TOKEN и остальные значения
make key                      # сгенерируй TOKEN_ENC_KEY и вставь в .env
make vendor                   # скачай библиотеки фронта (один раз, нужна сеть)
docker compose -f deploy/docker-compose.yml up -d postgres  # только БД
make run
```

Healthcheck: `curl http://localhost:8080/healthz`

Telegram не доставит вебхуки на localhost. Локально обновления перекачивает
`tgdev relay`: он читает `getUpdates` и POST-ит их в локальный вебхук, а
ответы бота приходят в твой настоящий Telegram.

```bash
go run ./cmd/tgdev relay -skip-old                      # мастер-бот
go run ./cmd/tgdev delete-webhook -tenant 1             # перед relay бота заведения
go run ./cmd/tgdev relay -tenant 1 -skip-old            # бот заведения
go run ./cmd/tgdev -h
```

Подробный протокол ручной проверки: [docs/tasks/README.md](docs/tasks/README.md).

## Разработка

```bash
make build              # бинарник в ./bin
make test               # юнит-тесты с race detector, без сети и БД
make test-integration   # + интеграционные и сквозной сценарий (нужен локальный Postgres)
make sqlc               # перегенерировать internal/db/gen после правки queries
make vet
```

Интеграционные тесты создают отдельную базу на каждый пакет
(`bonusly_test_<пакет>`) из `TEST_DATABASE_URL`. Сквозной сценарий
(`internal/e2e`) поднимает всё приложение целиком и проходит путь от
онбординга до биллинга против встроенного фейкового Telegram Bot API.

## Переменные окружения

Все — в [.env.example](.env.example). Ключевые:

| Переменная            | Назначение                                                          |
|-----------------------|---------------------------------------------------------------------|
| `MASTER_BOT_TOKEN`    | токен мастер-бота                                                   |
| `TOKEN_ENC_KEY`       | 32-байтовый hex-ключ шифрования токенов ботов (`make key`)          |
| `WEBHOOK_BASE_URL`    | публичный адрес приложения, по нему ходят вебхуки и открывается Mini App |
| `TG_PROXY`            | SOCKS5 для вызовов Telegram API (из РФ они замедлены), только поверх туннеля |
| `TG_API_URL`          | свой Bot API server или тестовый двойник (необязательно)            |
| `PLATFORM_ADMIN_TG_ID`| твой Telegram id: заявки на оплату, команды `/tenants`, `/activate`, `/suspend` |
| `PAYMENT_DETAILS`     | реквизиты для `/pay`                                                |
| `TRIAL_DAYS`, `BILLING_INTERVAL`, `DATA_DIR`, `INITDATA_MAX_AGE` | тонкая настройка |

Токены ботов хранятся зашифрованными и не попадают в логи.

## Деплой

Продакшн — Docker Compose + Caddy на VPS в РФ, SOCKS5 для Telegram API поверх
WireGuard, бэкапы и healthcheck по cron: [docs/05-deploy.md](docs/05-deploy.md).

Архитектура и продуктовые решения: [docs/](docs/)
Задачи, статус и протокол ручного тестирования: [docs/tasks/](docs/tasks/)
