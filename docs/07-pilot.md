# Чек-лист пилота

Порядок действий для запуска первых 3–5 заведений.

## Подготовка (один раз)

- [ ] Сеть: с машины, где идёт разработка, доступен `api.telegram.org`
      (VPN), либо в `.env` прописан `TG_PROXY=socks5://…`
- [ ] `.env`: `MASTER_BOT_TOKEN`, `TOKEN_ENC_KEY` (`make key`),
      `PLATFORM_ADMIN_TG_ID` (свой Telegram id), `PAYMENT_DETAILS`
- [ ] `make vendor` — библиотеки Mini App скачаны в `web/vendor`
- [ ] `make build vet test test-integration` — зелёные
- [ ] Юридическое: [06-legal-checklist.md](06-legal-checklist.md) — документы
      заполнены и согласованы, уведомление РКН подано
- [ ] Тестовый бот заведения в `@BotFather` для собственных прогонов
- [ ] Второй Telegram-аккаунт для роли клиента

## Живой прогон перед продажами

Локально (relay) или на стенде — по протоколу из [tasks/README.md](tasks/README.md):

1. Онбординг в мастер-боте до «готово»; `/start` показывает меню с ботом
2. Клиент: `/start`, `/card`, каталог, покупка
3. Сотрудник: скан QR клиента камерой, повтор (кулдаун), `/add`, `/redeem`
4. `/join` → код → добавление в мастер-боте; меню сотрудника открывает сканер
5. `/pay` → «Я оплатил» → `/activate <id>`; `/suspend <id>`
6. Mini App на телефоне (нужен публичный HTTPS): каталог с фото, сканер камерой

## Стенд

- [ ] VPS в РФ, домен, `.env` на сервере — по [05-deploy.md](05-deploy.md)
- [ ] `WEBHOOK_BASE_URL` = домен; `ENV=prod`; `TG_PROXY` через WireGuard
- [ ] После старта: `/healthz`, вебхук мастер-бота (`tgdev webhook-info`),
      `tgdev webhook-info -tenant N`
- [ ] Бэкапы и healthcheck в cron

## Каждое заведение

- [ ] Настройка при владельце за 10 минут (онбординг + 3–5 наград)
- [ ] Добавить 1–2 сотрудников: `/join` → код → панель
- [ ] Объяснить скан: камера телефона на QR клиента
- [ ] Первый клиент — сам владелец или мы: визит, покупка награды, выдача
- [ ] Взять обратную связь через неделю

## Метрики

Запросы к БД (`psql "$DATABASE_URL"`):

```sql
-- активные заведения: начисления за последние 7 дней
SELECT count(DISTINCT tenant_id) FROM point_events
WHERE delta > 0 AND created_at >= now() - interval '7 days';

-- активные клиенты за 30 дней
SELECT count(DISTINCT client_id) FROM point_events
WHERE created_at >= now() - interval '30 days';

-- продления после триала
SELECT count(*) FILTER (WHERE paid_until IS NOT NULL)::float / nullif(count(*), 0)
FROM tenants WHERE trial_ends_at < now();
```

Цели: ≥3 активных заведений, ≥50 активных клиентов, ≥50% продлений.

## Известные ограничения MVP

- Оплата и активация — вручную оператором (заявка через `/pay`)
- Каталог в чате показывает до 10 наград; фото наград — только в Mini App
- Клиентский интерфейс — чат; клиентский Mini App — после пилота
- Рассылки, тарифы, кастомные правила начисления — Phase 2
