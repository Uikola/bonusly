# T01 — Безопасность вебхуков + зрелость мастер-бота

Размер: M · Волна 1 · Зависит от: — · Открывают: T03, T07, T09

## Цель

Закрыть пробелы этапа 2 roadmap: вебхуки защищены секретом, мастер-бот
доступен в проде без ручных действий, а владелец с несколькими ботами
не проходит онбординг заново.

## Что прочитать

- `docs/tasks/README.md` — разделы «Общие контракты», «Правила», «Ручной протокол»
- `internal/bot/registry.go`, `internal/server/server.go`
- `internal/tenants/service.go`, `internal/tgx/client.go`
- `internal/bot/master/master.go`, `texts.go`, `fsm.go`
- `cmd/bonusly/main.go`, `cmd/tgdev/main.go`
- `internal/bot/registry_test.go`, `internal/bot/master/fsm_test.go`

## Нужно сделать

1. **Секрет вебхука.**
   - `bot.WebhookSecret(key []byte, token string) string` —
     `hex(HMAC-SHA256(key, "webhook:"+token))`, детерминированно, 64 hex.
   - `NewRegistry(logger, key []byte)` хранит секрет вместе с ботом;
     `Register(botToken, p)` кладёт `bots[path] = entry{processor, secret}`.
   - `Dispatch(path, secret string, body io.Reader) error` сверяет секрет
     за постоянное время (`crypto/subtle`), иначе `ErrBadSecret`.
     Регистр букв не важен: Telegram присылает hex в нижнем регистре, наш тоже нижний.
   - `server.webhook` передаёт заголовок `X-Telegram-Bot-Api-Secret-Token`.
     На `ErrBadSecret` — `Warn` без тела, ответ 200 (не выдаём, что путь существует).
2. **Секрет при установке вебхука.**
   - `tenants.Service` получает ключ при создании и заполняет
     `SetWebhookParams.SecretToken` в `Create`.
   - В `SetWebhookParams` добавить `DropPendingUpdates bool json:"drop_pending_updates,omitempty"`,
     для child-бота — `true` (мусор, накопленный до подключения, не нужен).
   - `tgx`: `SetMyCommands(ctx, token, commands []BotCommand)`, где
     `BotCommand{Command, Description string}` → `setMyCommands`.
3. **Мастер-бот в проде.** При `ENV=prod` `main` после создания мастер-бота
   вызывает `SetWebhook` с `WEBHOOK_BASE_URL + "/webhook/" + path`, секретом и
   `allowed_updates = ["message", "callback_query"]`; ошибка — fatal с понятным текстом.
   При `ENV=local` — `Info` «master webhook is not set in local env, use tgdev relay».
   В любом окружении — `setMyCommands`: `/start`, `/help`, `/cancel`, `/pay`
   (`/pay` появится в T07, команду в списке оставить).
4. **Токен мастер-бота не принимается как child.** `tenants.NewService` получает
   `masterBotID` (из `master.Bot().Me().ID` или отдельный `getMe` в main);
   в `Create` при `me.ID == masterBotID` — `ErrMasterToken`, мастер отвечает `textTokenMaster`.
5. **`/start` для владельца с ботами.** Если у отправителя есть tenant с ролью
   `owner` (новый sqlc-запрос `ListTenantsByOwner` в `tenants.sql`), вместо оферты
   показывается меню: по строке на бота (title, @username, статус, «триал до ДД.ММ»)
   и кнопки «Создать ещё бота» (переводит в `StepConsent` и показывает оферту),
   «Помощь». Ветка онбординга у такого владельца при `/start` продолжается как раньше
   (состояние в `onboarding_states` важнее меню).
6. **`/help`** — короткая справка: что умеет мастер-бот, куда писать при проблемах.
7. **Тексты.** `textDone` ведёт к child-боту ссылкой (`https://t.me/{username}`) и
   просит открыть его и нажать `/start`; `textTokenMaster`; `textOwnerMenu`; `textHelp`.
8. **`cmd/tgdev`**: `relay` и `inject` отправляют заголовок с секретом
   (ключ — `TOKEN_ENC_KEY` из env/.env); `set-webhook` ставит `secret_token`.

## Контракты

```go
// internal/bot
func WebhookSecret(key []byte, token string) string
var ErrBadSecret = errors.New("webhook secret mismatch")
func NewRegistry(logger *slog.Logger, key []byte) *Registry
func (r *Registry) Dispatch(path, secret string, body io.Reader) error

// internal/tenants
var ErrMasterToken = errors.New("token belongs to the master bot")
```

Внутренний интерфейс Telegram в `tenants` (для подмены в тестах):

```go
type tgAPI interface {
    GetMe(ctx context.Context, token string) (*tgx.User, error)
    SetWebhook(ctx context.Context, token string, p tgx.SetWebhookParams) error
    DeleteWebhook(ctx context.Context, token string) error
}
```

## Файлы

Можно: `internal/bot/registry*.go`, `internal/server/server*.go`,
`internal/tenants/*`, `internal/tgx/client.go`, `internal/bot/master/*`,
`internal/config/config.go`, `cmd/bonusly/main.go`, `cmd/tgdev/main.go`,
`internal/db/queries/tenants.sql` (+ `make sqlc`), `.env.example`.

Не трогать: `internal/db/migrations`, `internal/db/queries/*` кроме `tenants.sql`,
пакеты, которых нет в списке.

## Критерии приёмки

- [ ] `make build vet test` зелёные; `gofmt -l` пуст
- [ ] Тесты: `WebhookSecret` детерминирован, 64 hex, разный для разных токенов;
      `Dispatch` с верным секретом доставляет, с неверным/пустым — `ErrBadSecret`
- [ ] `tenants.Create` с fake `tgAPI`: дубль → `ErrDuplicateBot`; токен мастера →
      `ErrMasterToken`; ошибка `SetWebhook` → в БД ничего нет; ошибка записи →
      вызван `DeleteWebhook`
- [ ] `SetWebhookParams.SecretToken` и `DropPendingUpdates` уходят в Telegram
- [ ] `ENV=local`: вебхук мастера не ставится, в логе подсказка про relay
- [ ] `ENV=prod` (временно, локально без relay): `tgdev webhook-info` показывает URL
      и секрет принимается (`relay` при этом падает с 409 — ожидаемо; вернуть `local`)
- [ ] Онбординг через relay проходит до «готово», в `textDone` есть ссылка на бота
- [ ] Повторный `/start` от владельца показывает меню с его ботом
- [ ] В логах нет токенов (`grep -r "AAF" ` по логам пуст)

## Ручная проверка

1. Приложение и `go run ./cmd/tgdev relay -skip-old` запущены.
2. `/start` → оферта → «Принимаю условия» → вставить токен мастер-бота → `textTokenMaster`.
3. Вставить токен тестового бота → название → 3 награды → «готово» → в `textDone` ссылка.
4. `/start` → меню владельца со строкой бота; «Создать ещё бота» → оферта.
5. `psql "$DATABASE_URL" -c "select id, username, status, webhook_path from tenants"`.
