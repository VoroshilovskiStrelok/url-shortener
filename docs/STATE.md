# STATE — url-shortener / Слой 2

> Перезаписывается целиком после каждого закрытого шага. Не дополняется.
> Журнал решений — `docs/DECISIONS.md`. Как развернуть — `RUNBOOK.md`.

```yaml
layer: 2
step: S6 / S10 — systemd-юнит, hardening и лимиты
updated: 2026-12-01
repo: /mnt/storage/PetP-server/url_shortener/url-shortener
git_branch: main
code_build: OK (CGO_ENABLED=0, go vet чист, go test ./... — 6 пакетов OK)
runtime_verified: ДА (S5, бинарник sha256 c829d99f…)
last_artifact: bin/url-shortener  # в .gitignore, sha256 c829d99f7236cf61d7d49c15b4390e7dca6ba2e92cc493b8fbb316b2843a31c0

vm:
  name: ubuntuNik
  hypervisor_host: home-jump
  os: Ubuntu 26.04.1 LTS "resolute", kernel 7.0.0-44-generic
  ip_hostonly: 192.168.56.101
  user: petprojectubuntu
  sudo: требует пароль -> привилегированные команды выполняет владелец
  access: агент ходит по ключу Ed25519 владельца
  packages_required: [curl, openssl, tmux]

postgresql:
  version: 18
  database: urlshortener_db
  role: urlshortener                   # scram-sha-256
  listen: 127.0.0.1:5432

redis:
  version: 8.0.5
  listen: 127.0.0.1:6379
  maxmemory: 256mb, policy allkeys-lru, appendonly yes
  acl: "default off; admin ~* +@all; urlshortener ~cache:* +@read +@write +ping +hello +client|setinfo"

env_file:
  path: /opt/petproject/.env
  mode: "600 appsvc:appsvc"
  contains: [DATABASE_URL, REDIS_ADDR, REDIS_PASSWORD]
  pending: [HTTP_USER, HTTP_PASSWORD]   # добавить перед systemd-этапом; REDIS_USER имеет дефолт urlshortener в коде

app_runtime:
  binary: /tmp/url-shortener           # до S6; целевое место /opt/petproject/app/url-shortener
  verified: "health 200, ready 200, POST 200, GET 302, DELETE 200 -> 404, cache hit 0->1, ключ снят, graceful shutdown"
```

## Закрыто

| Шаг | Что сделано | Проверка |
|---|---|---|
| S0 | RUNBOOK v2 и файлы состояния, приведённые к фактической ОС | `RUNBOOK.md`, `docs/*` |
| S1 | `.gitignore`; артефакты и локальные секреты убраны из индекса | `git ls-files` чист |
| S2 | `pgx/v5`, `go-redis/v9`, cache-aside, env-конфиг, `/health` + `/ready`, `DELETE`, graceful shutdown | сборка, `go vet`, тесты |
| S3 | PostgreSQL 18, роль `urlshortener`, БД, `DATABASE_URL` в `.env` | TCP под ролью, только loopback |
| S4 | Redis 8.0.5, loopback, `maxmemory`, ACL в конфиге | `NOPERM`/`NOAUTH`, `PONG` после рестарта |
| S5 | Первый запуск приложения под `appsvc` против PG и Redis | `/ready` 200, кэш `0 -> 1` попадание, инвалидация, graceful shutdown |
| — | Исправлены два бага, найденные на S5: фатальный нечитаемый `.env` (`1596dee`) и `WRONGPASS` из-за отсутствия ACL-пользователя в клиенте (`d476f60`) | регрессионные тесты |

## Отложено по решению владельца

| Что | Почему | Напоминание |
|---|---|---|
| `config/local.yaml` с паролем в открытом виде | Владелец: не трогать до реального тестирования | **Предупредить перед публикацией/деплоем**: пароль в истории git, учётку сменить, файл удалить |

## Дальше

| Шаг | Содержание |
|---|---|
| S6 | **Сейчас:** `petproject.service` — установка бинарника в `/opt/petproject/app`, unit с hardening и лимитами cgroups, `enable --now`, проверка `kill -9` и `/sys/fs/cgroup` |
| S7 | Nginx: reverse proxy на 127.0.0.1:8000, статика `/static/`, TLS |
| S8 | `deploy.sh` (атомарная подмена) + `smoke-test.sh` (с учётом BasicAuth) |
| S9 | Миграция SQLite→PG на снапшоте `acceptance-test` |
| S10 | Финальная приёмка по DoD (`RUNBOOK.md` §14.4) |

## Предупреждения для следующей сессии

- Перед S6 нужен снапшот: сейчас рабочее состояние PG+Redis нигде не зафиксировано,
  существующий снапшот снят до их установки.
- `.env` пока без `HTTP_USER`/`HTTP_PASSWORD` — BasicAuth на `POST`/`DELETE` выключен.
  Добавить на S6 и проверить, что запросы без креденшелов получают `401`.
- `sudo` требует пароль: перед блоком `sudo -v`, в фоне только `sudo -n` и `</dev/null`,
  иначе фоновый `sudo` остановится с `STAT=T` и команда не выполнится.
- `user default off` в Redis: диагностика только через `--user admin`.
- Перед реальным деплоем напомнить про `config/local.yaml`.
