# STATE — url-shortener / Слой 2

> Перезаписывается целиком после каждого закрытого шага. Не дополняется.
> Журнал решений — `docs/DECISIONS.md`. Как развернуть — `RUNBOOK.md`.

```yaml
layer: 2
step: S10 закрыт — Слой 2 завершён
updated: 2026-12-02
repo: /mnt/storage/PetP-server/url_shortener/url-shortener
git_branch: main
code_build: OK (CGO_ENABLED=0, go vet чист, go test ./... — 6 пакетов OK)
runtime_verified: ДА
last_artifact: "bin/url-shortener sha256 c829d99f… -> /opt/petproject/app/url-shortener"

vm:
  name: ubuntuNik
  hypervisor_host: home-jump
  os: Ubuntu 26.04.1 LTS "resolute", kernel 7.0.0-44-generic
  ip_hostonly: 192.168.56.101
  user: petprojectubuntu
  sudo: требует пароль -> привилегированные операции выполняет владелец
  access: агент ходит ключом Ed25519; ключ для Git вынесен отдельно (id_ed25519_github)
  firewall: "22/tcp, 80/tcp, 443/tcp открыты; PG и Redis — только loopback"
  packages_required: [curl, openssl, tmux]

postgresql:
  version: 18.6, cluster 18/main online
  database: urlshortener_db
  role: urlshortener (scram-sha-256)
  listen: 127.0.0.1:5432
  data: "20 строк, перенесены из SQLite (CHECKSUM OK)" 

redis:
  version: 8.0.5
  listen: 127.0.0.1:6379
  maxmemory: 256mb, allkeys-lru, appendonly yes
  acl: "default off; admin ~* +@all; urlshortener ~cache:* +@read +@write +ping +hello +client|setinfo"

nginx:
  version: 1.28.3
  site: /etc/nginx/sites-available/petproject  (источник: nginx/ в репозитории)
  snippet: /etc/nginx/snippets/petproject-locations.conf
  static: /opt/petproject/app/static/index.html
  tls: "самоподписанный, CN=192.168.56.101, SAN IP:192.168.56.101"
  verified: "http и https снаружи 200; статику отдаёт Nginx; X-Real-IP доходит (from 192.168.56.1)"

app_runtime:
  binary: /opt/petproject/app/url-shortener
  unit: /etc/systemd/system/petproject.service   # enabled, active
  listen: 127.0.0.1:8000
  entry: "снаружи только через Nginx: http/https://192.168.56.101"
```

## Закрыто

| Шаг | Что сделано | Проверка |
|---|---|---|
| S0 | RUNBOOK v2 и файлы состояния под фактическую ОС | `RUNBOOK.md`, `docs/*` |
| S1 | `.gitignore`; артефакты и локальные секреты вне индекса | `git ls-files` чист |
| S2 | `pgx/v5`, `go-redis/v9`, cache-aside, env-конфиг, `/health`/`/ready`, `DELETE`, graceful shutdown | сборка, `go vet`, тесты |
| S3 | PostgreSQL 18, роль, БД, `DATABASE_URL` | TCP под ролью, loopback |
| S4 | Redis 8.0.5, loopback, `maxmemory`, ACL в конфиге | `NOPERM`/`NOAUTH`, `PONG` после рестарта |
| S5 | Первый запуск под `appsvc` | `/ready` 200, кэш `0 -> 1`, инвалидация, graceful shutdown |
| S6 | systemd-юнит с hardening и лимитами, бинарник в `/opt/petproject/app`, BasicAuth | `active`/`enabled`, `MemoryMax`, `kill -9` → `NRestarts=1`, `401` без кредов |
| S7 | Nginx: сайт + snippet, статика, `/nginx-health`, TLS; открыт 443 в UFW (с согласия владельца) | http/https снаружи `200`, статика от Nginx, `X-Real-IP` доходит |
| — | Исправлены баги S5: нечитаемый `.env` (`1596dee`), `WRONGPASS` (`d476f60`) | регрессионные тесты |

## Отложено по решению владельца

| Что | Почему | Действие |
|---|---|---|
| Пароль из `config/local.yaml` остаётся в истории git | Файл удалён из репозитория (`b92dd3c`), но в прошлых коммитах пароль есть | **Сменить учётные данные** перед публикацией; при желании почистить историю |

## Дальше

| Шаг | Содержание |
|---|---|
| S8 | `deploy.sh` (проверки, бэкап, атомарная подмена `install`+`mv`, рестарт, smoke-тест) и `smoke-test.sh` (`--insecure` для самоподписанного TLS, `--with-cache`, `--with-degradation`) |
| S9 | Миграция SQLite→PG: 20 записей (2 реальные + 18 со спецсимволами), `COUNT OK`, `CHECKSUM OK` (`de55cd58…` с обеих сторон), 9 alias проверены через HTTPS, значения попали в кэш |
| S10 | Перезагрузка (службы встали сами), `kill -9` → `NRestarts=1`, `systemctl stop` → `ExecMainStatus=0`, оба smoke-прогона `PASS`, 20 строк на месте. Приёмка: 16/17, не выполнен только drill восстановления бэкапа PG |

### Подтверждено по S8

`DEPLOY OK`, ротация бэкапов, откат `install`+`mv`, `SMOKE: PASS`. Независимо: **3** предупреждения кэша,
все `connection refused` в окне теста деградации (00:20:58–00:21:04), ошибок авторизации в Redis нет,
прогон `--with-cache` без ошибок — кэш и деградация работают как задумано.

## Предупреждения для следующей сессии

- Перед S8 нужен снапшот: `deploy.sh` заменяет бинарник и перезапускает сервис.
- `smoke-test.sh` должен работать с BasicAuth (креды берутся из `.env`), иначе `POST`/`DELETE` дадут `401`.
- Скрипты в репозитории (`scripts/`) устанавливаются в `/opt/petproject/app/` как исполняемые.
- `sudo` требует пароль: `sudo -v` перед блоком, в фоне только `sudo -n` и `</dev/null`.
- S9: в SQLite нет данных — без сида сверка будет `0 = 0`.
- Итоговый отчёт по всем этапам: `docs/REPORT.md`.
- Перед публикацией репозитория сменить учётные данные: пароль из удалённого `config/local.yaml` остаётся в истории git.
