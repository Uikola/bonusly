# T05 — REST API для Mini App

Размер: L · Волна 3 · Зависит от: T02, T03 · Открывает: T06

## Цель

Бэкенд панели владельца и сканера сотрудника: авторизация по Telegram `initData`,
роли, сканирование кодов, каталог с фото, сотрудники, статистика, подписка.
Фронт — отдельная задача (T06), которая работает по контрактам отсюда.

## Что прочитать

- `docs/tasks/README.md` — «Общие контракты», «Параллельная работа»
- `docs/01-architecture.md` — «Сканер», «Панель владельца»
- `docs/02-business.md` — цена и условия подписки
- `internal/server/server.go`, `internal/config/config.go`
- `internal/tenants/service.go` — как расшифровывается токен tenant
- `docs/tasks/T02-loyalty-domain.md` — контракт `loyalty.Service`

Спецификация Telegram Mini Apps (валидация `initData`, «Validating data received
via the Mini App»): сверяться с официальной документацией, не с памятью.

## Нужно сделать

1. **Авторизация `initData`** (`internal/api/initdata.go`):
   - заголовок `X-Telegram-Init-Data`; пары `k=v` через `&`, значения URL-decoded;
   - `data_check_string` — все пары, кроме `hash`, отсортированные по ключу,
     склеенные через `\n`; `secret_key = HMAC_SHA256(key = токен бота tenant,
     data = "WebAppData")`; `hash == hex(HMAC_SHA256(secret_key, data_check_string))`,
     сравнение за постоянное время;
   - `user` → `{id, is_bot, username, first_name}`; `is_bot` → отказ;
   - `auth_date` старше `INITDATA_MAX_AGE` (по умолчанию 24 ч) → `unauthorized`.
2. **Tenant и роль** (`middleware.go`): `{slug}` = `webhook_path` →
   `GetTenantByWebhookPath`; нет → 404 `tenant_not_found`; `status = suspended` →
   403 `tenant_suspended` (кроме `GET /subscription`); токен tenant расшифровывается
   на каждый запрос (дёшево, зато всегда свежий статус); `loyalty.Member` → роль.
3. **Хендлеры** по маршрутам ниже. Ошибки домена (`loyalty.Err*`) → коды из таблицы.
4. **Фото наград**: multipart `photo`, до 3 МБ, jpeg/png/webp (проверка через
   `image.DecodeConfig`), файл `DATA_DIR/rewards/{tenantID}/{rewardID}.{ext}`;
   `rewards.photo_path` хранит публичный путь `/media/{slug}/rewards/{id}`.
5. **Конфиг**: `DATA_DIR` (по умолчанию `./data`), `INITDATA_MAX_AGE`;
   `.gitignore` += `data/`.
6. **Проводка**: `server.Opts` получает `API *api.Deps` (nil → API не монтируется,
   существующие тесты сервера не меняются); `main` его заполняет.

## Контракты

```go
package api

type Deps struct {
    Pool           *pgxpool.Pool
    Queries        *gen.Queries
    Loyalty        Loyalty       // consumer-side интерфейс, см. T02
    Cipher         *tgx.Cipher
    DataDir        string
    MasterUsername string         // для ссылки на оплату
    MaxInitDataAge time.Duration
    Logger         *slog.Logger
}

func Mount(r chi.Router, d Deps)
```

Маршруты (`{slug}` — `webhook_path` tenant):

| Метод | Маршрут                             | Роль  | Тело → ответ                                                                 |
|-------|-------------------------------------|-------|------------------------------------------------------------------------------|
| GET   | `/api/{slug}/me`                    | любая | `{"tenant":{"id","title","username"},"role":"owner","user":{"id","username"}}` |
| GET   | `/api/{slug}/subscription`          | любая | `{"status","trial_ends_at","paid_until","price_rub":990,"pay_url"}`            |
| POST  | `/api/{slug}/scan`                  | любая | `{"code":"c-…"}` → результат скана (ниже)                                      |
| GET   | `/api/{slug}/rewards`               | любая | все награды, включая неактивные                                                |
| POST  | `/api/{slug}/rewards`               | owner | `{"title","cost_points"}` → 201 + награда                                       |
| PATCH | `/api/{slug}/rewards/{id}`          | owner | любое из `{"title","cost_points","active"}` → награда                          |
| DELETE| `/api/{slug}/rewards/{id}`          | owner | мягкое удаление: `active = false` (выдачи ссылаются на награду)                |
| POST  | `/api/{slug}/rewards/{id}/photo`    | owner | multipart `photo` → награда                                                    |
| DELETE| `/api/{slug}/rewards/{id}/photo`    | owner | → награда                                                                      |
| GET   | `/media/{slug}/rewards/{id}`        | —     | файл фото, без авторизации, `Cache-Control: public, max-age=31536000, immutable` |
| GET   | `/api/{slug}/members`               | owner | список сотрудников                                                             |
| POST  | `/api/{slug}/members`               | owner | `{"code":"123456"}` → 201 + сотрудник (код из `/join`, T04)                    |
| DELETE| `/api/{slug}/members/{id}`          | owner | → 204; владельца удалить нельзя → 409 `owner_immutable`                        |
| GET   | `/api/{slug}/stats`                 | любая | `loyalty.Stats` в snake_case                                                   |

Формы:

```
награда     {"id","title","cost_points","active","photo_url": string|null,"created_at"}
сотрудник   {"id","tg_id","username","role","created_at"}
скан        {"kind":"accrual","client":{"id","username"},"points":32,"delta":1}
            {"kind":"redemption","reward":"Капучино","client":{"id","username"}}
ошибка      {"error":"<код>","message":"<текст для пользователя>"}  — всегда этот вид
pay_url     https://t.me/{MasterUsername}?start=pay
```

Коды ошибок и HTTP-статусы:

| Код                 | HTTP | Когда                                       |
|---------------------|------|---------------------------------------------|
| `unauthorized`      | 401  | подпись неверна, устарела, `is_bot`         |
| `not_a_member`      | 403  | пользователь не сотрудник этого заведения   |
| `forbidden`         | 403  | роль не подходит (не owner)                 |
| `tenant_suspended`  | 403  | бот приостановлен                           |
| `tenant_not_found`  | 404  | неизвестный `{slug}`                        |
| `not_found`         | 404  | код / награда / сотрудник не найдены        |
| `validation`        | 400  | неверное тело (title 1–100 симв., cost 1–9999) |
| `cooldown`          | 409  | `loyalty.ErrCooldown` + `"points"` в ответе |
| `already_redeemed`  | 409  | `loyalty.ErrAlreadyRedeemed`                |
| `invite_invalid`    | 400  | `loyalty.ErrInviteInvalid`                  |
| `owner_immutable`   | 409  | `loyalty.ErrOwnerImmutable`                 |
| `payload_too_large` | 413  | фото больше 3 МБ                            |
| `unsupported_media` | 415  | не jpeg/png/webp                            |
| `internal`          | 500  | всё остальное (в лог с `err`)               |

Валидация: `title` 1–100 символов, `cost_points` 1–9999, код в `/scan` —
обрезанный, непустой, до 32 символов.

Новые sqlc-запросы в `rewards.sql`: `ListRewards`, `GetReward`, `UpdateReward`
(частичное обновление через `COALESCE`), `DeactivateReward`, `UpdateRewardPhoto`.

## Файлы

Можно: `internal/api/*`, `internal/server/server.go` (только `Opts.API` и `Mount`),
`internal/config/config.go`, `cmd/bonusly/main.go`, `internal/db/queries/rewards.sql`
(+ `make sqlc`), `.env.example`, `.gitignore`.

Не трогать: `internal/bot/**`, `internal/loyalty`, миграции, `internal/db/queries/*`
кроме `rewards.sql`.

Новые зависимости: нет.

## Критерии приёмки

- [ ] `make build vet test`, `make test-integration` зелёные
- [ ] Тесты `initdata`: корректная подпись проходит (хелпер сам подписывает данные
      тестовым токеном); изменённый `hash`, изменённый `user`, чужой токен,
      устаревший `auth_date`, `is_bot` → `unauthorized`
- [ ] Тесты хендлеров (`httptest`, фейки `Loyalty` и хранилища): роли;
      `suspended` tenant; все коды ошибок из таблицы; формы ответов
- [ ] Интеграционно (настоящая БД): `/scan` начисляет и гасит выдачу; CRUD наград;
      сотрудник по коду `/join`; `/stats`
- [ ] Фото сохраняется под `DATA_DIR` и отдаётся с `immutable`
- [ ] `GET /api/unknown/me` → 404 `tenant_not_found`; ответ всегда формата ошибки
- [ ] Существующие тесты `internal/server` не изменены и проходят

## Ручная проверка

Mini App требует публичный HTTPS, поэтому полный цикл на устройстве — в T06.
Здесь достаточно:

1. `make test-integration` — интеграционные тесты ходят в настоящую БД
   с подписанным тестовым токеном `initData`.
2. Запущенное приложение отвечает по контракту без клиента:
   - `GET /api/unknown/me` с любым заголовком → 404 `tenant_not_found`;
   - `GET /api/<webhook_path реального tenant>/me` без заголовка → 401 `unauthorized`;
   - `GET /media/<webhook_path>/rewards/1` → 404 формата ошибки.
3. В логах приложения нет токенов tenant (`grep` по логу после запросов).
