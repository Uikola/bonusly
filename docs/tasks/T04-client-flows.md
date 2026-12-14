# T04 — Клиентские флоу в чате child-бота

Размер: L · Волна 3 · Зависит от: T03 · Открывают: T06 (панель), T10

## Цель

Полный цикл лояльности без Mini App: клиент копит баллы и покупает награды
в чате, сотрудник начисляет и выдаёт, сканируя QR родной камерой телефона
или вводя код командой.

## Что прочитать

- `docs/tasks/README.md` — «Общие контракты», «Решения» (пункты 1, 5, 7)
- `docs/00-overview.md` — «Механика лояльности», «Способы сканирования»
- `docs/01-architecture.md` — «Клиент (chat child-бота)»
- `internal/bot/child/*`, `internal/bot/manager.go`
- `internal/loyalty/service.go` (контракты — в `docs/tasks/T02-loyalty-domain.md`)
- `internal/bot/master/{master.go,texts.go}` — стиль хендлеров и текстов

## Нужно сделать

Логика каждого шага — метод, который принимает распарсенный ввод и возвращает
`reply`, без `telebot.Context`. telebot-хендлеры только достают данные из `Update`
и отправляют `reply`. Так шаги тестируются с фейком `Loyalty`.

```go
type reply struct {
    Text    string
    KB      *tele.ReplyMarkup
    Photo   []byte // PNG с QR-кодом, если нужен
}
```

1. **`/start` без параметра**
   - сотрудник → `/help`-подобное меню сотрудника;
   - клиент (старый или только что зарегистрированный) → приветствие
     с названием заведения, строка про согласие с политикой
     (ссылка `{WebhookBaseURL}/legal/privacy`, страницы появятся в T09)
     и кнопки: «Моя карта», «Каталог наград», «Баланс».
2. **`/card`**: фото с QR (`https://t.me/{username}?start={card_code}`),
   подпись: баланс и сам код — для ввода вручную. Кнопка «Назад».
3. **`/catalog`**: inline-список активных наград («Капучино — 30»), до 10 штук,
   «Назад». Тап по награде → подтверждение: название, цена, баланс клиента,
   кнопки «Купить» / «Отмена».
4. **Покупка**: `loyalty.Issue`; успех → фото с QR выдачи
   (`…?start={code_secret}`) и «Покажи сотруднику»; `ErrNotEnoughPoints` →
   «Не хватает K баллов»; `ErrRewardUnavailable` → «Этой награды больше нет».
5. **`/balance`**: баллы, число непогашенных наград, последние 5 событий.
6. **Deep-link сканирование** (`/start` с параметром):
   - сотрудник + `c-…` → `loyalty.Scan(…, "scan")` → «+1 балл клиенту @u, баланс N»;
     `ErrCooldown` → «Балл уже начислен: не чаще раза в 5 минут»;
   - сотрудник + `r-…` → «Выдача «Капучино» клиенту @u подтверждена»;
     `ErrAlreadyRedeemed` → «Уже выдан», `ErrNotFound` → «Код не найден»;
   - клиент + любой код → «Этот код — для сотрудника, покажи его на кассе»
     и обычное приветствие (чужой QR не срабатывает).
7. **Команды сотрудника**: `/add <код>` и `/redeem <код>` (`source = "manual"`,
   те же тексты), `/join` → `loyalty.CreateInvite` → «Код сотрудника: 123456,
   покажи владельцу, действует 10 минут»; для сотрудника — «Ты уже сотрудник».
8. **Команды бота**: `setMyCommands` — `/start`, `/card`, `/catalog`, `/balance`,
   `/help` (регистрируются в `New`; `/join`, `/add`, `/redeem` в меню не выводить).
9. Имя клиента в сообщениях сотруднику: `@username`, иначе `#<id>`.

## Контракты

Расширить `child.Loyalty` (T03):

```go
type Loyalty interface {
    Member(ctx context.Context, tenantID, tgID int64) (loyalty.Member, bool, error)
    RegisterClient(ctx context.Context, tenantID, tgID int64, username string) (gen.Client, error)
    ClientByID(ctx context.Context, tenantID, clientID int64) (gen.Client, error)
    Accrue(ctx context.Context, p loyalty.AccrueParams) (loyalty.Accrual, error)
    Rewards(ctx context.Context, tenantID int64) ([]gen.Reward, error)
    Issue(ctx context.Context, tenantID, clientID, rewardID int64) (loyalty.Redemption, error)
    Redeem(ctx context.Context, tenantID int64, code string, memberID int64) (loyalty.Redemption, error)
    Redemptions(ctx context.Context, tenantID, clientID int64) ([]loyalty.Redemption, error)
    History(ctx context.Context, tenantID, clientID int64, limit int32) ([]gen.PointEvent, error)
    Scan(ctx context.Context, tenantID int64, code string, memberID int64, source string) (loyalty.ScanResult, error)
    CreateInvite(ctx context.Context, tenantID, tgID int64) (loyalty.Invite, error)
}
```

Callback-данные (уникальные строки telebot): `menu:card`, `menu:catalog`,
`menu:balance`, `buy:<reward_id>`, `buy_ok:<reward_id>`, `buy_no`, `home`.
Кнопка    «Купить» проверяет баланс через `Issue`, а не данным из кнопки.

`Deps` получает `WebhookBaseURL string` (ссылка на политику). Менеджер (T03)
прокидывает его при сборке.

QR-код: `github.com/skip2/go-qrcode` (чистый Go, без cgo), PNG в память,
`tele.Photo{File: tele.FromReader(bytes.NewReader(png))}`.

## Файлы

Можно: `internal/bot/child/*`, `internal/bot/manager.go` (только прокидывание
`WebhookBaseURL`), `cmd/bonusly/main.go` (одна строка проводки), `go.mod`/`go.sum`.

Не трогать: `internal/loyalty`, миграции, `internal/bot/master`, `internal/server`.

Новые зависимости: `github.com/skip2/go-qrcode`.

## Критерии приёмки

- [ ] `make build vet test` зелёные; `gofmt -l` пуст
- [ ] Тесты шагов с фейком `Loyalty`: `/start` клиента и сотрудника; каталог пустой
      и с наградами; подтверждение покупки при нехватке баллов; покупка успешна;
      deep-link `c-`/`r-` для сотрудника, все три ошибки; deep-link для клиента
      не вызывает `Scan`; `/join` для сотрудника и для клиента
- [ ] QR-код — валидный PNG с ожидаемым URL
- [ ] Клиент не может начислить себе балл никаким вводом
- [ ] `make test-integration` зелёный

## Ручная проверка

Аккаунт владельца — сотрудник, второй аккаунт — клиент. Relay на child-бота
(`delete-webhook -tenant N`, затем `relay -tenant N -skip-old`).

1. Клиент: `/start` → «Каталог» → тап по награде → «Купить» → «Не хватает K баллов».
2. Клиент: `/card` → QR. Сотрудник сканирует его родной камерой → открывается бот
   → «+1 балл клиенту». Повторное сканирование того же QR → кулдаун.
3. Сотрудник: `/add <код из подписи к QR>` → «не чаще раза в 5 минут» (кулдаун);
   через 5 минут тем же клиентом → «+1 балл».
4. Клиент: `/balance` → 2 балла → покупает награду за 2 → QR выдачи.
5. Сотрудник сканирует QR выдачи → «Выдача подтверждена»; повторно → «Уже выдан».
6. Клиент: `/add <код>` → «Ты не сотрудник»; сканирует чужой QR → «покажи его на кассе».
7. Второй сотрудник: `/join` → код; проверка кода появится в T05 (панель) —
   до этого `ApproveInvite` проверить интеграционным тестом T02.
