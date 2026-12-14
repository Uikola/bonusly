# T08 — Инфраструктура и деплой

Размер: M · Волна 1 · Зависит от: — · Открывает: T06 (стенд), T10

## Цель

Один набор файлов, по которому приложение и Caddy поднимаются на VPS в РФ,
бэкапы делаются по расписанию, падение сервиса приходит алертом в Telegram.
Плюс безопасная схема прокси для Telegram API.

## Что прочитать

- `docs/tasks/README.md` — «Решения» (пункт 9)
- `docs/01-architecture.md` — «Инфраструктура», `docs/02-business.md` — «152-ФЗ»
- `deploy/*`, `.env.example`, `Makefile`, `.gitignore`, `cmd/bonusly/main.go` (какие env читаются)

## Нужно сделать

1. **`.dockerignore`** (в корне): `.env`, `.git`, `bin/`, `data/`, `.idea/`, `.opencode/`,
   `docs/`. `COPY . .` иначе отправляет секреты из `.env` в контекст сборки.
   Файл уже создан в репозитории — проверить и дополнить при необходимости.
2. **`deploy/docker-compose.yml`** (база, dev): Postgres только на `127.0.0.1:5432`;
   `restart: unless-stopped` для обоих сервисов; `healthcheck` приложения
   (`wget -qO- http://127.0.0.1:8080/healthz`, в alpine есть busybox wget);
   лимиты логов json-file (10 МБ × 5); `depends_on: app: condition: service_healthy`
   нигде не нужен, но у app — `postgres: service_healthy`.
3. **`deploy/docker-compose.prod.yml`** (оверлей): сервис `caddy` (`caddy:2-alpine`,
   порты 80, 443/tcp, 443/udp, тома `Caddyfile`, `caddy_data`, `caddy_config`,
   restart), домен через env `BONUSLY_DOMAIN`; у `app` порт на хост не публикуется
   (`!reset` в оверлее — указать требуемую версию Compose в runbook).
4. **`deploy/Caddyfile`**: `{$BONUSLY_DOMAIN}`, `encode zstd gzip`,
   `reverse_proxy app:8080`, `request_body { max_size 4MB }` (фото до 3 МБ),
   заголовки для Mini App (`X-Content-Type-Options`, `Referrer-Policy`), доступ
   к логам без токенов.
5. **Бэкапы**: `deploy/backup.sh` — `pg_dump` через `docker compose … exec -T`,
   gzip в `/var/backups/bonusly/`, хранение 14 дней, проверка, что файл не пуст;
   `deploy/restore.sh` — восстановление из файла с подтверждением. Примеры строк
   crontab в runbook.
6. **Мониторинг**: `deploy/healthcheck.sh` — `/healthz` и `/readyz` снаружи
   (домен из env); при сбое одно сообщение в Telegram через мастер-бота
   (`sendMessage`, получатель `PLATFORM_ADMIN_TG_ID`), без спама: состояние
   в файле, повтор — раз в час, «восстановилось» — отдельным сообщением.
   Токен скрипт берёт из `.env` на сервере и не выводит.
7. **Прокси для Telegram API** — `docs/05-deploy.md`, раздел «Зарубежный VPS»:
   WireGuard между VPS (конфиги-примеры в `deploy/socks/`), SOCKS5-сервер
   (например, 3proxy) с логином-паролем, привязанный к адресу внутри туннеля;
   на основном VPS — `TG_PROXY=socks5://user:pass@10.x.x.x:1080` через туннель.
   Голый SOCKS5 через интернет запрещён: токены ботов и сообщения идут открытым текстом.
8. **`docs/05-deploy.md`** — runbook: создание VPS (Тимвеб/Селектел/VK Cloud), DNS,
   `ufw` (22, 80, 443), установка Docker Compose, `.env` на сервере, запуск с
   оверлеем, бэкапы по cron, `healthcheck.sh` по cron, обновление версии
   (`git pull` → `compose up -d --build`), откат, перенос на другой сервер.
9. **CI (опционально)**: `.github/workflows/ci.yml` — `make vet`, `make test`,
   сборка Docker-образа.
10. `README.md` — раздел «Деплой» со ссылкой на runbook; `.env.example` — новые
    переменные (`BONUSLY_DOMAIN`, `PLATFORM_ADMIN_TG_ID`).

## Контракты

```bash
# dev
docker compose -f deploy/docker-compose.yml up -d postgres
# prod
docker compose -f deploy/docker-compose.yml -f deploy/docker-compose.prod.yml up -d --build
docker compose -f deploy/docker-compose.yml -f deploy/docker-compose.prod.yml config -q
```

Скрипты: `set -euo pipefail`, читают `.env` из корня репозитория (путь можно
переопределить), печатают понятные ошибки, не выводят секреты.

## Файлы

Можно: `.dockerignore`, `deploy/**`, `docs/05-deploy.md`, `README.md`,
`.env.example`, `.github/**`.

Не трогать: `internal/**`, `cmd/**`, миграции, остальные доки.

Новые зависимости: нет.

## Критерии приёмки

- [ ] `docker compose -f deploy/docker-compose.yml -f deploy/docker-compose.prod.yml config -q` — без ошибок
- [ ] `caddy validate --config deploy/Caddyfile` проходит (в контейнере `caddy:2-alpine`)
- [ ] `.env` не попадает в образ: `docker build` с `COPY . .` не содержит файла
      (проверить через `docker history` / сборку промежуточного слоя)
- [ ] Локально: `backup.sh` создаёт архив, `restore.sh` восстанавливает в пустую базу
- [ ] Локально: `healthcheck.sh` при остановленном приложении присылает одно
      сообщение в Telegram, при восстановлении — «восстановилось», без спама
- [ ] В runbook нет реальных доменов, IP, токенов и паролей

## Ручная проверка

Полный прогон — на настоящем VPS, когда он появится (пилот). До этого: все
пункты критериев локально, включая сборку полного стека через оверлей
(`BONUSLY_DOMAIN=localhost`, Caddy с внутренним сертификатом).
