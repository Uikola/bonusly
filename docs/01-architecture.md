# Архитектура Bonusly

## Стек

| Слой                | Выбор                                                                 |
|---------------------|-----------------------------------------------------------------------|
| Язык                | Go 1.22+                                                              |
| Боты                | [telebot v3](https://github.com/tucnak/telebot)                       |
| HTTP-роутер         | chi (вебхуки + REST API)                                              |
| БД                  | PostgreSQL 16                                                         |
| Драйвер/запросы     | pgx v5 + sqlc (типизированные запросы)                                |
| Миграции            | goose                                                                 |
| Шифрование токенов  | AES-GCM (stdlib `crypto/aes`)                                         |
| Исходящие к TG API  | `http.Transport` + `golang.org/x/net/proxy` (SOCKS5)                  |
| Mini App            | Vue 3 через CDN (без сборки) + Tailwind standalone CLI + html5-qrcode |
| Статика             | Go `embed` — фронт вшит в бинарник                                    |
| Инфра               | Docker Compose, Caddy (TLS), VPS в РФ + зарубежный VPS под SOCKS5     |

## Требования, определившие архитектуру

1. **152-ФЗ (ч. 5 ст. 18)**: БД с ПДн граждан РФ — на сервере в РФ
   (Timeweb Cloud / Selectel / VK Cloud)
2. **Замедление `api.telegram.org` из РФ**: входящие вебхуки идут свободно,
   исходящие вызовы API — через SOCKS5-прокси на зарубежном VPS
   (резерв: свой Telegram Bot API server на том же VPS, свой `APIURL` у telebot)
3. **Все боты в одном процессе**: реестр `map[tenantID]*tele.Bot`; мастер-бот —
   тот же tenant с особым флагом. Апдейты: `POST /webhook/{secret_path}` →
   поиск бота → `bot.ProcessUpdate()`. Вебхук ставится при онбординге,
   путь = hash токена
4. **Задел под MAX (Phase 2)**: доменная логика (баллы, каталог, роли) не знает
   о мессенджере; транспорт (telebot, форматирование) — отдельный слой

## Структура проекта

```
bonusly/
├── cmd/bonusly/main.go
├── internal/
│   ├── config/                  # env-конфиг
│   ├── db/
│   │   ├── migrations/          # goose SQL-миграции
│   │   ├── queries/             # sqlc-запросы
│   │   └── gen/                 # сгенерированный код sqlc
│   ├── bot/
│   │   ├── registry.go          # реестр ботов + webhook-роутинг
│   │   ├── master/              # онбординг-флоу мастер-бота
│   │   └── child/               # клиентские флоу child-ботов
│   ├── domain/                  # бизнес-логика (без мессенджера)
│   ├── api/                     # REST (chi) для Mini App
│   │   ├── auth.go              # валидация Telegram initData (HMAC)
│   │   ├── handlers/
│   │   └── middleware.go
│   └── tgx/                     # TG API клиент через прокси, шифрование токенов
├── web/                         # Mini App статика
│   ├── admin/                   # панель владельца
│   └── scanner/                 # сканер админа
├── deploy/                      # docker-compose, Caddyfile
└── docs/
```

## Схема БД

| Таблица        | Поля (ключевые)                                                                     |
|----------------|-------------------------------------------------------------------------------------|
| `tenants`      | bot_id, username, title, token_encrypted, webhook_path, status (`trial/active/suspended`), trial_ends, paid_until, created_at |
| `members`      | tenant_id, tg_id, роль (`owner/admin`), created_at                                  |
| `clients`      | tenant_id, tg_id, username, card_code (секрет QR), points, created_at; unique(tenant_id, tg_id) |
| `rewards`      | tenant_id, title, cost_points, photo_path, active                                   |
| `point_events` | tenant_id, client_id, delta, source (scan/manual), member_id, created_at — аудит    |
| `redemptions`  | tenant_id, client_id, reward_id, code_secret, status (`issued/redeemed`), issued_at, redeemed_at |
| `campaigns`    | задел под рассылки (пустая в MVP)                                                   |

`tenants.client_ui_mode` — зарезервировано (`chat` в MVP).

## Ключевые флоу

### Онбординг владельца (мастер-бот)

1. `/start` → оферта + чекбокс согласия на обработку ПДн
2. Пошаговая инструкция BotFather (deep-link `t.me/BotFather`)
3. Владелец присылает токен (regex `^\d+:[\w-]{30,}$`)
4. Валидация `getMe` через прокси → создание tenant → `SetWebhook` с уникальным
   путём → бот подключён к реестру
5. Мини-онбординг: название заведения, 2–3 первые награды → ссылка на панель

### Клиент (chat child-бота)

`/start` → регистрация → «карта» с QR (`t.me/{bot}?startapp={card_code}`)
→ каталог inline-кнопками → покупка награды → QR выдачи → сканирование админом.

### Сканер (Mini App, роль admin)

initData-авторизация → проверка роли → html5-qrcode (или ручной ввод кода)
→ начисление «+1» / подтверждение выдачи награды.

### Панель владельца (Mini App, роль owner)

Каталог CRUD с фото · админы · счётчики (клиенты/визиты/выдачи) · подписка.

### Биллинг (MVP — ручная активация)

- `trial_ends = created + 14d`
- Cron-джоба (goroutine + ticker в том же процессе):
  напоминание за 3 дня → suspend по истечении (`deleteWebhook` +
  уведомление владельцу) → активация после оплаты
- Оплата: СБП-перевод, чеки НПД через «Мой налог» (вручную или API)
- Автоматизация оплаты — после пилота

## Инфраструктура

- **Основной VPS (РФ)**: Go-приложение + PostgreSQL + Caddy (TLS для вебхуков)
- **Прокси VPS (за рубежом)**: SOCKS5 для исходящих к `api.telegram.org`
- Бэкапы: `pg_dump` по cron
- Мониторинг MVP: healthcheck-эндпоинт + алерты себе в Telegram
