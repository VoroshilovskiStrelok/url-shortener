# url-shortener

Pet-проект: сервис коротких ссылок на Go, используемый как стенд для инфраструктуры
Слоя 2 — PostgreSQL, Redis, systemd-hardening, Nginx, деплой и smoke-тесты.

Полное операционное руководство — [RUNBOOK.md](RUNBOOK.md).
Состояние проекта — [docs/STATE.md](docs/STATE.md).
Журнал решений — [docs/DECISIONS.md](docs/DECISIONS.md).
Миграция SQLite → PostgreSQL — [docs/MIGRATION.sqlite-to-pg.md](docs/MIGRATION.sqlite-to-pg.md).

## Стек

| Компонент | Технология |
|---|---|
| Язык | Go (модуль объявляет `go 1.26`) |
| HTTP | `go-chi/chi/v5`, `go-chi/render` |
| Валидация | `go-playground/validator/v10` |
| Конфигурация | переменные окружения (`cleanenv` + `godotenv`) |
| Хранилище | PostgreSQL 14 через `jackc/pgx/v5` + `pgxpool` |
| Кэш | Redis через `redis/go-redis/v9` (cache-aside) |
| Логи | `log/slog` (JSON на сервере, pretty локально) |

## Структура

```
cmd/url-shortener/          точка входа, роутер, graceful shutdown
internal/config/            конфигурация из переменных окружения
internal/storage/           ошибки хранилища + драйвер PostgreSQL
internal/cache/             обёртка Redis, устойчивая к недоступности кэша
internal/service/           cache-aside: Redis -> PostgreSQL -> SETEX
internal/http-server/       обработчики: save, redirect, remove, health
internal/lib/               логирование, ответы API, генератор alias
scripts/                    migrate-sqlite-to-pg.sh
```

## Эндпоинты

| Метод | Путь | Назначение | Аутентификация |
|---|---|---|---|
| `POST` | `/` | создать короткую ссылку | BasicAuth |
| `GET` | `/{alias}` | редирект (302) | нет |
| `DELETE` | `/{alias}` | удалить ссылку | BasicAuth |
| `GET` | `/health` | liveness, без внешних зависимостей | нет |
| `GET` | `/ready` | readiness: PostgreSQL + Redis | нет |

## Быстрый старт

### 1. Сборка

```bash
go mod tidy                          # подтянуть зависимости
go build ./...                       # проверить, что всё компилируется
go vet ./...                         # статический анализ
go test ./...                        # тесты

# Бинарник для сервера: чистый Go, без CGO -> статический файл
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" \
  -o bin/url-shortener ./cmd/url-shortener
```

Проверка артефакта:

```bash
file bin/url-shortener       # ELF 64-bit ... statically linked
sha256sum bin/url-shortener  # хэш релиза
```

### 2. Конфигурация

```bash
cp .env.example .env
$EDITOR .env                 # заполнить DATABASE_URL, REDIS_PASSWORD, HTTP_PASSWORD
```

`.env` в git не попадает. На сервере вместо него `EnvironmentFile=/opt/petproject/.env`.

### 3. Запуск

```bash
go run ./cmd/url-shortener
# или
./bin/url-shortener
```

Требуется доступный PostgreSQL. Redis не обязателен: если кэш недоступен,
приложение предупредит в логе и продолжит работать напрямую с PostgreSQL
(cache-aside деградирует, а не падает).

### 4. Проверка

```bash
curl -s http://127.0.0.1:8000/health
curl -s http://127.0.0.1:8000/ready

# создать ссылку (BasicAuth, если HTTP_USER задан)
curl -si -u "$HTTP_USER:$HTTP_PASSWORD" -X POST http://127.0.0.1:8000/ \
  -H 'Content-Type: application/json' \
  -d '{"url":"https://example.com","alias":"exmpl1"}'

# редирект
curl -si http://127.0.0.1:8000/exmpl1 | head -5

# удалить
curl -si -u "$HTTP_USER:$HTTP_PASSWORD" -X DELETE http://127.0.0.1:8000/exmpl1
```

## Переменные окружения

| Переменная | Обязательна | Дефолт | Смысл |
|---|---|---|---|
| `DATABASE_URL` | да | — | DSN PostgreSQL |
| `DB_MAX_CONNS` | нет | `8` | размер пула соединений |
| `REDIS_ADDR` | нет | `127.0.0.1:6379` | адрес Redis |
| `REDIS_PASSWORD` | нет | — | пароль ACL-пользователя |
| `REDIS_DB` | нет | `0` | номер БД Redis |
| `HTTP_ADDR` | нет | `127.0.0.1:8000` | адрес прослушивания |
| `HTTP_USER` / `HTTP_PASSWORD` | нет | — | BasicAuth для POST/DELETE; пусто = выключено |
| `CACHE_TTL` | нет | `300s` | TTL ключа кэша |
| `LOG_LEVEL` | нет | `info` | `debug`/`info`/`warn`/`error` |
| `ENV` | нет | `local` | `local` — pretty-логи, иначе JSON |

## Миграция данных

```bash
DATABASE_URL='postgres://...' SQLITE_DB=./storage/storage.db \
  ./scripts/migrate-sqlite-to-pg.sh
```

Скрипт отказывается работать по непустой таблице (обход — `FORCE=1`),
сверяет количество строк и контрольную сумму содержимого.
Пошаговая процедура с откатом — в [docs/MIGRATION.sqlite-to-pg.md](docs/MIGRATION.sqlite-to-pg.md).
