# STATE — url-shortener / Слой 2

> Перезаписывается целиком после каждого закрытого шага. Не дополняется.
> Журнал решений — `docs/DECISIONS.md`. Как развернуть — `RUNBOOK.md`.

```yaml
layer: 2
step: S3 / S10 — установка PostgreSQL 18 на ВМ
updated: 2026-12-01
repo: /mnt/storage/PetP-server/url_shortener/url-shortener
git_branch: main
code_build: OK (CGO_ENABLED=0, go vet чист, go test ./... — все пакеты OK)
runtime_verified: НЕТ — PostgreSQL и Redis на стенде ещё не поднимались

vm:
  name: ubuntuNik
  hypervisor_host: home-jump           # VirtualBox 7.2.22, ВМ запущена headless
  disk: /mnt/storage/ubuntuvm/ubuntuNik/ubuntuNik.vdi
  os: Ubuntu 26.04.1 LTS "resolute"    # НЕ 22.04, как было в исходном описании
  kernel: 7.0.0-44-generic
  ip_hostonly: 192.168.56.101          # enp0s8, host-only; enp0s3 = NAT 10.0.2.15
  user: petprojectubuntu
  sudo: требует пароль -> привилегированные команды выполняет владелец
  resources: 5 vCPU, 3.4 GB RAM, 25 GB disk (12 GB свободно)
  installed: nginx 1.28.3 (active), ssh (active), ufw (active), git
  absent: postgresql, redis-server, go, psql, sqlite3, redis-cli
  users: appsvc (uid 997), petproject-dev (gid 1001, члены: petprojectubuntu, appsvc)
  app_dir: /opt/petproject/app (appsvc:petproject-dev, setgid, 2775)
  env_file: /opt/petproject/.env — ещё НЕ создан
  snapshots_dir: /mnt/storage/ubuntuvm/ubuntuNik/Snapshots/ (снят снапшот 01.12 17:36)
```

## Закрыто

| Шаг | Что сделано | Артефакт |
|---|---|---|
| S0 | RUNBOOK v2 под Go + PG + Redis; файлы состояния | `RUNBOOK.md`, `docs/*` |
| S0 | RUNBOOK приведён к фактической ОС: Ubuntu 26.04, PostgreSQL 18, Redis 8.0.5, Nginx 1.28.3 | `RUNBOOK.md` |
| S1 | `.gitignore` закрывает `local.env`, `storage/*.db`, дампы, CSV; из индекса убраны `storage/storage.db` и `local.env` | `.gitignore` |
| S2 | `mattn/go-sqlite3` → `jackc/pgx/v5` + `pgxpool`; добавлен `redis/go-redis/v9` и cache-aside | `internal/storage/postgres/`, `internal/cache/`, `internal/service/` |
| S2 | Конфиг — переменные окружения; `/health` (liveness) и `/ready` (PG + Redis); `DELETE /{alias}` + BasicAuth; graceful shutdown | `internal/config/`, `internal/http-server/handlers/`, `cmd/url-shortener/main.go` |
| S2 | Исправлена обёртка ошибок (`%w`): отсутствующий alias → 404 | `redirect.go`, `postgres.go` |
| S2 | Тесты: cache-aside (5), DELETE (3), редирект 404 | `internal/service/url_test.go`, `remove_test.go`, `redirect_test.go` |
| S2 | Скрипт миграции и README с командами сборки | `scripts/migrate-sqlite-to-pg.sh`, `README.md` |
| — | Агенту открыт доступ на ВМ по ключу; ВМ запущена, host-only сеть поднята | — |

## Отложено по решению владельца

| Что | Почему | Напоминание |
|---|---|---|
| `config/local.yaml` с паролем в открытом виде | Владелец: не трогать до реального тестирования | **Предупредить перед первым реальным деплоем**: пароль остаётся в истории git, учётку сменить, файл удалить |

## Дальше

| Шаг | Содержание |
|---|---|
| S3 | **Сейчас:** PostgreSQL 18: роль `urlshortener`, БД `urlshortener_db`, `pg_hba`, `DATABASE_URL` в `/opt/petproject/.env`, проверка TCP |
| S4 | Redis 8.0.5: `redis.conf` (loopback, `maxmemory`), ACL-пользователь, проверка |
| S5 | Сборка `CGO_ENABLED=0` на bastion → доставка на ВМ → **первая проверка рантайма** |
| S6 | `petproject.service`: hardening, лимиты, проверка `kill -9` и cgroup |
| S7 | Nginx: reverse proxy на 127.0.0.1:8000, статика `/static/`, TLS |
| S8 | `deploy.sh` + `smoke-test.sh` |
| S9 | Миграция SQLite→PG на снапшоте `acceptance-test` |
| S10 | Финальная приёмка по DoD (`RUNBOOK.md` §14.4) |

## Предупреждения для следующей сессии

- **`runtime_verified: НЕТ`.** Проверены компиляция, `go vet` и unit-тесты. Реального запуска
  против PostgreSQL и Redis не было — это шаг S5.
- `sudo` на ВМ требует пароль: привилегированные команды выполняет владелец, агент готовит блоки.
- Снапшот перед любым риском делает человек. Текущий снапшот снят 01.12 перед изменениями.
- Собирать бинарник на bastion (`GOOS=linux GOARCH=amd64 CGO_ENABLED=0`); Go из `apt` не
  подходит — модуль требует `go 1.26`.
- Перед реальным деплоем напомнить про `config/local.yaml`.
