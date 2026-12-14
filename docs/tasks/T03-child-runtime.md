# T03 — Runtime child-ботов + скелет child-бота

Размер: M · Волна 2 · Зависит от: T01, T02 · Открывают: T04, T05, T07

## Цель

После онбординга child-бот реально отвечает. Боты поднимаются при создании,
восстанавливаются после рестарта и снимаются по одному — это же нужно биллингу.

## Что прочитать

- `docs/tasks/README.md` — «Общие контракты», «Решения» (пункты 3–4), «Ручной протокол»
- `internal/bot/registry.go`, `internal/bot/master/master.go`
- `internal/tenants/service.go`, `internal/tgx/cipher.go`
- `cmd/bonusly/main.go`, `cmd/tgdev/main.go` (команда `relay -tenant`)
- `internal/loyalty/service.go` — `Member`, `RegisterClient`

## Нужно сделать

1. **`internal/bot/manager.go`** — держит живые child-боты. Пакет `bot` не импортирует
   `child`: сборку бота подменяет `Factory`, что делает Manager тестируемым.
2. **`internal/bot/child`** — тот же паттерн, что `master`: `New(Deps)` + `ProcessUpdate`.
   Скелет: `/start` (регистрация клиента или приветствие сотрудника), `/help`.
   Название заведения не кэшируется — читается из БД на каждый `/start`
   (владелец переименовывает бот на следующем шаге онбординга, после `Attach`).
3. **Подключение при онбординге**: `master.handleToken` после `tenants.Create`
   вызывает `Manager.Attach`; при ошибке — `tenants.Delete` (компенсация:
   `deleteWebhook` + удаление строки, каскад затирает остальное) и `textTokenFailed`.
4. **Загрузка на старте**: `main` вызывает `Load` после создания реестра;
   ошибка одного бота логируется (`tenant_id`, без токена) и не останавливает процесс.
5. **`tgdev`**: `relay -tenant N` уже есть; проверить, что `delete-webhook -tenant N`
   выводит понятную ошибку, если tenant не найден.

## Контракты

```go
// internal/bot/manager.go
type Runtime struct {
    Tenant gen.Tenant
    Token  string // расшифрованный; не логировать
}

type ManagerDeps struct {
    Registry *Registry
    Cipher   *tgx.Cipher
    Logger   *slog.Logger
    Factory  func(Runtime) (Processor, error) // обязателен
}

type tenantStore interface { // удовлетворяет *gen.Queries
    ListRunningTenants(ctx context.Context) ([]gen.Tenant, error) // status IN ('trial','active')
    GetTenant(ctx context.Context, id int64) (gen.Tenant, error)
}

func NewManager(d ManagerDeps, store tenantStore) *Manager
func (m *Manager) Load(ctx context.Context) (int, error) // возвращает число поднятых
func (m *Manager) Attach(ctx context.Context, tenantID int64) error
func (m *Manager) Detach(ctx context.Context, tenantID int64) error
func (m *Manager) Len() int
```

```go
// internal/bot/child
type Deps struct {
    TenantID  int64
    Token     string
    Client    *http.Client // общий клиент через SOCKS5
    Loyalty   Loyalty      // интерфейс ниже
    Store     Store        // интерфейс ниже
    Logger    *slog.Logger
}

type Loyalty interface { // consumer-side; *loyalty.Service его реализует
    Member(ctx context.Context, tenantID, tgID int64) (loyalty.Member, bool, error)
    RegisterClient(ctx context.Context, tenantID, tgID int64, username string) (gen.Client, error)
}

type Store interface {
    GetTenant(ctx context.Context, id int64) (gen.Tenant, error)
}

func New(d Deps) (*Service, error) // telebot.NewBot + setMyCommands
func (s *Service) ProcessUpdate(upd tele.Update)
```

```go
// internal/tenants
func (s *Service) Delete(ctx context.Context, tenantID int64) error
```

Новые sqlc-запросы в `tenants.sql`: `ListRunningTenants`, `GetTenant`, `DeleteTenant`.

Тексты (`child/texts.go`): клиент — «Привет! Это {title}. Здесь будет твоя карта
лояльности: 1 визит = 1 балл, баллы меняешь на награды»; сотрудник — «Ты сотрудник
{title} (роль: …)». `/help` перечисляет, что уже работает. Тексты перезапишет T04 —
не тратить на них время.

`OnError` у child-бота логирует `child handler error` с `tenant_id`.

## Файлы

Можно: `internal/bot/manager.go` (+ `_test.go`), `internal/bot/child/*`,
`internal/tenants/service.go`, `internal/db/queries/tenants.sql` (+ `make sqlc`),
`cmd/bonusly/main.go`, `internal/bot/master/master.go` (только `handleToken` и `Deps`),
`cmd/tgdev/main.go`.

Не трогать: `internal/bot/registry.go` (уже умеет `Remove`), миграции, `internal/loyalty`,
`internal/bot/master/texts.go`.

Новые зависимости: нет.

## Критерии приёмки

- [ ] `make build vet test` зелёные
- [ ] Тесты Manager (фейки `Factory` и `tenantStore`): `Load` поднимает все trial/active
      и пропускает suspended; ошибка `Factory` по одному tenant не ломает остальные;
      `Attach` регистрирует бота по правильному пути (`WebhookPath(token)`); `Detach`
      убирает; повторный `Attach` того же tenant не даёт дублей
- [ ] При ошибке `Attach` в онбординге tenant удаляется и владелец видит `textTokenFailed`
- [ ] После рестарта приложения все активные child-боты снова отвечают
- [ ] `readyz` по-прежнему 200; в логах нет токенов

## Ручная проверка

Нужны второй Telegram-аккаунт (клиент) и токен тестового бота из `@BotFather`.

1. Relay мастер-бота; пройти онбординг с токеном тестового бота до «готово».
2. `go run ./cmd/tgdev delete-webhook -tenant 1` — снять вебхук, поставленный онбордингом.
3. `go run ./cmd/tgdev relay -tenant 1 -skip-old`.
4. Открыть child-бота владельцем → `/start` → приветствие сотрудника.
5. Вторым аккаунтом → `/start` → приветствие клиента;
   `psql "$DATABASE_URL" -c "select tenant_id, tg_id, card_code from clients"`.
6. Перезапустить приложение, повторить `/start` — бот отвечает без повторного онбординга.
7. Дать `Attach` упасть (например, `TG_PROXY=socks5://127.0.0.1:1` при онбординге нового
   бота) → `textTokenFailed`, в `tenants` строки нет.
