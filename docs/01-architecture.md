# Архитектура Bonusly

## Стек

| Слой                | Выбор                                                                 |
|---------------------|-----------------------------------------------------------------------|
| Язык                | Go 1.27                                                               |
| Боты                | [telebot v3](https://github.com/tucnak/telebot)                       |
| HTTP-роутер         | chi (вебхуки + REST API + статика Mini App)                            |
| БД                  | PostgreSQL 16                                                         |
| Драйвер/запросы     | pgx v5 + sqlc (типизированные запросы)                                |
| Миграции            | goose (применяются при старте)                                        |
| Шифрование токенов  | AES-256-GCM (stdlib `crypto/aes`)                                     |
| Исходящие к TG API  | `http.Transport` + `golang.org/x/net/proxy` (SOCKS5)                  |
| Mini App            | Vue 3 + telegram-web-app.js + html5-qrcode; библиотеки вшиты в бинарник (`make vendor`), без сборки. Стили — руками на переменных темы Telegram |
| Статика             | Go `embed` — фронт и юридические страницы вшиты в бинарник            |
| Тесты               | юнит; интеграционные на настоящем Postgres; сквозной сценарий с фейковым Bot API (`internal/e2e`) |
| Инфра               | Docker Compose, Caddy (TLS), VPS в РФ + зарубежный VPS под SOCKS5     |

## Требования, определившие архитектуру

1. **152-ФЗ (ч. 5 ст. 18)**: БД с ПДн граждан РФ — на сервере в РФ
   (Timeweb Cloud / Selectel / VK Cloud)
2. **Замедление `api.telegram.org` из РФ**: входящие вебхуки идут свободно,
   исходящие вызовы API — через SOCKS5-прокси на зарубежном VPS
   (резерв: свой Telegram Bot API server, `TG_API_URL`)
3. **Все боты в одном процессе**: реестр `map[путь]→бот`; мастер-бот —
   такой же участник реестра. Апдейты: `POST /webhook/{secret_path}` →
   проверка секрета → поиск бота → `bot.ProcessUpdate()`. Вебхук ставится при
   онбординге, путь = усечённый SHA-256 токена, секрет вебхука = HMAC от ключа
   шифрования — оба детерминированы, ничего не хранится
4. **Задел под MAX (Phase 2)**: домен (`internal/loyalty`) не знает о
   мессенджере; транспорт (`internal/bot/*`, `internal/api`) — отдельные слои

## Структура проекта

```
bonusly/
├── cmd/
│   ├── bonusly/            # main: флаги, конфиг, сигналы
│   └── tgdev/              # локальный тест-инструмент: relay, getme, webhook-info
├── internal/
│   ├── app/                # проводка всех сервисов (используется и main, и e2e)
│   ├── config/             # env-конфиг с валидацией
│   ├── db/
│   │   ├── migrations/     # goose SQL-миграции
│   │   ├── queries/        # sqlc-запросы
│   │   └── gen/            # сгенерированный код sqlc
│   ├── bot/
│   │   ├── registry.go     # реестр ботов, секреты вебхуков, маршрутизация
│   │   ├── manager.go      # жизненный цикл child-ботов: Load/Attach/Detach
│   │   ├── master/         # онбординг, меню владельца, /pay, команды оператора
│   │   └── child/          # чат заведения: карта, каталог, скан, /join, /panel
│   ├── loyalty/            # домен: клиенты, баллы, награды, выдачи, сотрудники
│   ├── tenants/            # создание/удаление tenant'а, вебхук, шифрование токена
│   ├── billing/            # триал, напоминания, приостановка, активация
│   ├── api/                # REST для Mini App: initData, сканер, панель, фото
│   ├── server/             # chi: health, вебхуки, /api, /app, /legal
│   ├── tgx/                # клиент Bot API, SOCKS5, AES-GCM
│   ├── testutil/          # базы для интеграционных тестов, подпись initData
│   └── e2e/                # сквозной сценарий + фейковый Bot API
├── web/                    # Mini App (admin, scanner), стили, vendor, legal
├── deploy/                 # Dockerfile, compose (+prod), Caddyfile, скрипты
└── docs/
```

Импорты направлены только внутрь: `cmd/*` → `app` → транспорт (`bot/*`,
`api`, `server`) → домен (`loyalty`, `tenants`, `billing`) → инфраструктура
(`db/gen`, `tgx`). Интерфейсы объявляются на стороне потребителя
(`bot.Processor`, `billing.BotControl`, `api.Loyalty`, `child.Loyalty`), поэтому
каждый слой тестируется с фейками.

## Схема БД

| Таблица            | Поля (ключевые)                                                                     |
|--------------------|-------------------------------------------------------------------------------------|
| `tenants`          | bot_id, username, title, token_encrypted, webhook_path, status (`trial/active/suspended`), trial_ends_at, paid_until, trial_reminder_sent_at, suspended_at, payment_notified_at, client_ui_mode |
| `members`          | tenant_id, tg_id, username, роль (`owner/admin`), created_at                        |
| `member_invites`   | tenant_id, tg_id, username, code (6 цифр), expires_at, used_at                      |
| `clients`          | tenant_id, tg_id, username, card_code (`C-…`), points; unique(tenant_id, tg_id)     |
| `rewards`          | tenant_id, title, cost_points, photo_path, active                                   |
| `point_events`     | tenant_id, client_id, delta, source (`scan/manual/app/system`), member_id, created_at |
| `redemptions`      | tenant_id, client_id, reward_id, code_secret (`R-…`), status (`issued/redeemed`), issued_at, redeemed_at |
| `campaigns`        | задел под рассылки (пустая в MVP)                                                   |
| `onboarding_states`| chat_id, step, payload — состояние онбординга в мастер-боте                         |
| `owner_consents`   | tg_id, accepted_at, offer_version — согласия на обработку ПДн                       |

Публичный идентификатор заведения (slug) — `tenants.webhook_path`.

## Ключевые флоу

### Онбординг владельца (мастер-бот)

1. `/start` → оферта + ссылки на оферту/политику + кнопка согласия (записывается
   в `owner_consents`); у владельца с ботами вместо этого меню его ботов
2. Пошаговая инструкция BotFather (deep-link `t.me/BotFather`)
3. Токен (regex, токен мастер-бота отвергается) → `getMe` → `setWebhook` с секретом
   → tenant + owner в одной транзакции → child-бот поднимается сразу
4. Название заведения → до 3 наград («Название цена») → «готово»

### Клиент (chat бота заведения)

`/start` → регистрация → меню: «Моя карта» (фото с QR `t.me/{bot}?start=C-…`),
«Каталог наград», «Мои баллы». Покупка: тап по награде → «Купить» →
списание (атомарное, баланс не уходит в минус) → QR выдачи (`…?start=R-…`).

### Сотрудник

Сканирует QR клиента камерой телефона → открывается бот → `/start C-…` → +1 балл
(кулдаун 5 минут на клиента). QR выдачи → «Выдача подтверждена». Ввод руками:
`/add C-…`, `/redeem R-…`. Подключение сотрудника: `/join` → 6-значный код →
владелец вводит его в панели. `/panel` открывает Mini App (сканер; владельцу —
и панель).

### Сканер (Mini App)

`initData`-авторизация (HMAC токеном бота заведения) → роль → камера
(html5-qrcode) или ввод кода → `POST /api/{slug}/scan` → тот же доменный
метод `Scan`, что и в чате.

### Панель владельца (Mini App)

Каталог CRUD с фото (JPEG/PNG ≤ 3 МБ) · сотрудники · счётчики · подписка.
REST: `/api/{slug}/…`, роли `owner`/`admin`; у приостановленного бота доступны
только `/me` и `/subscription`.

### Биллинг

Планировщик в том же процессе (`BILLING_INTERVAL`): напоминания за 3 дня и за
день до конца триала → приостановка (detach, `deleteWebhook`, уведомление
владельцу) → после оплаты оператор активирует: `/activate <id>` в мастер-боте
→ вебхук ставится заново, бот поднимается. Заявка владельца: `/pay` →
«Я оплатил» → уведомление оператору (`PLATFORM_ADMIN_TG_ID`).

## Безопасность

- Вебхуки: путь — 128 бит хеша токена; каждый запрос сверяется с секретом
  за постоянное время; без секрета апдейт отбрасывается (ответ 200).
- Токены ботов: AES-256-GCM в БД, в логи не пишутся (сетевые ошибки
  очищаются от токена: `bot.Redact`).
- Mini App: подпись `initData` проверяется на каждом запросе токеном именно
  этого заведения; срок жизни сессии — `INITDATA_MAX_AGE`.
- Начисления и списания — транзакции с блокировкой строки клиента; списание
  не уходит в минус, повторная выдача невозможна (status guard).
- Пользовательский текст отправляется без parse mode (никаких сбоёв из-за
  `_` и `*` в именах).

## Инфраструктура

- **Основной VPS (РФ)**: приложение + PostgreSQL + Caddy (TLS)
- **Прокси VPS (за рубежом)**: SOCKS5 для исходящих к `api.telegram.org`,
  только поверх WireGuard
- Бэкапы `pg_dump` по cron, healthcheck с алертом в мастер-бот
- Подробности: [05-deploy.md](05-deploy.md)
