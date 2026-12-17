---
title: "Пет-проект: url-shortener на Go"
subtitle: "Runbook v2: Go + PostgreSQL 18 + Redis 8 + Nginx + systemd на Ubuntu 26.04 LTS (VirtualBox). Слой 2"
date: "1 декабря 2026"
lang: ru-RU
toc: true
toc-title: "Содержание"
---

# 0. Current state (машиночитаемая шапка)

> Этот блок — точка входа для новой сессии. Полное состояние — в `docs/STATE.md`,
> журнал решений — в `docs/DECISIONS.md`. Если файлы состояния недоступны — контекст
> не восстановлен, работу не начинать.

```yaml
layer: 2
os: Ubuntu 26.04.1 LTS (resolute), kernel 7.0
stack: Go (pgx/v5, go-redis/v9) + PostgreSQL 18 + Redis 8 + Nginx + systemd
repo: VoroshilovskiStrelok/url-shortener
runbook_version: 2
runbook_replaces: "RUNBOOK v1 (FastAPI + uvicorn) — устарел, Python-части удалены"
app_dir: /opt/petproject/app
binary: /opt/petproject/app/url-shortener
env_file: /opt/petproject/.env          # chmod 600, owner appsvc
unit: /etc/systemd/system/petproject.service
nginx_site: /etc/nginx/sites-available/petproject
db: urlshortener_db   # role urlshortener, 127.0.0.1:5432
cache: "127.0.0.1:6379 (ACL-пароль)"
http_listen: 127.0.0.1:8000
snapshots: [petproject-clean, acceptance-test]
```

> **Режим работы.** `sudo` на стенде требует пароль, поэтому привилегированные операции
> (`apt`, `systemctl`, запись в `/opt/petproject`, правки в `/etc`) выполняет владелец:
> агент готовит блоки команд, владелец запускает их и присылает вывод. Снапшот делает
> только человек, и только он снимается перед риском.
>
> **Длинные блоки запускать в `tmux`.** Обрыв SSH посреди `apt install` или между
> генерацией пароля и записью `.env` оставляет систему в половинчатом состоянии.
> `tmux new -s deploy` перед вставкой блока, `tmux attach -t deploy` после обрыва.
>
> **Фоновый `sudo` — отдельная ловушка.** `sudo` в фоне не может спросить пароль: он
> читает с терминала, получает `SIGTTIN` и остаётся в состоянии `T` навсегда, а команда
> не выполняется. Поэтому перед блоком делаем `sudo -v`, а в фоне используем только
> `sudo -n` (немедленный отказ вместо зависания) и `</dev/null`.
>
> **Что должно быть установлено на ВМ:** `curl` (smoke-test и проверки), `openssl`
> (генерация паролей), `tmux` (длинные блоки).

**Что изменилось против RUNBOOK v1.** Удалено всё Python-специфичное: `venv`, `pip`,
`requirements.txt`, `uvicorn`, `main.py`, Swagger из коробки, Telegram-автоматизация,
systemd-timers сборщика метрик, а также «план роста» ступени 3–9 (Docker, Kubernetes,
Terraform, Ansible, CI/CD) — это Слои 3–4. Переиспользовано: пользователи и права,
SSH/UFW/sysctl-hardening, установка PostgreSQL, systemd-hardening и cgroups, Nginx и TLS,
формат smoke-теста, диагностика и критерии приёмки.

---

# 1. Обзор: что строим

## 1.1. Архитектура

```
┌────────────────────────── Хост (Windows: PowerShell + VS Code Remote-SSH) ──────────────────────────┐
│                                                                                                    │
│  VirtualBox                                                                                        │
│  ┌──────────────────────────── VM: ubuntuNik (Ubuntu 26.04 LTS) ─────────────────────────────────┐ │
│  │                                                                                               │ │
│  │   :80/:443   ┌───────────┐   proxy_pass    ┌──────────────────────────────┐                   │ │
│  │  ───────────►│   Nginx   │────────────────►│  url-shortener (Go)          │                   │ │
│  │  ◄───────────│  точка    │  127.0.0.1:8000 │  systemd: petproject.service │                   │ │
│  │              │  входа    │                 │  User=appsvc                 │                   │ │
│  │              └─────┬─────┘                 └───────┬──────────────┬───────┘                   │ │
│  │                    │ /static/                      │ TCP loopback │ TCP loopback                │ │
│  │                    ▼ static/                       ▼              ▼                           │ │
│  │              /opt/petproject/app             ┌───────────┐  ┌───────────┐                     │ │
│  │                                              │PostgreSQL │  │  Redis    │                     │ │
│  │                                              │   18      │  │   :6379   │                     │ │
│  │                                              │ :5432     │  │  ACL      │                     │ │
│  │                                              └───────────┘  └───────────┘                     │ │
│  └───────────────────────────────────────────────────────────────────────────────────────────────┘ │
│   Адаптеры VM:  NAT 10.0.2.0/24 (интернет/apt)  ·  Host-Only 192.168.56.0/24 (192.168.56.101)     │
└────────────────────────────────────────────────────────────────────────────────────────────────────┘
```

Наружу открыты только 22/80/443. PostgreSQL и Redis слушают **только** 127.0.0.1.
Приложение доступно снаружи единственным путём: Nginx → 127.0.0.1:8000.

## 1.2. Стек и версии

| Компонент | Версия на Ubuntu 26.04 | Почему именно он |
|---|---|---|
| ОС | Ubuntu 26.04.1 LTS «resolute», ядро 7.0 | Фактическая ОС стенда (проверено на ВМ 01.12.2026) |
| Go | модуль объявляет `go 1.26` | `pgx/v5` и `go-redis/v9` — pure Go, сборка со `CGO_ENABLED=0` даёт статический бинарник |
| PostgreSQL | 18.x | Штатный пакет в `apt` 26.04, нативная установка без Docker |
| Redis | 8.0.5 | Штатный `redis-server` в `apt` 26.04; ACL, `SETEX`, `maxmemory-policy`, AOF |
| Nginx | 1.28.3 | Уже установлен на стенде; `proxy_pass`, `upstream`, keepalive к бэкенду |
| systemd | новее 249 | `Type=exec`, cgroups v2, `MemoryMax`, `ProtectProc` |

**Почему драйверы pure Go, без CGO.** `mattn/go-sqlite3` (текущий драйвер репозитория)
требует C-компилятора и тянет CGO. Целевой стек — `jackc/pgx/v5` напрямую (не через
`database/sql`) и `redis/go-redis/v9`. Сборка со `CGO_ENABLED=0` даёт один статический
файл без glibc-зависимостей: его можно собрать на одной машине и выполнить на другой.

## 1.3. Почему такой порядок работ

1. **База (PG).** Приложению нужно знать, куда подключаться.
2. **Кэш (Redis).** Второй внешний ресурс; добавляется до первого запуска сервиса, чтобы
   `/ready` сразу был правдивым.
3. **Сборка бинарника.** Сначала проверяем руками (`./url-shortener` в терминале),
   только потом отдаём под systemd.
4. **systemd.** Процесс должен жить сам и иметь лимиты.
5. **Nginx.** Снаружи остаётся только прокси.
6. **deploy.sh + smoke-test.sh.** Автоматизация рутины и объективный критерий готовности.

> **Правило:** сначала работает «руками», потом «под менеджером». systemd-юнит пишем
> после того, как убедились, что бинарник стартует и отвечает. Иначе будете дебажить
> юнит, а проблема окажется в коде.

## 1.4. Карта каталогов на сервере

```
/opt/petproject/
├── app/                      # код и артефакт релиза; владелец appsvc, группа petproject-dev
│   ├── url-shortener         # собранный статический бинарник (ExecStart)
│   └── static/               # отдаётся Nginx напрямую (если есть)
└── .env                      # секреты и конфигурация, chmod 600, owner appsvc
```

Каталог `app` — не для записи из-под работающего процесса: изменение кода = новый
релиз = перезапуск сервиса. Логи идут в journald, а не в файлы рядом с бинарником.

---

# 2. Стенд и доступы

## 2.1. Топология

| Звено | Что это | Адрес / имя | Пользователь |
|---|---|---|---|
| Рабочая станция | Windows laptop, PowerShell + VS Code Remote-SSH | — | — |
| Bastion | домашний ПК Ubuntu | `home-jump`, Tailscale `100.81.8.118` | `nik` |
| Целевая ВМ | VirtualBox `ubuntuNik` на `home-jump`, Ubuntu 26.04.1 LTS | Host-Only `192.168.56.101` | `petprojectubuntu` |

На bastion: UFW `deny incoming`, SSH только на интерфейсе `tailscale0`, только по ключу Ed25519.

## 2.2. Входы с ноутбука

```powershell
ssh home-jump          # bastion
ssh petproject-vm      # ВМ через bastion (Host-Only 192.168.56.101)
ssh -N petproject-web  # SOCKS/проброс для браузера, если настроен
```

## 2.3. Снапшоты VirtualBox

Существуют `petproject-clean` и `acceptance-test`.

**Правило.** Перед любым риском — миграция БД, установка PG/Redis, правка systemd/Nginx/
SSH/UFW — снапшот делает **человек**. Агент печатает команду и ждёт «snapshot done»:

```powershell
# [Windows Laptop / PowerShell] — снапшот перед изменениями
ssh home-jump "VBoxManage snapshot 'ubuntuNik' take '2026-12-02-before-redis'"
```

Проверка:

```powershell
ssh home-jump "VBoxManage snapshot 'ubuntuNik' list"
```

> Снапшот «на всякий случай» перед экспериментами на `acceptance-test` — не трата места,
> а единственный дешёвый откат для состояния вне git (пакеты, `/etc`, данные БД).

---

# 3. Пользователи, права, безопасность

## 3.1. Сервисный пользователь и группа

```bash
# [VM: petprojectubuntu@192.168.56.101] — системный пользователь без логина и без home
sudo useradd --system --no-create-home --shell /usr/sbin/nologin appsvc

# Группа разработчиков, владеющая кодом; setgid — чтобы новые файлы наследовали группу
sudo groupadd --system petproject-dev
sudo usermod -aG petproject-dev appsvc

sudo install -d -o appsvc -g petproject-dev -m 2750 /opt/petproject/app
sudo install -d -o appsvc -g petproject-dev -m 2750 /opt/petproject/app/static
```

Проверка: `ls -ld /opt/petproject/app` → `drwxr-s--- appsvc petproject-dev`.

## 3.2. Sudoers — точечно, без «всё можно»

Отдельный файл `/etc/sudoers.d/petproject` (только через `visudo -f`), а не правка
основного `/etc/sudoers`:

```
# Разрешаем ровно одну команду без пароля — деплой сервиса
petprojectubuntu ALL=(ALL) NOPASSWD: /usr/bin/systemctl restart petproject
petprojectubuntu ALL=(ALL) NOPASSWD: /usr/bin/systemctl reload nginx
```

> **Стоп-правило.** Правки `/etc/ssh/sshd_config*`, `/etc/sudoers*`, правил UFW, netplan,
> `/etc/fstab` выполняются только с per-change «yes» владельца.

## 3.3. SSH

Уже настроено на стенде (Слой 1): вход по ключу Ed25519, пароли и root по SSH запрещены.
Проверка:

```bash
# [VM] — ключевые параметры
sudo sshd -T | grep -Ei '^(permitrootlogin|passwordauthentication|pubkeyauthentication|maxauthtries|allowusers)'
```

## 3.4. UFW

```bash
# [VM] — наружу только 22/80/443, остальное закрыто
sudo ufw default deny incoming
sudo ufw default allow outgoing
sudo ufw allow 22/tcp
sudo ufw allow 80/tcp
sudo ufw allow 443/tcp
sudo ufw --force enable
sudo ufw status verbose
```

> **Проверять фактическое состояние, а не полагаться на описание стенда.** На этом стенде
> 443 оказался закрыт, хотя в схеме заявлен открытым: nginx слушал `0.0.0.0:443`, локальные
> запросы отвечали `200`, а снаружи порт молчал. Различить легко: `curl -k https://127.0.0.1/...`
> на ВМ против `cat < /dev/null > /dev/tcp/<ip>/443` снаружи. Правила UFW меняются
> **только с явного согласия владельца** на каждое изменение.

PG (5432) и Redis (6379) **не открываем**: они слушают loopback, и это единственная защита,
которая им нужна на этом стенде.

## 3.5. Hardening ядра (sysctl)

```bash
# [VM] /etc/sysctl.d/99-petproject.conf
net.ipv4.conf.all.rp_filter = 1
net.ipv4.tcp_syncookies = 1
net.ipv4.conf.all.accept_source_route = 0
net.ipv4.conf.all.send_redirects = 0
net.ipv4.conf.all.accept_redirects = 0
kernel.sysrq = 0
```

```bash
sudo sysctl --system
sudo sysctl net.ipv4.tcp_syncookies   # ожидаем 1
```

## 3.6. Итоговая проверка безопасности

```bash
# [VM] слушающие порты: 22, 80, 443 — публично; 5432/6379/8000 — только 127.0.0.1
sudo ss -tulpn
```

Ожидаемо: `postgresql` на `127.0.0.1:5432`, `redis-server` на `127.0.0.1:6379`,
бинарник на `127.0.0.1:8000`, `nginx` на `0.0.0.0:80` и `0.0.0.0:443`.

---

# 4. PostgreSQL 18 — нативная установка

## 4.1. Установка

```bash
# [VM]
sudo apt update
sudo apt install -y postgresql postgresql-contrib
sudo systemctl enable --now postgresql
sudo systemctl status postgresql --no-pager
psql --version        # psql (PostgreSQL) 18.x
```

Структура конфигурации в Debian/Ubuntu — с версией и кластером в пути:

```
/etc/postgresql/18/main/postgresql.conf
/etc/postgresql/18/main/pg_hba.conf
/var/lib/postgresql/18/main/          # данные
/var/log/postgresql/postgresql-18-main.log
```

> Типичная ошибка — править несуществующий `/etc/postgresql/postgresql.conf`.

## 4.2. Роль и база

```bash
# [VM] — роль приложения отдельно от владельца объектов
sudo -u postgres psql <<'SQL'
CREATE ROLE urlshortener WITH LOGIN PASSWORD 'ЗАМЕНИТЬ_НА_СГЕНЕРИРОВАННЫЙ';
CREATE DATABASE urlshortener_db OWNER urlshortener;

\connect urlshortener_db
-- В PG15+ схема public уже не даёт CREATE роли PUBLIC, но отзыв оставляем:
-- идемпотентно и явно фиксирует модель прав (в PG14 это было обязательно)
REVOKE ALL ON SCHEMA public FROM PUBLIC;
GRANT ALL ON SCHEMA public TO urlshortener;
ALTER DATABASE urlshortener_db SET search_path TO public;
SQL
```

Пароль генерируется, а не придумывается:

```bash
# Только [0-9a-f]: base64 может дать «/» и «+», которые ломают DSN/ACL и shell
openssl rand -hex 24
```

Хранится **только** в `/opt/petproject/.env` (chmod 600, owner appsvc) и не попадает в git.

## 4.3. Аутентификация

Дефолт для Debian/Ubuntu (в 26.04 такой же), менять ничего не нужно:

```
local   all   postgres             peer
local   all   all                  peer
host    all   all   127.0.0.1/32   scram-sha-256
host    all   all   ::1/128        scram-sha-256
```

Приложение ходит **по TCP на 127.0.0.1** — значит, по паролю (`scram-sha-256`), а не peer.
`listen_addresses` оставляем `localhost`: менять на `0.0.0.0` без необходимости — прямой
путь к открытой в интернет БД.

```bash
sudo -u postgres psql -c "SHOW password_encryption;"   # scram-sha-256
```

## 4.4. Проверка подключения

```bash
# [VM] — как это будет делать приложение
PGPASSWORD='...' psql -h 127.0.0.1 -U urlshortener -d urlshortener_db \
  -c 'SELECT current_user, current_database();'

sudo -u postgres psql -c '\l'          # база существует, владелец urlshortener
sudo -u postgres psql -c '\du urlshortener'
```

## 4.5. Резервная копия с проверкой восстановления

```bash
# [VM]
sudo -u postgres pg_dump -Fc urlshortener_db > /var/backups/urlshortener_db-$(date +%F).dump

# Обязательный шаг: восстановить в чистую базу и убедиться, что таблица на месте
sudo -u postgres createdb urlshortener_restore
sudo -u postgres pg_restore -d urlshortener_restore /var/backups/urlshortener_db-2026-12-02.dump
sudo -u postgres psql -d urlshortener_restore -c '\dt'
sudo -u postgres dropdb urlshortener_restore
```

> «Бэкап, который не восстанавливали, — это не бэкап». Демонстрируйте именно restore,
> а не факт наличия файла.

---

# 5. Redis — кэш

## 5.1. Установка

В штатном репозитории Ubuntu 26.04 лежит `redis-server 8.0.5` — сторонние репозитории
не нужны.

```bash
# [VM]
sudo apt update
apt-cache policy redis-server      # ожидаем 8.0.5 из штатного репозитория
sudo apt install -y redis-server
sudo systemctl enable --now redis-server
redis-server --version
```

**Развилка и решение.** В apt 26.04 есть также `valkey-server 9.0.6` — форк Redis, принятый
в Ubuntu как замена. Выбран **`redis-server 8.0.5`**: остаёмся на Redis, как зафиксировано
в задании; код и конфигурация при этом не меняются. Решение записано в `docs/DECISIONS.md`.

## 5.2. Конфигурация `/etc/redis/redis.conf`

```conf
# --- Сеть: только loopback ---
bind 127.0.0.1 -::1
protected-mode yes

# --- Память: без потолка Redis съест RAM, и OOM-killer убьёт соседей ---
maxmemory 256mb
maxmemory-policy allkeys-lru

# --- Персистентность ---
appendonly yes
```

Остальные директивы (`port`, `timeout`, `supervised`, `logfile`, `appendfsync`, `save`)
оставляем такими, как в дистрибутиве: они согласованы с systemd-юнитом
`redis-server.service`. Правка `supervised`/`logfile` вслепую ломает `Type=notify`, и юнит
не дождётся `READY=1`. `allkeys-lru` — правильная политика для кэша: лучше потерять запись
кэша, чем вернуть ошибку.

## 5.3. ACL: пользователи приложения и администратора

ACL задаём **в конфигурационном файле**, а не через `redis-cli ACL SETUSER`: пользователи,
созданные в рантайме, не переживают перезапуск — после рестарта `default` снова окажется
включённым, и анонимный доступ вернётся.

```bash
# [VM]
APP_REDIS_PASS="$(openssl rand -hex 24)"     # только [0-9a-f]: безопасно для ACL и shell
ADMIN_REDIS_PASS="$(openssl rand -hex 24)"

sudo cp -a /etc/redis/redis.conf "/etc/redis/redis.conf.$(date +%F-%H%M)"
sudo sed -i -E '/^[[:space:]]*(bind|protected-mode|maxmemory|maxmemory-policy|appendonly)[[:space:]]/d' /etc/redis/redis.conf
sudo sed -i -E '/^[[:space:]]*user[[:space:]]+(default|admin|urlshortener)\b/d' /etc/redis/redis.conf
sudo tee -a /etc/redis/redis.conf >/dev/null <<EOF
bind 127.0.0.1 -::1
protected-mode yes
maxmemory 256mb
maxmemory-policy allkeys-lru
appendonly yes

# ACL: анонимных подключений нет
user default off
# администратор — для диагностики; пароль восстанавливается из этого файла
user admin on >${ADMIN_REDIS_PASS} ~* &* +@all
# приложение: только своё пространство ключей и только чтение/запись
user urlshortener on >${APP_REDIS_PASS} ~cache:* +@read +@write +ping +hello +client|setinfo
EOF

sudo systemctl restart redis-server

# Пароль приложения -> .env (в git не попадает)
sudo sed -i '/^REDIS_/d' /opt/petproject/.env
printf 'REDIS_ADDR=127.0.0.1:6379\nREDIS_USER=urlshortener\nREDIS_PASSWORD=%s\n' "$APP_REDIS_PASS" \
  | sudo tee -a /opt/petproject/.env >/dev/null
```

Что это даёт:

* `user default off` — анонимных подключений нет вообще;
* `~cache:*` — приложение физически не может читать или писать чужие ключи;
* `+@read +@write` — недоступны `CONFIG SET`, `FLUSHALL`, `SHUTDOWN`, `MODULE LOAD`;
* `+hello` и `+client|setinfo` — служебные команды, которые `go-redis` v9 отправляет при
  установлении соединения (RESP3 и идентификация клиента). Без них приложение не подключится;
* отдельный `admin` — диагностика без правки конфигурации.

> `redis-cli -a ПАРОЛЬ` виден в `ps` всем пользователям. Используйте `REDISCLI_AUTH`.
> Пароль администратора восстанавливается из файла:
> `sudo sed -n 's/^user admin on >\([^ ]*\).*/\1/p' /etc/redis/redis.conf`

## 5.4. Проверка

```bash
# [VM]
ADMIN_PASS="$(sudo sed -n 's/^user admin on >\([^ ]*\).*/\1/p' /etc/redis/redis.conf)"
APP_PASS="$(sudo sed -n 's/^user urlshortener on >\([^ ]*\).*/\1/p' /etc/redis/redis.conf)"

# 1) Подключение приложения и базовые операции
REDISCLI_AUTH="$APP_PASS" redis-cli --user urlshortener ping          # PONG
REDISCLI_AUTH="$APP_PASS" redis-cli --user urlshortener set cache:smoke ok
REDISCLI_AUTH="$APP_PASS" redis-cli --user urlshortener get cache:smoke
REDISCLI_AUTH="$APP_PASS" redis-cli --user urlshortener del cache:smoke

# 2) Границы прав: чужой ключ и админская команда должны быть запрещены
REDISCLI_AUTH="$APP_PASS" redis-cli --user urlshortener set other:key 1   # ожидаем NOPERM
REDISCLI_AUTH="$APP_PASS" redis-cli --user urlshortener info server       # ожидаем NOPERM

# 3) Анонимный доступ запрещён
redis-cli ping                                                            # ожидаем NOAUTH

# 4) Версия, память, список пользователей — от администратора
REDISCLI_AUTH="$ADMIN_PASS" redis-cli --user admin INFO server | grep -E 'redis_version|redis_mode'
REDISCLI_AUTH="$ADMIN_PASS" redis-cli --user admin INFO memory | grep -E 'used_memory_human|maxmemory_human'
REDISCLI_AUTH="$ADMIN_PASS" redis-cli --user admin ACL LIST

# 5) Только loopback
sudo ss -tlnp | grep 6379        # 127.0.0.1:6379, не 0.0.0.0

# 6) Права переживают перезапуск (иначе default снова включится)
sudo systemctl restart redis-server
REDISCLI_AUTH="$APP_PASS" redis-cli --user urlshortener ping          # снова PONG
```

---

# 6. Сборка Go-бинарника

## 6.1. Где собирать

Рекомендуется собирать **на bastion** и копировать готовый файл на ВМ. Тогда Go на ВМ не
нужен вообще, а на сервере оказывается только артефакт.

```bash
# [Jump Host: nik@HomePCNik] — статическая сборка под Linux/amd64
cd /path/to/url-shortener
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" \
  -o /tmp/url-shortener ./cmd/url-shortener

file /tmp/url-shortener       # ELF 64-bit ... statically linked
sha256sum /tmp/url-shortener  # хэш релиза — фиксируется в отчёте
```

```bash
# [Jump Host] — доставка на ВМ (через bastion-транзит)
scp /tmp/url-shortener petprojectubuntu@192.168.56.101:/tmp/url-shortener
```

Альтернатива — установить тулчейн Go на ВМ из официального тарбола (`/usr/local/go`).
Штатный `apt install golang` даёт версию ниже требуемой модулем (`go 1.26`) — не годится.
Если ставите тулчейн на ВМ, только официальный архив с go.dev, а не apt.

## 6.2. Зависимости

Текущий `go.mod` тянет `mattn/go-sqlite3` (CGO). Целевые драйверы, которых в `go.mod`
**пока нет** и которые добавляются на шаге правки кода:

| Задача | Модуль | Примечание |
|---|---|---|
| PostgreSQL-пул | `github.com/jackc/pgx/v5` (пакет `pgxpool`) | pure Go, без CGO |
| Redis-клиент | `github.com/redis/go-redis/v9` | pure Go, поддерживает ACL |

Остальные зависимости репозитория (`go-chi/chi/v5`, `go-chi/render`,
`go-playground/validator/v10`, `ilyakaznacheev/cleanenv`, `stretchr/testify`) остаются.

```bash
# [Repo] — после правки импортов
go get github.com/jackc/pgx/v5@latest
go get github.com/redis/go-redis/v9@latest
go mod tidy
go build ./... && go test ./...
```

## 6.3. Установка артефакта на ВМ

```bash
# [VM] — атомарная подмена: сначала во временный файл, потом mv
sudo install -o appsvc -g appsvc -m 0755 /tmp/url-shortener /opt/petproject/app/url-shortener
sudo -u appsvc test -x /opt/petproject/app/url-shortener && echo "binary ok"
sudo rm -f /tmp/url-shortener
```

---

# 7. Приложение: конфигурация и контракт

## 7.1. `.env` — `/opt/petproject/.env`

```bash
# [VM]
sudo install -o appsvc -g appsvc -m 0600 /dev/null /opt/petproject/.env
sudo -u appsvc tee /opt/petproject/.env >/dev/null <<'ENV'
DATABASE_URL=postgres://urlshortener:ЗАМЕНИТЬ@127.0.0.1:5432/urlshortener_db?sslmode=disable
REDIS_ADDR=127.0.0.1:6379
REDIS_USER=urlshortener
REDIS_PASSWORD=ЗАМЕНИТЬ
HTTP_ADDR=127.0.0.1:8000
LOG_LEVEL=info
CACHE_TTL=300s
ENV
sudo chmod 600 /opt/petproject/.env
```

| Переменная | Смысл | Дефолт в коде |
|---|---|---|
| `DATABASE_URL` | DSN для `pgxpool` | нет, обязательна |
| `REDIS_ADDR` | `host:port` Redis | нет, обязательна |
| `REDIS_USER` | имя ACL-пользователя | `urlshortener` |
| `REDIS_PASSWORD` | пароль ACL-пользователя | нет, обязательна |
| `HTTP_ADDR` | адрес прослушивания | `127.0.0.1:8000` |
| `LOG_LEVEL` | `debug`/`info`/`warn`/`error` | `info` |
| `CACHE_TTL` | TTL ключа кэша для `GET /{alias}` | `300s` (значение предложено, см. DECISIONS) |

**Что сейчас не так в коде.** `internal/config` требует YAML и `CONFIG_PATH`, а пароль
Basic-Auth лежит открытым текстом в `config/local.yaml` (`user: myuser` / `password: mypass`)
— это пароль, закоммиченный в git. На шаге правки кода конфиг переводится на переменные
окружения, а `local.yaml` из репозитория удаляется.

## 7.2. Контракт эндпоинтов (целевой)

| Метод | Путь | Назначение | Ответ |
|---|---|---|---|
| `POST` | `/` | создать короткую ссылку | `200` `{"status":"OK","alias":"..."}` |
| `GET` | `/` | открыть страницу в браузере | `302` → `/static/index.html` (страницу отдаёт Nginx) |
| `GET` | `/{alias}` | редирект | `302` + `Location` |
| `DELETE` | `/{alias}` | удалить ссылку | `200` `{"status":"OK"}` |
| `GET` | `/health` | liveness, **без** обращений к PG/Redis | `200` всегда, пока процесс жив |
| `GET` | `/ready` | readiness: PG + Redis | `200`, иначе `503` |

**Почему `GET /` — редирект, а не страница.** Корень занят API: `POST /` создаёт ссылку.
Отдавать по тому же пути HTML нельзя — сломается создание. Поэтому приложение
перенаправляет браузер на `/static/index.html`, а статику отдаёт Nginx. Если этого не
делать, в браузере на `/` видна строка-заглушка, и кажется, что сервис не работает.

**Разделение liveness/readiness — не формальность.** Если `/health` начнёт ходить в БД,
то при недоступной БД оркестратор/мониторинг будет рестартовать живой процесс вместо того,
чтобы просто вывести его из балансировки.

**Известные дефекты, которые чинятся вместе с драйвером** (DevOps-обоснование: без них
кэш и обработка ошибок не работают):

* `internal/storage/sqlite/sqlite.go:33,56` — `fmt.Errorf("#{op}: #{err}")`: строка не
  интерполируется и не оборачивает ошибку через `%w`;
* из-за этого `storage.ErrURLExists` / `storage.ErrURLNotFound` **никогда** не находятся
  через `errors.Is`, и `redirect` отдаёт `not found` с кодом `200` вместо `404`;
* в `cmd/url-shortener/main.go` `middleware.Logger` подключён дважды (двойные строки логов);
* `router.Post("/url", ...)` и `router.Route("/url", ...)` дублируют обработчик;
* `DELETE` не реализован (`//TODO`), а кэш без инвалидации на `DELETE`/`POST` нельзя.

## 7.3. Graceful shutdown — обязательное требование

При `SIGTERM` от `systemctl stop` сервис должен:

1. перестать принимать новые соединения (`http.Server.Shutdown` с контекстом и таймаутом);
2. дождаться завершения текущих запросов;
3. закрыть пул `pgxpool` (`pool.Close()`);
4. закрыть клиент Redis (`rdb.Close()`);
5. выйти с кодом 0.

Без этого `TimeoutStopSec=30` будет добивать процесс, рвать запросы и оставлять
незакрытые соединения к PG. Сейчас в `main.go` стоит `srv.ListenAndServe()` без обработки
сигналов — это правится на шаге кода.

## 7.4. Первый запуск «руками» (до systemd)

```bash
# [VM] — от имени сервисного пользователя, конфиг подхватывается из окружения
sudo -v                                                  # заранее: фоновый sudo иначе зависнет
sudo -n -u appsvc bash -c 'set -a; . /opt/petproject/.env; set +a; exec /opt/petproject/app/url-shortener'
# В фоне: ... < /dev/null > /tmp/app.log 2>&1 &  — и проверять pgrep -x url-shortener, а не pgrep -f
```

В другом терминале:

```bash
# [VM]
curl -s http://127.0.0.1:8000/health
curl -s http://127.0.0.1:8000/ready
curl -si -X POST http://127.0.0.1:8000/ -H 'Content-Type: application/json' \
  -d '{"url":"https://example.com","alias":"exmpl1"}' | head -20
curl -si http://127.0.0.1:8000/exmpl1 | head -5     # 302 + Location
```

Только после успешного ответа — переходим к systemd.

---

# 8. systemd: `/etc/systemd/system/petproject.service`

## 8.1. Полный текст юнита

```ini
[Unit]
Description=Pet Project API (Go url-shortener)
Documentation=file:/opt/petproject/app/RUNBOOK.md
After=network-online.target postgresql.service redis-server.service
Wants=network-online.target
StartLimitIntervalSec=60
StartLimitBurst=5

[Service]
Type=exec
User=appsvc
Group=appsvc
WorkingDirectory=/opt/petproject/app
EnvironmentFile=/opt/petproject/.env

# Дешёвая проверка до старта: нет/не исполняем бинарник — падаем сразу и внятно
ExecStartPre=/usr/bin/test -x /opt/petproject/app/url-shortener
# Абсолютный путь обязателен: systemd не использует PATH из /etc/environment
ExecStart=/opt/petproject/app/url-shortener

Restart=always
RestartSec=5
TimeoutStartSec=30
TimeoutStopSec=30
KillSignal=SIGTERM

# --- Лимиты ресурсов (cgroups v2) ---
MemoryHigh=256M
MemoryMax=384M
MemorySwapMax=0
TasksMax=64
CPUQuota=50%

# --- Hardening ---
NoNewPrivileges=true
PrivateTmp=true
PrivateDevices=true
ProtectSystem=strict
ProtectHome=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
ProtectClock=true
ProtectHostname=true
ProtectProc=invisible
RestrictSUIDSGID=true
RestrictRealtime=true
RestrictNamespaces=true
LockPersonality=true
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
SystemCallArchitectures=native
UMask=0077
ReadWritePaths=/opt/petproject
RuntimeDirectory=petproject
RuntimeDirectoryMode=0750

StandardOutput=journal
StandardError=journal
SyslogIdentifier=petproject

[Install]
WantedBy=multi-user.target
```

## 8.2. Разбор — что и почему

### `[Unit]`

| Параметр | Зачем |
|---|---|
| `After=network-online.target` | Стартовать после появления IP/шлюза, а не просто после подъёма сетевого стека |
| `After=postgresql.service redis-server.service` | Порядок: сначала зависимости, потом приложение. Это **не** гарантия готовности — за готовность отвечает `/ready` |
| `Wants=network-online.target` | Мягкая зависимость: target не поднялся — юнит всё равно стартует |
| `StartLimitIntervalSec` / `StartLimitBurst` | Не дать уйти в цикл рестартов: 5 попыток за 60 с, затем `start request repeated too quickly` |

### `[Service]`

| Параметр | Зачем |
|---|---|
| `Type=exec` | Юнит считается запущенным после успешного `execve`: нет бинарника — видно сразу |
| `User=` / `Group=` | Процесс работает не от root: уязвимость даёт злоумышленнику только права `appsvc` |
| `EnvironmentFile=` | Секреты отдельно от кода, файл 600 |
| `ExecStart=` | Абсолютный путь: у systemd свой минимальный `PATH` |
| `Restart=always` | Перезапуск при любом завершении, включая `kill -9`; `systemctl stop` рестарт подавляет |
| `RestartSec=5` | Пауза против «горячего цикла», съедающего CPU и диск |
| `KillSignal=SIGTERM` + `TimeoutStopSec=30` | Дать приложению время на graceful shutdown, но не ждать бесконечно |
| `MemoryHigh=256M` | Мягкий лимит: при превышении ядро притормаживает процесс (throttling), процесс жив |
| `MemoryMax=384M` | Жёсткий лимит: срабатывает cgroup-aware OOM-killer, убивает процесс внутри этой cgroup |
| `MemorySwapMax=0` | Запрет swap в cgroup: отказ становится быстрым и локальным, а не «всё зависло» |
| `TasksMax=64` | Потолок на число задач — защита от форк-бомбы |
| `CPUQuota=50%` | Не более половины ядра |

> **Ключевая мысль:** лимит памяти — это не «чтобы не ел много», а предсказуемость отказа.
> Изоляция превращает падение сервиса в локальный инцидент, а не в деградацию всего сервера.

### Hardening

| Параметр | Что даёт |
|---|---|
| `NoNewPrivileges=true` | Блокирует повышение привилегий через setuid |
| `PrivateTmp=true` | Свой `/tmp`: чужие файлы не видны, атака через world-writable `/tmp` невозможна |
| `ProtectSystem=strict` | Вся ФС read-only, кроме `/dev`, `/proc`, `/sys`; запись — только в `ReadWritePaths` |
| `ProtectHome=true` | `/home`, `/root`, `/run/user` скрыты — сервис не достанет чужие ключи |
| `ProtectKernelTunables/Modules`, `ProtectControlGroups` | Нельзя менять параметры ядра, грузить модули и выходить из своей cgroup |
| `ProtectProc=invisible` | Сервис не видит процессы других пользователей (systemd 249 — поддерживает) |
| `RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX` | Только нужные семейства сокетов |
| `SystemCallArchitectures=native` | Только 64-битные syscall'ы |
| `UMask=0077` | Создаваемые файлы — 600/700 |
| `ReadWritePaths=/opt/petproject` | Единственное исключение из read-only |
| `RuntimeDirectory=petproject` | systemd создаст `/run/petproject` (750) и уберёт при остановке |

> При отладке `ProtectSystem=strict` и `ProtectProc=invisible` мешают смотреть внутрь.
> Отключайте **конкретный** параметр, а не весь набор hardening.

## 8.3. Запуск и проверка

```bash
# [VM] — юнит хранится в git как systemd/petproject.service (добавляется на шаге S6),
# при выкладке копируется в /opt/petproject/app/systemd/
sudo install -o root -g root -m 0644 /opt/petproject/app/systemd/petproject.service \
  /etc/systemd/system/petproject.service
sudo systemd-analyze verify /etc/systemd/system/petproject.service
sudo systemctl daemon-reload
sudo systemctl enable --now petproject
sudo systemctl status petproject --no-pager
```

Ожидаемо: `Active: active (running)`, `Main PID: <pid> (url-shortener)`,
`Memory: ... (limit: 384.0M)`, `Tasks: ... (limit: 64)`.

```bash
sudo journalctl -u petproject -f            # follow
sudo journalctl -u petproject --since "10 min ago"
sudo journalctl -u petproject -p err        # только ошибки
```

## 8.4. Проверка автоперезапуска и лимитов

```bash
# [VM] — имитируем падение
MAINPID=$(systemctl show -p MainPID --value petproject); echo "MainPID = $MAINPID"
sudo kill -9 "$MAINPID"
sleep 7
systemctl show -p MainPID -p NRestarts --value petproject   # PID новый, NRestarts вырос
```

Ожидаемый журнал: `Main process exited, code=killed, status=9/KILL` → `Scheduled restart job`.

```bash
# Лимиты, которые применил systemd
sudo systemctl show petproject -p MemoryMax -p MemoryHigh -p MemorySwapMax -p TasksMax
# MemoryMax=402653184  MemoryHigh=268435456  MemorySwapMax=0  TasksMax=64

# Что реально в cgroup
sudo cat /sys/fs/cgroup/system.slice/petproject.service/memory.max
sudo systemctl show petproject -p MemoryCurrent
sudo systemd-cgtop -m --iterations=1
```

> Для Go graceful shutdown особенно важен: `kill -9` перехватить нельзя, поэтому «вечность»
> процесса обеспечивает **менеджер процесса**, а не приложение.

---

# 9. Nginx — точка входа

## 9.1. Установка и удаление дефолтного сайта

```bash
# [VM]
sudo apt install -y nginx
sudo systemctl enable --now nginx
nginx -v
sudo rm -f /etc/nginx/sites-enabled/default   # иначе перехватит default_server
```

## 9.2. Конфигурация

Источник правды — файлы в репозитории, они копируются на ВМ при установке:

```
nginx/sites-available/petproject          -> /etc/nginx/sites-available/petproject
nginx/snippets/petproject-locations.conf  -> /etc/nginx/snippets/petproject-locations.conf
static/index.html                         -> /opt/petproject/app/static/index.html
```

Общие `location` вынесены в snippet: иначе их пришлось бы дублировать между :80 и :443.

```nginx
# /etc/nginx/sites-available/petproject
upstream petproject_backend {
    server 127.0.0.1:8000 max_fails=3 fail_timeout=10s;
    keepalive 16;
}

server {
    listen 80 default_server;
    listen [::]:80 default_server;
    server_name _;
    server_tokens off;

    access_log /var/log/nginx/petproject.access.log;
    error_log  /var/log/nginx/petproject.error.log warn;
    client_max_body_size 1m;

    include /etc/nginx/snippets/petproject-locations.conf;

    client_body_timeout 15s;
    client_header_timeout 15s;
    send_timeout 30s;
}

server {
    listen 443 ssl default_server;
    listen [::]:443 ssl default_server;
    server_name _;
    server_tokens off;

    ssl_certificate     /etc/ssl/certs/petproject.crt;
    ssl_certificate_key /etc/ssl/private/petproject.key;
    ssl_protocols       TLSv1.2 TLSv1.3;
    ssl_ciphers         HIGH:!aNULL:!MD5;
    ssl_session_cache   shared:SSL:10m;
    ssl_session_timeout 10m;

    access_log /var/log/nginx/petproject.access.log;
    error_log  /var/log/nginx/petproject.error.log warn;
    client_max_body_size 1m;

    include /etc/nginx/snippets/petproject-locations.conf;

    client_body_timeout 15s;
    client_header_timeout 15s;
    send_timeout 30s;
}
```

```nginx
# /etc/nginx/snippets/petproject-locations.conf — общие location для :80 и :443

# Статику отдаёт сам Nginx. Префикс /static/ выбран намеренно:
# корень "/" занят API (POST /) и редиректами GET /{alias}.
location /static/ {
    alias /opt/petproject/app/static/;
    try_files $uri =404;
    access_log off;
    expires 1h;
}

location / {
    proxy_pass http://petproject_backend;
    proxy_http_version 1.1;

    proxy_set_header Host              $host;
    proxy_set_header X-Real-IP         $remote_addr;
    proxy_set_header X-Forwarded-For   $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header Connection        "";

    proxy_connect_timeout 5s;
    proxy_send_timeout    60s;
    proxy_read_timeout    60s;

    proxy_buffering on;
    proxy_buffers 16 16k;
    proxy_busy_buffers_size 32k;
}

location = /nginx-health {
    access_log off;
    default_type text/plain;
    return 200 "ok\n";
}
```

## 9.3. Разбор — что и почему

| Директива | Зачем |
|---|---|
| `upstream` | Именованная группа бэкендов: адреса меняются в одном месте, включается keepalive и отказоустойчивость |
| `max_fails=3 fail_timeout=10s` | Бэкенд, трижды не ответивший, считается недоступным на 10 секунд — простейший балансировщик |
| `keepalive 16` + `proxy_http_version 1.1` + `Connection ""` | Nginx держит до 16 соединений к бэкенду. HTTP/1.0 keep-alive не умеет, а `Connection: close` его рвёт — нужны все три директивы вместе |
| `X-Real-IP` / `X-Forwarded-For` | Только Nginx видит реальный IP клиента; без заголовков в логах Go будет `127.0.0.1` |
| `X-Forwarded-Proto` | Приложение понимает, что клиент пришёл по HTTPS |
| `proxy_read_timeout 60s` | Без него зависший бэкенд держит клиента бесконечно |
| `proxy_buffering on` | Развязывает скорость бэкенда и клиента |
| `location /static/` + `alias` | Статика силами Nginx: epoll, десятки тысяч соединений, ноль интерпретации |
| `server_tokens off` | Не отдавать версию nginx в заголовках и на страницах ошибок |
| `location = /nginx-health` | Технический эндпоинт без логов — для внешнего мониторинга |

**Почему статика на `/static/`, а не на `/`.** Целевой контракт API держит `POST /` и
`GET /{alias}` в корне. `try_files` для корня отдал бы `index.html` и на `POST /`,
сломав создание ссылки. Поэтому корень целиком проксируется, а статика живёт под префиксом.
**Следствие:** псевдоним (alias) не должен начинаться с зарезервированных слов
(`static`, `health`, `ready`, `nginx-health`) — эту проверку надо добавить в валидацию
на этапе правки кода, иначе alias перекроет служебный путь.

## 9.4. Активация и проверка

```bash
# [VM]
sudo ln -sf /etc/nginx/sites-available/petproject /etc/nginx/sites-enabled/petproject
sudo nginx -t                       # ОБЯЗАТЕЛЬНО до reload
sudo systemctl reload nginx
sleep 2                             # старые воркеры доигрывают на прежнем конфиге

curl -s http://127.0.0.1/nginx-health
curl -s http://127.0.0.1/health
curl -s http://127.0.0.1/ready
```

> **Про `reload`.** Nginx не убивает старые воркеры мгновенно: они завершают текущие
> соединения, и часть новых запросов в первые секунды может попасть в них — то есть
> обслуживаться **прежним** конфигом. Если сразу после `reload` часть путей отдаёт `404`,
> это не поломка: подождите пару секунд и повторите запрос.

## 9.5. HTTPS — самоподписанный сертификат

```bash
# [VM] CN и SAN — Host-Only адрес стенда
sudo openssl req -x509 -nodes -days 365 -newkey rsa:2048 \
  -keyout /etc/ssl/private/petproject.key \
  -out /etc/ssl/certs/petproject.crt \
  -subj "/CN=192.168.56.101" \
  -addext "subjectAltName=IP:192.168.56.101"
sudo chmod 600 /etc/ssl/private/petproject.key
```

Сервер :443 уже описан в `sites-available/petproject` (§9.2) и использует тот же snippet.
Важно: сертификат должен существовать **до** `nginx -t`, иначе проверка конфигурации упадёт.

```bash
sudo nginx -t && sudo systemctl reload nginx
curl -k https://127.0.0.1/health
curl -k -s https://192.168.56.101/nginx-health
```

Let's Encrypt на стенде невозможен: нет публичного домена и внешнего 80/443. Для локального
стенда это ожидаемо; в проде — `certbot --nginx`.

---

# 10. `deploy.sh` — выкладка одной командой

Источник в git: `scripts/deploy.sh`, устанавливается как `/opt/petproject/app/deploy.sh`
(владелец `root`, режим `0755`). Запускается на ВМ **от root**:

```bash
sudo /opt/petproject/app/deploy.sh /tmp/url-shortener
```

Порядок действий внутри скрипта:

1. **Проверка артефакта** — файл существует и является ELF-бинарником Linux (`file`).
2. **Бэкап** текущего бинарника в `url-shortener.bak-<дата-время>` — быстрый откат без снапшота.
3. **Атомарная подмена** — `install` во временное имя рядом, затем `mv`: `rename` в пределах
   одной ФС атомарен, поэтому на месте бинарника никогда не оказывается недописанный файл.
4. **Рестарт** unit и проверка `systemctl is-active`; при неудаче — `journalctl -n 25` и выход с кодом 1.
5. **`smoke-test.sh`** как критерий успеха деплоя (отключается флагом `--no-smoke`).
6. **Ротация бэкапов** — оставляются 5 последних.

> Порядок важен: сначала проверки, потом бэкап, потом **атомарная** подмена, и только затем
> рестарт. Так окна, в котором на диске лежит битый бинарник, не возникает.

---

# 11. `smoke-test.sh` — объективный критерий готовности

Источник в git: `scripts/smoke-test.sh`, устанавливается как
`/opt/petproject/app/smoke-test.sh` (`root:root`, `0755`). Безвреден: ничего не убивает
и не перезапускает, кроме явного флага `--with-degradation` (тот на время останавливает
`redis-server` и возвращает его обратно).

```bash
sudo /opt/petproject/app/smoke-test.sh --insecure https://192.168.56.101
sudo /opt/petproject/app/smoke-test.sh --insecure --with-cache https://192.168.56.101
```

> **`--insecure` обязателен для HTTPS на этом стенде.** Сертификат самоподписанный, и `curl`
> без `-k` завершается с кодом 60 (`SSL certificate problem`), а `%{http_code}` при этом
> пустой — вы увидите `000` на **всех** проверках, хотя сервис здоров. Флаг добавляет `-k`
> ко всем запросам скрипта. Без `-k` имеет смысл только проверка через `http://`. 

Что проверяет:

| Проверка | Ожидание |
|---|---|
| `GET /health` | `200` |
| `GET /ready` | `200` — PostgreSQL и Redis доступны |
| `GET /nginx-health` | `200` — только при обращении через Nginx |
| `POST /` без креденшелов | `401` |
| `POST /` с кредами | `200` и alias в ответе |
| `GET /{alias}` | `302` на исходный URL |
| повторный `GET /{alias}` | `302` — путь попадания в кэш |
| `DELETE /{alias}` | `200`, затем `404` |
| `--with-cache` | ключ `cache:<alias>` появляется после `GET` и исчезает после `DELETE` |
| `--with-degradation` | при остановленном Redis `POST` и `GET` работают через PostgreSQL, `/ready` восстанавливается |

Креды BasicAuth берутся из `HTTP_USER`/`HTTP_PASSWORD` или из `/opt/petproject/.env`
(при необходимости — через `sudo -n`). Если кредов нет, проверки с аутентификацией
пропускаются с предупреждением, а не падают.

**Почему важна проверка деградации.** «Приложение продолжает работать, когда кэш упал» —
главное свойство cache-aside: при недоступном Redis чтение обязано деградировать до
PostgreSQL, а не отвечать `5xx`.

---

# 12. Миграция данных SQLite → PostgreSQL

Пошаговая процедура с верификацией вынесена в отдельный документ:
**`docs/MIGRATION.sqlite-to-pg.md`**. Кратко: свежий снапшот → схема в PG → экспорт CSV
(`sqlite3 .mode csv`) → `\copy` → сверка количества и контрольной суммы → выборочное
сравнение записей. Источник данных при необходимости наполняется скриптом
`scripts/seed-sqlite-test-data.sh` — его записи специально содержат запятые, кавычки,
кириллицу и другие спецсимволы, чтобы проверить экранирование CSV.

> Миграция меняет данные в рабочей базе, поэтому выполняется **только после**
> «snapshot done» от владельца. Снапшот `acceptance-test` для этой цели не подходит:
> он снят до установки PostgreSQL, то есть мигрировать в нём некуда — нужен свежий.

---

# 13. Откат

| Ситуация | Откат |
|---|---|
| Сломан бинарник после деплоя | `sudo cp -a /opt/petproject/app/url-shortener.bak-<stamp> /opt/petproject/app/url-shortener && sudo systemctl restart petproject` |
| Сломана конфигурация Nginx | `sudo rm -f /etc/nginx/sites-enabled/petproject && sudo systemctl reload nginx` |
| Сломана конфигурация PG/Redis | `sudo git -C /etc/petproject-config diff` → вернуть файл из бэкапа, `systemctl reload` |
| Сломано состояние системы целиком | `sudo systemctl stop petproject; ssh home-jump "VBoxManage snapshot 'ubuntuNik' restore 'acceptance-test'"` |
| Неудачный коммит | `git revert <sha>` — история остаётся честной |

**Правило:** откат со снапшота — последнее средство. Сначала пробуем `git revert`,
бэкап бинарника и рестарт конкретного сервиса.

---

# 14. Диагностика, чек-лист и критерии приёмки

## 14.1. Таблица «симптом → причина → команда»

| Симптом | Вероятная причина | Команда |
|---|---|---|
| `502 Bad Gateway` из Nginx | Приложение не слушает `127.0.0.1:8000` | `sudo journalctl -u petproject -n 50`; `sudo ss -tlnp \| grep 8000` |
| `unit is not active`, рестарты по кругу | Ошибка конфига/DSN, процесс падает на старте | `sudo journalctl -u petproject -n 100`; `sudo -u appsvc ... ./url-shortener` руками |
| `/ready` → `503`, `/health` → `200` | Недоступны PG или Redis | `pg_isready -h 127.0.0.1`; `redis-cli --user admin` с `REDISCLI_AUTH` |
| `connection refused` к PG | Кластер не поднят | `sudo systemctl status postgresql` |
| `password authentication failed` | Неверный пароль/роль в DSN | `PGPASSWORD=... psql -h 127.0.0.1 -U urlshortener -d urlshortener_db -c 'select 1'` |
| `NOAUTH` / `WRONGPASS` в Redis | Не тот ACL-пользователь/пароль | `REDISCLI_AUTH=... redis-cli --user admin ACL LIST` |
| `start request repeated too quickly` | Цикл падений исчерпал `StartLimitBurst` | `sudo systemctl reset-failed petproject` после починки причины |
| Редирект `200` вместо `302` | alias не найден, но ошибка не обёрнута `%w` | Проверить `errors.Is(err, storage.ErrURLNotFound)` в коде |
| Кэш не инвалидируется | Нет `DEL` на POST/DELETE | `redis-cli --user admin --scan --pattern 'cache:*'`; проверить код |
| Скрипт молча обрывается на середине, без сообщения об ошибке | `set -euo pipefail` + `команда \| head`: `head` закрывает канал, команда получает SIGPIPE, `pipefail` возвращает 141 и `set -e` завершает скрипт | убрать `\| head` или добавить `\|\| true`; проверить `echo $?` |
| Фоновый процесс «висит», `ps` показывает `STAT=T`, детей нет, лог пуст | `sudo` запущен в фоне (`&`) без закэшированного пароля: он читает пароль с терминала, получает `SIGTTIN` и останавливается навсегда | перед блоком `sudo -v`; в фоне только `sudo -n` и `< /dev/null` |
| `Command 'curl' not found` | На ВМ не установлен `curl` | `sudo apt install -y curl` (нужен для smoke-test и проверок) |
| Часть путей отдаёт `404` сразу после `reload nginx` | Старые воркеры ещё обслуживают запросы на прежнем конфиге | подождать 1–2 с и повторить; `sudo nginx -T` покажет действующую конфигурацию |
| HTTPS извне не отвечает (таймаут), но `curl -k https://127.0.0.1/...` на ВМ даёт `200` | Порт 443 закрыт файрволом: nginx слушает, но пакеты до него не доходят | `sudo ufw status numbered`; проверить снаружи `cat < /dev/null > /dev/tcp/<ip>/443`; добавить `sudo ufw allow 443/tcp` **с согласия владельца** |
| `smoke-test.sh` показывает `000` на всех проверках, `curl` завершается с кодом 60 | Самоподписанный сертификат, а `curl` вызван без `-k` | запускать с `--insecure`; проверить вручную `curl -k https://...` |
| `cp: cannot create regular file '…/url-shortener': Text file busy` | Попытка перезаписать **работающий** исполняемый файл: ядро запрещает запись в занятый inode | не `cp`, а атомарная замена `install` во временное имя + `mv`, как в `deploy.sh` |
| Вывод `psql` открылся в `less` и висит на `(END)` | `psql` включает пейджер, когда пишет на терминал | нажать `q`; в скриптах и блоках использовать `psql -P pager=off` или `export PAGER=cat` |

## 14.2. Шпаргалка команд

```bash
# --- Статус ---
systemctl status petproject postgresql redis-server nginx --no-pager
systemctl is-active petproject postgresql redis-server nginx

# --- Логи ---
sudo journalctl -u petproject -f
sudo journalctl -u petproject -p err --since "1 hour ago"
sudo tail -f /var/log/nginx/petproject.error.log

# --- Порты и сеть ---
sudo ss -tulpn
sudo ufw status verbose

# --- База ---
pg_isready -h 127.0.0.1 -p 5432
sudo -u postgres psql -d urlshortener_db -c 'SELECT count(*) FROM url;'

# --- Кэш ---
# --- Кэш (все команды — от администратора: default отключён) ---
ADMIN_PASS="$(sudo sed -n 's/^user admin on >\([^ ]*\).*/\1/p' /etc/redis/redis.conf)"
REDISCLI_AUTH="$ADMIN_PASS" redis-cli --user admin INFO memory | grep used_memory_human
REDISCLI_AUTH="$ADMIN_PASS" redis-cli --user admin --scan --pattern 'cache:*' | head

# --- Сервис ---
curl -s http://127.0.0.1:8000/health
curl -s http://127.0.0.1:8000/ready
/opt/petproject/app/smoke-test.sh
```

## 14.3. Что должно работать после перезагрузки ВМ

```bash
# [VM] через минуту после reboot
systemctl is-active petproject postgresql redis-server nginx
# ожидаемо: active active active active

curl -s http://127.0.0.1/ready
curl -k https://127.0.0.1/health
```

## 14.4. Критерии приёмки (Definition of Done) Слоя 2

**Функциональные**

- [x] `POST /` создаёт ссылку, `GET /{alias}` отвечает `302` с корректным `Location`
- [x] `DELETE /{alias}` удаляет и возвращает `404` на повторный `GET`
- [x] `GET /health` не зависит от PG/Redis; `GET /ready` проверяет оба
- [x] Данные лежат в PostgreSQL; `GET` обслуживается через cache-aside
- [x] Инвалидация кэша на `POST` и `DELETE` подтверждена

**Надёжность и процессы**

- [x] Graceful shutdown: `systemctl stop` завершает процесс с кодом 0 в пределах `TimeoutStopSec` (`ExecMainStatus=0`, `Result=success`)
- [x] `Restart=always` подтверждён через `kill -9` (PID меняется, `NRestarts` растёт)
- [x] Лимиты `MemoryMax`/`TasksMax`/`CPUQuota` видны в `/sys/fs/cgroup/...`
- [x] `smoke-test.sh` проходит целиком, включая деградацию без Redis
- [x] `deploy.sh` выполняет атомарную подмену и сам проверяет результат

**Безопасность**

- [x] Пароли только в `/opt/petproject/.env` (600, `appsvc`), `.env` не в git
- [x] `config/local.yaml` удалён из репозитория. **Важно:** пароль остаётся в истории git (`git log -- config/local.yaml`) — учётку считать скомпрометированной и сменить
- [x] `storage/*.db` и `local.env` не отслеживаются git
- [x] Наружу открыты только 22/80/443; PG и Redis — только loopback
- [x] Процесс работает от `appsvc`, юнит содержит полный набор hardening-флагов

**Инженерная культура**

- [x] Есть `docs/STATE.md`, `docs/DECISIONS.md`, `docs/MIGRATION.sqlite-to-pg.md`
- [x] Миграция выполнена с верификацией: совпали count и контрольная сумма
- [ ] **НЕ ВЫПОЛНЕНО:** бэкап PG проверен восстановлением. Процедура описана (`RUNBOOK.md` §4.5), но `pg_dump`/`pg_restore` на этом стенде ещё не прогонялись

## 14.5. Итоговая команда «проверить всё»

```bash
# [VM]
systemctl is-active petproject postgresql redis-server nginx \
  && /opt/petproject/app/smoke-test.sh \
  && curl -fsS http://127.0.0.1/ready >/dev/null \
  && echo "ALL GREEN"
```

---

# Приложение А. Вопросы, которые зададут на собеседовании

1. **Почему pgx, а не `database/sql` + драйвер?** `pgx/v5` даёт нативный протокол,
   `pgxpool` с настройками пула и меньше аллокаций; `CGO_ENABLED=0` — статический бинарник.
2. **Почему `ProtectSystem=strict`, а не просто отдельный пользователь?** Пользователь
   ограничивает права, hardening — доступ к ФС и ядру. Это разные слои.
3. **Зачем `MemorySwapMax=0`?** Чтобы отказ по памяти был явным и локальным
   (OOM-kill в своей cgroup), а не «всё зависло» из-за свопа.
4. **Чем liveness отличается от readiness?** Liveness — «процесс жив, рестартить не надо».
   Readiness — «готов принимать трафик» (PG и Redis доступны). Смешивать нельзя.
5. **Что произойдёт при падении Redis?** Cache-aside деградирует до PostgreSQL: чтение
   продолжает работать, latency растёт, `/ready` сигналит о нездоровье зависимости.
6. **Как убедиться, что миграция прошла корректно?** Совпадение count и детерминированной
   контрольной суммы (`alias|url` по порядку), плюс ручная сверка 3–5 записей.
7. **Почему `SystemCallArchitectures=native` и `RestrictAddressFamilies`?** Сокращают
   поверхность атаки: нет 32-битного ABI-обхода, нет лишних семейств сокетов.
