# T09 — Юрчасть: оферта, политика, согласия

Размер: S · Волна 2 · Зависит от: T01 · Открывает: T06 (общий `web/embed.go`)

## Цель

Согласие на обработку ПДн фиксируется в БД, а не просто переводит на следующий
шаг; оферта и политика доступны по ссылке прямо из кнопки согласия и из
приветствия клиента.

## Что прочитать

- `docs/02-business.md` — весь
- `docs/tasks/README.md` — «Правила»
- `internal/bot/master/{master.go,texts.go,fsm.go}` — `onConsent`, `consentKB`
- `internal/server/server.go`, `internal/db/queries/onboarding.sql`

## Нужно сделать

1. **Документы** — `web/legal/offer.html` и `web/legal/privacy.html` (статичный
   HTML, читаемая печать, без внешних ресурсов). Черновики для самозанятого
   оператора платформы: оферта (предмет, тариф 990 ₽/мес и триал 14 дней, порядок
   оплаты через СБП и чеки НПД, приостановка, ответственность, изменение условий),
   политика (кто оператор, какие данные: tg_id, username, код карты, история
   баллов; зачем; где хранятся — серверы в РФ; сроки; права субъекта; роли
   платформы и заведения — заведение тоже оператор данных своих клиентов).
   Места, которые заполняет владелец проекта, — плейсхолдерами `[[ФИО]]`,
   `[[ИНН]]`, `[[реквизиты для оплаты]]`, `[[почта для запросов]]`.
2. **Раздача**: `web/embed.go` (`package web`, `//go:embed legal`, `FS embed.FS`)
   и публичный маршрут `GET /legal/{page}` для `offer` и `privacy` — без
   авторизации, с `Content-Type: text/html; charset=utf-8`. T06 расширит embed
   и маршруты для Mini App.
3. **Миграция `00004_consents.sql`**:
   `CREATE TABLE owner_consents (tg_id BIGINT PRIMARY KEY, accepted_at TIMESTAMPTZ
   NOT NULL DEFAULT now(), offer_version TEXT NOT NULL)`.
4. **Фиксация согласия**: `onConsent` перед переходом к `StepAwaitToken` делает
   `UpsertOwnerConsent(tg_id, OfferVersion)`; ошибка записи → `textGenericError`,
   шаг не меняется. `const OfferVersion = "2026-12"` — менять при изменении текста.
5. **Кнопки**: в клавиатуре согласия вторая строка — «Оферта» и «Политика
   конфиденциальности» (URL-кнопки). `master.Deps` получает `LegalBaseURL`
   (= `WEBHOOK_BASE_URL`).
6. **`docs/06-legal-checklist.md`**: уведомление РКН по шагам, что заполнить
   в документах перед пилотом, чеки НПД «Мой налог», напоминание: документы —
   черновики, перед пилотом согласовать с юристом/бухгалтером.

## Контракты

```
GET /legal/offer    → text/html
GET /legal/privacy  → text/html
GET /legal/other    → 404
```

```go
// internal/bot/master
const OfferVersion = "2026-12"
// Deps.LegalBaseURL string — база для ссылок на документы
```

Новый запрос в `consents.sql`: `UpsertOwnerConsent :exec`
(`ON CONFLICT (tg_id) DO UPDATE SET accepted_at = now(), offer_version = EXCLUDED.offer_version`).

Ссылка на политику в приветствии клиента (T04) — `{WebhookBaseURL}/legal/privacy`:
страница с этой задачей начинает открываться.

## Файлы

Можно: `web/embed.go`, `web/legal/*`, `internal/server/server.go` (только `/legal`),
`internal/db/migrations/00004_consents.sql`, `internal/db/queries/consents.sql`
(+ `make sqlc`), `internal/bot/master/{master.go,texts.go}`, `cmd/bonusly/main.go`
(одна строка), `docs/06-legal-checklist.md`.

Не трогать: `internal/bot/child`, `internal/api`, `internal/loyalty`, остальные миграции.

Новые зависимости: нет.

## Критерии приёмки

- [ ] `make build vet test` зелёные
- [ ] Нажатие «Принимаю условия» создаёт строку в `owner_consents` с версией оферты;
      повторное — обновляет дату; текст без нажатия дальше не пускает (уже так)
- [ ] Ошибка записи согласия не переводит на следующий шаг
- [ ] `/legal/offer`, `/legal/privacy` — 200 HTML; `/legal/unknown` — 404;
      страницы без внешних запросов (нет `https://` в `<script>`/`<link>`)
- [ ] Клавиатура согласия содержит обе ссылки; они открываются из Telegram
- [ ] В документах и чек-листе нет реальных персональных данных

## Ручная проверка

1. Relay мастер-бота: `/start` → под кнопкой согласия ссылки «Оферта» и «Политика»
   открываются (локально `WEBHOOK_BASE_URL` недоступен из Telegram — проверить
   страницы в браузере: `http://127.0.0.1:8080/legal/offer`).
2. Нажать «Принимаю условия» → `psql "$DATABASE_URL" -c "select * from owner_consents"`.
3. `/cancel`, `/start`, снова согласиться → `accepted_at` обновился, строка одна.
