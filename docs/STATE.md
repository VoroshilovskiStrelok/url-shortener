# STATE — url-shortener / Слой 2

> Перезаписывается целиком после каждого закрытого шага. Не дополняется.
> Журнал решений — `docs/DECISIONS.md`. Как развернуть — `RUNBOOK.md`.

```yaml
layer: 2
step: S4 / S10 — установка и настройка Redis 8.0.5 на ВМ
updated: 2026-12-01
repo: /mnt/storage/PetP-server/url_shortener/url-shortener
git_branch: main
code_build: OK (CGO_ENABLED=0, go vet чист, go test ./... — все пакеты OK)
runtime_verified: НЕТ — приложение на стенде ещё не запускалось (шаг S5)

vm:
  name: ubuntuNik
  hypervisor_host: home-jump           # VirtualBox 7.2.22, запущена headless
  disk: /mnt/storage/ubuntuvm/ubuntuNik/ubuntuNik.vdi
  os: Ubuntu 26.04.1 LTS "resolute"
  kernel: 7.0.0-44-generic
  ip_hostonly: 192.168.56.101          # enp0s8; enp0s3 = NAT 10.0.2.15
  user: petprojectubuntu
  sudo: требует пароль -> привилегированные команды выполняет владелец
  access: агент ходит по ключу Ed25519 владельца (добавлен в authorized_keys)
  resources: 5 vCPU, 3.4 GB RAM, 25 GB disk (12 GB свободно)

postgresql:
  version: 18
  cluster: "18 main 5432 online postgres /var/lib/postgresql/18/main"
  database: urlshortener_db
  role: urlshortener                   # LOGIN, scram-sha-256
  listen: 127.0.0.1:5432               # только loopback, проверено ss
  password_encryption: scram-sha-256
  pg_hba_loopback: "host all all 127.0.0.1/32 scram-sha-256"

env_file:
  path: /opt/petproject/.env
  mode: "600 appsvc:appsvc"
  contains: [DATABASE_URL]
  pending: [REDIS_ADDR, REDIS_PASSWORD, HTTP_ADDR, HTTP_USER, HTTP_PASSWORD, LOG_LEVEL]

redis:
  installed: нет
  planned: "redis-server 8.0.5 из штатного apt"
```

## Закрыто

| Шаг | Что сделано | Проверка / артефакт |
|---|---|---|
| S0 | RUNBOOK v2 + файлы состояния; руководство приведено к фактической ОС (26.04, PG 18, Redis 8, Nginx 1.28.3) | `RUNBOOK.md`, `docs/*` |
| S1 | `.gitignore` дополнен; `storage/storage.db` и `local.env` убраны из индекса | `git ls-files` чист |
| S2 | PostgreSQL-драйвер `pgx/v5` + `pgxpool`, Redis-клиент `go-redis/v9`, cache-aside, env-конфиг, `/health` + `/ready`, `DELETE`, graceful shutdown, фикс `%w` | сборка + `go vet` + тесты |
| S3 | Установлен PostgreSQL 18, созданы роль `urlshortener` и БД `urlshortener_db` | `pg_lsclusters` → 18 main online |
| S3 | `DATABASE_URL` записан в `/opt/petproject/.env` (600, appsvc) | `ls -l` → `-rw------- appsvc appsvc` |
| S3 | Проверки: шифрование паролей, `pg_hba`, TCP-подключение под ролью, только loopback | `scram-sha-256`; `urlshortener \| urlshortener_db`; `127.0.0.1:5432` |
| — | Удалён дубликат `docs/RUNBOOK.md` (устаревшая копия) | `docs/` содержит только STATE/DECISIONS/MIGRATION |

## Отложено по решению владельца

| Что | Почему | Напоминание |
|---|---|---|
| `config/local.yaml` с паролем в открытом виде | Владелец: не трогать до реального тестирования | **Предупредить перед первым реальным деплоем**: пароль остаётся в истории git, учётку сменить, файл удалить |

## Дальше

| Шаг | Содержание |
|---|---|
| S4 | **Сейчас:** Redis 8.0.5 — `redis.conf` (loopback, `maxmemory`), ACL (`default off` + `admin` + `urlshortener`), `REDIS_*` в `.env`, проверка прав и перезапуска |
| S5 | Сборка `CGO_ENABLED=0` на bastion → доставка на ВМ → **первый запуск приложения** и проверка эндпоинтов |
| S6 | `petproject.service`: hardening, лимиты, проверка `kill -9` и cgroup |
| S7 | Nginx: reverse proxy на 127.0.0.1:8000, статика `/static/`, TLS |
| S8 | `deploy.sh` + `smoke-test.sh` |
| S9 | Миграция SQLite→PG на снапшоте `acceptance-test` |
| S10 | Финальная приёмка по DoD (`RUNBOOK.md` §14.4) |

## Предупреждения для следующей сессии

- **`runtime_verified: НЕТ`.** Приложение ни разу не запускалось против реальных PG и Redis —
  это шаг S5. До него нельзя утверждать, что интеграция работает.
- `sudo` на ВМ требует пароль: привилегированные команды выполняет владелец, агент готовит блоки.
- `user default off` в Redis означает, что для диагностики нужен `--user admin`
  (пароль восстанавливается из `/etc/redis/redis.conf`, см. RUNBOOK §5.4).
- Снапшот перед любым риском делает человек. Актуальный снапшот снят 01.12.
- Перед реальным деплоем напомнить про `config/local.yaml`.
