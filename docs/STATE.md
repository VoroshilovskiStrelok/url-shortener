# STATE — url-shortener / Слой 2

> Перезаписывается целиком после каждого закрытого шага. Не дополняется.
> Журнал решений — `docs/DECISIONS.md`. Как развернуть — `RUNBOOK.md`.

```yaml
layer: 2
step: S7 / S10 — закрыт (кроме правила UFW для 443); следующий S8
updated: 2026-12-01
repo: /mnt/storage/PetP-server/url_shortener/url-shortener
git_branch: main
code_build: OK (CGO_ENABLED=0, go vet чист, go test ./... — 6 пакетов OK)
runtime_verified: ДА
last_artifact: "bin/url-shortener sha256 c829d99f… (установлен в /opt/petproject/app/url-shortener)"

vm:
  name: ubuntuNik
  hypervisor_host: home-jump
  os: Ubuntu 26.04.1 LTS "resolute", kernel 7.0.0-44-generic
  ip_hostonly: 192.168.56.101
  user: petprojectubuntu
  sudo: требует пароль -> привилегированные операции выполняет владелец
  access: агент ходит ключом Ed25519; ключ для Git вынесен отдельно (id_ed25519_github)
  packages_required: [curl, openssl, tmux]

postgresql:
  version: 18.6, cluster 18/main online
  database: urlshortener_db
  role: urlshortener (scram-sha-256)
  listen: 127.0.0.1:5432

redis:
  version: 8.0.5
  listen: 127.0.0.1:6379
  maxmemory: 256mb, allkeys-lru, appendonly yes
  acl: "default off; admin ~* +@all; urlshortener ~cache:* +@read +@write +ping +hello +client|setinfo"

env_file:
  path: /opt/petproject/.env
  mode: "600 appsvc:appsvc"
  contains: [DATABASE_URL, REDIS_ADDR, REDIS_PASSWORD, HTTP_USER, HTTP_PASSWORD]
  note: REDIS_USER имеет дефолт urlshortener в коде, в .env не обязателен

app_runtime:
  binary: /opt/petproject/app/url-shortener     # appsvc:appsvc 0755
  unit: /etc/systemd/system/petproject.service  # enabled, active
  listen: 127.0.0.1:8000
  verified: "health 200, ready 200, POST 401 без кредов / 200 с кредами, GET 302, DELETE 200, kill -9 -> NRestarts=1"
```

## Закрыто

| Шаг | Что сделано | Проверка |
|---|---|---|
| S0 | RUNBOOK v2 и файлы состояния под фактическую ОС | `RUNBOOK.md`, `docs/*` |
| S1 | `.gitignore`; артефакты и локальные секреты вне индекса | `git ls-files` чист |
| S2 | `pgx/v5`, `go-redis/v9`, cache-aside, env-конфиг, `/health`/`/ready`, `DELETE`, graceful shutdown | сборка, `go vet`, тесты |
| S3 | PostgreSQL 18, роль, БД, `DATABASE_URL` | TCP под ролью, только loopback |
| S4 | Redis 8.0.5, loopback, `maxmemory`, ACL в конфиге | `NOPERM`/`NOAUTH`, `PONG` после рестарта |
| S5 | Первый запуск приложения под `appsvc` | `/ready` 200, кэш `0 -> 1`, инвалидация, graceful shutdown |
| S6 | systemd-юнит с hardening и лимитами; бинарник в `/opt/petproject/app`; BasicAuth включён | `active`/`enabled`, `User=appsvc`, `MemoryMax=402653184`, `TasksMax=64`, `kill -9` → `NRestarts=1`, `POST` без кредов `401` |
| — | Исправлены баги, найденные на S5: нечитаемый `.env` (`1596dee`), `WRONGPASS` (`d476f60`) | регрессионные тесты |

## Отложено по решению владельца

| Что | Почему | Напоминание |
|---|---|---|
| `config/local.yaml` с паролем в открытом виде | Владелец: не трогать до реального тестирования | **Предупредить перед публикацией/деплоем**: пароль в истории git, учётку сменить, файл удалить |

## Дальше

| Шаг | Содержание |
|---|---|
| S7 | **Сейчас:** Nginx — сайт `petproject`, upstream на 127.0.0.1:8000, статика `/static/`, `/nginx-health`, самоподписанный TLS; проверка через прокси снаружи (порт 80/443) |
| S8 | `deploy.sh` (атомарная подмена бинарника) + `smoke-test.sh` (с BasicAuth) |
| S9 | Миграция SQLite→PG на снапшоте `acceptance-test` |
| S10 | Финальная приёмка по DoD (`RUNBOOK.md` §14.4) |

## Предупреждения для следующей сессии

- Перед S7 нужен снапшот (правка Nginx).
- UFW уже открывает 80/443 — проверить `ufw status`, что 443 действительно разрешён.
- Приложение защищено BasicAuth: проверки через прокси выполняются с `-u "url-shortener:<пароль из .env>"`.
- `sudo` требует пароль: `sudo -v` перед блоком, в фоне только `sudo -n` и `</dev/null`.
- `user default off` в Redis: диагностика только через `--user admin`.
- Перед реальным деплоем напомнить про `config/local.yaml`.
