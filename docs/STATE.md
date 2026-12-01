# STATE — url-shortener / Слой 2

> Перезаписывается целиком после каждого закрытого шага. Не дополняется.
> Журнал решений — `docs/DECISIONS.md`. Как развернуть — `RUNBOOK.md`.

```yaml
layer: 2
step: S3 / S10 — установка PostgreSQL 14 на ВМ
updated: 2026-12-01
repo: /mnt/storage/PetP-server/url_shortener/url-shortener
git_branch: main
worktree: см. git log
code_build: OK (CGO_ENABLED=0, go vet чист, go test ./... — все пакеты OK)
runtime_verified: НЕТ — реальные PostgreSQL и Redis на стенде ещё не поднимались
```

## Закрыто

| Шаг | Что сделано | Артефакт |
|---|---|---|
| S0 | Переписан RUNBOOK v2 под Go + PG + Redis, без Python | `RUNBOOK.md` |
| S0 | Созданы файлы состояния | `docs/STATE.md`, `docs/DECISIONS.md`, `docs/MIGRATION.sqlite-to-pg.md` |
| S1 | `.gitignore` закрывает `local.env`, `storage/*.db`, дампы и CSV | `.gitignore` |
| S1 | Из индекса git убраны `storage/storage.db` и `local.env` (файлы на диске не тронуты) | — |
| S2 | Драйвер заменён: `mattn/go-sqlite3` (CGO) → `jackc/pgx/v5` + `pgxpool` | `internal/storage/postgres/postgres.go` |
| S2 | Добавлен Redis-клиент `redis/go-redis/v9` и слой cache-aside | `internal/cache/cache.go`, `internal/service/url.go` |
| S2 | Конфиг переведён на переменные окружения, секретов в коде нет | `internal/config/config.go`, `.env.example` |
| S2 | Добавлены `/health` (liveness) и `/ready` (PG + Redis) | `internal/http-server/handlers/health/health.go` |
| S2 | Реализован `DELETE /{alias}` + BasicAuth на POST/DELETE | `internal/http-server/handlers/remove/remove.go` |
| S2 | Graceful shutdown: `SIGTERM` → `Shutdown` → `pgxpool.Close()` → `redis.Close()` | `cmd/url-shortener/main.go` |
| S2 | Исправлена обёртка ошибок (`%w`): `ErrURLNotFound` теперь даёт 404, а не 200 | `redirect.go`, `postgres.go` |
| S2 | Тесты: добавлены cache-aside, DELETE (200/404/500), редирект 404 | `internal/service/url_test.go`, `remove_test.go`, `redirect_test.go` |
| S2 | Скрипт миграции с защитой от повторной загрузки и сверкой контрольной суммы | `scripts/migrate-sqlite-to-pg.sh` |
| S2 | README: команды сборки, запуска и проверки | `README.md` |

## Отложено по решению владельца

| Что | Почему | Напоминание |
|---|---|---|
| `config/local.yaml` с паролем в открытом виде | Владелец: «пока не трогать, зашифруем когда будем реально тестировать» | **Предупредить владельца перед первым реальным деплоем**: пароль `mypass` остаётся в истории git и должен быть отозван/заменён, а файл — удалён из репозитория |

## Открытые вопросы

1. ~~TTL кэша~~ — подтверждено: `CACHE_TTL=300s`.
2. ~~Версия Redis~~ — выбрано: штатный `redis-server 6.0.16` из `apt` (стабильный пакет, обновления безопасности с системой; ACL есть с 6.0).
3. ~~BasicAuth~~ — подтверждено: оставляем на `POST`/`DELETE`, креды из `.env`.
4. ~~Статика~~ — подтверждено: префикс `/static/`.

## Дальше

| Шаг | Содержание |
|---|---|
| S3 | Снапшот → PostgreSQL 14 на ВМ: роль `urlshortener`, БД `urlshortener_db`, `pg_hba`, проверка TCP-подключения |
| S4 | Снапшот → Redis: `redis.conf` (loopback, `maxmemory`), ACL-пользователь, проверка |
| S5 | Сборка `CGO_ENABLED=0` на bastion → доставка на ВМ → запуск руками (первая проверка рантайма) |
| S6 | `petproject.service`: hardening, лимиты, проверка `kill -9` и cgroup |
| S7 | Nginx + TLS, статика на `/static/` |
| S8 | `deploy.sh` + `smoke-test.sh` |
| S9 | Миграция SQLite→PG на снапшоте `acceptance-test` через `scripts/migrate-sqlite-to-pg.sh` |
| S10 | Финальная приёмка по DoD (`RUNBOOK.md` §14.4) |

## Предупреждения для следующей сессии

- **`runtime_verified: НЕТ`.** Проверены только компиляция, `go vet` и unit-тесты. Реального
  запуска против PostgreSQL и Redis не было — это делается на ВМ на шаге S5.
- Любой шаг, затрагивающий PG/Redis/systemd/Nginx/SSH/UFW — только после снапшота,
  который делает **человек**.
- Собирать бинарник на bastion (`GOOS=linux GOARCH=amd64 CGO_ENABLED=0`); на ВМ Go из `apt`
  (1.18) не подходит — модуль требует `go 1.26`.
- Перед реальным деплоем напомнить про `config/local.yaml` (см. «Отложено»).
