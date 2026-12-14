# T02 — Домен лояльности

Размер: L · Волна 1 · Зависит от: — · Открывают: T03, T04, T05, T07, T10

## Цель

Единственное место, где меняются баллы, награды и сотрудники. Никакого Telegram
и HTTP: транспортные задачи (T04, T05) только вызывают эти методы.

## Что прочитать

- `docs/tasks/README.md` — «Общие контракты», «Правила»
- `docs/00-overview.md` — «Механика лояльности»
- `internal/db/migrations/00001_init.sql`
- `internal/db/queries/*.sql`, один файл из `internal/db/gen/` (как выглядят типы), `sqlc.yaml`
- `internal/db/db.go`, `internal/tenants/service.go` (стиль работы с pgx и транзакциями)
- `internal/tgx/cipher.go` — стиль маленькой криптографической утилиты и её тестов

## Нужно сделать

Пакет `internal/loyalty` поверх sqlc-запросов и `pgxpool`. Все изменения
баллов — в транзакциях с блокировкой строки клиента (`SELECT … FOR UPDATE`),
чтобы параллельные начисления и покупки не терялись и не уходили в минус.

1. **Коды** (`codes.go`): генерация `c-XXXXXXXXXX` / `r-XXXXXXXXXX` из
   `crypto/rand` по алфавиту из контрактов; 6-значный код сотрудника.
2. **Миграция `00002_member_invites.sql`**:
   `member_invites(id, tenant_id → tenants CASCADE, tg_id, code CHAR(6), expires_at, used_at, created_at)`,
   `UNIQUE (tenant_id, tg_id)` — один активный запрос на сотрудника.
3. **Запросы sqlc**: `clients.sql`, `point_events.sql`, `redemptions.sql`,
   `members.sql` (в `members.sql` сейчас только `CreateMember`), `member_invites.sql`.
4. **Интеграционные тесты с настоящим Postgres**: `internal/testutil/db.go`
   (см. ниже) и цель в `Makefile`.

## Контракты

```go
package loyalty

func New(pool *pgxpool.Pool) *Service

var (
    ErrNotFound          // код не найден у этого заведения
    ErrCooldown          // балл этому клиенту уже начислен недавно
    ErrNotEnoughPoints   // не хватает баллов
    ErrRewardUnavailable // награда удалена или неактивна
    ErrAlreadyRedeemed   // код выдачи уже использован
    ErrInviteInvalid     // код сотрудника не найден / истёк / использован
    ErrOwnerImmutable    // владельца нельзя удалить
)

const Cooldown = 5 * time.Minute

type Member struct {
    ID   int64
    Role string // "owner" | "admin"
}

func (s *Service) Member(ctx context.Context, tenantID, tgID int64) (Member, bool, error)

// RegisterClient идемпотентен: существующий клиент возвращается как есть.
func (s *Service) RegisterClient(ctx context.Context, tenantID, tgID int64, username string) (gen.Client, error)
func (s *Service) ClientByID(ctx context.Context, tenantID, clientID int64) (gen.Client, error)

type AccrueParams struct {
    TenantID int64
    CardCode string
    MemberID int64  // 0 → NULL в point_events
    Source   string // scan | manual | app
}

type Accrual struct {
    Client gen.Client
    Points int32 // баланс после операции
    Delta  int32 // 0 при ErrCooldown
}

// Accrue начисляет +1. При ErrCooldown возвращает Accrual с текущим балансом.
func (s *Service) Accrue(ctx context.Context, p AccrueParams) (Accrual, error)

func (s *Service) Rewards(ctx context.Context, tenantID int64) ([]gen.Reward, error) // только active, по возрастанию цены

type Redemption struct {
    gen.Redemption
    Reward gen.Reward
    Client gen.Client
}

// Issue списывает цену награды и создаёт выдачу со статусом issued.
func (s *Service) Issue(ctx context.Context, tenantID, clientID, rewardID int64) (Redemption, error)
func (s *Service) Redeem(ctx context.Context, tenantID int64, code string, memberID int64) (Redemption, error)
func (s *Service) Redemptions(ctx context.Context, tenantID, clientID int64) ([]Redemption, error) // только issued
func (s *Service) History(ctx context.Context, tenantID, clientID int64, limit int32) ([]gen.PointEvent, error)

type ScanResult struct {
    Kind       string // "accrual" | "redemption"
    Accrual    Accrual
    Redemption Redemption
}

// Scan маршрутизирует код по префиксу: c- → Accrue, r- → Redeem.
// Одинаков для deep-link (T04), команд и Mini App (T05).
func (s *Service) Scan(ctx context.Context, tenantID int64, code string, memberID int64, source string) (ScanResult, error)

type Invite struct {
    Code      string
    ExpiresAt time.Time
}

func (s *Service) CreateInvite(ctx context.Context, tenantID, tgID int64) (Invite, error) // 10 минут
func (s *Service) ApproveInvite(ctx context.Context, tenantID int64, code string) (gen.Member, error) // роль admin
func (s *Service) Members(ctx context.Context, tenantID int64) ([]gen.Member, error)
func (s *Service) RemoveMember(ctx context.Context, tenantID, memberID int64) error

type Stats struct {
    Clients           int64
    Visits7d          int64
    Visits30d         int64
    Redemptions30d    int64
    PointsOutstanding int64 // сумма clients.points
}

func (s *Service) Stats(ctx context.Context, tenantID int64) (Stats, error)
```

Правила операций:

- **Accrue**: заблокировать клиента (`FOR UPDATE`); если есть `point_event`
  с `delta > 0` и `created_at > now() - Cooldown` → `ErrCooldown`; иначе
  `points + 1` и событие `delta = 1`.
- **Issue**: заблокировать клиента; награда активна и принадлежит tenant;
  `UPDATE clients SET points = points - $cost WHERE id = $1 AND points >= $cost`
  — 0 строк → `ErrNotEnoughPoints`; вставить выдачу с кодом `r-…` и событие
  `delta = -cost, source = 'system'`.
- **Redeem**: `UPDATE redemptions SET status = 'redeemed', redeemed_at = now()
  WHERE tenant_id = $1 AND code_secret = $2 AND status = 'issued' RETURNING …`;
  0 строк → записи нет → `ErrNotFound`, иначе `ErrAlreadyRedeemed`.
- **ApproveInvite**: код активен (`used_at IS NULL`, `expires_at > now()`);
  если пользователь уже member — вернуть его, инвайт пометить использованным.
- **RegisterClient**: `INSERT … ON CONFLICT (tenant_id, tg_id) DO UPDATE SET
  username = EXCLUDED.username RETURNING *`. Коллизия `card_code` (глобальный
  UNIQUE) — повторить генерацию до 3 раз.

### `internal/testutil` и `make test-integration`

Интеграционные тесты — в файлах с `//go:build integration`, чтобы `make test`
оставался без сети и БД.

```go
// DB возвращает пул к отдельной базе тестового пакета и применяет миграции.
// База создаётся из TEST_DATABASE_URL (подключение к обслуживающей базе postgres):
// CREATE DATABASE bonusly_test_<пакет> — пакеты идут параллельно процессами
// и не мешают друг другу. Таблицы очищаются при первом обращении.
// Тест пропускается, если TEST_DATABASE_URL пуст.
func DB(t testing.TB) *pgxpool.Pool
```

Цель в `Makefile`:

```make
test-integration: ## Run integration tests against a real PostgreSQL
	$(GO) test -race -count=1 -tags=integration ./...
```

`TEST_DATABASE_URL` по умолчанию — локальная база из docker compose
(`postgres://bonusly:bonusly@localhost:5432/bonusly?sslmode=disable`), в `.env.example`
её добавить. Внутри пакета интеграционные тесты не используют `t.Parallel()`.

## Файлы

Можно: `internal/loyalty/*`, `internal/testutil/*`, `internal/db/queries/{clients,point_events,redemptions,members,member_invites}.sql`,
`internal/db/migrations/00002_member_invites.sql`, `internal/db/gen/` (только `make sqlc`),
`Makefile`, `.env.example`.

Не трогать: `cmd/`, `internal/bot`, `internal/server`, `internal/tenants`,
существующие запросы в `tenants.sql`, `onboarding.sql`, `rewards.sql`.

Новые зависимости: нет.

## Критерии приёмки

- [ ] `make build vet test` и `make test-integration` зелёные
- [ ] Коды: формат, алфавит, длина; префикс без распознавания — `ErrNotFound`
- [ ] `RegisterClient` идемпотентен, `points = 0`
- [ ] `Accrue`: +1 и событие; повтор в пределах кулдауна → `ErrCooldown` с балансом;
      после кулдауна — снова +1
- [ ] Гонка: 20 горутин начисляют одному клиенту одновременно → ровно одно событие
- [ ] `Issue`: успех, `ErrNotEnoughPoints`, не уходит в минус; две горутины покупают
      награду при баллах ровно на одну → одна выдача
- [ ] `Redeem`: успех; повтор → `ErrAlreadyRedeemed`; чужой код → `ErrNotFound`;
      код другого tenant не находится
- [ ] Инвайты: создание, истечение, повторное использование, уже существующий member;
      `RemoveMember` владельца → `ErrOwnerImmutable`
- [ ] `Stats` считает клиентов, визиты за 7/30 дней, выдачи за 30 дней
- [ ] `Scan` возвращает `Kind` по префиксу и прокидывает ошибки операций

## Ручная проверка

UI здесь нет. Достаточно: `make test-integration` и просмотр результата в БД
после тестов (`select * from members join member_invites …` в базе
`bonusly_test_loyalty`).
