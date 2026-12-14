# Деплой и эксплуатация

## Состав

- **Основной VPS (РФ)** — приложение, PostgreSQL и Caddy через Docker Compose.
  База с персональными данными граждан РФ находится на территории РФ (ч. 5 ст. 18 152-ФЗ).
- **Прокси VPS (за рубежом)** — SOCKS5 для исходящих вызовов `api.telegram.org`
  (из РФ они замедлены). Только поверх шифрованного туннеля, см. ниже.

Входящие вебхуки Telegram идут напрямую на основной VPS — они не замедляются.

## Первый запуск

1. **VPS**: любой хостинг в РФ (Timeweb, Selectel, VK Cloud), 1 vCPU / 1 ГБ достаточно
   на пилот. Ubuntu 22.04/24.04.
2. **DNS**: A-запись домена на адрес VPS.
3. ** Firewall**: `ufw allow 22,80,443/tcp`, `ufw allow 443/udp`, `ufw enable`.
4. **Docker**: официальная документация Docker (`docker-compose-plugin`, версия ≥ 2.24).
5. **Код**: `git clone` репозитория в `/opt/bonusly`.
6. **`.env`** в корне репозитория (по образцу `.env.example`):

   ```
   ENV=prod
   LOG_LEVEL=info
   DATABASE_URL=postgres://bonusly:bonusly@postgres:5432/bonusly?sslmode=disable   # переопределяется compose
   MASTER_BOT_TOKEN=…
   WEBHOOK_BASE_URL=https://bonusly.example.com
   TOKEN_ENC_KEY=<make key>
   TG_PROXY=socks5://user:pass@10.10.0.1:1080
   PLATFORM_ADMIN_TG_ID=<твой Telegram id>
   PAYMENT_DETAILS=<реквизиты СБП>
   BONUSLY_DOMAIN=bonusly.example.com
   DATA_DIR=/data
   HEALTHCHECK_URL=https://bonusly.example.com
   ```

   Для `DATA_DIR` примонтируйте том: добавьте в оверлей `app.volumes: - app_data:/data`
   и `volumes: app_data:` (иначе фото пропадут при пересборке контейнера).
7. **Запуск**:

   ```bash
   docker compose -f deploy/docker-compose.yml -f deploy/docker-compose.prod.yml up -d --build
   curl -fsS https://bonusly.example.com/healthz
   ```

   При старте приложение применяет миграции, ставит вебхук мастер-бота и поднимает
   все активные боты заведений.

## Обновление версии

```bash
cd /opt/bonusly && git pull
docker compose -f deploy/docker-compose.yml -f deploy/docker-compose.prod.yml up -d --build app
docker image prune -f
```

Миграции применяются автоматически при старте новой версии; они написаны так,
что старая версия продолжает работать во время обновления (только добавление
колонок и таблиц).

**Откат**: `git checkout <предыдущий тег>` и повторить сборку. Откатывать миграции
вручную (`goose down`) не нужно: старый код игнорирует новые колонки.

## Бэкапы

```bash
sudo install -m 755 deploy/backup.sh /opt/bonusly/deploy/   # уже в репозитории
sudo mkdir -p /var/backups/bonusly && sudo chown "$(id -u)" /var/backups/bonusly
crontab -e   # добавить:
15 3 * * * /opt/bonusly/deploy/backup.sh >> /var/log/bonusly-backup.log 2>&1
```

Хранение — 14 дней в `/var/backups/bonusly` (`KEEP_DAYS`). Для пилота копируйте
архивы вручную на другую машину; автоматически (rclone в S3-совместимое хранилище) —
после пилота.

**Восстановление** (останавливает приложение, заменяет всю базу):

```bash
deploy/restore.sh /var/backups/bonusly/bonusly_2026-12-14_03-15.sql.gz
```

## Мониторинг

`deploy/healthcheck.sh` проверяет `/healthz` и `/readyz` снаружи и пишет оператору
в мастер-бот: одно сообщение при падении, повтор раз в час, «восстановился» при
подъёме.

```bash
sudo mkdir -p /var/lib/bonusly && sudo chown "$(id -u)" /var/lib/bonusly
crontab -e   # добавить:
*/5 * * * * /opt/bonusly/deploy/healthcheck.sh >> /var/log/bonusly-health.log 2>&1
```

Скрипт читает `.env` репозитория; нужны `MASTER_BOT_TOKEN`, `PLATFORM_ADMIN_TG_ID`,
`HEALTHCHECK_URL` (или `WEBHOOK_BASE_URL`) и, при наличии, `TG_PROXY`.

Логи приложения — JSON в stdout контейнера: `docker compose logs -f app`.
Токены ботов и сообщения пользователей в логи не пишутся.

## Прокси для Telegram API

Голый SOCKS5 через открытый интернет **не подходит**: между VPS он гоняет токены
ботов и сообщения клиентов открытым текстом. Порядок:

1. **WireGuard-туннель** между VPS (конфиги: `deploy/socks/wg0.conf.example`).
   Держите порт WireGuard закрытым для всех, кроме адреса второго VPS.
2. **SOCKS5-сервер** на зарубежном VPS, привязанный к адресу внутри туннеля,
   с логином и паролем (`deploy/socks/3proxy.cfg`).
3. На основном VPS: `TG_PROXY=socks5://user:pass@10.10.0.1:1080`.

Резервный вариант без прокси — собственный Telegram Bot API server на зарубежном VPS
и `http://10.10.0.1:8081` как база API (в коде — `tgx.DefaultAPIBase`); для пилота
не требуется.

## Перенос на другой сервер

1. `deploy/backup.sh` на старом сервере, скопировать архив и `.env` на новый.
2. На новом: шаги «Первый запуск», затем `deploy/restore.sh <архив>`.
3. `DATA_DIR` с фото скопировать вручную (rsync).
