# T07 — Биллинг: триал, приостановка, активация

Размер: M · Волна 3 · Зависит от: T03 · Открывает: T10

## Цель

Триал кончается сам: владелец получает напоминания, бот приостанавливается,
после оплаты оператор возвращает его одной командой. Пока без автоматического
приёма платежей — ручная сверка, как в 01-architecture.md.

## Что прочитать

- `docs/tasks/README.md` — «Общие контракты» (статусы), «Решения» (пункт 6)
- `docs/01-architecture.md` — «Биллинг», `docs/02-business.md` — «Основа»
- `internal/tenants/service.go` — как ставится вебхук с секретом
- `internal/bot/manager.go` — `Attach`, `Detach`, `Load` (какие статусы грузятся)
- `internal/bot/master/{master.go,texts.go}` — меню владельца из T01
- `internal/config/config.go`

## Нужно сделать

1. **Миграция `00003_billing.sql`**: `ALTER TABLE tenants ADD COLUMN
   trial_reminder_sent_at TIMESTAMPTZ, ADD COLUMN suspended_at TIMESTAMPTZ,
   ADD COLUMN payment_notified_at TIMESTAMPTZ`.
2. **Планировщик `internal/billing`** — один проход `Pass(ctx, now)` без
   побочных таймеров внутри, чтобы время подменялось в тестах. `Run` вызывает
   `Pass` сразу при старте (наверстывает простой) и затем раз в `BILLING_INTERVAL`.
3. **Правила прохода** (`now` — аргумент):
   - `trial` и до конца триала ≤ 72 ч, напоминание ещё не отправлено → напоминание
     владельцу, `trial_reminder_sent_at = now`;
   - `trial` и до конца ≤ 24 ч, единственное напоминание отправлено раньше, чем
     за 24 ч до конца → второе напоминание;
   - `trial` и `trial_ends_at < now` → **приостановка**;
   - `active` и `paid_until < now` → **приостановка**.
4. **Приостановка** (общая функция для автоматики и оператора): `status =
   suspended`, `suspended_at = now`, `Bots.Detach`, `DeleteWebhook`, уведомление
   владельцу с причиной и инструкцией по оплате. После рестарта приложения
   suspended-боты не поднимаются (`Load` берёт только trial/active — уже так в T03).
5. **Активация**: `paid_until = max(now, paid_until) + days`, `status = active`,
   `suspended_at = NULL`, сброс `payment_notified_at`; вебхук ставится заново
   (с секретом), `Bots.Attach`; уведомление владельцу.
6. **Мастер-бот, владелец**: `/pay` → статус, «триал до» / «оплачено до», цена,
   реквизиты и условия, кнопка «Я оплатил» (записывает `payment_notified_at`,
   уведомляет оператора: id, название, владелец). Если у владельца несколько
   заведений — сначала выбор. Кнопка «Оплата» в меню владельца (`/start`).
7. **Мастер-бот, оператор** (`PLATFORM_ADMIN_TG_ID`, int64, необязательный —
   без него команды не регистрируются): `/tenants` — список (id, название,
   статус, оплачено до), не более 25 строк; `/activate <id> [дней=30]`;
   `/suspend <id> [причина]`. Чужие вызовы игнорируются с `Warn` в логе.
8. **Конфиг**: `PLATFORM_ADMIN_TG_ID`, `BILLING_INTERVAL` (по умолчанию `1h`).
9. **Тексты**: напоминание (за 3 дня и за день), приостановка, активация,
   заявка оператору. Реквизиты оплаты — константа в `texts.go` с пометкой
   `// TODO(pilot): заполнить перед пилотом` — СБП/карта, чек НПД.

## Контракты

```go
package billing

type Deps struct {
    Pool        *pgxpool.Pool
    Q           *gen.Queries
    TG          tgAPI        // SetWebhook, DeleteWebhook (как в tenants)
    Bots        interface {  // *bot.Manager
        Attach(ctx context.Context, tenantID int64) error
        Detach(ctx context.Context, tenantID int64) error
    }
    Notify      func(ctx context.Context, ownerTgID int64, text string) error // через мастер-бота
    SecretKey   []byte
    WebhookBase string
    Interval    time.Duration
    Logger      *slog.Logger
}

type Report struct {
    Reminded  int
    Suspended int
}

func New(d Deps) *Scheduler
func (s *Scheduler) Run(ctx context.Context) error
func (s *Scheduler) Pass(ctx context.Context, now time.Time) (Report, error)
func (s *Scheduler) Activate(ctx context.Context, tenantID int64, now time.Time, days int) error
func (s *Scheduler) Suspend(ctx context.Context, tenantID int64, now time.Time, reason string) error
```

`master.Service` получает `Notify(tgID int64, text string) error` и ссылки на
`Activate`/`Suspend`/список tenant для команд оператора.

Новые sqlc-запросы в `tenants.sql`: выборки по статусу и времени
(`ListTrialsReminding`, `ListOverdueTenants`), `SetTenantStatus`,
`SetTrialReminderSent`, `SetPaidUntil`, `SetPaymentNotified`, `ListTenantsForOperator`.

Callback-данные: `pay:<tenant_id>`, `pay_done:<tenant_id>`.

## Файлы

Можно: `internal/billing/*`, `internal/db/migrations/00003_billing.sql`,
`internal/db/queries/tenants.sql` (+ `make sqlc`), `internal/bot/master/*`,
`internal/config/config.go`, `cmd/bonusly/main.go`, `.env.example`.

Не трогать: `internal/bot/child`, `internal/api`, `web`, `internal/loyalty`,
`internal/bot/manager.go`.

Новые зависимости: нет.

## Критерии приёмки

- [ ] `make build vet test`, `make test-integration` зелёные
- [ ] Интеграционные тесты `Pass` с подменой `now` и фейками `TG`/`Bots`/`Notify`:
      день 11 — одно напоминание; день 13 — второе; повторный проход в тот же день
      ничего не шлёт; день 15 — приостановка: статус, `suspended_at`, вызовы
      `Detach` и `DeleteWebhook`, уведомление; `active` с истёкшим `paid_until`
      приостанавливается; оплаченный не трогается
- [ ] `Activate`: статус, `paid_until`, вебхук поставлен с секретом, `Attach`
      вызван, владелец уведомлён; повторная активация продлевает от более поздней
      из дат
- [ ] Оператор: команды работают только с `PLATFORM_ADMIN_TG_ID`; без env не регистрируются
- [ ] Ошибка отправки уведомления (владелец заблокировал бота) не прерывает проход
- [ ] В логах нет токенов и сообщений владельцев

## Ручная проверка

1. Локально `BILLING_INTERVAL=10s`, `PLATFORM_ADMIN_TG_ID=<твой tg_id>`
   (id есть в логе relay или `tgdev updates`).
2. Онбординг до конца → у tenant статус `trial`, бот отвечает.
3. `psql "$DATABASE_URL" -c "update tenants set trial_ends_at = now() + interval '2 hours' where id = N"`
   → через 10 с приходит напоминание.
4. `… set trial_ends_at = now() - interval '1 minute' …` → бот приостановлен:
   статус `suspended`, `tgdev webhook-info -tenant N` показывает пустой URL,
   child-бот не отвечает.
5. `/pay` → «Я оплатил» → оператору пришла заявка.
6. `/activate N` → владельцу «активирован», статус `active`, `paid_until` +30 дней;
   `delete-webhook -tenant N` + relay → бот снова отвечает.
7. `/suspend N тест` → приостановлен с причиной.
