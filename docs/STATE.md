# STATE — url-shortener / Слой 2

> Перезаписывается целиком после каждого закрытого шага. Не дополняется.
> Журнал решений — `docs/DECISIONS.md`. Как развернуть — `RUNBOOK.md`.

```yaml
layer: 2
step: S5 / S10 — первый запуск приложения против реальных PG и Redis
updated: 2026-12-01
repo: /mnt/storage/PetP-server/url_shortener/url-shortener
git_branch: main
code_build: OK (CGO_ENABLED=0, go vet чист, go test ./... — все пакеты OK)
runtime_verified: НЕТ — приложение ещё ни разу не запускалось (это и есть шаг S5)

vm:
  name: ubuntuNik
  hypervisor_host: home-jump
  os: Ubuntu 26.04.1 LTS "resolute", kernel 7.0.0-44-generic
  ip_hostonly: 192.168.56.101          # enp0s8; enp0s3 = NAT
  user: petprojectubuntu
  sudo: требует пароль -> привилегированные команды выполняет владелец
  access: агент ходит по ключу Ed25519 владельца
  resources: 5 vCPU, 3.4 GB RAM, 25 GB disk

postgresql:
  version: 18
  cluster: "18 main 5432 online"
  database: urlshortener_db
  role: urlshortener                   # LOGIN, scram-sha-256
  listen: 127.0.0.1:5432               # только loopback

redis:
  version: 8.0.5                       # пакет 5:8.0.5-1ubuntu0.1, active + enabled
  listen: "127.0.0.1:6379, [::1]:6379" # только loopback
  maxmemory: 256mb
  maxmemory_policy: allkeys-lru
  persistence: appendonly yes
  acl:
    default: off                       # анонимный доступ даёт NOAUTH
    admin: "~* &* +@all"               # для диагностики
    urlshortener: "~cache:* +@read +@write +ping +hello +client|setinfo"
  acl_storage: директива user в /etc/redis/redis.conf (переживает перезапуск)
  notes: "redis.conf — root:redis 640, приложению не читается; диагностика через --user admin"

env_file:
  path: /opt/petproject/.env
  mode: "600 appsvc:appsvc"
  size: 223 bytes                      # DATABASE_URL + REDIS_ADDR + REDIS_PASSWORD
  pending: [HTTP_USER, HTTP_PASSWORD, LOG_LEVEL]   # HTTP_ADDR имеет дефолт в коде
```

## Закрыто

| Шаг | Что сделано | Проверка |
|---|---|---|
| S0 | RUNBOOK v2 + файлы состояния, приведённые к фактической ОС (26.04, PG 18, Redis 8, Nginx 1.28.3) | `RUNBOOK.md`, `docs/*` |
| S1 | `.gitignore` дополнен; `storage/storage.db` и `local.env` убраны из индекса | `git ls-files` чист |
| S2 | `pgx/v5` + `pgxpool`, `go-redis/v9`, cache-aside, env-конфиг, `/health` + `/ready`, `DELETE`, graceful shutdown, фикс `%w` | сборка + `go vet` + тесты |
| S3 | PostgreSQL 18: роль `urlshortener`, БД `urlshortener_db`, `DATABASE_URL` в `.env` | TCP под ролью, только loopback, `scram-sha-256` |
| S4 | Redis 8.0.5: loopback, `maxmemory 256mb`/`allkeys-lru`, ACL в конфиге (`default off` + `admin` + `urlshortener`), `REDIS_*` в `.env` | `NOPERM` на чужой ключ и `INFO`, `NOAUTH` анонимно, `PONG` после рестарта |
| — | Удалён дубликат `docs/RUNBOOK.md`; в диагностику добавлен случай `pipefail` + `head` | `9891f69` |

## Отложено по решению владельца

| Что | Почему | Напоминание |
|---|---|---|
| `config/local.yaml` с паролем в открытом виде | Владелец: не трогать до реального тестирования | **Предупредить перед первым реальным деплоем**: пароль остаётся в истории git, учётку сменить, файл удалить |

## Дальше

| Шаг | Содержание |
|---|---|
| S5 | **Сейчас:** запуск бинарника под `appsvc` против PG и Redis, проверка `/health`, `/ready`, `POST /`, `GET /{alias}`, `DELETE`, попадания в кэш |
| S6 | `petproject.service`: hardening, лимиты, проверка `kill -9` и cgroup |
| S7 | Nginx: reverse proxy на 127.0.0.1:8000, статика `/static/`, TLS |
| S8 | `deploy.sh` + `smoke-test.sh` |
| S9 | Миграция SQLite→PG на снапшоте `acceptance-test` |
| S10 | Финальная приёмка по DoD (`RUNBOOK.md` §14.4) |

## Предупреждения для следующей сессии

- **`runtime_verified: НЕТ`.** До завершения S5 нельзя утверждать, что приложение работает
  с PG и Redis: проверены только компиляция, `go vet`, unit-тесты и сами зависимости.
- `sudo` на ВМ требует пароль: запуск под `appsvc` и любые привилегированные команды
  выполняет владелец, агент готовит блоки.
- `.env` пока без `HTTP_USER`/`HTTP_PASSWORD` — значит, BasicAuth на `POST`/`DELETE` сейчас
  выключен. Перед systemd-этапом (S6) добавить и перезапустить.
- `user default off` в Redis: для диагностики нужен `--user admin`, пароль берётся из
  `/etc/redis/redis.conf` (файл root:redis 640, читается только через `sudo`).
- Снапшот перед любым риском делает человек. Актуальный снапшот снят 01.12.
- Перед реальным деплоем напомнить про `config/local.yaml`.
