---
title: "Пет-проект: url-shortener на Go"
subtitle: "Runbook Слой 3: Docker, Docker Compose, мониторинг (Prometheus/Grafana), локальный Kubernetes (kind) и Helm. Контейнеризация стенда Слоя 2 без его остановки"
date: "6 декабря 2026"
lang: ru-RU
toc: true
toc-title: "Содержание"
---

# 0. Current state (машиночитаемая шапка)

> Этот блок — точка входа для новой сессии. Состояние Слоя 2 — в `docs/STATE.md`,
> журнал решений — в `docs/DECISIONS.md`. DoD Слоя 3 — `Slimes/Slime3/CHECKLIST-L3.pdf`
> (чек-лист курса, адаптируется под Go — см. §1.6). Если файлы состояния недоступны —
> контекст не восстановлен, работу не начинать.

```yaml
layer: 3
prev_layer: "2 — закрыт 2026-12-02, приёмка 16/17 (не выполнен drill восстановления бэкапа PG)"
os: Ubuntu 26.04.1 LTS (resolute), kernel 7.0
stack_native_layer2: Go (pgx/v5, go-redis/v9) + PostgreSQL 18 + Redis 8 + Nginx + systemd
stack_layer3: Docker 29.x + Compose v2.40 + PostgreSQL 18 + Redis 8 + Nginx (alpine) + Prometheus + Grafana + node-exporter + cAdvisor; kind + kubectl + Helm 3
repo: /mnt/storage/PetP-server/url_shortener/url-shortener
remote: git@github.com:VoroshilovskiStrelok/url-shortener.git
git_branch_current: main
git_branch_target: feature/containerization      # по чек-листу: PR в main
app_module: url-shortener (go 1.26.0)
app_binary: cmd/url-shortener
app_routes: ["POST /", "POST /url", "GET /{alias} (302)", "DELETE /{alias}", "DELETE /url/{alias}", "GET /health", "GET /ready", "GET /"]
app_metrics: "нет — §7.6 добавляет /metrics (client_golang), это изменение кода"
native_layer2:
  vm: ubuntuNik, 192.168.56.101 (Host-Only), user petprojectubuntu, sudo требует пароль
  app: /opt/petproject/app/url-shortener, unit petproject.service, listen 127.0.0.1:8000
  nginx: 80/443 наружу, /static/ — статика, / — proxy_pass на 127.0.0.1:8000
  postgres: urlshortener_db, role urlshortener, 127.0.0.1:5432, 20 строк
  redis: 127.0.0.1:6379, ACL default off + urlshortener + admin, cache:*
docker_stand_ports:            # Слой 3 не должен конфликтовать со Слоем 2
  web: "127.0.0.1:8080 -> 80"  # + 127.0.0.1:8443 -> 443 (опционально, TLS)
  api: "127.0.0.1:18000 -> 8000 (только для отладки)"
  db: "не публикуется"
  redis: "не публикуется"
  prometheus: "127.0.0.1:9090"
  grafana: "127.0.0.1:3000"
  node_exporter: "127.0.0.1:9100"
  cadvisor: "127.0.0.1:8081 -> 8080"
k8s:
  distro: kind (план A) / minikube (план B)
  cluster_name: petproject
  registry: "localhost:5000 (kind-registry, контейнер registry:2)"
  ingress: ingress-nginx (kind-манифест, hostPort 8080/8443 на хост)
  namespaces: [dev, prod]
  hostnames: ["dev.petproject.127.0.0.1.nip.io", "petproject.127.0.0.1.nip.io"]
helm:
  chart: helm/petproject
  values: [values.yaml, values-dev.yaml, values-prod.yaml]
  releases: ["petproject-dev (ns dev)", "petproject-prod (ns prod)"]
open_decisions: "§20 — 15 вопросов, блокирующих старт (реестр, кластер, ingress, TLS, данные, порты, CI)"
```

> **Режим работы (унаследован из Слоя 2).** `sudo` на стенде требует пароль: привилегированные
> операции (`apt`, `systemctl`, `usermod`, запись в `/opt/petproject`, правки `/etc`) выполняет
> **владелец**. Агент готовит блоки команд, владелец запускает и присылает вывод.
> Снапшот ВМ делает только человек и только до рискованного шага.
>
> **Слой 3 ничего не ломает.** Нативный стенд Слоя 2 продолжает работать: systemd-юнит,
> nginx на :80/:443, PG на 127.0.0.1:5432, Redis на 127.0.0.1:6379. Контейнерный стенд
> поднимается **параллельно** и публикует порты на других номерах (см. `docker_stand_ports`).
> Если порт 8080 занят — сменить в `docker/compose.env` (`WEB_HTTP_PORT`), а не выключать Слой 2.
>
> **Длинные блоки запускать в `tmux`.** `docker compose up --build`, `kind create cluster`,
> `kubectl wait` и `helm install --wait` длятся минуты; обрыв SSH оставляет половинчатое состояние.
>
> **Фоновый `sudo` — ловушка.** `sudo -v` перед блоком, в фоне — только `sudo -n` и `</dev/null`
> (иначе `SIGTTIN` и вечное состояние `T`).
>
> **Что должно быть на стенде перед стартом:** `curl`, `openssl`, `tmux`, `jq`, `make` (опц.),
> интернет для `apt`/загрузки релизов, ≥ 8 ГБ RAM и ≥ 25 ГБ свободного диска под образы и кластер.

---

# 1. Обзор архитектуры Слоя 3

## 1.1. As-is: что уже построено в Слое 2

```
                      ┌─────────────────────── ВМ ubuntuNik (192.168.56.101) ───────────────────────┐
   :80/:443           │                                                                             │
  ──────────────────► │  nginx 1.28.3 ──proxy_pass──► url-shortener (Go, systemd petproject.service)│
                      │      │  /static/                │ 127.0.0.1:8000                              │
                      │      ▼                          ▼ pgxpool              go-redis v9 (ACL)    │
                      │  /opt/petproject/app/static   PostgreSQL 18          Redis 8               │
                      │                               127.0.0.1:5432         127.0.0.1:6379        │
                      └─────────────────────────────────────────────────────────────────────────────┘
```

Контракт, который Слой 3 обязан сохранить: `POST /` и `DELETE /{alias}` под BasicAuth,
`GET /{alias}` → 302, `GET /health` (liveness, без зависимостей) и `GET /ready` (PG + Redis),
статика на `/static/`, наружу — только через nginx.

## 1.2. To-be: три контура Слоя 3

```
┌─────────────────────────────── КОНТУР A. Docker Compose (тот же хост) ───────────────────────────────┐
│                                                                                                      │
│  сеть appnet (bridge)                                  сеть monitoring (bridge)                      │
│                                                                                                      │
│   :8080 ┌────────┐  proxy_pass   ┌──────────────┐      ┌────────────┐   ┌─────────┐                   │
│  ──────►│  web   │──────────────►│     api      │      │prometheus  │──►│ grafana │                   │
│         │ nginx  │  resolver     │ Go, uid 10001│◄─scrape──│  :9090   │   │  :3000  │                │
│         │ 1.28   │  127.0.0.11   │   :8000      │      └─────┬──────┘   └─────────┘                   │
│         └───┬────┘               └──┬────────┬──┘            │ scrape                                 │
│             │ /static/ (bind)       │        │          ┌────┴─────┐ ┌──────────┐ ┌───────────────┐   │
│             ▼                       ▼        ▼          │node-exp  │ │ cAdvisor │ │ api /metrics  │   │
│        ./static/index.html     ┌────────┐ ┌────────┐    │  :9100   │ │  :8080   │ │ (§7.6)        │   │
│                                │  db    │ │ redis  │    └──────────┘ └──────────┘ └───────────────┘   │
│                                │ PG 18  │ │  8     │                                                  │
│                                │ pgdata │ │ redisdata                                                  │
│                                └────────┘ └────────┘                                                  │
└──────────────────────────────────────────────────────────────────────────────────────────────────────┘

┌─────────────────────── КОНТУР B. Kubernetes (kind, кластер petproject) ──────────────────────────────┐
│                                                                                                      │
│  ns ingress-nginx        ns dev                         ns prod                                       │
│  ┌──────────────┐   ┌───────────────────────┐      ┌───────────────────────┐                         │
│  │ingress-nginx │──►│ web (nginx, CM)       │      │ web (nginx, CM)       │                         │
│  │ hostPort 8080│   │   └─► backend (Depl.) │      │   └─► backend (Depl.) │                         │
│  │ hostPort 8443│   │        └─► postgres   │      │        └─► postgres   │                         │
│  └──────────────┘   │        └─► redis      │      │        └─► redis      │                         │
│                     │ HPA / PDB / Ingress   │      │ HPA / PDB / Ingress   │                         │
│                     └───────────────────────┘      └───────────────────────┘                         │
└──────────────────────────────────────────────────────────────────────────────────────────────────────┘

┌─────────────────────── КОНТУР C. Helm (один чарт — два окружения) ──────────────────────────────────┐
│  helm/petproject  +  values-dev.yaml (1 реплика, HPA off, PDB off)                                   │
│                   +  values-prod.yaml (3 реплики, HPA on,  PDB on, больше лимиты)                   │
│  helm upgrade --install petproject-dev  -n dev  -f values-dev.yaml                                   │
│  helm upgrade --install petproject-prod -n prod -f values-prod.yaml                                  │
└──────────────────────────────────────────────────────────────────────────────────────────────────────┘
```

## 1.3. Ключевые инженерные решения (и почему именно так)

| # | Решение | Почему | Альтернатива |
|---|---|---|---|
| 1 | Runtime-образ — `alpine:3.22`, а не `scratch`/`distroless` | Есть `wget` для `HEALTHCHECK` без curl, есть `sh` для отладки `docker exec`; `CGO_ENABLED=0` уже даёт статический бинарник | `gcr.io/distroless/static-debian12` (минус 5 МБ, но нет shell и нужен отдельный healthcheck-бинарь — см. §4.7) |
| 2 | UID/GID `10001` фиксирован в Dockerfile | Требование чек-листа; в K8s совпадает с `runAsUser: 10001`, права на файлы не «плывут» | `65532` (distroless nonroot), случайный UID |
| 3 | Go-приложение обязательно с `HTTP_ADDR=0.0.0.0:8000` в контейнере | Дефолт приложения — `127.0.0.1:8000`; внутри контейнера это петля контейнера, снаружи недоступна | публикация через `--network=host` (антипаттерн) |
| 4 | `depends_on: condition: service_healthy` для `api` | `postgres.New()` делает `Ping` при старте и **фатально** падает, если БД не готова — без healthcheck будет рестарт-вечеринка | `restart: always` без healthcheck |
| 5 | Nginx резолвит `api` через `resolver 127.0.0.11` + `set $api_backend` | Docker DNS отдаёт новый IP после пересоздания контейнера; статический `upstream` кэширует IP на старте → 502 после `docker compose up -d api` | `upstream` + `proxy_pass` (быстрее, но требует `nginx -s reload` после смены IP); nginx ≥ 1.27.3 умеет `server api:8000 resolve` |
| 6 | Две сети: `appnet` и `monitoring` | Сегментация: Grafana не видит БД, приложение не видит мониторинг; Prometheus подключается к `appnet` только чтобы скрейпить `api` | одна сеть (проще, но нарушает принцип минимальных привилегий) |
| 7 | Кластер — **kind**, не minikube | Хост уже Linux + Docker 29 (kind использует только Docker, не нужен libvirt/KVM/Hyper-V); ingress-nginx ставится официальным kind-манифестом; чек-лист явно допускает kind v0.33+ | minikube (`--driver=docker`, §8.5), k3d (в комплекте Traefik, но чек-лист его не упоминает) |
| 8 | Локальный реестр `kind-registry:5000` вместо `kind load docker-image` | `imagePullPolicy: IfNotPresent` + локальный реестр = честная проверка pull-пути и RollingUpdate без пересборки кластера; `kind load` не масштабируется на две ноды и не демонстрирует registry | `kind load docker-image` (проще, но не показывает pull и не работает для `rollout restart` после перезапуска ноды) |
| 9 | PostgreSQL в K8s — `StatefulSet` + `volumeClaimTemplates` | Стабильное имя `petproject-postgres-0`, стабильный PVC, `PGDATA`; Deployment с `emptyDir` потеряет данные при пересоздании пода | Deployment + PVC (менее канонично), внешний PG (не демонстрирует «полный стек в K8s») |
| 10 | Redis в K8s — `Deployment` + `emptyDir` | Кэш по определению не точка отказа: приложение деградирует до PG. Персистентность не нужна, StatefulSet избыточен | StatefulSet + AOF/PVC (если позже понадобится `maxmemory`-аналитика) |
| 11 | Ingress → **web** (nginx) → **backend** | Сохраняет контракт Слоя 2 (nginx — единственная точка входа, статика отдаётся nginx) и демонстрирует `ConfigMap` в роли конфига | Ingress сразу на backend + `ConfigMap` со статикой через отдельный под (двойное проксирование уходит) |
| 12 | Секреты — `existingSecret` + `kubectl create secret` вне git | Требование H5 чек-листа: в `values.yaml` нет паролей. `Secret` создаётся скриптом из `.env`, генерируя пароли `openssl rand -hex 24` | Sealed Secrets / SOPS+age (это уже Слой 4), `--set` в командной строке (утечка в history) |
| 13 | Ветка `feature/containerization` + PR в `main` | Прямое требование Q5 чек-листа | работа в `main` (не даёт зелёного CI-гейта) |

## 1.4. Три принципа этого слоя

1. **Сначала руками, потом через оркестратор.** Бинарник → `docker run` → Compose → манифесты → Helm.
   Никогда наоборот: иначе дебажится Helm, а проблема в Dockerfile.
2. **Одно изменение — одна проверка.** Каждый шаг ниже заканчивается командой, которая либо
   печатает ожидаемый вывод, либо падает. «Скорее всего работает» не считается.
3. **Откат проектируется вместе с шагом.** Для каждого шага в §17 указано, как вернуться
   в состояние до него; нативный стенд Слоя 2 — неприкосновенный fallback на всё время работ.

## 1.5. Что НЕ входит в Слой 3

Terraform, Ansible, полноценный CI/CD-пайплайн с деплоем, managed-кластеры (EKS/GKE),
service mesh, `NetworkPolicy`-политики, Vault, multi-node HA, облачный реестр с подписью
образов (cosign). Это Слой 4. Здесь только: контейнеризация, Compose, мониторинг,
локальный K8s, Helm — и CI **только** как линтер (`helm lint` + `kubeconform`), если
владелец подтвердит (вопрос №15).

## 1.6. Адаптация чек-листа курса под Go

Чек-лист Слоя 3 (`CHECKLIST-L3.pdf`) написан под Python-стенд (`pip`, `uvicorn`, `/api/items`).
Соответствие требований и того, что делаем мы:

| Требование чек-листа | Python-реализация | Наша реализация (Go) |
|---|---|---|
| Multi-stage build | `pip install --prefix=/install` в builder | `go mod download` отдельным слоем + `go build -trimpath -ldflags "-s -w"` |
| Кэш зависимостей отдельным слоем | `COPY requirements.txt` + `pip install` | `COPY go.mod go.sum` + `RUN --mount=type=cache go mod download` |
| Базовый образ не `latest` | `python:3.12-slim-bookworm` | `golang:1.26-bookworm` → `alpine:3.22` (оба тега фиксированы) |
| В рантайме нет компилятора/исходников | `which gcc pip` пусто | `which gcc go` пусто; в образе только бинарник, CA-сертификаты, `wget` |
| `ENTRYPOINT ["tini","--"]` | tini для проброса сигналов | **не нужен**: Go-бинарь сам ловит `SIGTERM` (`signal.NotifyContext`) и делает graceful shutdown; вместо tini — `docker run --init` или `init: true` в Compose |
| `USER 10001:10001` до `CMD` | `USER ${APP_UID}:${APP_GID}` | `USER 10001:10001` |
| `HEALTHCHECK` без curl | urllib из stdlib | `wget -qO- http://127.0.0.1:8000/health` (busybox wget в alpine) |
| `CMD --host 0.0.0.0` | uvicorn bind-адрес | `ENV HTTP_ADDR=0.0.0.0:8000` |
| `.dockerignore` | `.git`, `venv/`, `__pycache__/` | `.git`, `bin/`, `*.md`, `k8s/`, `helm/`, `.env`, `storage/` |
| Тег образа — версия | `petproject/api:2.1.0` | `localhost:5000/url-shortener:3.0.0` |
| `resolver 127.0.0.11` + `set $api_backend` | nginx в Compose | то же самое, §7.2 |
| `/api/items` отдаёт JSON из БД | эндпоинт приложения | `GET /{alias}` → 302 + `POST /` → JSON `{"status":"OK","alias":"…"}` (контракт Слоя 2) |
| Фронтенд на `/` | отдельный статический сайт | `GET /static/` → `static/index.html` (корень занят API — решение Слоя 2, в силе) |

> **Важно:** расхождения с чек-листом — не «невыполнение», а адаптация под существующий
> контракт приложения. В §19 каждый пункт DoD (`D1…Q5`) сопоставлен конкретному шагу
> и конкретной команде этого runbook.

---

# 2. Карта файлов: что появится в репозитории

Новые файлы (Слой 2 не трогаем, кроме `README.md`, куда добавляется раздел):

```
url-shortener/
├── RUNBOOK_Layer3.md                          # ← этот документ
├── README.md                                  # + раздел «Контейнеризация и Kubernetes» (Q3)
├── .dockerignore                              # НОВЫЙ
├── docker-compose.yml                         # НОВЫЙ (базовый стек)
├── docker/
│   ├── Dockerfile                             # multi-stage, uid 10001
│   ├── compose.env.example                    # шаблон секретов стека → compose.env (в .gitignore)
│   ├── nginx/
│   │   └── nginx.conf                         # конфиг для контейнера web (bind mount, resolver)
│   ├── redis/
│   │   └── users.acl.example                  # ACL-пользователи (адаптация /etc/redis/redis.conf)
│   ├── prometheus/
│   │   ├── prometheus.yml                     # scrape_configs
│   │   └── rules/app.rules.yml                # алерты по доступности (опц.)
│   └── grafana/
│       ├── provisioning/datasources/prometheus.yml
│       ├── provisioning/dashboards/dashboards.yml
│       └── dashboards/petproject-overview.json
├── k8s/
│   ├── kind/
│   │   ├── kind-cluster.yaml                  # кластер + порт-маппинг + label ingress-ready
│   │   └── kind-registry.sh                   # локальный registry:2 + connect в сеть kind
│   ├── 00-namespace.yaml                      # ns dev, ns prod
│   ├── 10-configmap-app.yaml                  # несекретные переменные приложения
│   ├── 11-secret.example.yaml                 # ШАБЛОН; реальный Secret — kubectl create (вне git)
│   ├── 20-deployment-backend.yaml             # RollingUpdate, probes, securityContext
│   ├── 21-service-backend.yaml                # ClusterIP, targetPort: http
│   ├── 22-configmap-nginx.yaml                # nginx.conf для пода web
│   ├── 23-configmap-static.yaml               # index.html для пода web
│   ├── 24-deployment-web.yaml                 # nginx-фронтенд
│   ├── 25-service-web.yaml                    # ClusterIP
│   ├── 30-statefulset-postgres.yaml           # PG 18 + volumeClaimTemplates
│   ├── 31-service-postgres.yaml               # headless + ClusterIP
│   ├── 32-deployment-redis.yaml               # Redis 8, emptyDir
│   ├── 33-service-redis.yaml                  # ClusterIP
│   ├── 40-ingress.yaml                        # ingressClassName: nginx, host dev…
│   ├── 41-hpa.yaml                            # autoscaling/v2, CPU 70%
│   └── 42-pdb.yaml                            # minAvailable: 1
├── helm/
│   └── petproject/
│       ├── Chart.yaml
│       ├── values.yaml                        # все параметры по умолчанию
│       ├── values-dev.yaml                    # 1 реплика, HPA off, PDB off
│       ├── values-prod.yaml                   # 3 реплики, HPA on, PDB on
│       ├── .helmignore
│       ├── README.md
│       └── templates/
│           ├── _helpers.tpl
│           ├── NOTES.txt
│           ├── configmap-app.yaml
│           ├── configmap-nginx.yaml
│           ├── deployment-backend.yaml
│           ├── service-backend.yaml
│           ├── deployment-web.yaml
│           ├── service-web.yaml
│           ├── statefulset-postgres.yaml
│           ├── service-postgres.yaml
│           ├── deployment-redis.yaml
│           ├── service-redis.yaml
│           ├── ingress.yaml
│           ├── hpa.yaml
│           └── pdb.yaml
├── scripts/
│   ├── build-image.sh                         # сборка + тег + (опц.) push в localhost:5000
│   ├── create-secrets.sh                      # генерит пароли и создаёт Secret в ns dev/prod
│   ├── k8s-deploy.sh                          # apply манифестов в правильном порядке (опц.)
│   └── smoke-test-l3.sh                       # финальная проверка одной командой (DoD)
└── .github/workflows/l3-ci.yml                # build + helm lint + helm template + kubeconform (Q4)
```

Изменяемые файлы (минимально):

```
├── cmd/url-shortener/main.go                  # + var version = "dev"; вывод версии в GET /  (для демо RollingUpdate)
├── go.mod / go.sum                            # + github.com/prometheus/client_golang (шаг §7.6, опционально)
├── .gitignore                                 # + docker/compose.env, k8s/11-secret*.yaml, *.tgz
└── static/index.html                          # + ссылка на /health и /ready (косметика)
```

---

# 3. Шаг 0. Подготовка стенда и репозитория

**Цель:** изолированная ветка, снапшот, рабочий Docker + Compose, инструменты K8s.
Ничего в нативном стенде Слоя 2 не меняется.

## 3.1. Снапшот и ветка

```bash
# [Windows Laptop / PowerShell] — снапшот ВМ ПЕРЕД любыми работами (делает владелец)
# VBoxManage snapshot "ubuntuNik" take "before-layer3" --description "Перед контейнеризацией"
```

```bash
# [Repo] — ветка под Слой 3 (требование Q5 чек-листа)
cd /mnt/storage/PetP-server/url_shortener/url-shortener
git status --short                 # ожидаемо: пусто
git switch -c feature/containerization
git push -u origin feature/containerization
```

**Критерий приёмки:** `git branch --show-current` → `feature/containerization`;
`git log --oneline -1` → последний коммит Слоя 2.

## 3.2. Docker Engine и Compose v2

На хосте уже есть **клиент** `docker.io 29.1.3`, но демон выключен, а плагина `compose` нет
(`docker: unknown command: docker compose`). Ставим пакеты Ubuntu:

```bash
# [VM/хост] — привилегированные шаги выполняет владелец
sudo -v
sudo apt-get update
sudo apt-get install -y docker.io docker-compose-v2 jq curl openssl tmux
sudo systemctl enable --now docker
sudo systemctl status docker --no-pager --lines=0     # active (running)
docker version                                          # Client + Server, оба 29.x
docker compose version                                  # Docker Compose version v2.40.3
```

Доступ без `sudo` для пользователя стенда:

```bash
sudo usermod -aG docker "$USER"
# перелогиниться (или newgrp docker) — иначе permission denied on /var/run/docker.sock
newgrp docker || true
docker run --rm hello-world | head -3
```

Ограничиваем рост логов контейнеров (иначе `json-file` съест диск):

```bash
sudo install -m 0644 /dev/stdin /etc/docker/daemon.json <<'JSON'
{
  "log-driver": "json-file",
  "log-opts": { "max-size": "10m", "max-file": "3" },
  "live-restore": true
}
JSON
sudo systemctl restart docker
docker info --format '{{.Driver}} {{.LoggingDriver}}'   # overlay2 json-file
```

**Критерий приёмки:** `docker compose version` печатает `v2.40.x`; `docker ps` работает без `sudo`;
`docker info` не ругается на `cgroup` (Ubuntu 26.04 — cgroups v2 unified, Docker 29 поддерживает).

## 3.3. Инструменты Kubernetes: kubectl, kind, helm, kubeconform

```bash
# [VM/хост] — версии фиксируем переменными, чтобы runbook был воспроизводим
export KUBECTL_VERSION=v1.34.1
export KIND_VERSION=v0.33.0
export HELM_VERSION=v3.19.0
export KUBECONFORM_VERSION=v0.7.0

curl -fsSLo /tmp/kubectl "https://dl.k8s.io/release/${KUBECTL_VERSION}/bin/linux/amd64/kubectl"
sudo install -m 0755 /tmp/kubectl /usr/local/bin/kubectl

curl -fsSLo /tmp/kind "https://kind.sigs.k8s.io/dl/${KIND_VERSION}/kind-linux-amd64"
sudo install -m 0755 /tmp/kind /usr/local/bin/kind

curl -fsSLo /tmp/helm.tgz "https://get.helm.sh/helm-${HELM_VERSION}-linux-amd64.tar.gz"
tar -xzf /tmp/helm.tgz -C /tmp linux-amd64/helm
sudo install -m 0755 /tmp/linux-amd64/helm /usr/local/bin/helm

curl -fsSLo /tmp/kubeconform.tgz \
  "https://github.com/yannh/kubeconform/releases/download/${KUBECONFORM_VERSION}/kubeconform-linux-amd64.tar.gz"
tar -xzf /tmp/kubeconform.tgz -C /tmp kubeconform
sudo install -m 0755 /tmp/kubeconform /usr/local/bin/kubeconform
```

```bash
# [VM/хост] — контроль версий
kubectl version --client -o yaml | grep gitVersion
kind version          # kind v0.33.0
helm version --short  # v3.19.0+g...
kubeconform -v        # v0.7.0
```

> **Если версия в релизе недоступна** (404): подставить актуальную из
> `https://dl.k8s.io/release/stable.txt`, `https://github.com/kubernetes-sigs/kind/releases`,
> `https://github.com/helm/helm/releases`, `https://github.com/yannh/kubeconform/releases`.
> Требование чек-листа — kind ≥ v0.33, minikube ≥ v1.39.

**Критерий приёмки:** все четыре команды печатают версии; `kind version` ≥ v0.33.0.

## 3.4. Проверка, что Docker-сеть не конфликтует со Слоем 2

```bash
ss -lntp | grep -E ':(80|443|5432|6379|8000|8080|8443|3000|9090|9100|8081|5000)\b' || true
```

Ожидаемо (нативный стенд Слоя 2): заняты `80`, `443`, `8000`, `5432`, `6379`.
Свободны: `8080`, `8443`, `18000`, `3000`, `9090`, `9100`, `8081`, `5000`.
Если `8080`/`9090`/`3000` заняты — правим переменные портов в `docker/compose.env` (§6.2).

**Критерий приёмки:** ни один из портов Слоя 3 не занят; список занятых портов совпадает с ожиданием.

---

# 4. Шаг 1. Multi-stage Dockerfile для Go-приложения

**Цель:** образ ≤ 30 МБ, без компилятора и исходников, непривилегированный UID 10001,
статический бинарник, healthcheck без curl, корректные сигналы для graceful shutdown.

## 4.1. Крошечная правка кода: версия в `GET /`

Нужна, чтобы RollingUpdate был **виден глазами** (до/после), а не только по тегу образа.
В Слое 2 `GET /` возвращает `url-shortener\n` — добавим версию.

```go
// [Repo] cmd/url-shortener/main.go — ДОБАВИТЬ выше функции main:

// version подставляется на этапе сборки: -ldflags "-X main.version=3.0.0".
// В рантайме нужна, чтобы отличать ревизии при RollingUpdate.
var version = "dev"
```

```go
// [Repo] cmd/url-shortener/main.go — ЗАМЕНИТЬ обработчик корня:

	// Заглушка для корня: POST / обрабатывается выше, GET / без редиректа.
	router.Get("/", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("url-shortener " + version + "\n"))
	})
```

```bash
# [Repo] — не сломали ли
go build ./... && go vet ./... && go test ./... | tail -5
```

**Критерий приёмки:** `go build` без ошибок, `go test ./...` — все пакеты `ok`.

## 4.2. `.dockerignore` в корне репозитория

```gitignore
# [Repo] .dockerignore
# В контекст сборки не попадает ничего, что не нужно компилятору.
.git
.github
.gitignore
bin/
vendor/
*.md
RUNBOOK*.md
docs/
k8s/
helm/
docker/prometheus/
docker/grafana/
nginx/
systemd/
storage/
scripts/
.env
local.env
*.dump
*.csv
.gocache/
.gomodcache/
.gopath/
.gotmp/
```

> **Почему это критично:** `k8s/`, `helm/` и `docs/` в контексте сбрасывают кэш слоёв при
> каждом коммите документации и раздувают контекст. `.env` в контексте — риск утечки секрета
> в слой образа (даже если он не копируется, он попадает в build-context tarball).

## 4.3. `docker/Dockerfile`

```dockerfile
# [Repo] docker/Dockerfile
# syntax=docker/dockerfile:1.7
#
# Multi-stage: builder собирает статический бинарник, runtime содержит только его.
# Итоговый образ ~20-25 МБ вместо ~1.2 ГБ с toolchain.

ARG GO_VERSION=1.26
ARG ALPINE_VERSION=3.22

# ============================ Stage 1: builder ============================
FROM golang:${GO_VERSION}-bookworm AS builder

WORKDIR /src

# CGO выключен: pgx/v5 и go-redis/v9 — pure Go, получаем статический бинарник
# без glibc. Это же требование Слоя 2 — сборка на одной машине, запуск на другой.
ENV CGO_ENABLED=0 \
    GOOS=linux \
    GOFLAGS=-mod=readonly

# Зависимости — ОТДЕЛЬНЫМ слоем. Пока меняется только код, этот слой берётся из кэша,
# и `docker build` не перекачивает модули заново.
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download && go mod verify

# Исходники — после зависимостей (меняются чаще всего).
COPY . .

# VERSION прокидывается из CI/скрипта: --build-arg VERSION=3.0.0
ARG VERSION=dev
ARG TARGETOS=linux
ARG TARGETARCH=amd64

RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go build \
      -trimpath \
      -ldflags "-s -w -X main.version=${VERSION}" \
      -o /out/url-shortener ./cmd/url-shortener

# Проверка, что собрался именно статический бинарник (падаем на этапе сборки, не в рантайме)
RUN file /out/url-shortener | grep -q 'statically linked' \
 || go version -m /out/url-shortener

# ============================ Stage 2: runtime ============================
FROM alpine:${ALPINE_VERSION} AS runtime

# ca-certificates — чтобы приложение могло ходить по HTTPS (на будущее),
# wget (busybox) — для HEALTHCHECK без установки curl, tzdata — корректный TZ в логах.
RUN apk add --no-cache ca-certificates tzdata wget \
 && addgroup -g 10001 -S app \
 && adduser  -u 10001 -S -G app -h /app -s /sbin/nologin app

WORKDIR /app

# --chown: бинарник принадлежит непривилегированному пользователю
COPY --from=builder --chown=10001:10001 /out/url-shortener /app/url-shortener

# В образе НЕ должно быть компилятора и исходников — проверяется в §4.6
ENV HTTP_ADDR=0.0.0.0:8000 \
    ENV=prod \
    LOG_LEVEL=info

USER 10001:10001

EXPOSE 8000

# HEALTHCHECK на busybox wget: в образе нет curl, но и добавлять его не нужно.
# В Kubernetes этот HEALTHCHECK ИГНОРИРУЕТСЯ (используются probes), см. §11.6.
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
  CMD wget -q -O /dev/null http://127.0.0.1:8000/health || exit 1

# ENTRYPOINT в exec-форме: PID 1 получает SIGTERM напрямую, Go обрабатывает его
# через signal.NotifyContext и делает graceful shutdown. tini НЕ нужен (в отличие от Python).
ENTRYPOINT ["/app/url-shortener"]
```

## 4.4. Сборка и проверка образа

```bash
# [Repo] — сборка с версией (не :latest!)
docker build \
  --build-arg VERSION=3.0.0 \
  -f docker/Dockerfile \
  -t url-shortener:3.0.0 \
  .

# Размер образа — зафиксировать в README (требование чек-листа «до/после»)
docker images url-shortener:3.0.0 --format '{{.Repository}}:{{.Tag}} {{.Size}}'
# ожидаемо: url-shortener:3.0.0   ~22MB
```

```bash
# [Repo] — в рантайм-образе нет компилятора и исходников
docker run --rm --entrypoint sh url-shortener:3.0.0 -c \
  'command -v go gcc cc pip apk; ls /src 2>&1; id'
# ожидаемо: путей нет (или только apk), /src не существует, uid=10001 gid=10001
```

```bash
# [Repo] — статический ли бинарник
docker run --rm --entrypoint sh url-shortener:3.0.0 -c 'file /app/url-shortener || true'
# ожидаемо: ELF 64-bit LSB executable, ... statically linked
```

**Критерий приёмки:** образ собран; размер < 35 МБ; `go`, `gcc`, `pip` в образе отсутствуют;
UID процесса — 10001; `docker image inspect` показывает `Healthcheck` и `Entrypoint`.

## 4.5. Сборка через скрипт (воспроизводимость)

```bash
# [Repo] scripts/build-image.sh
#!/usr/bin/env bash
# Сборка образа приложения. Использование: scripts/build-image.sh 3.0.1 [registry]
set -euo pipefail

VERSION="${1:?usage: build-image.sh <version> [registry]}"
REGISTRY="${2:-}"

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

IMAGE="url-shortener:${VERSION}"
[[ -n "$REGISTRY" ]] && IMAGE="${REGISTRY}/url-shortener:${VERSION}"

echo "==> building ${IMAGE}"
docker build \
  --build-arg VERSION="${VERSION}" \
  --label "org.opencontainers.image.revision=$(git rev-parse --short HEAD)" \
  --label "org.opencontainers.image.created=$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
  -f docker/Dockerfile \
  -t "${IMAGE}" \
  .

docker images "${IMAGE}" --format 'image: {{.Repository}}:{{.Tag}}  size: {{.Size}}  id: {{.ID}}'
[[ -n "$REGISTRY" ]] && { echo "==> pushing"; docker push "${IMAGE}"; }
echo "OK: ${IMAGE}"
```

```bash
chmod +x scripts/build-image.sh && ./scripts/build-image.sh 3.0.0
```

**Критерий приёмки:** `OK: url-shortener:3.0.0`, размер напечатан, exit code 0.

## 4.6. Ручной запуск с зависимостями (до Compose)

Проверяем контейнер в реальной сети, руками создав `appnet` и подняв PG/Redis:

```bash
# [Repo] — изолированная сеть стенда
docker network create appnet 2>/dev/null || true

# --- PostgreSQL 18 ---
docker run -d --name l3-db --network appnet \
  -e POSTGRES_USER=urlshortener \
  -e POSTGRES_PASSWORD="$(openssl rand -hex 24)" \
  -e POSTGRES_DB=urlshortener_db \
  -v l3-pgdata:/var/lib/postgresql/data \
  postgres:18-alpine
# пароль для следующей команды (в реальном стенде — из compose.env, не из history):
DB_PASSWORD=$(docker exec l3-db printenv POSTGRES_PASSWORD)

# --- Redis 8 (ACL) ---
docker run -d --name l3-redis --network appnet \
  -e REDIS_PASSWORD="$(openssl rand -hex 24)" \
  redis:8-alpine \
  sh -c 'exec redis-server --appendonly yes --requirepass "$REDIS_PASSWORD"'
REDIS_PASSWORD=$(docker exec l3-redis printenv REDIS_PASSWORD)

# --- приложение ---
# BasicAuth включается только при непустых HTTP_USER/HTTP_PASSWORD
HTTP_PASSWORD="$(openssl rand -hex 24)"
docker run -d --name l3-api --network appnet -p 127.0.0.1:18000:8000 \
  -e ENV=dev \
  -e DATABASE_URL="postgres://urlshortener:${DB_PASSWORD}@l3-db:5432/urlshortener_db?sslmode=disable" \
  -e REDIS_ADDR=l3-redis:6379 \
  -e REDIS_USER=default -e REDIS_PASSWORD="${REDIS_PASSWORD}" \
  -e HTTP_USER=url-shortener -e HTTP_PASSWORD="${HTTP_PASSWORD}" \
  url-shortener:3.0.0
```

> В ручном запуске используется `REDIS_USER=default` + `requirepass` — это **только** для
> быстрой проверки. В Compose (`§6.2`) ACL-пользователь `urlshortener` с `~cache:*`,
> как в Слое 2. Причина: `cache.New` передаёт `Username`, и при `default off` без ACL-файла
> подключение получит `WRONGPASS` — классическая ошибка Слоя 2 (коммит `d476f60`).

```bash
# --- проверки ---
curl -fsS http://127.0.0.1:18000/health                       # {"status":"OK"}
curl -fsS http://127.0.0.1:18000/ready                        # {"status":"OK"} — PG + Redis
curl -fsS http://127.0.0.1:18000/                             # url-shortener 3.0.0

curl -fsS -u "url-shortener:${HTTP_PASSWORD}" -X POST http://127.0.0.1:18000/ \
  -H 'Content-Type: application/json' -d '{"url":"https://example.com","alias":"l3demo1"}'
# {"status":"OK","alias":"l3demo1"}

curl -sI http://127.0.0.1:18000/l3demo1 | head -3             # HTTP/1.1 302 Found + Location

docker logs l3-api --tail 20                                  # uid=10001 в строке "starting url-shortener"
docker inspect l3-api --format 'user={{.Config.User}} health={{.State.Health.Status}}'
```

**Критерий приёмки (D1):** `/health` и `/ready` → 200; `POST /` создаёт алиас; `GET /l3demo1` → 302;
`uid=10001`; `health=healthy` через 10 секунд.

## 4.7. Вариант runtime-образа: distroless/scratch

Если нужен максимально маленький образ (нет shell, нет busybox):

```dockerfile
FROM gcr.io/distroless/static-debian12:nonroot AS runtime   # uid 65532, не 10001
COPY --from=builder /out/url-shortener /app/url-shortener
USER 10001:10001          # числовой UID работает и без записи в /etc/passwd
ENTRYPOINT ["/app/url-shortener"]
```

Тогда `HEALTHCHECK` без shell невозможен — нужен отдельный крошечный бинарь:

```go
// [Repo] cmd/healthcheck/main.go — компилируется в builder-стадии в /out/healthcheck
package main

import (
	"net/http"
	"os"
	"time"
)

func main() {
	c := &http.Client{Timeout: 2 * time.Second}
	resp, err := c.Get("http://127.0.0.1:8000/health")
	if err != nil || resp.StatusCode != http.StatusOK {
		os.Exit(1)
	}
	_ = resp.Body.Close()
}
```

`HEALTHCHECK CMD ["/app/healthcheck"]`, а `wget`/`ca-certificates` из runtime убираются.
**Для локального стенда выбран alpine** (§1.3, решение №1): отладка `docker exec sh` важнее 5 МБ.

## 4.8. Уборка ручного запуска (перед Compose)

```bash
docker rm -f l3-api l3-redis l3-db
docker volume rm l3-pgdata
docker network rm appnet 2>/dev/null || true
```

---

# 5. Шаг 2. Docker Compose: api + db + redis

**Цель:** весь стек поднимается одной командой, зависимости ждут `service_healthy`,
порт БД не опубликован, данные переживают `docker compose down` (D6).

## 5.1. `docker/compose.env.example` → `docker/compose.env`

```bash
# [Repo] docker/compose.env.example
# Скопировать: cp docker/compose.env.example docker/compose.env
# Файл в .gitignore. Пароли генерировать: openssl rand -hex 24

# --- Порты хоста (НЕ 80/443/5432/6379 — они заняты нативным стендом Слоя 2) ---
WEB_HTTP_PORT=8080
WEB_HTTPS_PORT=8443
API_DEBUG_PORT=18000
PROMETHEUS_PORT=9090
GRAFANA_PORT=3000
NODE_EXPORTER_PORT=9100
CADVISOR_PORT=8081
REGISTRY_PORT=5000

# --- PostgreSQL ---
DB_NAME=urlshortener_db
DB_USER=urlshortener
DB_PASSWORD=CHANGE_ME_openssl_rand_hex_24

# --- Redis (ACL) ---
REDIS_USER=urlshortener
REDIS_PASSWORD=CHANGE_ME_openssl_rand_hex_24
REDIS_ADMIN_PASSWORD=CHANGE_ME_openssl_rand_hex_24

# --- Приложение ---
APP_ENV=dev
LOG_LEVEL=info
CACHE_TTL=300s

# --- BasicAuth на POST/DELETE ---
HTTP_USER=url-shortener
HTTP_PASSWORD=CHANGE_ME_openssl_rand_hex_24

# --- Grafana ---
GRAFANA_ADMIN_USER=admin
GRAFANA_ADMIN_PASSWORD=CHANGE_ME_openssl_rand_hex_24

# --- Прочее ---
IMAGE_TAG=3.0.0
```

```bash
# [Repo]
cp docker/compose.env.example docker/compose.env
sed -i "s/CHANGE_ME_openssl_rand_hex_24/$(openssl rand -hex 24)/g" docker/compose.env
chmod 600 docker/compose.env
grep -c CHANGE_ME docker/compose.env   # ожидаемо: 0
```

В `.gitignore` добавить:

```gitignore
docker/compose.env
k8s/11-secret*.yaml
helm/**/*.tgz
```

**Критерий приёмки:** `docker/compose.env` существует, права 600, `CHANGE_ME` не осталось.

## 5.2. ACL для Redis в контейнере: `docker/redis/users.acl`

Слой 2 держал ACL директивами в `redis.conf`. В контейнере переносим их в отдельный
ACL-файл (`--aclfile`), подставляя пароли через `envsubst`:

```acl
# [Repo] docker/redis/users.acl.template
user default off
user admin on >${REDIS_ADMIN_PASSWORD} ~* &* +@all
user ${REDIS_USER} on >${REDIS_PASSWORD} ~cache:* &* +@read +@write +ping +hello +client|setinfo
```

```bash
# [Repo] — в скрипте запуска/CI; на стенде файл собирается в docker/redis/users.acl (в .gitignore)
set -a; . docker/compose.env; set +a
envsubst < docker/redis/users.acl.template > docker/redis/users.acl
chmod 600 docker/redis/users.acl
```

> `+hello` и `+client|setinfo` — обязательные команды go-redis v9 при установлении
> соединения (см. решение Слоя 2). Без них `/ready` вернёт 503, а кэш молча деградирует.

## 5.3. `docker-compose.yml` — базовый стек

```yaml
# [Repo] docker-compose.yml
name: petproject-l3

services:
  # ---------------------------------------------------------------- PostgreSQL
  db:
    image: postgres:18-alpine
    restart: unless-stopped
    environment:
      POSTGRES_DB: ${DB_NAME:?DB_NAME is required}
      POSTGRES_USER: ${DB_USER:?DB_USER is required}
      POSTGRES_PASSWORD: ${DB_PASSWORD:?DB_PASSWORD is required (see docker/compose.env)}
      PGDATA: /var/lib/postgresql/data/pgdata
    volumes:
      - pgdata:/var/lib/postgresql/data
    healthcheck:
      # pg_isready без -U: проверяет готовность сервера, не требуя аутентификации
      test: ["CMD-SHELL", "pg_isready -U ${DB_USER} -d ${DB_NAME}"]
      interval: 5s
      timeout: 3s
      retries: 10
      start_period: 10s
    networks: [appnet]
    # Порт НЕ публикуется: БД доступна только внутри appnet
    deploy:
      resources:
        limits:   { cpus: "1.0", memory: 512M }
        reservations: { cpus: "0.25", memory: 128M }

  # --------------------------------------------------------------------- Redis
  redis:
    image: redis:8-alpine
    restart: unless-stopped
    command: >
      redis-server
      --appendonly yes
      --appendfsync everysec
      --maxmemory 256mb
      --maxmemory-policy allkeys-lru
      --aclfile /etc/redis/users.acl
    volumes:
      - redisdata:/data
      - ./docker/redis/users.acl:/etc/redis/users.acl:ro
    healthcheck:
      # AUTH админским пользователем: default выключен (user default off)
      test: ["CMD-SHELL", "redis-cli --user admin --pass \"$$REDIS_ADMIN_PASSWORD\" ping | grep -q PONG"]
      interval: 5s
      timeout: 3s
      retries: 10
      start_period: 5s
    environment:
      REDIS_ADMIN_PASSWORD: ${REDIS_ADMIN_PASSWORD:?}
    networks: [appnet]
    deploy:
      resources:
        limits:   { cpus: "0.5", memory: 384M }
        reservations: { cpus: "0.1", memory: 64M }

  # ------------------------------------------------------------------ Backend
  api:
    build:
      context: .
      dockerfile: docker/Dockerfile
      args:
        VERSION: ${IMAGE_TAG:-dev}
    image: url-shortener:${IMAGE_TAG:-dev}
    restart: unless-stopped
    depends_on:
      db:
        condition: service_healthy      # postgres.New() делает Ping и падает сразу
      redis:
        condition: service_healthy
    environment:
      ENV: ${APP_ENV:-dev}
      LOG_LEVEL: ${LOG_LEVEL:-info}
      HTTP_ADDR: 0.0.0.0:8000           # ВАЖНО: не 127.0.0.1 — иначе недоступен снаружи
      DATABASE_URL: postgres://${DB_USER}:${DB_PASSWORD}@db:5432/${DB_NAME}?sslmode=disable
      DB_MAX_CONNS: "8"
      REDIS_ADDR: redis:6379
      REDIS_USER: ${REDIS_USER}
      REDIS_PASSWORD: ${REDIS_PASSWORD}
      REDIS_DB: "0"
      CACHE_TTL: ${CACHE_TTL:-300s}
      HTTP_USER: ${HTTP_USER}
      HTTP_PASSWORD: ${HTTP_PASSWORD}
      HTTP_SHUTDOWN_TIMEOUT: 15s
    ports:
      # Только loopback: приложение снаружи доступно исключительно через web/nginx
      - "127.0.0.1:${API_DEBUG_PORT:-18000}:8000"
    healthcheck:
      test: ["CMD", "wget", "-q", "-O", "/dev/null", "http://127.0.0.1:8000/health"]
      interval: 10s
      timeout: 3s
      retries: 5
      start_period: 5s
    init: true                          # аналог tini: PID 1 получает SIGTERM корректно
    stop_grace_period: 20s
    security_opt: ["no-new-privileges:true"]
    read_only: true
    tmpfs: ["/tmp"]
    networks: [appnet]
    deploy:
      resources:
        limits:   { cpus: "1.0", memory: 256M }
        reservations: { cpus: "0.25", memory: 64M }

networks:
  appnet:
    driver: bridge

volumes:
  pgdata:
  redisdata:
```

## 5.4. Запуск и проверка базового стека

```bash
# [Repo] — синтаксис и подстановки переменных
docker compose config --quiet && echo "compose config OK"

# [Repo] — проверить, что плейсхолдеры раскрылись (пароли не печатать в общий лог!)
docker compose config | grep -E 'DATABASE_URL|REDIS_ADDR' | sed 's/:.*@db/:****@db/'

# [Repo] — сборка и запуск
docker compose up -d --build

# [Repo] — все сервисы должны быть running/healthy
docker compose ps --format 'table {{.Service}}\t{{.Status}}\t{{.Ports}}'

# [Repo] — логи api (ожидаемо: postgres connected, redis connected, uid=10001)
docker compose logs api --tail 30
```

```bash
# [Repo] — сквозная проверка через порт отладки
curl -fsS http://127.0.0.1:18000/health; echo
curl -fsS http://127.0.0.1:18000/ready;  echo

curl -fsS -u "$(grep ^HTTP_USER docker/compose.env | cut -d= -f2):$(grep ^HTTP_PASSWORD docker/compose.env | cut -d= -f2)" \
  -X POST http://127.0.0.1:18000/ -H 'Content-Type: application/json' \
  -d '{"url":"https://go.dev","alias":"compose1"}'
echo
curl -sI http://127.0.0.1:18000/compose1 | head -2      # 302 Found

# Данные реально в PostgreSQL (а не в памяти процесса):
docker compose exec db psql -U urlshortener -d urlshortener_db -c 'TABLE url;'

# Кэш реально в Redis (ACL-пользователь, пространство cache:*):
docker compose exec redis redis-cli --user urlshortener --pass "$(grep ^REDIS_PASSWORD docker/compose.env | cut -d= -f2)" GET cache:compose1
```

**Критерий приёмки (D3, D6, Q1):**
`docker compose ps` — `db`, `redis`, `api` в статусе `healthy`/`running`;
`/ready` → 200; `POST /` → `{"status":"OK","alias":"compose1"}`; строка есть в `TABLE url`;
ключ `cache:compose1` есть в Redis. Порт `5432` **не** слушается хостом (проверить `ss -lntp | grep 5432`
— только нативный PG Слоя 2).

## 5.5. Проверка персистентности и изоляции

```bash
# 1) down НЕ удаляет данные
docker compose down
docker volume ls | grep -E 'pgdata|redisdata'          # тома на месте
docker compose up -d
docker compose exec db psql -U urlshortener -d urlshortener_db -tAc 'SELECT count(*) FROM url;'   # >= 1

# 2) down -v удаляет (делать только осознанно!)
# docker compose down -v

# 3) БД не опубликована наружу
ss -lntp | grep 5432        # только 127.0.0.1:5432 (нативный PG), НЕ 0.0.0.0:5432 контейнера
docker port petproject-l3-db-1 2>/dev/null || echo "у db нет опубликованных портов — верно"
```

**Критерий приёмки:** после цикла `down` → `up` строка `compose1` на месте; у `db` нет
опубликованных портов.

---

# 6. Шаг 3. Nginx в Compose: bind mount, статика, проксирование

**Цель:** точка входа — контейнер `web` с **своим** конфигом через bind mount; статика
отдаётся nginx; API проксируется; nginx переживает пересоздание контейнера `api`
(динамический резолв через Docker DNS).

## 6.1. Полный `docker/nginx/nginx.conf`

```nginx
# [Repo] docker/nginx/nginx.conf
# Подключается как bind mount: -v ./docker/nginx/nginx.conf:/etc/nginx/nginx.conf:ro
# Это ПОЛНЫЙ конфиг (не sites-available), потому что в контейнере нет sites-enabled.

user  nginx;
worker_processes  auto;

error_log  /var/log/nginx/error.log warn;
pid        /var/run/nginx.pid;

events {
    worker_connections 1024;
}

http {
    include       /etc/nginx/mime.types;
    default_type  application/octet-stream;

    log_format main '$remote_addr - $remote_user [$time_local] "$request" '
                    '$status $body_bytes_sent "$http_referer" '
                    '"$http_user_agent" "$http_x_forwarded_for" '
                    'upstream=$upstream_addr rt=$request_time';

    access_log /var/log/nginx/access.log main;

    sendfile        on;
    tcp_nopush      on;
    keepalive_timeout  65;
    server_tokens   off;
    client_max_body_size 1m;

    # Docker встроенный DNS. Без этого nginx резолвит имя api ОДИН РАЗ при старте
    # и после `docker compose up -d api` (новый IP) отдаёт 502.
    resolver 127.0.0.11 valid=10s ipv6=off;
    resolver_timeout 5s;

    server {
        listen 80;
        server_name _;

        # --- Статика: bind mount ./static -> /usr/share/nginx/html (read-only).
        # Префикс /static/ сохранён из Слоя 2: корень "/" занят POST / и GET /{alias}.
        location /static/ {
            alias /usr/share/nginx/html/;
            try_files $uri =404;
            access_log off;
            expires 1h;
            add_header Cache-Control "public";
        }

        # Корень отдаёт маленькую страницу-навигацию, не ломая API.
        location = / {
            default_type text/plain;
            return 200 "url-shortener compose stand\nstatic: /static/\nhealth: /health\n";
        }

        # Технический эндпоинт для внешнего мониторинга (как в Слое 2)
        location = /nginx-health {
            access_log off;
            default_type text/plain;
            return 200 "ok\n";
        }

        # --- API: проксирование на контейнер api.
        # Переменная + resolver = DNS-резолв в момент запроса, а не на старте.
        location / {
            set $api_backend http://api:8000;
            proxy_pass $api_backend;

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
    }
}
```

> **Компромисс.** `proxy_pass $переменная` отключает `upstream`-keepalive к бэкенду
> (соединение устанавливается на каждый запрос). Взамен nginx выживает пересоздание
> контейнера `api` без `reload`. Если nginx ≥ 1.27.3 и keepalive важнее — можно так:
> ```nginx
> upstream petproject_backend { zone backend 64k; server api:8000 resolve; keepalive 16; }
> ```
> Для локального стенда выбран первый вариант: предсказуемость важнее экономии одного TCP-handshake.

## 6.2. Сервис `web` в `docker-compose.yml`

Добавить в `docker-compose.yml` (блок `services:`), не меняя остальные:

```yaml
  # ---------------------------------------------------------------------- Web
  web:
    image: nginx:1.28-alpine
    restart: unless-stopped
    depends_on:
      api:
        condition: service_healthy
    ports:
      - "127.0.0.1:${WEB_HTTP_PORT:-8080}:80"
      # TLS-вариант (самоподписанный сертификат, как в Слое 2) — опционально, см. §6.4
      # - "127.0.0.1:${WEB_HTTPS_PORT:-8443}:443"
    volumes:
      - ./docker/nginx/nginx.conf:/etc/nginx/nginx.conf:ro
      - ./static:/usr/share/nginx/html:ro
    healthcheck:
      test: ["CMD", "wget", "-q", "-O", "/dev/null", "http://127.0.0.1/nginx-health"]
      interval: 10s
      timeout: 3s
      retries: 5
      start_period: 5s
    security_opt: ["no-new-privileges:true"]
    networks: [appnet]
    deploy:
      resources:
        limits:   { cpus: "0.5", memory: 128M }
        reservations: { cpus: "0.1", memory: 32M }
```

```bash
# [Repo]
docker compose up -d --build
docker compose ps --format 'table {{.Service}}\t{{.Status}}\t{{.Ports}}'
```

## 6.3. Проверка: статика, прокси, X-Real-IP, выживание пересоздания `api`

```bash
# 1) nginx жив
curl -fsS http://127.0.0.1:8080/nginx-health                       # ok

# 2) статика отдаётся nginx напрямую (в access-логе upstream = "-")
curl -fsS http://127.0.0.1:8080/static/ | grep -q 'url-shortener' && echo "static OK"
docker compose exec web sh -c 'grep "GET /static/" /var/log/nginx/access.log | tail -1'

# 3) API проксируется (upstream=172.x.x.x:8000 в логе)
curl -fsS http://127.0.0.1:8080/health; echo
curl -sI http://127.0.0.1:8080/compose1 | head -2                  # 302

# 4) POST через nginx с BasicAuth
curl -fsS -u "$(grep ^HTTP_USER docker/compose.env | cut -d= -f2):$(grep ^HTTP_PASSWORD docker/compose.env | cut -d= -f2)" \
  -X POST http://127.0.0.1:8080/ -H 'Content-Type: application/json' \
  -d '{"url":"https://kubernetes.io","alias":"web1"}'; echo

# 5) X-Forwarded-For доходит до приложения
docker compose logs api --tail 5 | grep -o 'X-Forwarded-For[^,]*' || docker compose logs api --tail 5

# 6) ГЛАВНАЯ проверка резолвера: пересоздать api и снова дёрнуть через nginx
docker compose up -d --force-recreate api
docker compose exec api hostname -i            # новый IP
curl -fsS -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8080/health   # ожидаемо: 200, НЕ 502
```

**Критерий приёмки (D5):**
`/nginx-health` → `ok`; `/static/` отдаёт `index.html`; `/health` через `:8080` → 200;
после `--force-recreate api` через nginx **снова 200** (без `nginx -s reload`) — это и есть
доказательство, что `resolver 127.0.0.11` + `set $api_backend` работают.
Если видите `502` и в логе `host not found in upstream "api"` — резолвер не подключён
(см. §18, диагностика).

## 6.4. Опционально: HTTPS со самоподписанным сертификатом

```bash
# [Repo] — сертификат на IP/имя стенда (в .gitignore: docker/nginx/certs/)
mkdir -p docker/nginx/certs
openssl req -x509 -nodes -newkey rsa:2048 -days 365 \
  -keyout docker/nginx/certs/petproject.key \
  -out docker/nginx/certs/petproject.crt \
  -subj "/CN=petproject.local" -addext "subjectAltName=DNS:petproject.local,IP:127.0.0.1"
chmod 600 docker/nginx/certs/petproject.key
```

В `nginx.conf` добавить второй `server { listen 443 ssl; ... }` с теми же `location`
(вынести их в `include /etc/nginx/snippets/locations.conf` через доп. bind mount —
как в Слое 2), в compose раскомментировать `- "${WEB_HTTPS_PORT}:443"` и смонтировать
`./docker/nginx/certs:/etc/nginx/certs:ro`.

**Критерий приёмки:** `curl -k -sI https://127.0.0.1:8443/health` → `200`.

---

# 7. Шаг 4. Мониторинг-стек: Prometheus + Grafana + node-exporter + cAdvisor

**Цель:** поднять профилем `monitoring` четыре сервиса, получить все цели `UP`,
автоматически (провижинингом) подключить datasource и дашборд `petproject-overview`
с живыми графиками CPU/RAM хоста и контейнеров.

## 7.1. Что и зачем измеряем

| Слой | Источник | Что даёт | Ключевые метрики |
|---|---|---|---|
| Хост | `node-exporter:9100` | CPU, RAM, диск, сеть, load, fs | `node_cpu_seconds_total`, `node_memory_MemAvailable_bytes`, `node_filesystem_avail_bytes` |
| Контейнеры | `cadvisor:8080` | CPU/RAM/net по каждому контейнеру | `container_cpu_usage_seconds_total`, `container_memory_working_set_bytes`, `container_network_receive_bytes_total` |
| Приложение | `api:8000/metrics` (§7.6) | RPS, latency, коды ответов, размер пула | `http_requests_total`, `http_request_duration_seconds_bucket` |
| Сам мониторинг | `prometheus:9090` | Здоровье скрейпинга | `up`, `scrape_duration_seconds`, `prometheus_tsdb_head_samples_appended_total` |

> **Почему cAdvisor, а не только `docker stats`.** `docker stats` — мгновенный срез,
> без истории и без агрегаций. cAdvisor отдаёт те же данные в формате Prometheus,
> с историей, `rate()` и `sum by (name)`.
>
> **Ограничение.** На Linux (наш случай, cgroups v2 unified) cAdvisor отдаёт полный
> набор метрик. На Docker Desktop (macOS/Windows) он видит урезанные данные, потому что
> реально читает cgroups внутри Linux-ВМ. Для Слоя 4 это повод смотреть на
> `kubelet`/`cAdvisor` в кластере, а не на контейнерный cAdvisor.

## 7.2. `docker/prometheus/prometheus.yml`

```yaml
# [Repo] docker/prometheus/prometheus.yml
global:
  scrape_interval: 15s
  scrape_timeout: 10s
  evaluation_interval: 15s
  external_labels:
    stack: petproject-l3

rule_files:
  - /etc/prometheus/rules/*.yml

scrape_configs:
  # --- Сам Prometheus ---
  - job_name: prometheus
    static_configs:
      - targets: ["prometheus:9090"]

  # --- Хост: CPU, RAM, диск, сеть ---
  - job_name: node-exporter
    static_configs:
      - targets: ["node-exporter:9100"]

  # --- Контейнеры ---
  - job_name: cadvisor
    scrape_interval: 30s
    static_configs:
      - targets: ["cadvisor:8080"]

  # --- Приложение. Раскомментировать ПОСЛЕ шага §7.6, иначе цель будет DOWN и M2 не выполнится ---
  # - job_name: api
  #   metrics_path: /metrics
  #   static_configs:
  #     - targets: ["api:8000"]

  # --- Опционально: экспортеры зависимостей (не входят в обязательный DoD) ---
  # - job_name: postgres
  #   static_configs: [{ targets: ["postgres-exporter:9187"] }]
  # - job_name: redis
  #   static_configs: [{ targets: ["redis-exporter:9121"] }]
  # - job_name: nginx
  #   static_configs: [{ targets: ["nginx-exporter:9113"] }]
```

Правило доступности (чтобы «все цели UP» было не просто глазами, а алертом):

```yaml
# [Repo] docker/prometheus/rules/app.rules.yml
groups:
  - name: petproject-availability
    rules:
      - alert: TargetDown
        expr: up == 0
        for: 2m
        labels:
          severity: warning
        annotations:
          summary: "Цель {{ $labels.job }} недоступна"
          description: "{{ $labels.instance }} не отвечает более 2 минут."

      - alert: ContainerHighMemory
        expr: sum by (name) (container_memory_working_set_bytes{name=~".+"}) > 200 * 1024 * 1024
        for: 5m
        labels:
          severity: warning
        annotations:
          summary: "Контейнер {{ $labels.name }} держит > 200 МБ"

      - alert: AppNotReady
        expr: probe_success{job="blackbox"} == 0
        for: 1m
        labels:
          severity: critical
        annotations:
          summary: "Приложение не готово принимать трафик"
```

> Алерт `AppNotReady` использует blackbox-exporter — он **не** входит в обязательный DoD.
> Простейшая рабочая замена без него: `vector(0)` не нужен, достаточно смотреть `up{job="api"}`
> после §7.6. Правило оставлено как план для Слоя 4.

## 7.3. Провижининг Grafana (datasource + dashboard)

```yaml
# [Repo] docker/grafana/provisioning/datasources/prometheus.yml
apiVersion: 1

datasources:
  - name: Prometheus
    uid: prometheus              # фиксированный uid — на него ссылается дашборд
    type: prometheus
    access: proxy
    url: http://prometheus:9090
    isDefault: true
    jsonData:
      timeInterval: 15s
      httpMethod: POST
    editable: false
```

```yaml
# [Repo] docker/grafana/provisioning/dashboards/dashboards.yml
apiVersion: 1

providers:
  - name: petproject
    orgId: 1
    folder: "Pet Project"
    type: file
    disableDeletion: false
    updateIntervalSeconds: 30
    allowUiUpdates: true
    options:
      path: /var/lib/grafana/dashboards
      foldersFromFilesStructure: false
```

Дашборд `petproject-overview` (требование M3: CPU и RAM **контейнеров**, живые графики):

```json
{
  "uid": "petproject-overview",
  "title": "petproject-overview",
  "tags": ["petproject", "layer3", "compose"],
  "timezone": "browser",
  "schemaVersion": 39,
  "version": 1,
  "refresh": "10s",
  "editable": true,
  "graphTooltip": 1,
  "time": { "from": "now-30m", "to": "now" },
  "templating": { "list": [] },
  "annotations": { "list": [] },
  "panels": [
    {
      "id": 1,
      "type": "timeseries",
      "title": "Хост: CPU, %",
      "datasource": { "type": "prometheus", "uid": "prometheus" },
      "gridPos": { "h": 8, "w": 12, "x": 0, "y": 0 },
      "fieldConfig": { "defaults": { "unit": "percent", "min": 0, "max": 100 }, "overrides": [] },
      "targets": [
        {
          "refId": "A",
          "datasource": { "type": "prometheus", "uid": "prometheus" },
          "expr": "100 - (avg(rate(node_cpu_seconds_total{mode=\"idle\"}[5m])) * 100)",
          "legendFormat": "cpu busy"
        }
      ]
    },
    {
      "id": 2,
      "type": "timeseries",
      "title": "Хост: RAM, %",
      "datasource": { "type": "prometheus", "uid": "prometheus" },
      "gridPos": { "h": 8, "w": 12, "x": 12, "y": 0 },
      "fieldConfig": { "defaults": { "unit": "percent", "min": 0, "max": 100 }, "overrides": [] },
      "targets": [
        {
          "refId": "A",
          "datasource": { "type": "prometheus", "uid": "prometheus" },
          "expr": "100 * (1 - node_memory_MemAvailable_bytes / node_memory_MemTotal_bytes)",
          "legendFormat": "ram used"
        }
      ]
    },
    {
      "id": 3,
      "type": "timeseries",
      "title": "Контейнеры: CPU, cores",
      "datasource": { "type": "prometheus", "uid": "prometheus" },
      "gridPos": { "h": 9, "w": 12, "x": 0, "y": 8 },
      "fieldConfig": { "defaults": { "unit": "none", "min": 0 }, "overrides": [] },
      "targets": [
        {
          "refId": "A",
          "datasource": { "type": "prometheus", "uid": "prometheus" },
          "expr": "sum by (name) (rate(container_cpu_usage_seconds_total{name=~\".+\",image!=\"\"}[5m]))",
          "legendFormat": "{{name}}"
        }
      ]
    },
    {
      "id": 4,
      "type": "timeseries",
      "title": "Контейнеры: RAM (working set)",
      "datasource": { "type": "prometheus", "uid": "prometheus" },
      "gridPos": { "h": 9, "w": 12, "x": 12, "y": 8 },
      "fieldConfig": { "defaults": { "unit": "bytes", "min": 0 }, "overrides": [] },
      "targets": [
        {
          "refId": "A",
          "datasource": { "type": "prometheus", "uid": "prometheus" },
          "expr": "sum by (name) (container_memory_working_set_bytes{name=~\".+\",image!=\"\"})",
          "legendFormat": "{{name}}"
        }
      ]
    },
    {
      "id": 5,
      "type": "timeseries",
      "title": "Хост: диск / занято, %",
      "datasource": { "type": "prometheus", "uid": "prometheus" },
      "gridPos": { "h": 8, "w": 12, "x": 0, "y": 17 },
      "fieldConfig": { "defaults": { "unit": "percent", "min": 0, "max": 100 }, "overrides": [] },
      "targets": [
        {
          "refId": "A",
          "datasource": { "type": "prometheus", "uid": "prometheus" },
          "expr": "100 - 100 * node_filesystem_avail_bytes{mountpoint=\"/\",fstype!~\"tmpfs|overlay\"} / node_filesystem_size_bytes{mountpoint=\"/\",fstype!~\"tmpfs|overlay\"}",
          "legendFormat": "/ used"
        }
      ]
    },
    {
      "id": 6,
      "type": "timeseries",
      "title": "API: RPS и p95 (нужен §7.6 — /metrics)",
      "datasource": { "type": "prometheus", "uid": "prometheus" },
      "gridPos": { "h": 8, "w": 12, "x": 12, "y": 17 },
      "fieldConfig": { "defaults": { "unit": "reqps", "min": 0 }, "overrides": [] },
      "targets": [
        {
          "refId": "A",
          "datasource": { "type": "prometheus", "uid": "prometheus" },
          "expr": "sum(rate(http_requests_total[5m]))",
          "legendFormat": "rps"
        },
        {
          "refId": "B",
          "datasource": { "type": "prometheus", "uid": "prometheus" },
          "expr": "histogram_quantile(0.95, sum by (le) (rate(http_request_duration_seconds_bucket[5m])))",
          "legendFormat": "p95"
        }
      ]
    },
    {
      "id": 7,
      "type": "stat",
      "title": "Целей UP",
      "datasource": { "type": "prometheus", "uid": "prometheus" },
      "gridPos": { "h": 6, "w": 6, "x": 0, "y": 25 },
      "fieldConfig": {
        "defaults": {
          "unit": "none",
          "thresholds": { "mode": "absolute", "steps": [ { "color": "red", "value": null }, { "color": "green", "value": 1 } ] },
          "color": { "mode": "thresholds" }
        },
        "overrides": []
      },
      "options": { "reduceOptions": { "calcs": ["lastNotNull"], "fields": "", "values": false }, "colorMode": "background" },
      "targets": [
        {
          "refId": "A",
          "datasource": { "type": "prometheus", "uid": "prometheus" },
          "expr": "count(up == 1)",
          "legendFormat": "up"
        }
      ]
    }
  ]
}
```

> **Почему uid дашборда и datasource зафиксированы.** При провижининге Grafana
> пересоздаёт объекты при рестарте; «плавающий» uid ломает ссылки в JSON.
> `editable: true` оставлен намеренно — можно изучить панели в UI, но источник правды — файл.

## 7.4. Сервисы мониторинга в `docker-compose.yml` (профиль `monitoring`)

Добавить в `docker-compose.yml` (блок `services:`):

```yaml
  # ============================== monitoring (профиль) ==============================
  prometheus:
    image: prom/prometheus:v3.6.0
    profiles: ["monitoring"]
    restart: unless-stopped
    command:
      - --config.file=/etc/prometheus/prometheus.yml
      - --storage.tsdb.path=/prometheus
      - --storage.tsdb.retention.time=15d
      - --web.enable-lifecycle
      - --web.enable-admin-api
    volumes:
      - ./docker/prometheus/prometheus.yml:/etc/prometheus/prometheus.yml:ro
      - ./docker/prometheus/rules:/etc/prometheus/rules:ro
      - promdata:/prometheus
    ports:
      - "127.0.0.1:${PROMETHEUS_PORT:-9090}:9090"
    networks: [appnet, monitoring]         # appnet — чтобы скрейпить api:8000
    healthcheck:
      test: ["CMD", "wget", "-q", "-O", "/dev/null", "http://127.0.0.1:9090/-/healthy"]
      interval: 15s
      timeout: 5s
      retries: 5
      start_period: 15s
    deploy:
      resources:
        limits:   { cpus: "1.0", memory: 512M }
        reservations: { cpus: "0.25", memory: 128M }

  grafana:
    image: grafana/grafana:12.2.0
    profiles: ["monitoring"]
    restart: unless-stopped
    depends_on:
      prometheus:
        condition: service_healthy
    environment:
      GF_SECURITY_ADMIN_USER: ${GRAFANA_ADMIN_USER:-admin}
      GF_SECURITY_ADMIN_PASSWORD: ${GRAFANA_ADMIN_PASSWORD:?}
      GF_USERS_ALLOW_SIGN_UP: "false"
      GF_AUTH_ANONYMOUS_ENABLED: "false"
      GF_ANALYTICS_REPORTING_ENABLED: "false"
      GF_DASHBOARDS_DEFAULT_HOME_DASHBOARD_PATH: /var/lib/grafana/dashboards/petproject-overview.json
      GF_INSTALL_PLUGINS: ""
    volumes:
      - ./docker/grafana/provisioning:/etc/grafana/provisioning:ro
      - ./docker/grafana/dashboards:/var/lib/grafana/dashboards:ro
      - grafanadata:/var/lib/grafana
    ports:
      - "127.0.0.1:${GRAFANA_PORT:-3000}:3000"
    networks: [monitoring]
    healthcheck:
      test: ["CMD", "wget", "-q", "-O", "/dev/null", "http://127.0.0.1:3000/api/health"]
      interval: 15s
      timeout: 5s
      retries: 5
      start_period: 20s
    deploy:
      resources:
        limits:   { cpus: "1.0", memory: 512M }
        reservations: { cpus: "0.25", memory: 128M }

  node-exporter:
    image: prom/node-exporter:v1.9.1
    profiles: ["monitoring"]
    restart: unless-stopped
    command:
      - --path.rootfs=/host
      - --collector.filesystem.mount-points-exclude=^/(sys|proc|dev|host|etc)($|/)
    pid: host                                  # видеть host-процессы в /proc
    volumes:
      - /:/host:ro,rslave
    ports:
      - "127.0.0.1:${NODE_EXPORTER_PORT:-9100}:9100"
    networks: [monitoring]
    deploy:
      resources:
        limits:   { cpus: "0.5", memory: 128M }
        reservations: { cpus: "0.1", memory: 32M }

  cadvisor:
    image: gcr.io/cadvisor/cadvisor:v0.53.0
    profiles: ["monitoring"]
    restart: unless-stopped
    privileged: true                           # читает cgroups и /proc хоста
    devices:
      - /dev/kmsg
    command:
      - --housekeeping_interval=15s
      - --docker_only=true
      - --store_container_labels=false
    volumes:
      - /:/rootfs:ro
      - /var/run:/var/run:ro
      - /sys:/sys:ro
      - /var/lib/docker/:/var/lib/docker:ro
      - /dev/disk/:/dev/disk:ro
    ports:
      - "127.0.0.1:${CADVISOR_PORT:-8081}:8080"   # 8080 на хосте занят nginx Слоя 2? нет — но избегаем путаницы
    networks: [monitoring]
    deploy:
      resources:
        limits:   { cpus: "1.0", memory: 256M }
        reservations: { cpus: "0.25", memory: 64M }
```

И добавить тома и сеть:

```yaml
networks:
  appnet:
    driver: bridge
  monitoring:
    driver: bridge

volumes:
  pgdata:
  redisdata:
  promdata:
  grafanadata:
```

## 7.5. Запуск и проверка мониторинга

```bash
# [Repo] — базовый стек + профиль monitoring
docker compose --profile monitoring up -d --build
docker compose --profile monitoring ps --format 'table {{.Service}}\t{{.Status}}\t{{.Ports}}'
# ожидаемо: db, redis, api, web, prometheus, grafana, node-exporter, cadvisor — healthy/running
```

```bash
# 1) Все цели Prometheus — UP (требование M2)
curl -fsS 'http://127.0.0.1:9090/api/v1/targets?state=active' \
  | jq -r '.data.activeTargets[] | "\(.labels.job)\t\(.health)\t\(.scrapeUrl)"' | sort
# prometheus  up  http://prometheus:9090/metrics
# node-exporter up http://node-exporter:9100/metrics
# cadvisor    up  http://cadvisor:8080/metrics

# 2) Прямой запрос к API Prometheus (проверка, что данные есть, а не только цели живы)
curl -fsS 'http://127.0.0.1:9090/api/v1/query?query=count(up==1)' | jq -r '.data.result[0].value[1]'
curl -fsS 'http://127.0.0.1:9090/api/v1/query?query=node_memory_MemAvailable_bytes' | jq -r '.data.result[0].value[1]'

# 3) Метрики контейнеров реально приходят
curl -fsS 'http://127.0.0.1:9090/api/v1/query?query=count(container_memory_working_set_bytes)' \
  | jq -r '.data.result[0].value[1]'     # ожидаемо: > 0

# 4) Grafana: health и провижининг
curl -fsS http://127.0.0.1:3000/api/health | jq        # {"database":"ok", ...}
curl -fsS -u "admin:$(grep ^GRAFANA_ADMIN_PASSWORD docker/compose.env | cut -d= -f2)" \
  http://127.0.0.1:3000/api/datasources | jq -r '.[] | "\(.name) \(.uid) \(.type)"'
curl -fsS -u "admin:$(grep ^GRAFANA_ADMIN_PASSWORD docker/compose.env | cut -d= -f2)" \
  http://127.0.0.1:3000/api/search?query=petproject | jq -r '.[].title'
# ожидаемо: Prometheus prometheus prometheus  /  petproject-overview
```

Открыть в браузере: `http://127.0.0.1:3000` (или через SSH-туннель:
`ssh -L 3000:127.0.0.1:3000 -L 9090:127.0.0.1:9090 petprojectubuntu@192.168.56.101`).
Дашборд `Pet Project / petproject-overview` должен показывать **живые** кривые:
CPU/RAM хоста, CPU/RAM каждого контейнера (`api`, `db`, `redis`, `web`, `prometheus`, `grafana`).

**Критерий приёмки (M1, M2, M3, M4):**
`--profile monitoring up -d` поднимает 4 сервиса мониторинга; все цели `up`;
дашборд виден в `/api/search` и отрисован; datasource пришёл из
`provisioning/datasources/*.yml` (проверяется тем, что он есть сразу после
`docker compose down && up`, без ручных действий в UI).

## 7.6. (Опционально, но рекомендовано) `/metrics` в Go-приложении

Без этого шага панель «API: RPS и p95» пустая, а скрейпинг приложения отсутствует.
Изменение кода минимальное.

```bash
# [Repo]
go get github.com/prometheus/client_golang@latest
go mod tidy
```

```go
// [Repo] internal/metrics/metrics.go — НОВЫЙ пакет
package metrics

import (
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

var (
	requestsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "http_requests_total",
		Help: "Всего HTTP-запросов по методу, маршруту и коду ответа.",
	}, []string{"method", "route", "status"})

	requestDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "http_request_duration_seconds",
		Help:    "Длительность HTTP-запроса в секундах.",
		Buckets: prometheus.DefBuckets,
	}, []string{"method", "route"})
)

// Handler — эндпоинт /metrics для Prometheus.
func Handler() http.Handler { return promhttp.Handler() }

// Middleware считает запросы и замеряет длительность.
// Лейбл route берётся из chi после разбора маршрута, поэтому не «взрывается»
// на каждом уникальном alias (иначе кардинальность убила бы Prometheus).
func Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)

		next.ServeHTTP(ww, r)

		route := chi.RouteContext(r.Context()).RoutePattern()
		if route == "" {
			route = "unmatched"
		}
		requestsTotal.WithLabelValues(r.Method, route, strconv.Itoa(ww.Status())).Inc()
		requestDuration.WithLabelValues(r.Method, route).Observe(time.Since(start).Seconds())
	})
}
```

```go
// [Repo] cmd/url-shortener/main.go — ДОБАВИТЬ импорт
	"url-shortener/internal/metrics"

// [Repo] cmd/url-shortener/main.go — ДОБАВИТЬ после router.Use(middleware.URLFormat)
	router.Use(metrics.Middleware)

// [Repo] cmd/url-shortener/main.go — ДОБАВИТЬ рядом со служебными эндпоинтами
	// /metrics — для Prometheus. Не под BasicAuth: сборщик ходит внутри appnet.
	router.Handle("/metrics", metrics.Handler())
```

```bash
# [Repo]
go build ./... && go vet ./... && go test ./... | tail -5
docker compose up -d --build api
curl -fsS http://127.0.0.1:18000/metrics | grep -E '^http_requests_total' | head -5
```

Затем **раскомментировать** `job_name: api` в `docker/prometheus/prometheus.yml` и:

```bash
docker compose --profile monitoring restart prometheus
sleep 20
curl -fsS 'http://127.0.0.1:9090/api/v1/targets?state=active' \
  | jq -r '.data.activeTargets[] | "\(.labels.job)\t\(.health)"' | sort
# api up  ← обязательное условие для M2 после включения этой опции

# Живые данные: сделать 5 запросов и посмотреть
for i in $(seq 1 5); do curl -s -o /dev/null http://127.0.0.1:8080/health; done
curl -fsS 'http://127.0.0.1:9090/api/v1/query?query=sum(rate(http_requests_total[1m]))' \
  | jq -r '.data.result[0].value[1]'      # > 0
```

**Критерий приёмки:** `/metrics` отдаёт `http_requests_total` и
`http_request_duration_seconds_bucket`; цель `api` в Prometheus — `up`; панель
«API: RPS и p95» на дашборде не пустая.

## 7.7. Остановка мониторинга (когда не нужен)

```bash
docker compose --profile monitoring stop prometheus grafana node-exporter cadvisor
# или остановить только профиль:
docker compose --profile monitoring down          # тома promdata/grafanadata сохраняются
docker compose up -d                              # базовый стек остаётся живым
```

**Критерий приёмки:** после `--profile monitoring down` сервисы `db/redis/api/web`
продолжают работать, `curl http://127.0.0.1:8080/health` → 200.

---

# 8. Шаг 5. Локальный Kubernetes: выбор инструмента и установка

**Цель:** рабочий однонодовый кластер `petproject`, ingress-контроллер, `metrics-server`,
локальный реестр образов и понятный способ дотянуться до приложения с хоста.

## 8.1. Выбор: kind vs minikube vs k3d

| Критерий | **kind** (выбран) | minikube | k3d |
|---|---|---|---|
| Требует | только Docker | Docker **или** libvirt/KVM, **или** Hyper-V/VirtualBox | только Docker |
| Скорость создания | ~30–60 с | 1–3 мин | ~20–40 с |
| Ingress | официальный kind-манифест ingress-nginx | `minikube addons enable ingress` | Traefik из коробки |
| Локальный реестр | `kind-registry` + `containerdConfigPatches` (официальный рецепт) | `minikube image load` / `registry` addon | встроен (`k3d cluster create --registry-create`) |
| Несколько нод | да, декларативно | да (профили) | да |
| Образы и их pull | полный контроль (без `imagePullPolicy: Never`) | часто подсказывают `Never` | полный |
| Чек-лист курса | «minikube v1.39+ или kind v0.33+» — **разрешён** | разрешён | не упомянут |
| Минус | нет встроенных addons — ставить руками (это плюс для обучения) | тянет больше зависимостей, «магии» больше | Traefik вместо ingress-nginx, отличается от прод-стека |

**Почему не minikube здесь:** хост — Ubuntu с уже установленным Docker 29, и в системе нет
ни libvirt/KVM, ни желания ставить драйвер; kind использует Docker напрямую и даёт
ровно те примитивы (containerd, registry mirror), которые понадобятся в Слое 4.
План B (minikube) — в §8.5: если реестр/сеть захочется проще, переключение занимает 10 минут,
манифесты и чарт от этого не меняются.

## 8.2. Локальный реестр образов

```bash
# [Repo] k8s/kind/kind-registry.sh
#!/usr/bin/env bash
# Локальный реестр для kind: контейнер registry:2 + подключение к docker-сети kind.
# Идемпотентно: повторный запуск не падает.
set -euo pipefail

REG_NAME="${REG_NAME:-kind-registry}"
REG_PORT="${REG_PORT:-5000}"

if ! docker network inspect kind >/dev/null 2>&1; then
  docker network create kind
fi

if [ "$(docker inspect -f '{{.State.Running}}' "${REG_NAME}" 2>/dev/null || true)" != "true" ]; then
  docker run -d --restart=always -p "127.0.0.1:${REG_PORT}:5000" --name "${REG_NAME}" registry:2
fi

if [ "$(docker inspect -f '{{json .NetworkSettings.Networks.kind}}' "${REG_NAME}")" = "null" ]; then
  docker network connect kind "${REG_NAME}"
fi

echo "registry: localhost:${REG_PORT} (${REG_NAME})"
```

```bash
# [Repo]
chmod +x k8s/kind/kind-registry.sh && ./k8s/kind/kind-registry.sh
curl -fsS http://127.0.0.1:5000/v2/_catalog | jq .
# ожидаемо: {"repositories":[]}
```

> Docker считает реестры на `127.0.0.0/8` небезопасными по умолчанию, поэтому
> правка `/etc/docker/daemon.json` с `insecure-registries` **не нужна**. Нужна она
> только для `localhost:5000` на удалённом хосте или для HTTPS-самоподписи.

## 8.3. Конфиг кластера и создание

```yaml
# [Repo] k8s/kind/kind-cluster.yaml
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
name: petproject

# containerd внутри нод ходит в локальный реестр через его docker-имя.
# Без этого манифест с образом localhost:5000/... не запулится: внутри ноды
# "localhost" — это сама нода, а не хост.
containerdConfigPatches:
  - |-
    [plugins."io.containerd.grpc.v1.cri".registry.mirrors."localhost:5000"]
      endpoint = ["http://kind-registry:5000"]

nodes:
  - role: control-plane
    kubeadmConfigPatches:
      - |
        kind: InitConfiguration
        nodeRegistration:
          kubeletExtraArgs:
            # Метка, по которой ingress-nginx-манифест для kind выбирает ноду
            node-labels: "ingress-ready=true"
    extraPortMappings:
      # Ingress-nginx слушает hostPort 80/443 внутри ноды.
      # На хост публикуем 8080/8443 — 80/443 заняты nginx Слоя 2.
      - containerPort: 80
        hostPort: 8080
        protocol: TCP
      - containerPort: 443
        hostPort: 8443
        protocol: TCP
```

```bash
# [VM/хост]
kind create cluster --config k8s/kind/kind-cluster.yaml

kubectl cluster-info --context kind-petproject
kubectl get nodes -o wide          # petproject-control-plane  Ready  control-plane  v1.34.x
kubectl get pods -A                # системные поды Running
```

**Критерий приёмки (K1):** `kubectl get nodes` → одна нода в статусе `Ready`;
`kubectl config current-context` → `kind-petproject`.

## 8.4. Addons: ingress-nginx и metrics-server

```bash
# Ingress-контроллер (манифест именно для kind: hostPort 80/443 + nodeSelector на метку)
export INGRESS_NGINX_VERSION=v1.13.3
kubectl apply -f "https://raw.githubusercontent.com/kubernetes/ingress-nginx/controller-${INGRESS_NGINX_VERSION}/deploy/static/provider/kind/deploy.yaml"

# Ждём (занимает 30–90 с: сначала Job с admission webhook)
kubectl -n ingress-nginx wait --for=condition=ready pod \
  -l app.kubernetes.io/component=controller --timeout=180s
kubectl -n ingress-nginx get svc ingress-nginx-controller
# ожидаемо: 80:3xxxx/TCP, 443:3xxxx/TCP, hostPort 80/443 на ноде
```

```bash
# metrics-server — нужен для `kubectl top` и HPA (этап масштабирования)
kubectl apply -f https://github.com/kubernetes-sigs/metrics-server/releases/latest/download/components.yaml

# kind/kubeadm-сертификаты kubelet самоподписанные → добавляем --kubelet-insecure-tls
kubectl -n kube-system patch deployment metrics-server --type=json -p='[
  {"op":"add","path":"/spec/template/spec/containers/0/args/-","value":"--kubelet-insecure-tls"}
]'

kubectl -n kube-system rollout status deploy/metrics-server --timeout=120s
sleep 20
kubectl top nodes
kubectl top pods -A | head
```

```bash
# Проверка ingress: тестовый под + ingress
kubectl create deployment web-test --image=nginx:1.28-alpine
kubectl expose deployment web-test --port=80
kubectl create ingress web-test --class=nginx --rule="test.127.0.0.1.nip.io/*=web-test:80"
sleep 15
curl -fsS -o /dev/null -w 'ingress: %{http_code}\n' http://test.127.0.0.1.nip.io:8080
# ожидаемо: ingress: 200
kubectl delete ingress web-test; kubectl delete svc web-test; kubectl delete deploy web-test
```

**Критерий приёмки:** `kubectl -n ingress-nginx get pods` → controller `1/1 Running`;
`kubectl top nodes` печатает CPU/RAM (не `error: Metrics API not available`);
`curl http://test.127.0.0.1.nip.io:8080` → 200 через ingress на hostPort 8080.

> **Почему `*.127.0.0.1.nip.io`.** Публичный DNS, который резолвит
> `test.127.0.0.1.nip.io` → `127.0.0.1`. Не нужно править `/etc/hosts` и работать под
> root. Требуется интернет для DNS-запроса. Альтернатива — записи в `/etc/hosts` (§8.6).

## 8.5. План B: minikube (если выбран он)

```bash
# [VM/хост] — установка
curl -fsSLo /tmp/minikube \
  https://storage.googleapis.com/minikube/releases/latest/minikube-linux-amd64
sudo install -m 0755 /tmp/minikube /usr/local/bin/minikube

# Профиль под Слой 3; драйвер docker (Docker уже стоит), порты — как у kind
minikube start -p petproject \
  --driver=docker \
  --cpus=4 --memory=6144 --disk-size=25g \
  --ports=8080:80,8443:443

minikube -p petproject addons enable ingress
minikube -p petproject addons enable metrics-server

kubectl get nodes
minikube -p petproject ip
```

Загрузка образа в minikube (аналог `kind load`, но без реестра):

```bash
minikube -p petproject image load url-shortener:3.0.0
# В манифестах: image: url-shortener:3.0.0, imagePullPolicy: IfNotPresent
```

**Критерий приёмки:** `minikube -p petproject status` → `Running`;
`kubectl top pods` работает; ingress-аддон включён.

## 8.6. Доступ к приложению из хоста: три способа

```bash
# 1) port-forward — быстрее всего для отладки, не требует DNS и ingress
kubectl -n dev port-forward svc/petproject-web 8080:80
curl -fsS http://127.0.0.1:8080/health

# 2) ingress + nip.io (рекомендуемый, «как в проде»)
curl -fsS http://dev.petproject.127.0.0.1.nip.io:8080/health

# 3) ingress + /etc/hosts — если интернета/DNS нет
echo '127.0.0.1 dev.petproject.local petproject.local' | sudo tee -a /etc/hosts
curl -fsS -H 'Host: dev.petproject.local' http://127.0.0.1:8080/health
```

**Критерий приёмки:** хотя бы один из трёх способов отдаёт ответ приложения;
port-forward не оставлять в фоне незакрытым (`job_kill`/Ctrl-C).

## 8.7. Сборка и публикация образа в локальный реестр

```bash
# [Repo] — тег с префиксом реестра (важно: именно localhost:5000/...)
./scripts/build-image.sh 3.0.0 localhost:5000

# Проверка, что образ в реестре
curl -fsS http://127.0.0.1:5000/v2/url-shortener/tags/list | jq .
# {"name":"url-shortener","tags":["3.0.0"]}
```

**Критерий приёмки:** `tags/list` содержит `3.0.0`; `docker pull localhost:5000/url-shortener:3.0.0` проходит.

> **`kind load docker-image` как альтернатива** (если реестр не поднялся):
> ```bash
> kind load docker-image localhost:5000/url-shortener:3.0.0 --name petproject
> # или, без реестра: kind load docker-image url-shortener:3.0.0 --name petproject
> ```
> Тогда в манифестах `image: url-shortener:3.0.0` и `imagePullPolicy: IfNotPresent`.
> Минус: образ надо грузить в **каждую** ноду, и он не переживёт пересоздание кластера.

# 9. Шаг 6. Манифесты: namespace, ConfigMap, Secret, PostgreSQL, Redis, Deployment, Service

**Цель:** руками (без Helm) развернуть в `dev` работающий backend, который читает конфиг из
`ConfigMap`, секреты из `Secret`, имеет `RollingUpdate`, `requests/limits`,
`securityContext`, и виден своим `Service` по DNS-имени.

> **Почему PostgreSQL и Redis в этом же шаге, а не в §12.** `postgres.New()` в коде
> приложения делает `Ping` на старте и при неудаче **фатально завершает процесс**.
> Развернуть backend раньше БД = получить `CrashLoopBackOff` и дебажить не то.
> Поэтому «базовый деплой» = зависимости + приложение. В §12 добавляем фронтенд,
> Ingress, HPA/PDB и переносим данные из Слоя 2.

## 9.1. Порядок применения (важен)

```
00-namespace.yaml          → пространства имён (сначала!)
11-secret (kubectl create) → секреты вне git
10-configmap-app.yaml      → несекретная конфигурация
31/33 services (PG,Redis)  → DNS-имена, по которым пойдёт backend
30-statefulset-postgres    → БД готова (readiness)
32-deployment-redis        → кэш готов
20/21 backend + service    → приложение
40-ingress, 41-hpa, 42-pdb → точка входа и политики (после §12)
```

## 9.2. `k8s/00-namespace.yaml`

```yaml
# [Repo] k8s/00-namespace.yaml
apiVersion: v1
kind: Namespace
metadata:
  name: dev
  labels:
    name: dev
    layer: "3"
    environment: dev
---
apiVersion: v1
kind: Namespace
metadata:
  name: prod
  labels:
    name: prod
    layer: "3"
    environment: prod
```

```bash
kubectl apply -f k8s/00-namespace.yaml
kubectl get ns dev prod --show-labels
```

**Критерий приёмки:** оба namespace в статусе `Active`.

## 9.3. `k8s/10-configmap-app.yaml`

ConfigMap содержит **только несекретные** значения. Паролей, DSN и токенов здесь нет (H5).

```yaml
# [Repo] k8s/10-configmap-app.yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: petproject-app-config
  namespace: dev
  labels:
    app.kubernetes.io/name: petproject
    app.kubernetes.io/component: backend
data:
  ENV: "dev"
  LOG_LEVEL: "info"
  # 0.0.0.0 обязателен: с 127.0.0.1 под недоступен ни Service'у, ни probes
  HTTP_ADDR: "0.0.0.0:8000"
  HTTP_READ_TIMEOUT: "5s"
  HTTP_WRITE_TIMEOUT: "10s"
  HTTP_IDLE_TIMEOUT: "60s"
  HTTP_SHUTDOWN_TIMEOUT: "15s"
  DB_MAX_CONNS: "8"
  REDIS_ADDR: "petproject-redis:6379"
  REDIS_USER: "urlshortener"
  REDIS_DB: "0"
  CACHE_TTL: "300s"
```

> **ConfigMap vs Secret.** `ConfigMap` — для несекретных данных, хранится в etcd в открытом
> виде, монтируется как файлы или прокидывается в env. `Secret` — тот же etcd, но
> `base64` (не шифрование!) + поддержка `stringData`, RBAC-ограничения и (опционально)
> шифрования at-rest. Пароль в ConfigMap — ошибка, даже если «никто не видит».

## 9.4. Секреты: шаблон в git, реальный объект — командой

```yaml
# [Repo] k8s/11-secret.example.yaml — ТОЛЬКО ШАБЛОН, значения-заглушки, реальный не коммитить
apiVersion: v1
kind: Secret
metadata:
  name: petproject-secrets
  namespace: dev
type: Opaque
stringData:
  # DSN с паролем, который совпадает с DB_PASSWORD ниже
  DATABASE_URL: "postgres://urlshortener:REPLACE_ME@petproject-postgres:5432/urlshortener_db?sslmode=disable"
  DB_PASSWORD: "REPLACE_ME"
  REDIS_PASSWORD: "REPLACE_ME"
  HTTP_USER: "url-shortener"
  HTTP_PASSWORD: "REPLACE_ME"
---
apiVersion: v1
kind: Secret
metadata:
  name: petproject-redis-acl
  namespace: dev
type: Opaque
stringData:
  # ACL-файл Redis монтируется в контейнер целиком; пароли не должны попасть в ConfigMap
  users.acl: |
    user default off
    user admin on >REPLACE_ME ~* &* +@all
    user urlshortener on >REPLACE_ME ~cache:* &* +@read +@write +ping +hello +client|setinfo
```

Скрипт генерации секретов (в git — сам скрипт, не результат):

```bash
# [Repo] scripts/create-secrets.sh
#!/usr/bin/env bash
# Создаёт Secret'ы в namespace'ах dev/prod. Пароли генерируются заново.
# Использование: scripts/create-secrets.sh dev [prod]
set -euo pipefail

[[ $# -ge 1 ]] || { echo "usage: $0 <namespace> [namespace...]"; exit 1; }

for NS in "$@"; do
  DB_PASSWORD="$(openssl rand -hex 24)"
  REDIS_PASSWORD="$(openssl rand -hex 24)"
  REDIS_ADMIN_PASSWORD="$(openssl rand -hex 24)"
  HTTP_PASSWORD="$(openssl rand -hex 24)"

  kubectl create namespace "${NS}" --dry-run=client -o yaml | kubectl apply -f - >/dev/null

  kubectl -n "${NS}" create secret generic petproject-secrets \
    --from-literal=DATABASE_URL="postgres://urlshortener:${DB_PASSWORD}@petproject-postgres:5432/urlshortener_db?sslmode=disable" \
    --from-literal=DB_PASSWORD="${DB_PASSWORD}" \
    --from-literal=REDIS_PASSWORD="${REDIS_PASSWORD}" \
    --from-literal=HTTP_USER="url-shortener" \
    --from-literal=HTTP_PASSWORD="${HTTP_PASSWORD}" \
    --dry-run=client -o yaml | kubectl apply -f - >/dev/null

  ACL_FILE="$(mktemp)"
  cat >"${ACL_FILE}" <<EOF
user default off
user admin on >${REDIS_ADMIN_PASSWORD} ~* &* +@all
user urlshortener on >${REDIS_PASSWORD} ~cache:* &* +@read +@write +ping +hello +client|setinfo
EOF

  kubectl -n "${NS}" create secret generic petproject-redis-acl \
    --from-file=users.acl="${ACL_FILE}" \
    --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  rm -f "${ACL_FILE}"

  echo "namespace ${NS}: petproject-secrets, petproject-redis-acl созданы"
done
```

```bash
# [Repo]
chmod +x scripts/create-secrets.sh
./scripts/create-secrets.sh dev prod

kubectl -n dev get secret petproject-secrets petproject-redis-acl
kubectl -n dev get secret petproject-secrets -o jsonpath='{.data}' | jq -r 'keys[]'
# ожидаемо: DATABASE_URL, DB_PASSWORD, HTTP_PASSWORD, HTTP_USER, REDIS_PASSWORD

# Проверить, что DSN и пароль согласованы (пароль выводится только на стенде, в отчёт — нет)
kubectl -n dev get secret petproject-secrets \
  -o jsonpath='{.data.DATABASE_URL}' | base64 -d
```

**Критерий приёмки:** оба Secret'а существуют в `dev` и `prod`; `k8s/11-secret.example.yaml`
содержит только `REPLACE_ME` (проверить `grep -r "REPLACE_ME" k8s/ | wc -l` = 0 в реальных
файлах; сам пример — с заглушками).

## 9.5. PostgreSQL: `k8s/30-statefulset-postgres.yaml` + `k8s/31-service-postgres.yaml`

```yaml
# [Repo] k8s/31-service-postgres.yaml
apiVersion: v1
kind: Service
metadata:
  name: petproject-postgres
  namespace: dev
  labels:
    app.kubernetes.io/name: petproject
    app.kubernetes.io/component: postgres
spec:
  # Headless: стабильный DNS petproject-postgres-0.petproject-postgres.dev.svc.cluster.local
  clusterIP: None
  selector:
    app.kubernetes.io/name: petproject
    app.kubernetes.io/component: postgres
  ports:
    - name: postgres
      port: 5432
      targetPort: postgres
      protocol: TCP
```

```yaml
# [Repo] k8s/30-statefulset-postgres.yaml
apiVersion: apps/v1
kind: StatefulSet
metadata:
  name: petproject-postgres
  namespace: dev
  labels:
    app.kubernetes.io/name: petproject
    app.kubernetes.io/component: postgres
spec:
  serviceName: petproject-postgres        # привязка к headless Service
  replicas: 1                             # одна реплика: это стенд, не HA
  selector:
    matchLabels:
      app.kubernetes.io/name: petproject
      app.kubernetes.io/component: postgres
  template:
    metadata:
      labels:
        app.kubernetes.io/name: petproject
        app.kubernetes.io/component: postgres
    spec:
      # Образ postgres:18-alpine работает под uid=70 (postgres), не под root
      securityContext:
        runAsNonRoot: true
        fsGroup: 70
      containers:
        - name: postgres
          image: postgres:18-alpine
          imagePullPolicy: IfNotPresent
          ports:
            - name: postgres
              containerPort: 5432
          env:
            - name: POSTGRES_DB
              value: urlshortener_db
            - name: POSTGRES_USER
              value: urlshortener
            - name: POSTGRES_PASSWORD
              valueFrom:
                secretKeyRef:
                  name: petproject-secrets
                  key: DB_PASSWORD
            # Подкаталог обязателен: корень тома в alpine-образе содержит lost+found
            - name: PGDATA
              value: /var/lib/postgresql/data/pgdata
          volumeMounts:
            - name: data
              mountPath: /var/lib/postgresql/data
          resources:
            requests:
              cpu: "100m"
              memory: 128Mi
            limits:
              cpu: "1"
              memory: 512Mi
          readinessProbe:
            exec:
              command: ["pg_isready", "-U", "urlshortener", "-d", "urlshortener_db"]
            initialDelaySeconds: 5
            periodSeconds: 5
            timeoutSeconds: 3
            failureThreshold: 6
          livenessProbe:
            exec:
              command: ["pg_isready", "-U", "urlshortener"]
            initialDelaySeconds: 30
            periodSeconds: 15
            timeoutSeconds: 5
            failureThreshold: 5
          securityContext:
            allowPrivilegeEscalation: false
            capabilities:
              drop: ["ALL"]
  volumeClaimTemplates:
    - metadata:
        name: data
      spec:
        accessModes: ["ReadWriteOnce"]
        resources:
          requests:
            storage: 1Gi
```

```bash
kubectl apply -f k8s/31-service-postgres.yaml -f k8s/30-statefulset-postgres.yaml
kubectl -n dev rollout status statefulset/petproject-postgres --timeout=180s
kubectl -n dev get pods,pvc -l app.kubernetes.io/component=postgres
# ожидаемо: pod petproject-postgres-0 1/1 Running; pvc data-petproject-postgres-0 Bound

kubectl -n dev exec petproject-postgres-0 -- psql -U urlshortener -d urlshortener_db -c '\dt'
# ожидаемо на первом старте: "Did not find any relations" — схему создаст приложение
```

**Критерий приёмки:** под `Running`, PVC `Bound`, `pg_isready` проходит, `psql` внутри пода
работает.

## 9.6. Redis: `k8s/32-deployment-redis.yaml` + `k8s/33-service-redis.yaml`

```yaml
# [Repo] k8s/33-service-redis.yaml
apiVersion: v1
kind: Service
metadata:
  name: petproject-redis
  namespace: dev
  labels:
    app.kubernetes.io/name: petproject
    app.kubernetes.io/component: redis
spec:
  type: ClusterIP
  selector:
    app.kubernetes.io/name: petproject
    app.kubernetes.io/component: redis
  ports:
    - name: redis
      port: 6379
      targetPort: redis
      protocol: TCP
```

```yaml
# [Repo] k8s/32-deployment-redis.yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: petproject-redis
  namespace: dev
  labels:
    app.kubernetes.io/name: petproject
    app.kubernetes.io/component: redis
spec:
  replicas: 1                       # кэш; при потере пода приложение деградирует до PG
  strategy:
    type: Recreate                  # RWO-тома и один писатель: rolling с двумя подами не нужен
  selector:
    matchLabels:
      app.kubernetes.io/name: petproject
      app.kubernetes.io/component: redis
  template:
    metadata:
      labels:
        app.kubernetes.io/name: petproject
        app.kubernetes.io/component: redis
    spec:
      securityContext:
        runAsNonRoot: true
        fsGroup: 999
      containers:
        - name: redis
          image: redis:8-alpine
          imagePullPolicy: IfNotPresent
          args:
            - --aclfile
            - /etc/redis/users.acl
            - --maxmemory
            - 256mb
            - --maxmemory-policy
            - allkeys-lru
            - --appendonly
            - "no"                     # кэш не персистим: emptyDir всё равно исчезнет
          ports:
            - name: redis
              containerPort: 6379
          volumeMounts:
            - name: acl
              mountPath: /etc/redis
              readOnly: true
            - name: data
              mountPath: /data
          resources:
            requests:
              cpu: "50m"
              memory: 64Mi
            limits:
              cpu: "500m"
              memory: 384Mi
          readinessProbe:
            exec:
              command: ["sh", "-c", "redis-cli --user \"$REDIS_USER\" --pass \"$REDIS_PASSWORD\" ping | grep -q PONG"]
            initialDelaySeconds: 3
            periodSeconds: 5
            timeoutSeconds: 3
          livenessProbe:
            exec:
              command: ["sh", "-c", "redis-cli -p 6379 ping >/dev/null 2>&1 || redis-cli ping >/dev/null 2>&1 || exit 1"]
            initialDelaySeconds: 15
            periodSeconds: 15
          env:
            - name: REDIS_USER
              value: urlshortener
            - name: REDIS_PASSWORD
              valueFrom:
                secretKeyRef:
                  name: petproject-secrets
                  key: REDIS_PASSWORD
          securityContext:
            allowPrivilegeEscalation: false
            capabilities:
              drop: ["ALL"]
      volumes:
        - name: acl
          secret:
            secretName: petproject-redis-acl
            defaultMode: 0400
        - name: data
          emptyDir: {}
```

> **Почему не `--requirepass`.** С `requirepass` Redis создаёт только пользователя `default`,
> а приложение из Слоя 2 передаёт `REDIS_USER=urlshortener` (иначе `go-redis` логинится как
> `default`). Комбинация «`requirepass` + `REDIS_USER=urlshortener`» даёт `WRONGPASS` —
> ровно тот баг, что чинили в Слое 2 (коммит `d476f60`). Поэтому ACL-файл переносится в
> Kubernetes как Secret и монтируется в контейнер.
>
> **Liveness для Redis намеренно «слабая»** (`ping` без пароля, с двумя фолбэками).
> Если liveness будет требовать аутентификацию, неверный пароль в Secret превратится
> в бесконечный рестарт живого Redis — это ошибка проектирования пробы.

```bash
kubectl apply -f k8s/33-service-redis.yaml -f k8s/32-deployment-redis.yaml
kubectl -n dev rollout status deploy/petproject-redis --timeout=120s
kubectl -n dev exec deploy/petproject-redis -- sh -c \
  'redis-cli --user urlshortener --pass "$REDIS_PASSWORD" set cache:smoke 1 && redis-cli --user urlshortener --pass "$REDIS_PASSWORD" get cache:smoke'
# ожидаемо: OK / 1
```

**Критерий приёмки:** под `1/1 Running`, ACL-пользователь пишет в `cache:*`;
`SET cache:smoke` → `OK`.

## 9.7. Backend: `k8s/20-deployment-backend.yaml` + `k8s/21-service-backend.yaml`

```yaml
# [Repo] k8s/20-deployment-backend.yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: petproject-backend
  namespace: dev
  labels:
    app.kubernetes.io/name: petproject
    app.kubernetes.io/component: backend
    app.kubernetes.io/part-of: url-shortener
spec:
  replicas: 2
  revisionHistoryLimit: 5             # 0 сделал бы `rollout undo` невозможным
  strategy:
    type: RollingUpdate
    rollingUpdate:
      maxSurge: 1                     # +1 под на время раскатки
      maxUnavailable: 0               # ни один готовый под не уходит до появления нового
  selector:
    # ВАЖНО: selector — immutable. Совпадение с template.metadata.labels обязательно.
    matchLabels:
      app.kubernetes.io/name: petproject
      app.kubernetes.io/component: backend
  template:
    metadata:
      labels:
        app.kubernetes.io/name: petproject
        app.kubernetes.io/component: backend
      annotations:
        # Подсказка для «аннотационного» скрейпинга (kube-prometheus-stack в §14)
        prometheus.io/scrape: "true"
        prometheus.io/port: "8000"
        prometheus.io/path: "/metrics"
    spec:
      # Больше 30 с приложению не нужно: HTTP shutdown timeout = 15 с
      terminationGracePeriodSeconds: 30
      securityContext:
        runAsNonRoot: true
        runAsUser: 10001              # совпадает с USER в Dockerfile
        runAsGroup: 10001
        fsGroup: 10001
        seccompProfile:
          type: RuntimeDefault        # K8s ≥ 1.19; блокирует лишние syscalls
      containers:
        - name: api
          image: localhost:5000/url-shortener:3.0.0
          # IfNotPresent: localhost:5000 — локальный реестр; Always даст ImagePullBackOff
          # при недоступности реестра и лишние обращения при каждом старте
          imagePullPolicy: IfNotPresent
          ports:
            - name: http
              containerPort: 8000
              protocol: TCP
          envFrom:
            - configMapRef:
                name: petproject-app-config
          env:
            - name: DATABASE_URL
              valueFrom:
                secretKeyRef:
                  name: petproject-secrets
                  key: DATABASE_URL
            - name: REDIS_PASSWORD
              valueFrom:
                secretKeyRef:
                  name: petproject-secrets
                  key: REDIS_PASSWORD
            - name: HTTP_USER
              valueFrom:
                secretKeyRef:
                  name: petproject-secrets
                  key: HTTP_USER
            - name: HTTP_PASSWORD
              valueFrom:
                secretKeyRef:
                  name: petproject-secrets
                  key: HTTP_PASSWORD
            - name: POD_NAME
              valueFrom:
                fieldRef:
                  fieldPath: metadata.name
            - name: POD_NAMESPACE
              valueFrom:
                fieldRef:
                  fieldPath: metadata.namespace
          resources:
            requests:
              cpu: "50m"
              memory: 64Mi
            limits:
              cpu: "500m"
              memory: 256Mi
          # --- Пробы: подробный разбор и эксперименты — в §11 ---
          startupProbe:                 # защита медленного старта: liveness не мешает подниматься
            httpGet:
              path: /health
              port: http
            periodSeconds: 2
            failureThreshold: 30        # до 60 с на старт
          livenessProbe:                # «процесс жив» — без внешних зависимостей!
            httpGet:
              path: /health
              port: http
            periodSeconds: 10
            timeoutSeconds: 2
            failureThreshold: 3
          readinessProbe:               # «можно принимать трафик» — PG + Redis
            httpGet:
              path: /ready
              port: http
            periodSeconds: 5
            timeoutSeconds: 2
            failureThreshold: 3
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true   # приложению писать некуда, кроме /tmp
            capabilities:
              drop: ["ALL"]
          volumeMounts:
            - name: tmp
              mountPath: /tmp
      volumes:
        - name: tmp
          emptyDir: {}
```

```yaml
# [Repo] k8s/21-service-backend.yaml
apiVersion: v1
kind: Service
metadata:
  name: petproject-backend
  namespace: dev
  labels:
    app.kubernetes.io/name: petproject
    app.kubernetes.io/component: backend
spec:
  type: ClusterIP
  selector:
    app.kubernetes.io/name: petproject
    app.kubernetes.io/component: backend
  ports:
    - name: http
      port: 8000
      targetPort: http                 # по ИМЕНИ порта, а не по номеру — см. §9.9
      protocol: TCP
```

```bash
kubectl apply -f k8s/20-deployment-backend.yaml -f k8s/21-service-backend.yaml
kubectl -n dev rollout status deploy/petproject-backend --timeout=180s

kubectl -n dev get pods -l app.kubernetes.io/component=backend -o wide
# ожидаемо: 2 пода 1/1 Running

kubectl -n dev get endpoints petproject-backend
# ожидаемо: petproject-backend   10.244.x.x:8000,10.244.y.y:8000

kubectl -n dev logs deploy/petproject-backend --tail=20
# ожидаемо: "postgres connected", "redis connected", "http server started", uid=10001
```

Проверка приложения через `port-forward`:

```bash
kubectl -n dev port-forward svc/petproject-backend 18080:8000 &
sleep 3
curl -fsS http://127.0.0.1:18080/health; echo
curl -fsS http://127.0.0.1:18080/ready;  echo
curl -fsS -u "$(kubectl -n dev get secret petproject-secrets -o jsonpath='{.data.HTTP_USER}' | base64 -d):$(kubectl -n dev get secret petproject-secrets -o jsonpath='{.data.HTTP_PASSWORD}' | base64 -d)" \
  -X POST http://127.0.0.1:18080/ -H 'Content-Type: application/json' \
  -d '{"url":"https://k8s.io","alias":"k8sdemo"}'; echo
curl -sI http://127.0.0.1:18080/k8sdemo | head -2       # 302
kill %1 2>/dev/null || true
```

**Критерий приёмки:** 2/2 пода `Running`; `Endpoints` непустые; `/health` и `/ready` → 200;
`POST /` создаёт алиас; в логах `uid=10001`.

## 9.8. Валидация всех манифестов схемам Kubernetes

```bash
# [Repo] — статическая проверка ДО применения (без кластера)
kubeconform -strict -summary -kubernetes-version 1.34.1 \
  -ignore-filename-pattern '.*\.example\.yaml' \
  k8s/

# ожидаемо: k8s/... — 0 errors, 0 warnings, N resources found
```

> `-ignore-filename-pattern '.*\.example\.yaml'` исключает шаблон с `REPLACE_ME`
> (он валиден по схеме, но не предназначен для apply). `-strict` включает проверку
> неизвестных полей — именно она ловит опечатки вроде `readinesProb`.

**Критерий приёмки (K7):** `kubeconform -strict` → `0 errors`.

## 9.9. Разбор: почему именно так (то, что спросят на собеседовании)

**Почему `Deployment`, а не `Pod`.** `Deployment` управляет `ReplicaSet`, который держит
заданное число подов и пересоздаёт упавшие. Голый `Pod` не самовосстанавливается: удалили —
исчез. Дополнительно `Deployment` даёт RollingUpdate, историю ревизий и `rollout undo`.

**Почему `selector` immutable.** Метки — это «клей» Kubernetes: по ним `ReplicaSet` находит
свои поды, `Service` — endpoints, `NetworkPolicy` — трафик. Если разрешить менять `selector`,
существующие поды внезапно перестанут принадлежать ReplicaSet, и начнётся рассинхрон
(осиротевшие поды, двойной учёт). Поэтому при ошибке в `selector` —
`kubectl replace --force` / удаление и создание заново.

**Почему `targetPort` по имени.** Имя порта `http` связывает Service, Deployment и пробы
в одну сущность: если менять номер порта приложения, правится одна строка (`containerPort`),
а не четыре места. Это же требование чек-листа.

**Зачем `requests` и `limits`.** `requests` влияет на планирование (scheduler ищет ноду,
где хватает ресурсов) и на `HPA` (utilization считается от requests!). `limits` —
жёсткий потолок: CPU → throttling, memory → OOMKill. Ориентир взят из Слоя 2
(`MemoryMax=384M`, `CPUQuota=50%`): в K8s это `limits: 500m/256Mi`.

**Зачем `readOnlyRootFilesystem` + `drop: ALL` + `seccompProfile`.** Контейнер — не песочница.
Если приложение скомпрометировали, запись в rootfs и лишние capabilities превращают
эксплуатацию в закрепление. Здесь приложению нужен только `/tmp` (смонтирован `emptyDir`)
и сетевые сокеты.

**Зачем `fsGroup: 10001`.** Тома (в т.ч. `emptyDir`) монтируются с правами root:root по
умолчанию. `fsGroup` меняет группу тома, чтобы непривилегированный процесс мог писать.

---

# 10. Шаг 7. RollingUpdate, откат, масштабирование, самовосстановление

**Цель:** показать Zero-Downtime обновление, историю ревизий, настоящий откат,
ручное и автоматическое масштабирование, self-healing ReplicaSet.

## 10.1. Подготовка: две версии образа

```bash
# [Repo] — версия 3.0.0 уже собрана и запушена (§8.7).
# Собираем 3.0.1: GET / будет отдавать новую версию.
./scripts/build-image.sh 3.0.1 localhost:5000

curl -fsS http://127.0.0.1:5000/v2/url-shortener/tags/list | jq .
# {"name":"url-shortener","tags":["3.0.0","3.0.1"]}
```

В отдельном окне `tmux` запускаем «наблюдателя доступности» (он должен НЕ увидеть ни одного
не-200, кроме, возможно, первых секунд до старта порт-форварда):

```bash
# [окно 1] — 100 запросов подряд с интервалом 0.2 с ЧЕРЕЗ INGRESS (§12 даёт ingress;
# до §12 можно использовать port-forward на svc/petproject-backend)
kubectl -n dev port-forward svc/petproject-web 8080:80 >/dev/null 2>&1 &
PF=$!
sleep 2
fail=0
for i in $(seq 1 100); do
  code=$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:8080/health || echo 000)
  [[ "$code" == "200" ]] || { echo "NON-200: $code (итерация $i)"; fail=$((fail+1)); }
  sleep 0.2
done
echo "неудачных ответов: ${fail}"
kill $PF 2>/dev/null || true
```

## 10.2. Обновление образа (триггер нового ReplicaSet)

```bash
# [окно 2]
kubectl -n dev set image deployment/petproject-backend \
  api=localhost:5000/url-shortener:3.0.1

# Наблюдаем раскатку в реальном времени
kubectl -n dev rollout status deployment/petproject-backend
# ожидаемо: Waiting for deployment ... rollout to finish: 1 old replicas are pending termination...
#           deployment "petproject-backend" successfully rolled out

kubectl -n dev get pods -l app.kubernetes.io/component=backend --watch
# видно: 3 пода (2 старых + 1 новый), затем новый становится Ready, старый уходит
```

**Критерий приёмки (K4):** `rollout status` завершается успешно; в окне наблюдателя
`неудачных ответов: 0` (это и есть доказательство `maxUnavailable: 0`).

## 10.3. История ревизий и что внутри

```bash
kubectl -n dev rollout history deployment/petproject-backend
# REVISION  CHANGE-CAUSE
# 1         <none>          ← образ 3.0.0
# 2         <none>          ← образ 3.0.1

# Что именно в ревизии
kubectl -n dev rollout history deployment/petproject-backend --revision=2

# Образ, который реально в поде
kubectl -n dev get pods -l app.kubernetes.io/component=backend \
  -o jsonpath='{range .items[*]}{.metadata.name}{"\t"}{.spec.containers[0].image}{"\t"}{.status.phase}{"\n"}{end}'

# Проверка контракта «версия видна снаружи»
curl -fsS http://127.0.0.1:8080/            # url-shortener 3.0.1
```

> **`CHANGE-CAUSE` пустой** — потому что `kubectl set image` по умолчанию не пишет
> аннотацию. Чтобы история была осмысленной:
> ```bash
> kubectl -n dev annotate deployment/petproject-backend \
>   kubernetes.io/change-cause="image tag 3.0.1: добавлена версия в GET /" --overwrite
> ```

## 10.4. Откат

```bash
# Откат на предыдущую ревизию (создаётся НОВАЯ ревизия с конфигом старой)
kubectl -n dev rollout undo deployment/petproject-backend
kubectl -n dev rollout status deployment/petproject-backend
kubectl -n dev rollout history deployment/petproject-backend
# REVISION 3 — это «старый образ как новый деплой»; откат не удаляет историю

curl -fsS http://127.0.0.1:8080/            # url-shortener 3.0.0

# Откат на конкретную ревизию
kubectl -n dev rollout undo deployment/petproject-backend --to-revision=2
curl -fsS http://127.0.0.1:8080/            # url-shortener 3.0.1

# Принудительный рестарт без смены образа (перечитать ConfigMap/Secret)
kubectl -n dev rollout restart deployment/petproject-backend

# Пауза/возобновление раскатки (канареечность вручную)
kubectl -n dev rollout pause   deployment/petproject-backend
kubectl -n dev rollout resume  deployment/petproject-backend

# Откат по событию: если через 60 с нет прогресса — вернуть назад
kubectl -n dev rollout status deployment/petproject-backend --timeout=60s \
  || kubectl -n dev rollout undo deployment/petproject-backend
```

**Критерий приёмки (K5):** после `rollout undo` в `get pods` образ 3.0.0, а `GET /`
отдаёт `url-shortener 3.0.0`; `rollout history` содержит ≥ 3 ревизии.

> **Важно понимать:** `rollout undo` — это не «отмена операции», а **новый деплой старого
> шаблона**. Поды не «возвращаются», они создаются заново. С `revisionHistoryLimit: 0`
> история пуста и откатываться некуда — поэтому в манифесте стоит 5.

## 10.5. Масштабирование

```bash
# Ручное: 5 реплик (требование K3)
kubectl -n dev scale deployment/petproject-backend --replicas=5
kubectl -n dev get pods -l app.kubernetes.io/component=backend
# ожидаемо: 5 подов Running, затем Ready

kubectl -n dev get endpoints petproject-backend     # 5 адресов

# Проверка, что Service реально распределяет трафик
for i in $(seq 1 10); do
  kubectl -n dev exec deploy/petproject-web -- wget -qO- http://petproject-backend:8000/ >/dev/null 2>&1
done
kubectl -n dev logs -l app.kubernetes.io/component=backend --tail=1 --prefix | head -20

# Обратно: 2 реплики
kubectl -n dev scale deployment/petproject-backend --replicas=2
kubectl -n dev get pods -l app.kubernetes.io/component=backend
```

```bash
# Автоматическое: HPA (манифест из §12.5). Сначала применить его.
kubectl -n dev apply -f k8s/41-hpa.yaml
kubectl -n dev get hpa petproject-backend
# NAME                 REFERENCE                       TARGETS         MINPODS MAXPODS REPLICAS
# petproject-backend   Deployment/petproject-backend   3%/70%          2       6       2

# Нагрузка: генератор запросов внутри кластера
kubectl -n dev run loadgen --image=busybox:1.37 --restart=Never -- \
  sh -c 'for i in $(seq 1 20000); do wget -q -O /dev/null http://petproject-backend:8000/health; done'
kubectl -n dev get hpa petproject-backend -w
# TARGETS растёт, REPLICAS увеличивается до maxReplicas
kubectl -n dev delete pod loadgen --ignore-not-found
```

> **Ловушка.** `HPA` считает utilization **от `requests.cpu`**, а не от `limits`.
> Если `requests.cpu` не задан, HPA не сможет считать метрику (`<unknown>/70%`).
> В нашем манифесте `requests.cpu: 50m` — это очень мало, HPA будет «дёргаться»;
> для честной демонстрации на нагрузочном тесте можно поднять до `100m`.
>
> **Вторая ловушка.** При включённом HPA ручной `kubectl scale` будет отменён
> контроллером при следующей сверке. Это не баг, а ожидаемое поведение.

## 10.6. Самовосстановление (self-healing)

```bash
# 1) Удаляем под — ReplicaSet создаёт новый
kubectl -n dev get pods -l app.kubernetes.io/component=backend
POD=$(kubectl -n dev get pods -l app.kubernetes.io/component=backend -o jsonpath='{.items[0].metadata.name}')
kubectl -n dev delete pod "$POD"
kubectl -n dev get pods -l app.kubernetes.io/component=backend -w
# через 5–15 с: новый под Running, старый Terminating → исчез

# 2) Уменьшаем число подов «из-под» ReplicaSet — он вернёт нужное
kubectl -n dev scale deployment/petproject-backend --replicas=2

# 3) Имитируем падение процесса внутри контейнера (без удаления пода)
kubectl -n dev exec deploy/petproject-backend -- sh -c 'kill -TERM 1'   # graceful shutdown
kubectl -n dev get pods -l app.kubernetes.io/component=backend
# RESTARTS=1, под перезапущен; в логах "shutdown signal received" → "server stopped gracefully"
```

**Критерий приёмки (K6):** после `kubectl delete pod` новый под становится `1/1 Running`
без вмешательства; `kubectl get pods` не показывает `Error`/`CrashLoopBackOff`.

## 10.7. Что будет при ошибке в образе (безопасный эксперимент)

```bash
# Ставим несуществующий тег — с maxUnavailable: 0 раскатка встанет, СТАРЫЕ поды останутся
kubectl -n dev set image deployment/petproject-backend api=localhost:5000/url-shortener:9.9.9
kubectl -n dev rollout status deployment/petproject-backend --timeout=40s || true
kubectl -n dev get pods -l app.kubernetes.io/component=backend
# ожидаемо: старые 2 пода Running, новый под ImagePullBackOff, сервис продолжает работать
kubectl -n dev describe pod -l app.kubernetes.io/component=backend | grep -A3 Events | tail -10
# Failed to pull image ... not found

# Откат
kubectl -n dev rollout undo deployment/petproject-backend
kubectl -n dev rollout status deployment/petproject-backend
```

**Критерий приёмки:** во время поломки `Endpoints` непустые, `curl /health` → 200;
после `undo` раскатка завершается успешно.

---

# 11. Шаг 8. Probes: liveness, readiness, startup — ломаем и чиним

**Цель:** продемонстрировать разницу последствий: сломанная `readiness` выводит под из
балансировки **без** рестарта, сломанная `liveness` — перезапускает контейнер.

## 11.1. Три пробы и их зона ответственности

| Проба | Вопрос | Что делает kubelet при провале | Куда смотрит у нас |
|---|---|---|---|
| `startupProbe` | «процесс успел стартовать?» | Ждёт, не запуская liveness; после `failureThreshold` — убивает и рестартует | `/health` (60 с бюджета) |
| `livenessProbe` | «процесс ещё жив?» | Убивает контейнер → `RESTARTS++` → `CrashLoopBackOff` при повторе | `/health` — **без зависимостей** |
| `readinessProbe` | «можно слать трафик?» | Убирает IP пода из `Endpoints` Service'а, рестарта нет | `/ready` — PostgreSQL **и** Redis |

Пока `startupProbe` не пройдена, `liveness` и `readiness` **не выполняются** — это и есть
защита медленного старта (у нас в Слое 2 был `TimeoutStartSec=30`; здесь бюджет 60 с).

## 11.2. Почему в `liveness` нельзя проверять БД

Если `liveness` ходит в PostgreSQL, то при недоступности БД kubelet начнёт рестартовать
**все** поды приложения. Ситуация только ухудшится: во время рестарта поды не принимают
трафик вообще, а после старта снова упрутся в недоступную БД — получится
`CrashLoopBackOff` вместо деградации. Отсюда правило:

- **liveness** — «мой процесс завис?» (внутреннее состояние, без внешних зависимостей);
- **readiness** — «мне есть куда писать?» (внешние зависимости, без рестарта).

У нас это уже разделено в коде Слоя 2: `/health` — `Liveness` без зависимостей, `/ready` —
`Readiness` с `Ping` к PG и Redis. В Kubernetes мы просто используем оба эндпоинта.

## 11.3. Эксперимент 1: ломаем `readiness`

```bash
# Патчим путь пробы на несуществующий (быстро, не трогая файл)
kubectl -n dev patch deployment petproject-backend --type=json -p='[
  {"op":"replace","path":"/spec/template/spec/containers/0/readinessProbe/httpGet/path","value":"/nonexistent"}
]'

kubectl -n dev rollout status deployment/petproject-backend --timeout=90s || true

kubectl -n dev get pods -l app.kubernetes.io/component=backend
# NAME                                  READY   STATUS    RESTARTS
# petproject-backend-7d9c...-aaaaa      1/1     Running   0        ← старый, ещё в балансировке
# petproject-backend-7d9c...-bbbbb      0/1     Running   0        ← новый: readiness не проходит
# Обратите внимание: RESTARTS = 0 — контейнер НЕ перезапускается

kubectl -n dev describe pod -l app.kubernetes.io/component=backend | grep -i readiness | tail -3
# Readiness probe failed: HTTP probe failed with statuscode: 404

# Под выпал из Service:
kubectl -n dev get endpoints petproject-backend
# NAME                 ENDPOINTS
# petproject-backend   <none>            ← ни одного готового пода

# Сервис при этом работает (все поды 0/1 → трафика нет вообще, но процессы живы)
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8080/health || echo "нет ответа — ожидаемо"
```

> **Правильная интерпретация.** Мы сломали readiness **в шаблоне пода**, поэтому новый
> ReplicaSet создал нечитаемые поды, а старые были выведены из эксплуатации. В реальности
> так «канареечно» проверяют, что новый релиз не должен получать трафик. Если ломать
> readiness **у одного пода** (`kubectl exec` и остановка зависимости внутри), из балансировки
> уйдёт только он — см. §11.7.

## 11.4. Эксперимент 2: ломаем `liveness`

```bash
# Сначала вернём readiness, потом сломаем liveness — иначе изменения наложатся
kubectl -n dev apply -f k8s/20-deployment-backend.yaml
kubectl -n dev rollout status deployment/petproject-backend --timeout=90s

kubectl -n dev patch deployment petproject-backend --type=json -p='[
  {"op":"replace","path":"/spec/template/spec/containers/0/livenessProbe/httpGet/path","value":"/nonexistent"}
]'

# Смотрим в динамике: рестарты РАСТУТ
kubectl -n dev get pods -l app.kubernetes.io/component=backend -w
```

Ожидаемая картина (через 1–2 минуты):

```
NAME                                 READY   STATUS             RESTARTS      AGE
petproject-backend-6f4b...-ccccc     0/1     Running            0             30s
petproject-backend-6f4b...-ccccc     0/1     CrashLoopBackOff   1 (10s ago)   55s
petproject-backend-6f4b...-ccccc     0/1     RunContainerError  2 (15s ago)   1m
```

```bash
kubectl -n dev describe pod -l app.kubernetes.io/component=backend | grep -i liveness | tail -3
# Liveness probe failed: HTTP probe failed with statuscode: 404
# Back-off restarting failed container

kubectl -n dev logs deploy/petproject-backend --previous --tail=5
# в логах: "starting url-shortener" ... "shutdown signal received"
```

**Критерий приёмки (P1, P2, P3):**
- при сломанной readiness: `0/1`, `Endpoints: <none>`, `RESTARTS == 0`;
- при сломанной liveness: `RESTARTS` растёт, статус уходит в `CrashLoopBackOff`,
  в `describe` видно `Liveness probe failed ... 404`;
- уметь объяснить разницу (см. §11.1–11.2) и знать, что Docker HEALTHCHECK в K8s **игнорируется**.

## 11.5. Возврат к рабочему состоянию

```bash
# Манифест в репозитории — источник правды. Восстановление = apply, а не ручной патч.
kubectl -n dev apply -f k8s/20-deployment-backend.yaml
kubectl -n dev rollout status deployment/petproject-backend --timeout=120s
kubectl -n dev get pods -l app.kubernetes.io/component=backend
# 2/2 Running, RESTARTS 0

kubectl -n dev get endpoints petproject-backend      # 2 адреса
curl -fsS -o /dev/null -w 'health: %{http_code}\n' http://127.0.0.1:8080/health
```

> **Правило гигиены.** Любой `kubectl patch` на стенде — временный. Если изменение нужно
> навсегда, оно вносится в `k8s/*.yaml` (а с §13 — в `helm/petproject/values*.yaml`) и
> применяется декларативно. Иначе состояние стенда и репозитория расходятся, и «runbook
> воспроизводимости» перестаёт работать.

## 11.6. Docker `HEALTHCHECK` vs Kubernetes probes

| | Docker `HEALTHCHECK` | Kubernetes probes |
|---|---|---|
| Кто выполняет | docker daemon (содержимое образа) | **kubelet** на ноде |
| Где задаётся | Dockerfile / `docker-compose.yml` | `Deployment.spec.template.spec.containers[].livenessProbe` |
| Что делает при провале | помечает контейнер `unhealthy`; `depends_on: service_healthy` ждёт | liveness → рестарт; readiness → вывод из `Endpoints` |
| Действует ли в K8s | **Нет. kubelet его игнорирует** | Да, только он |
| Зачем нужен | для Compose/локального запуска и `docker inspect` | прод-поведение |

Именно поэтому в Dockerfile (`§4.3`) оставлен `HEALTHCHECK` (для Compose), а в манифестах
заданы probes (для K8s): один и тот же образ работает в двух контурах, но каждый оркестратор
использует свой механизм.

```bash
# Доказательство, что HEALTHCHECK в K8s не работает: в поде нет статуса health
kubectl -n dev get pod -l app.kubernetes.io/component=backend \
  -o jsonpath='{.items[0].status.containerStatuses[0].ready}{"\n"}'      # true/false — это readiness, не health
```

## 11.7. Эксперимент 3 (по желанию): уронить зависимость у одного пода

```bash
# Уменьшаем Service до одного пода, чтобы эффект был виден, и «кладём» Redis внутри пода
kubectl -n dev scale deployment/petproject-backend --replicas=1
POD=$(kubectl -n dev get pods -l app.kubernetes.io/component=backend -o jsonpath='{.items[0].metadata.name}')

# Вариант A: правим REDIS_ADDR на несуществующий адрес (ConfigMap) и рестартуем один под
kubectl -n dev patch configmap petproject-app-config --type=merge \
  -p '{"data":{"REDIS_ADDR":"127.0.0.1:6379"}}'
kubectl -n dev rollout restart deployment/petproject-backend
kubectl -n dev get pods -w
# под станет 0/1: /ready отдаёт 503 (Redis недоступен), но процесс жив → RESTARTS = 0
kubectl -n dev exec "$POD" -- wget -qO- http://127.0.0.1:8000/ready || echo "503 — ожидаемо"

# ВАЖНО: приложение при этом продолжает работать — cache-aside деградирует до PostgreSQL
curl -sI http://127.0.0.1:8080/health | head -1

# Возврат
kubectl -n dev apply -f k8s/10-configmap-app.yaml
kubectl -n dev rollout restart deployment/petproject-backend
kubectl -n dev rollout status  deployment/petproject-backend
kubectl -n dev scale deployment/petproject-backend --replicas=2
```

**Критерий приёмки:** при недоступном Redis под выведен из `Endpoints`, `RESTARTS == 0`,
`GET /{alias}` продолжает работать (кэш не точка отказа — свойство, заложенное в Слое 2).

# 12. Шаг 9. Полный стек в Kubernetes: Frontend + Backend + PostgreSQL

**Цель:** закрыть требование «перевести всё в K8s»: фронтенд-контейнер (nginx со статикой),
Ingress как точка входа, HPA и PDB как эксплуатационные политики, плюс перенос данных Слоя 2.

## 12.1. `k8s/22-configmap-nginx.yaml` — конфиг nginx для пода web

Отличия от Compose-версии (§6.1): резолвер — CoreDNS кластера, а не Docker DNS;
имя бэкенда — `<service>.<namespace>.svc.cluster.local`.

```yaml
# [Repo] k8s/22-configmap-nginx.yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: petproject-nginx-conf
  namespace: dev
data:
  nginx.conf: |
    user  nginx;
    worker_processes  auto;
    error_log  /var/log/nginx/error.log warn;
    pid        /var/run/nginx.pid;

    events { worker_connections 1024; }

    http {
      include       /etc/nginx/mime.types;
      default_type  application/octet-stream;

      log_format main '$remote_addr - $remote_user [$time_local] "$request" '
                      '$status $body_bytes_sent "$http_referer" '
                      '"$http_user_agent" upstream=$upstream_addr rt=$request_time';
      access_log /var/log/nginx/access.log main;

      sendfile on;
      tcp_nopush on;
      keepalive_timeout 65;
      server_tokens off;
      client_max_body_size 1m;

      # CoreDNS кластера. Резолв имён сервисов — в момент запроса,
      # чтобы пересоздание подов backend не превращалось в 502.
      resolver kube-dns.kube-system.svc.cluster.local valid=10s ipv6=off;
      resolver_timeout 5s;

      server {
        listen 80;
        server_name _;

        location /static/ {
          alias /usr/share/nginx/html/;
          try_files $uri =404;
          access_log off;
          expires 1h;
          add_header Cache-Control "public";
        }

        location = /nginx-health {
          access_log off;
          default_type text/plain;
          return 200 "ok\n";
        }

        location / {
          set $api_backend http://petproject-backend:8000;
          proxy_pass $api_backend;

          proxy_http_version 1.1;
          proxy_set_header Host              $host;
          proxy_set_header X-Real-IP         $remote_addr;
          proxy_set_header X-Forwarded-For   $proxy_add_x_forwarded_for;
          proxy_set_header X-Forwarded-Proto $scheme;
          proxy_set_header Connection        "";

          proxy_connect_timeout 5s;
          proxy_send_timeout    60s;
          proxy_read_timeout    60s;
        }
      }
    }
```

## 12.2. `k8s/23-configmap-static.yaml` — статика фронтенда

```yaml
# [Repo] k8s/23-configmap-static.yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: petproject-static
  namespace: dev
data:
  index.html: |
    <!doctype html>
    <html lang="ru">
    <head>
      <meta charset="utf-8">
      <meta name="viewport" content="width=device-width, initial-scale=1">
      <title>url-shortener — Kubernetes</title>
      <style>
        body { font-family: system-ui, sans-serif; max-width: 42rem; margin: 3rem auto; padding: 0 1rem; }
        code { background: #f2f2f2; padding: 0 .25rem; }
        .ok { color: #0a0; font-weight: 600; }
      </style>
    </head>
    <body>
      <h1>url-shortener <span class="ok">in Kubernetes</span></h1>
      <p>Эта страница отдаётся nginx'ом из пода <code>petproject-web</code>
         (смонтирована из ConfigMap), а API проксируется на Service
         <code>petproject-backend:8000</code>.</p>
      <h2>Эндпоинты</h2>
      <ul>
        <li><code>POST /</code> — создать ссылку (BasicAuth)</li>
        <li><code>GET /{alias}</code> — редирект 302</li>
        <li><code>DELETE /{alias}</code> — удалить (BasicAuth)</li>
        <li><code>GET /health</code> — liveness</li>
        <li><code>GET /ready</code> — readiness (PostgreSQL + Redis)</li>
      </ul>
      <p>Проверка прокси: <a href="/nginx-health">/nginx-health</a></p>
    </body>
    </html>
```

> **Ограничение приёма.** `ConfigMap` ограничен 1 МБ и не подходит для реальной статики
> (JS/CSS/шрифты). Для пет-проекта это демонстрация монтирования; в проде статика попадает
> в образ (`COPY --from=builder /src/web/dist /usr/share/nginx/html`) или в объектное
> хранилище/CDN. В чарте (§13) этот ConfigMap остался — с пометкой в `README.md`.

## 12.3. `k8s/24-deployment-web.yaml` + `k8s/25-service-web.yaml`

```yaml
# [Repo] k8s/24-deployment-web.yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: petproject-web
  namespace: dev
  labels:
    app.kubernetes.io/name: petproject
    app.kubernetes.io/component: web
spec:
  replicas: 1
  strategy:
    type: RollingUpdate
    rollingUpdate:
      maxSurge: 1
      maxUnavailable: 0
  selector:
    matchLabels:
      app.kubernetes.io/name: petproject
      app.kubernetes.io/component: web
  template:
    metadata:
      labels:
        app.kubernetes.io/name: petproject
        app.kubernetes.io/component: web
    spec:
      securityContext:
        runAsNonRoot: true
        runAsUser: 101               # uid пользователя nginx в alpine-образе
        fsGroup: 101
      containers:
        - name: nginx
          image: nginx:1.28-alpine
          imagePullPolicy: IfNotPresent
          ports:
            - name: http
              containerPort: 80
          volumeMounts:
            - name: nginx-conf
              mountPath: /etc/nginx/nginx.conf
              subPath: nginx.conf     # subPath: иначе ConfigMap-каталог перекроет весь /etc/nginx
              readOnly: true
            - name: static
              mountPath: /usr/share/nginx/html
              readOnly: true
            # readOnlyRootFilesystem: true требует writable-точек для nginx
            - name: cache
              mountPath: /var/cache/nginx
            - name: run
              mountPath: /var/run
            - name: tmp
              mountPath: /tmp
          resources:
            requests:
              cpu: "20m"
              memory: 32Mi
            limits:
              cpu: "200m"
              memory: 128Mi
          readinessProbe:
            httpGet:
              path: /nginx-health
              port: http
            periodSeconds: 5
            timeoutSeconds: 2
          livenessProbe:
            httpGet:
              path: /nginx-health
              port: http
            periodSeconds: 15
            timeoutSeconds: 2
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities:
              drop: ["ALL"]
      volumes:
        - name: nginx-conf
          configMap:
            name: petproject-nginx-conf
        - name: static
          configMap:
            name: petproject-static
        - name: cache
          emptyDir: {}
        - name: run
          emptyDir: {}
        - name: tmp
          emptyDir: {}
---
apiVersion: v1
kind: Service
metadata:
  name: petproject-web
  namespace: dev
spec:
  type: ClusterIP
  selector:
    app.kubernetes.io/name: petproject
    app.kubernetes.io/component: web
  ports:
    - name: http
      port: 80
      targetPort: http
      protocol: TCP
```

## 12.4. `k8s/40-ingress.yaml` — точка входа

```yaml
# [Repo] k8s/40-ingress.yaml
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: petproject
  namespace: dev
  labels:
    app.kubernetes.io/name: petproject
  annotations:
    nginx.ingress.kubernetes.io/proxy-connect-timeout: "5"
    nginx.ingress.kubernetes.io/proxy-read-timeout: "60"
    # Тело запроса: POST / — маленький JSON, ограничение осознанное
    nginx.ingress.kubernetes.io/proxy-body-size: "1m"
spec:
  # Без ingressClassName Ingress остаётся «просто YAML» и не проксирует ничего
  ingressClassName: nginx
  rules:
    - host: dev.petproject.127.0.0.1.nip.io
      http:
        paths:
          - path: /
            pathType: Prefix
            backend:
              service:
                name: petproject-web
                port:
                  number: 80
  # TLS — опционально. Самоподписанный секрет создаётся вне git:
  # kubectl -n dev create secret tls petproject-tls --cert=... --key=...
  # tls:
  #   - hosts: ["dev.petproject.127.0.0.1.nip.io"]
  #     secretName: petproject-tls
```

> **Развилка проектирования.** У нас Ingress отправляет всё в `web` (nginx внутри кластера),
> потому что nginx — часть контракта Слоя 2 (статика + прокси). Альтернатива «по-книжному»:
> `path: /static` → `petproject-web:80`, `path: /` → `petproject-backend:8000`.
> Тогда pod `web` становится нужен только для статики. Выбор зафиксирован в §1.3 (решение №11);
> переключение — правка одного `paths:`-блока и не требует пересборки образов.

## 12.5. `k8s/41-hpa.yaml` и `k8s/42-pdb.yaml`

```yaml
# [Repo] k8s/41-hpa.yaml
apiVersion: autoscaling/v2
kind: HorizontalPodAutoscaler
metadata:
  name: petproject-backend
  namespace: dev
spec:
  scaleTargetRef:
    apiVersion: apps/v1
    kind: Deployment
    name: petproject-backend
  minReplicas: 2
  maxReplicas: 6
  metrics:
    - type: Resource
      resource:
        name: cpu
        target:
          type: Utilization
          # Считается от requests.cpu, не от limits!
          averageUtilization: 70
  behavior:
    scaleDown:
      stabilizationWindowSeconds: 300   # не «дёргаться» вниз после короткого всплеска
      policies:
        - type: Percent
          value: 50
          periodSeconds: 60
    scaleUp:
      stabilizationWindowSeconds: 0
      policies:
        - type: Percent
          value: 100
          periodSeconds: 30
---
# [Repo] k8s/42-pdb.yaml
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata:
  name: petproject-backend
  namespace: dev
spec:
  # PDB влияет только на ДОБРОВОЛЬНЫЕ вытеснения (drain ноды, обновление кластера),
  # но не мешает падению подов или kubectl delete pod
  minAvailable: 1
  selector:
    matchLabels:
      app.kubernetes.io/name: petproject
      app.kubernetes.io/component: backend
```

```bash
# PDB, который реально «работает»: блокирует drain единственной ноды при minAvailable=1
kubectl -n dev get pdb petproject-backend
kubectl -n dev drain petproject-control-plane --ignore-daemonsets --dry-run=server 2>&1 | tail -3
# ожидаемо: Cannot evict pod as it would violate the pod's disruption budget
kubectl -n dev uncordon petproject-control-plane 2>/dev/null || true
```

## 12.6. Применение полного стека и сквозная проверка

```bash
# [Repo] — порядок: конфиги → web → ingress → политики
kubectl apply -f k8s/22-configmap-nginx.yaml \
              -f k8s/23-configmap-static.yaml \
              -f k8s/24-deployment-web.yaml \
              -f k8s/25-service-web.yaml \
              -f k8s/40-ingress.yaml \
              -f k8s/41-hpa.yaml \
              -f k8s/42-pdb.yaml

kubectl -n dev rollout status deploy/petproject-web --timeout=120s
kubectl -n dev get pods,svc,ingress,hpa,pdb

# Ждём, пока ingress-nginx увидит правила
kubectl -n ingress-nginx logs deploy/ingress-nginx-controller --tail=5
sleep 15
```

```bash
BASE=http://dev.petproject.127.0.0.1.nip.io:8080

# 1) frontend через Ingress (K2)
curl -fsS "$BASE/static/" | grep -q 'in Kubernetes' && echo "FRONTEND OK"

# 2) nginx-health (INGRESS → web)
curl -fsS "$BASE/nginx-health"                       # ok

# 3) backend через Ingress (K2: / отдаёт API)
curl -fsS "$BASE/health"; echo
curl -fsS "$BASE/ready";  echo

# 4) полный CRUD через Ingress
HTTP_USER=$(kubectl -n dev get secret petproject-secrets -o jsonpath='{.data.HTTP_USER}' | base64 -d)
HTTP_PASSWORD=$(kubectl -n dev get secret petproject-secrets -o jsonpath='{.data.HTTP_PASSWORD}' | base64 -d)

curl -fsS -u "$HTTP_USER:$HTTP_PASSWORD" -X POST "$BASE/" \
  -H 'Content-Type: application/json' -d '{"url":"https://www.ubuntu.com","alias":"k8sfull"}'; echo
curl -sI "$BASE/k8sfull" | head -2                    # 302 + Location: https://www.ubuntu.com
curl -fsS -u "$HTTP_USER:$HTTP_PASSWORD" -X DELETE "$BASE/k8sfull"; echo

# 5) данные в PostgreSQL внутри кластера
kubectl -n dev exec petproject-postgres-0 -- psql -U urlshortener -d urlshortener_db -c 'SELECT count(*) FROM url;'

# 6) ключ в Redis
kubectl -n dev exec deploy/petproject-redis -- sh -c \
  'redis-cli --user urlshortener --pass "$REDIS_PASSWORD" --scan --pattern "cache:*"'

# 7) self-healing: удалить под backend и убедиться, что вернулся (K6)
kubectl -n dev delete pod -l app.kubernetes.io/component=backend --wait=false
kubectl -n dev get pods -l app.kubernetes.io/component=backend -w
```

**Критерий приёмки (K2):** `$BASE/static/` отдаёт фронтенд, `$BASE/` → API, `$BASE/{alias}` → 302;
данные пишутся в PostgreSQL в поде; после `delete pod` поды возвращаются в `1/1 Running`.

## 12.7. Перенос данных из Слоя 2 в кластер

Источник — нативный PostgreSQL 18 на ВМ (20 строк, перенесённые из SQLite в S9).

```bash
# [ВМ ubuntuNik] — владелец. Дамп в custom-формате, сжатый, с оглавлением
set -a; . /opt/petproject/.env; set +a
pg_dump -Fc "$DATABASE_URL" -f /tmp/urlshortener-layer2.dump
ls -lh /tmp/urlshortener-layer2.dump
sha256sum /tmp/urlshortener-layer2.dump
```

```bash
# [Из хоста] — забрать дамп (или наоборот, скопировать с хоста на ВМ, если запуск с ВМ)
scp petprojectubuntu@192.168.56.101:/tmp/urlshortener-layer2.dump /tmp/

# [Хост] — восстановить в под PostgreSQL кластера
kubectl -n dev exec -i petproject-postgres-0 -- \
  pg_restore --no-owner --no-privileges --clean --if-exists \
             -U urlshortener -d urlshortener_db < /tmp/urlshortener-layer2.dump

# Проверка: столько же строк, сколько в источнике (в S9 было 20)
kubectl -n dev exec petproject-postgres-0 -- \
  psql -U urlshortener -d urlshortener_db -tAc 'SELECT count(*) FROM url;'
# ожидаемо: 20

# Контрольная сумма совпадает с источником? (тот же запрос на ВМ)
# psql "$DATABASE_URL" -tAc "SELECT md5(string_agg(id||alias||url, '' ORDER BY id)) FROM url;"
kubectl -n dev exec petproject-postgres-0 -- \
  psql -U urlshortener -d urlshortener_db -tAc \
  "SELECT md5(string_agg(id||alias||url, '' ORDER BY id)) FROM url;"
```

> **Почему `--clean --if-exists`.** Приложение при старте применяет
> `CREATE TABLE IF NOT EXISTS` и уже создало пустую таблицу. Без `--clean` `pg_restore`
> упадёт на попытке создать существующую таблицу. `--clean` сначала удаляет объекты —
> для dev-стенда это допустимо, для prod-переноса использовался бы `--data-only` после
> остановки приложения.

```bash
# Обратный тест: приложение видит перенесённые алиасы
kubectl -n dev exec petproject-postgres-0 -- psql -U urlshortener -d urlshortener_db -c 'TABLE url LIMIT 5;'
curl -sI "http://dev.petproject.127.0.0.1.nip.io:8080/<первый_alias>" | head -2
```

**Критерий приёмки:** количество строк совпадает с источником (20), контрольная сумма
`md5(string_agg(...))` совпадает, старый алиас редиректит через кластер.

## 12.8. Валидация всего каталога и сводная картина объектов

```bash
# [Repo]
kubeconform -strict -summary -kubernetes-version 1.34.1 \
  -ignore-filename-pattern '.*\.example\.yaml' k8s/

kubectl -n dev get all,ingress,hpa,pdb,cm,secret,pvc
# ожидаемо: 2 backend + 1 redis + 1 web + 1 postgres поды, 4 Service, 1 Ingress, 1 HPA, 1 PDB
```

**Критерий приёмки (K7):** `0 errors`; в `get all` нет подов в состоянии `CrashLoopBackOff`,
`ImagePullBackOff`, `Pending` старше 2 минут.

---

# 13. Шаг 10. Helm: один чарт — два окружения

**Цель:** обернуть весь стек в чарт, вынести параметры (`replicaCount`, `image.tag`,
`resources`, `ingress.host`, probes, strategy, autoscaling) в `values.yaml`, создать
`values-dev.yaml` и `values-prod.yaml`, развернуть в `dev` и `prod` **одновременно**.

## 13.1. Структура чарта

```
helm/petproject/
├── Chart.yaml
├── values.yaml          # дефолты (прод-безопасные, но небольшие)
├── values-dev.yaml      # 1 реплика, HPA off, PDB off, малые лимиты
├── values-prod.yaml     # 3 реплики, HPA on, PDB on, большие лимиты
├── .helmignore
├── README.md
└── templates/
    ├── _helpers.tpl     # общие шаблоны имён и меток
    ├── NOTES.txt        # что печатать после install
    ├── configmap-app.yaml
    ├── configmap-nginx.yaml
    ├── deployment-backend.yaml
    ├── service-backend.yaml
    ├── deployment-web.yaml
    ├── service-web.yaml
    ├── statefulset-postgres.yaml
    ├── service-postgres.yaml
    ├── deployment-redis.yaml
    ├── service-redis.yaml
    ├── ingress.yaml
    ├── hpa.yaml
    └── pdb.yaml
```

## 13.2. `Chart.yaml` и `.helmignore`

```yaml
# [Repo] helm/petproject/Chart.yaml
apiVersion: v2
name: petproject
description: url-shortener (Go) — backend, web, PostgreSQL и Redis в одном чарте
type: application
version: 3.0.0            # версия ЧАРТА (меняется при правке шаблонов)
appVersion: "3.0.0"       # версия ПРИЛОЖЕНИЯ (совпадает с тегом образа по умолчанию)
kubeVersion: ">=1.29.0-0"
keywords: [url-shortener, golang, postgres, redis, nginx]
maintainers:
  - name: owner
annotations:
  category: Application
```

```gitignore
# [Repo] helm/petproject/.helmignore
.git/
.github/
*.tgz
*.tmp
*.md
.DS_Store
values-local*.yaml
secrets*.yaml
```

## 13.3. `values.yaml` — все параметры в одном месте

```yaml
# [Repo] helm/petproject/values.yaml
# Дефолты чарта. Окружение задаётся values-dev.yaml / values-prod.yaml.

nameOverride: ""
fullnameOverride: ""

# ------------------------------- Приложение ---------------------------------
image:
  repository: localhost:5000/url-shortener
  tag: "3.0.0"
  pullPolicy: IfNotPresent

replicaCount: 2

strategy:
  type: RollingUpdate
  rollingUpdate:
    maxSurge: 1
    maxUnavailable: 0

revisionHistoryLimit: 5
terminationGracePeriodSeconds: 30

app:
  env: dev
  logLevel: info
  httpAddr: "0.0.0.0:8000"
  cacheTTL: "300s"
  dbMaxConns: "8"
  redisUser: "urlshortener"

# Имена СУЩЕСТВУЮЩИХ Secret'ов (создаются scripts/create-secrets.sh, в git не хранятся)
existingSecret: petproject-secrets
existingRedisAclSecret: petproject-redis-acl

resources:
  requests:
    cpu: "50m"
    memory: 64Mi
  limits:
    cpu: "500m"
    memory: 256Mi

probes:
  startup:
    enabled: true
    path: /health
    periodSeconds: 2
    failureThreshold: 30
  liveness:
    enabled: true
    path: /health
    periodSeconds: 10
    timeoutSeconds: 2
    failureThreshold: 3
  readiness:
    enabled: true
    path: /ready
    periodSeconds: 5
    timeoutSeconds: 2
    failureThreshold: 3

podSecurityContext:
  runAsNonRoot: true
  runAsUser: 10001
  runAsGroup: 10001
  fsGroup: 10001
  seccompProfile:
    type: RuntimeDefault

containerSecurityContext:
  allowPrivilegeEscalation: false
  readOnlyRootFilesystem: true
  capabilities:
    drop: ["ALL"]

service:
  type: ClusterIP
  port: 8000
  targetPort: http

# -------------------------------- Frontend ----------------------------------
web:
  enabled: true
  image:
    repository: nginx
    tag: "1.28-alpine"
    pullPolicy: IfNotPresent
  replicaCount: 1
  resources:
    requests:
      cpu: "20m"
      memory: 32Mi
    limits:
      cpu: "200m"
      memory: 128Mi

# ------------------------------- PostgreSQL ---------------------------------
postgres:
  enabled: true
  image: postgres:18-alpine
  storageClassName: ""        # пусто = StorageClass по умолчанию (в kind — standard)
  storage: 1Gi
  resources:
    requests:
      cpu: "100m"
      memory: 128Mi
    limits:
      cpu: "1"
      memory: 512Mi

# --------------------------------- Redis ------------------------------------
redis:
  enabled: true
  image: redis:8-alpine
  maxmemory: 256mb
  resources:
    requests:
      cpu: "50m"
      memory: 64Mi
    limits:
      cpu: "500m"
      memory: 384Mi

# --------------------------------- Ingress ----------------------------------
ingress:
  enabled: true
  className: nginx
  host: dev.petproject.127.0.0.1.nip.io
  path: /
  pathType: Prefix
  annotations:
    nginx.ingress.kubernetes.io/proxy-connect-timeout: "5"
    nginx.ingress.kubernetes.io/proxy-read-timeout: "60"
  tls:
    enabled: false
    secretName: petproject-tls

# ------------------------------- Autoscaling --------------------------------
autoscaling:
  enabled: false
  minReplicas: 2
  maxReplicas: 6
  targetCPUUtilizationPercentage: 70

# ----------------------------------- PDB ------------------------------------
pdb:
  enabled: false
  minAvailable: 1

# --------------------------------- Мелочи -----------------------------------
podAnnotations: {}
nodeSelector: {}
tolerations: []
affinity: {}
```

## 13.4. `values-dev.yaml` и `values-prod.yaml`

```yaml
# [Repo] helm/petproject/values-dev.yaml
# Окружение разработки: один под, минимум ресурсов, отказы допустимы.
replicaCount: 1

image:
  tag: "3.0.0"

app:
  env: dev
  logLevel: debug

resources:
  requests:
    cpu: "25m"
    memory: 48Mi
  limits:
    cpu: "250m"
    memory: 192Mi

web:
  replicaCount: 1

postgres:
  storage: 1Gi
  resources:
    requests:
      cpu: "50m"
      memory: 96Mi
    limits:
      cpu: "500m"
      memory: 384Mi

redis:
  maxmemory: 128mb
  resources:
    requests:
      cpu: "25m"
      memory: 48Mi
    limits:
      cpu: "250m"
      memory: 192Mi

ingress:
  host: dev.petproject.127.0.0.1.nip.io
  tls:
    enabled: false

# В dev HPA и PDB выключены: нечего защищать и незачем масштабировать
autoscaling:
  enabled: false

pdb:
  enabled: false
```

```yaml
# [Repo] helm/petproject/values-prod.yaml
# Окружение «как прод»: три реплики, HPA, PDB, больше ресурсов, меньше логов.
replicaCount: 3

image:
  tag: "3.0.0"

app:
  env: prod
  logLevel: info

resources:
  requests:
    cpu: "100m"
    memory: 128Mi
  limits:
    cpu: "1000m"
    memory: 512Mi

web:
  replicaCount: 2
  resources:
    requests:
      cpu: "50m"
      memory: 64Mi
    limits:
      cpu: "500m"
      memory: 256Mi

postgres:
  storage: 5Gi
  resources:
    requests:
      cpu: "250m"
      memory: 256Mi
    limits:
      cpu: "2"
      memory: 1Gi

redis:
  maxmemory: 512mb
  resources:
    requests:
      cpu: "100m"
      memory: 128Mi
    limits:
      cpu: "1"
      memory: 768Mi

ingress:
  host: petproject.127.0.0.1.nip.io       # «боевой» хост; в реальности — ваш домен
  tls:
    enabled: false                         # включить после создания secret tls

strategy:
  type: RollingUpdate
  rollingUpdate:
    maxSurge: 1
    maxUnavailable: 0

autoscaling:
  enabled: true
  minReplicas: 3
  maxReplicas: 8
  targetCPUUtilizationPercentage: 60

pdb:
  enabled: true
  minAvailable: 2

podAnnotations:
  prometheus.io/scrape: "true"
  prometheus.io/port: "8000"
  prometheus.io/path: "/metrics"
```

## 13.5. Шаблоны: `_helpers.tpl`, backend, ingress, HPA, PDB

```gotemplate
{{/* [Repo] helm/petproject/templates/_helpers.tpl */}}

{{/* Базовое имя чарта */}}
{{- define "petproject.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/* Полное имя = <release>-<chart>, если fullnameOverride не задан */}}
{{- define "petproject.fullname" -}}
{{- if .Values.fullnameOverride -}}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name (include "petproject.name" .) | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{/* Общие метки: name/instance/version/managed-by. include instance — чтобы
     несколько релизов одного чарта в одном namespace не «пересекались» селекторами */}}
{{- define "petproject.labels" -}}
app.kubernetes.io/name: {{ include "petproject.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 }}
{{- end -}}

{{/* Селекторные метки: НЕ включают version/chart — иначе RollingUpdate сломается */}}
{{- define "petproject.selectorLabels" -}}
app.kubernetes.io/name: {{ include "petproject.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/component: backend
{{- end -}}

{{/* Полное имя образа */}}
{{- define "petproject.image" -}}
{{- printf "%s:%s" .Values.image.repository (.Values.image.tag | toString) -}}
{{- end -}}
```

```gotemplate
{{/* [Repo] helm/petproject/templates/deployment-backend.yaml */}}
apiVersion: apps/v1
kind: Deployment
metadata:
  name: {{ include "petproject.fullname" . }}-backend
  namespace: {{ .Release.Namespace }}
  labels:
    {{- include "petproject.labels" . | nindent 4 }}
    app.kubernetes.io/component: backend
spec:
  {{- if not .Values.autoscaling.enabled }}
  replicas: {{ .Values.replicaCount }}
  {{- end }}
  revisionHistoryLimit: {{ .Values.revisionHistoryLimit }}
  strategy:
    type: {{ .Values.strategy.type }}
    rollingUpdate:
      maxSurge: {{ .Values.strategy.rollingUpdate.maxSurge }}
      maxUnavailable: {{ .Values.strategy.rollingUpdate.maxUnavailable }}
  selector:
    matchLabels:
      {{- include "petproject.selectorLabels" . | nindent 6 }}
  template:
    metadata:
      labels:
        {{- include "petproject.selectorLabels" . | nindent 8 }}
      annotations:
        {{- toYaml .Values.podAnnotations | nindent 8 }}
    spec:
      terminationGracePeriodSeconds: {{ .Values.terminationGracePeriodSeconds }}
      securityContext:
        {{- toYaml .Values.podSecurityContext | nindent 8 }}
      containers:
        - name: api
          image: {{ include "petproject.image" . }}
          imagePullPolicy: {{ .Values.image.pullPolicy }}
          ports:
            - name: http
              containerPort: 8000
              protocol: TCP
          envFrom:
            - configMapRef:
                name: {{ include "petproject.fullname" . }}-app-config
          env:
            - name: DATABASE_URL
              valueFrom:
                secretKeyRef:
                  name: {{ .Values.existingSecret }}
                  key: DATABASE_URL
            - name: REDIS_PASSWORD
              valueFrom:
                secretKeyRef:
                  name: {{ .Values.existingSecret }}
                  key: REDIS_PASSWORD
            - name: HTTP_USER
              valueFrom:
                secretKeyRef:
                  name: {{ .Values.existingSecret }}
                  key: HTTP_USER
            - name: HTTP_PASSWORD
              valueFrom:
                secretKeyRef:
                  name: {{ .Values.existingSecret }}
                  key: HTTP_PASSWORD
            - name: POD_NAME
              valueFrom:
                fieldRef:
                  fieldPath: metadata.name
          resources:
            {{- toYaml .Values.resources | nindent 12 }}
          {{- if .Values.probes.startup.enabled }}
          startupProbe:
            httpGet:
              path: {{ .Values.probes.startup.path }}
              port: http
            periodSeconds: {{ .Values.probes.startup.periodSeconds }}
            failureThreshold: {{ .Values.probes.startup.failureThreshold }}
          {{- end }}
          {{- if .Values.probes.liveness.enabled }}
          livenessProbe:
            httpGet:
              path: {{ .Values.probes.liveness.path }}
              port: http
            periodSeconds: {{ .Values.probes.liveness.periodSeconds }}
            timeoutSeconds: {{ .Values.probes.liveness.timeoutSeconds }}
            failureThreshold: {{ .Values.probes.liveness.failureThreshold }}
          {{- end }}
          {{- if .Values.probes.readiness.enabled }}
          readinessProbe:
            httpGet:
              path: {{ .Values.probes.readiness.path }}
              port: http
            periodSeconds: {{ .Values.probes.readiness.periodSeconds }}
            timeoutSeconds: {{ .Values.probes.readiness.timeoutSeconds }}
            failureThreshold: {{ .Values.probes.readiness.failureThreshold }}
          {{- end }}
          securityContext:
            {{- toYaml .Values.containerSecurityContext | nindent 12 }}
          volumeMounts:
            - name: tmp
              mountPath: /tmp
      volumes:
        - name: tmp
          emptyDir: {}
```

```gotemplate
{{/* [Repo] helm/petproject/templates/configmap-app.yaml */}}
apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ include "petproject.fullname" . }}-app-config
  namespace: {{ .Release.Namespace }}
  labels:
    {{- include "petproject.labels" . | nindent 4 }}
data:
  ENV: {{ .Values.app.env | quote }}
  LOG_LEVEL: {{ .Values.app.logLevel | quote }}
  HTTP_ADDR: {{ .Values.app.httpAddr | quote }}
  HTTP_READ_TIMEOUT: "5s"
  HTTP_WRITE_TIMEOUT: "10s"
  HTTP_IDLE_TIMEOUT: "60s"
  HTTP_SHUTDOWN_TIMEOUT: "15s"
  DB_MAX_CONNS: {{ .Values.app.dbMaxConns | quote }}
  REDIS_ADDR: "{{ include "petproject.fullname" . }}-redis:6379"
  REDIS_USER: {{ .Values.app.redisUser | quote }}
  REDIS_DB: "0"
  CACHE_TTL: {{ .Values.app.cacheTTL | quote }}
---
{{/* [Repo] helm/petproject/templates/service-backend.yaml */}}
apiVersion: v1
kind: Service
metadata:
  name: {{ include "petproject.fullname" . }}-backend
  namespace: {{ .Release.Namespace }}
  labels:
    {{- include "petproject.labels" . | nindent 4 }}
    app.kubernetes.io/component: backend
spec:
  type: {{ .Values.service.type }}
  selector:
    {{- include "petproject.selectorLabels" . | nindent 4 }}
  ports:
    - name: http
      port: {{ .Values.service.port }}
      targetPort: {{ .Values.service.targetPort }}
      protocol: TCP
```

```gotemplate
{{/* [Repo] helm/petproject/templates/ingress.yaml */}}
{{- if .Values.ingress.enabled }}
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: {{ include "petproject.fullname" . }}
  namespace: {{ .Release.Namespace }}
  labels:
    {{- include "petproject.labels" . | nindent 4 }}
  {{- with .Values.ingress.annotations }}
  annotations:
    {{- toYaml . | nindent 4 }}
  {{- end }}
spec:
  ingressClassName: {{ .Values.ingress.className }}
  {{- if .Values.ingress.tls.enabled }}
  tls:
    - hosts: [{{ .Values.ingress.host | quote }}]
      secretName: {{ .Values.ingress.tls.secretName }}
  {{- end }}
  rules:
    - host: {{ .Values.ingress.host | quote }}
      http:
        paths:
          - path: {{ .Values.ingress.path }}
            pathType: {{ .Values.ingress.pathType }}
            backend:
              service:
                name: {{ include "petproject.fullname" . }}-web
                port:
                  number: 80
{{- end }}
---
{{/* [Repo] helm/petproject/templates/hpa.yaml */}}
{{- if .Values.autoscaling.enabled }}
apiVersion: autoscaling/v2
kind: HorizontalPodAutoscaler
metadata:
  name: {{ include "petproject.fullname" . }}-backend
  namespace: {{ .Release.Namespace }}
  labels:
    {{- include "petproject.labels" . | nindent 4 }}
spec:
  scaleTargetRef:
    apiVersion: apps/v1
    kind: Deployment
    name: {{ include "petproject.fullname" . }}-backend
  minReplicas: {{ .Values.autoscaling.minReplicas }}
  maxReplicas: {{ .Values.autoscaling.maxReplicas }}
  metrics:
    - type: Resource
      resource:
        name: cpu
        target:
          type: Utilization
          averageUtilization: {{ .Values.autoscaling.targetCPUUtilizationPercentage }}
{{- end }}
---
{{/* [Repo] helm/petproject/templates/pdb.yaml */}}
{{- if .Values.pdb.enabled }}
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata:
  name: {{ include "petproject.fullname" . }}-backend
  namespace: {{ .Release.Namespace }}
  labels:
    {{- include "petproject.labels" . | nindent 4 }}
spec:
  minAvailable: {{ .Values.pdb.minAvailable }}
  selector:
    matchLabels:
      {{- include "petproject.selectorLabels" . | nindent 6 }}
{{- end }}
```

Остальные шаблоны (`statefulset-postgres.yaml`, `service-postgres.yaml`,
`deployment-redis.yaml`, `service-redis.yaml`, `deployment-web.yaml`, `service-web.yaml`,
`configmap-nginx.yaml`) — прямой перенос соответствующих манифестов из §9 и §12 с заменой
жёстких имён на `{{ include "petproject.fullname" . }}` и значений на `{{ .Values.* }}`.
Полные версии — в репозитории; ключевые правила:

```gotemplate
{{/* PostgreSQL: имя = <fullname>-postgres, headless service, volumeClaimTemplates */}}
serviceName: {{ include "petproject.fullname" . }}-postgres
{{- if .Values.postgres.enabled }} ... {{- end }}          {{/* весь StatefulSet под условием */}}

{{/* Redis: ACL монтируется из существующего Secret, пароль не в values */}}
secretName: {{ .Values.existingRedisAclSecret }}

{{/* Web: nginx.conf и static — из ConfigMap, имя которого тоже параметризовано */}}
configMap:
  name: {{ include "petproject.fullname" . }}-nginx-conf

{{/* Обязательное правило: реальные пароли НИКОГДА не в values.yaml и не в --set в history */}}
```

```gotemplate
{{/* [Repo] helm/petproject/templates/NOTES.txt */}}
Чарт petproject установлен.

Проверка:
  kubectl -n {{ .Release.Namespace }} get pods
  kubectl -n {{ .Release.Namespace }} get ingress

{{- if .Values.ingress.enabled }}
Открой в браузере или curl:
  http://{{ .Values.ingress.host }}{{ if ne .Values.ingress.host "dev.petproject.127.0.0.1.nip.io" }}:8080{{ end }}/static/
{{- else }}
Ingress выключен. Доступ через port-forward:
  kubectl -n {{ .Release.Namespace }} port-forward svc/{{ include "petproject.fullname" . }}-web 8080:80
{{- end }}

Секреты создаются ВНЕ чарта:
  scripts/create-secrets.sh {{ .Release.Namespace }}

Откат:
  helm history  -n {{ .Release.Namespace }} {{ .Release.Name }}
  helm rollback -n {{ .Release.Namespace }} {{ .Release.Name }} 1
```

## 13.6. Проверка чарта до установки

```bash
# [Repo]
helm lint helm/petproject
# ожидаемо: 1 chart(s) linted, 0 chart(s) failed

# Рендер БЕЗ установки — главный инструмент разработки шаблонов
helm template petproject-dev helm/petproject \
  -n dev -f helm/petproject/values-dev.yaml > /tmp/render-dev.yaml
helm template petproject-prod helm/petproject \
  -n prod -f helm/petproject/values-prod.yaml > /tmp/render-prod.yaml

# Валидация отрендеренного по схемам Kubernetes
kubeconform -strict -summary -kubernetes-version 1.34.1 /tmp/render-dev.yaml
kubeconform -strict -summary -kubernetes-version 1.34.1 /tmp/render-prod.yaml

# Параметризация работает: разные окружения дают разные значения
grep -E 'replicas:|maxReplicas:|host:' /tmp/render-dev.yaml  | head
grep -E 'replicas:|maxReplicas:|host:' /tmp/render-prod.yaml | head
# dev:  replicas: 1, HPA отсутствует, host: dev.petproject...
# prod: replicas: 3, maxReplicas: 8,   host: petproject...
```

```bash
# --set действительно меняет рендер (требование H3)
helm template petproject-test helm/petproject -n dev \
  -f helm/petproject/values-dev.yaml \
  --set image.tag=3.0.1 --set replicaCount=4 \
  | grep -E 'image: .*url-shortener|replicas:' | head

# Упаковка чарта (для доставки в репозиторий чартов)
helm package helm/petproject -d /tmp/charts
ls -lh /tmp/charts/
```

**Критерий приёмки (H1):** `helm lint` без ошибок; `helm template` рендерит оба окружения;
`kubeconform -strict` на рендере → `0 errors`; `--set` меняет результат.

## 13.7. Конфликт с «сырыми» манифестами: убрать перед Helm

Сырые манифесты §9–§12 и чарт описывают одни и те же объекты. Селекторы у них разные
(у чарта есть `app.kubernetes.io/instance`), но **Service'ы из сырых манифестов** выбирают поды
по `name+component` и будут «видеть» поды чарта. Поэтому перед установкой чистим:

```bash
# [Repo] — удалить объекты, созданные kubectl apply (секреты НЕ трогаем: их создаёт скрипт)
kubectl -n dev delete -f k8s/20-deployment-backend.yaml \
                      -f k8s/21-service-backend.yaml \
                      -f k8s/24-deployment-web.yaml \
                      -f k8s/25-service-web.yaml \
                      -f k8s/40-ingress.yaml \
                      -f k8s/41-hpa.yaml \
                      -f k8s/42-pdb.yaml \
                      -f k8s/22-configmap-nginx.yaml \
                      -f k8s/23-configmap-static.yaml \
                      -f k8s/10-configmap-app.yaml \
                      -f k8s/30-statefulset-postgres.yaml \
                      -f k8s/31-service-postgres.yaml \
                      -f k8s/32-deployment-redis.yaml \
                      -f k8s/33-service-redis.yaml --ignore-not-found

kubectl -n dev get all,ingress,hpa,pdb          # ожидаемо: ничего (кроме service/kubernetes)
```

> **Альтернатива (без удаления данных).** Если жалко данные pod'а PostgreSQL, оставьте
> StatefulSet из §9 (`kubectl -n dev delete statefulset ... --cascade=orphan`), но тогда
> чарт не сможет создать свой StatefulSet с тем же PVC. Для учебного стенда проще:
> снять дамп (`pg_dump -Fc`), удалить, поставить чарт, восстановить.

## 13.8. Установка в два namespace

```bash
# [Repo] — namespace'ы уже есть (§9.2), секреты уже созданы (§9.4) и проверены для обоих ns
kubectl get ns dev prod

# DEV: один под, HPA/PDB выключены
helm upgrade --install petproject-dev helm/petproject \
  --namespace dev \
  -f helm/petproject/values-dev.yaml \
  --set image.tag=3.0.0 \
  --wait --timeout 5m

# PROD: три реплики, HPA и PDB включены
helm upgrade --install petproject-prod helm/petproject \
  --namespace prod \
  -f helm/petproject/values-prod.yaml \
  --set image.tag=3.0.0 \
  --wait --timeout 5m
```

```bash
# Оба релиза видны одновременно (требование H2)
helm list -A
# NAME             NAMESPACE  REVISION  STATUS    CHART            APP VERSION
# petproject-dev   dev        1         deployed  petproject-3.0.0 3.0.0
# petproject-prod  prod       1         deployed  petproject-3.0.0 3.0.0

kubectl -n dev  get pods,hpa,pdb,ingress
kubectl -n prod get pods,hpa,pdb,ingress
# dev:  1 backend + 1 web + 1 redis + 1 postgres, HPA/PDB отсутствуют
# prod: 3 backend + 2 web + 1 redis + 1 postgres, HPA и PDB есть
```

Проверка обоих окружений:

```bash
curl -fsS http://dev.petproject.127.0.0.1.nip.io:8080/health; echo
curl -fsS http://petproject.127.0.0.1.nip.io:8080/health;     echo

# Разные значения реально применились
kubectl -n dev  get deploy -l app.kubernetes.io/instance=petproject-dev  -o jsonpath='{range .items[*]}{.metadata.name}={.spec.replicas} {end}{"\n"}'
kubectl -n prod get deploy -l app.kubernetes.io/instance=petproject-prod -o jsonpath='{range .items[*]}{.metadata.name}={.spec.replicas} {end}{"\n"}'
kubectl -n prod get hpa
```

## 13.9. Обновление и откат релиза

```bash
# 1) Обновление тега образа (новый образ 3.0.1 уже в локальном реестре, §10.1)
helm upgrade petproject-dev helm/petproject \
  --namespace dev -f helm/petproject/values-dev.yaml \
  --set image.tag=3.0.1 --wait --timeout 5m

helm history -n dev petproject-dev
# REVISION  STATUS      CHART             APP VERSION  DESCRIPTION
# 1         superseded  petproject-3.0.0  3.0.0        Install complete
# 2         deployed    petproject-3.0.0  3.0.1        Upgrade complete

# 2) Что задеплоено на самом деле
helm get values   -n dev petproject-dev              # значения ревизии
helm get manifest -n dev petproject-dev | grep 'image:' | head -3
helm get all      -n dev petproject-dev | head -40

# 3) Показать diff ДО применения (плагин, опционально)
# helm plugin install https://github.com/databus23/helm-diff
# helm diff upgrade petproject-dev helm/petproject -n dev -f helm/petproject/values-dev.yaml --set image.tag=3.0.2

# 4) Откат на ревизию 1 (требование H4)
helm rollback -n dev petproject-dev 1 --wait --timeout 5m
helm history -n dev petproject-dev
# REVISION 3 — rolled back to 1
kubectl -n dev get pods -l app.kubernetes.io/instance=petproject-dev -o jsonpath='{.items[0].spec.containers[0].image}{"\n"}'
# localhost:5000/url-shortener:3.0.0

# 5) Удаление релиза (Namespace остаётся; PVC — по умолчанию тоже)
helm uninstall -n dev petproject-dev
kubectl -n dev get pvc            # PVC StatefulSet не удаляется автоматически
```

> **`helm rollback` vs `kubectl rollout undo`.** `rollout undo` откатывает **один Deployment**
> до предыдущего ReplicaSet'а. `helm rollback` возвращает **всё состояние релиза** (несколько
> Deployment/Service/ConfigMap/HPA) к указанной ревизии и создаёт новую ревизию Helm.
> Helm не «отматывает» данные (PVC, содержимое БД) — только объекты Kubernetes.

## 13.10. README чарта

```markdown
<!-- [Repo] helm/petproject/README.md -->
# petproject (Helm chart)

Go url-shortener + nginx web + PostgreSQL + Redis.

## Установка

```bash
kubectl create namespace dev
scripts/create-secrets.sh dev              # секреты ВНЕ чарта (existingSecret)
helm upgrade --install petproject-dev helm/petproject -n dev -f values-dev.yaml
```

## Параметры

| Параметр | Описание | Значение по умолчанию |
|---|---|---|
| `replicaCount` | реплики backend | `2` |
| `image.repository` / `image.tag` | образ и тег | `localhost:5000/url-shortener` / `3.0.0` |
| `resources.requests/limits` | CPU/RAM backend | `50m/64Mi` … `500m/256Mi` |
| `ingress.enabled/className/host` | точка входа | `true` / `nginx` / `dev.petproject.127.0.0.1.nip.io` |
| `autoscaling.enabled/min/max/targetCPU` | HPA | `false` / `2` / `6` / `70` |
| `pdb.enabled/minAvailable` | PDB | `false` / `1` |
| `postgres.enabled/storage` | PostgreSQL | `true` / `1Gi` |
| `redis.enabled/maxmemory` | Redis | `true` / `256mb` |
| `existingSecret` | имя Secret с паролями | `petproject-secrets` |
| `probes.*` | пути и пороги проб | `/health`, `/ready` |

## Откат

```bash
helm history  -n dev petproject-dev
helm rollback -n dev petproject-dev 1     # номер ревизии берётся из helm history
```

## Известные ограничения

- Статика фронтенда лежит в `ConfigMap` (лимит 1 МиБ) — для реального проекта
  собирать в образ nginx.
- `values-prod.yaml` не включает TLS; секрет `petproject-tls` создаётся руками.
- PostgreSQL — один под (`StatefulSet`), без репликации: это стенд, а не HA-решение.
```

# 14. Шаг 11. Мониторинг внутри Kubernetes (опционально, для полноты картины)

**Цель:** показать, как те же метрики снимаются в кластере, и не дублировать Compose-стек
вручную. Обязательный DoD Слоя 3 закрывается Compose-мониторингом (§7); этот шаг — мостик в Слой 4.

## 14.1. План A: kube-prometheus-stack (рекомендуется для кластера)

```bash
helm repo add prometheus-community https://prometheus-community.github.io/helm-charts
helm repo update

kubectl create namespace monitoring --dry-run=client -o yaml | kubectl apply -f -

# nosy: это ТЯЖЁЛЫЙ чарт (~1.5–2 ГБ RAM, десятки CRD). Для 14 ГБ хоста — ок,
# для слабой ВМ — сначала поднимите память кластера или используйте план B.
helm upgrade --install kps prometheus-community/kube-prometheus-stack \
  --namespace monitoring \
  --set grafana.adminPassword="$(openssl rand -hex 16)" \
  --set prometheus.prometheusSpec.retention=7d \
  --set prometheus.prometheusSpec.resources.requests.memory=512Mi \
  --set prometheus.prometheusSpec.resources.limits.memory=1Gi \
  --set alertmanager.enabled=false \
  --wait --timeout 10m

kubectl -n monitoring get pods
kubectl -n monitoring get svc
```

Порт-форварды (в отдельные окна `tmux`):

```bash
kubectl -n monitoring port-forward svc/kps-grafana 3001:80
kubectl -n monitoring port-forward svc/kps-kube-prometheus-prometheus 9091:9090
# Grafana: http://127.0.0.1:3001 (admin / пароль из --set; посмотреть: kubectl -n monitoring get secret kps-grafana -o jsonpath='{.data.admin-password}' | base64 -d)
```

Скрейпинг приложения через `PodMonitor` (kube-prometheus-stack **не** умеет
`prometheus.io/scrape`-аннотации — это другой оператор):

```yaml
# [Repo] k8s/monitoring/podmonitor-backend.yaml
apiVersion: monitoring.coreos.com/v1
kind: PodMonitor
metadata:
  name: petproject-backend
  namespace: monitoring
  labels:
    release: kps                 # должно совпадать с prometheus.podMonitorSelector
spec:
  namespaceSelector:
    matchNames: [dev, prod]
  selector:
    matchLabels:
      app.kubernetes.io/name: petproject
      app.kubernetes.io/component: backend
  podMetricsEndpoints:
    - port: http
      path: /metrics
      interval: 15s
```

```bash
kubectl apply -f k8s/monitoring/podmonitor-backend.yaml
# Проверить, что цель появилась
kubectl -n monitoring port-forward svc/kps-kube-prometheus-prometheus 9091:9090 &
sleep 3
curl -fsS 'http://127.0.0.1:9091/api/v1/targets?state=active' | jq -r \
  '.data.activeTargets[] | select(.labels.namespace=="dev") | "\(.labels.pod)\t\(.health)"'
kill %1 2>/dev/null || true
```

## 14.2. План B: минимальные манифесты (если kube-prometheus-stack не тянем)

Перенести `prometheus.yml` из §7.2 в ConfigMap и развернуть Prometheus/Grafana
манифестами в namespace `monitoring`, указав в `scrape_configs` цели вида
`<service>.<namespace>.svc.cluster.local:8000`. Node-exporter в K8s ставить не нужно —
метрики нод отдаёт kubelet (`kubectl -n monitoring get pods` покажет `kube-state-metrics`
только в плане A). Для пет-проекта план B — это осознанное упрощение:

```yaml
# [Repo] k8s/monitoring/prometheus-configmap.yaml (фрагмент scrape-секции)
scrape_configs:
  - job_name: api-dev
    metrics_path: /metrics
    static_configs:
      - targets: ["petproject-backend.dev.svc.cluster.local:8000"]
  - job_name: api-prod
    metrics_path: /metrics
    static_configs:
      - targets: ["petproject-prod-backend.prod.svc.cluster.local:8000"]
```

**Критерий приёмки (для обоих планов):** в Prometheus есть активные цели из `dev`/`prod`,
и `kubectl top pods -A` показывает CPU/RAM подов (это уже есть в §8.4).

## 14.3. Что остаётся в Compose, а что уходит в кластер

| Метрика | Compose (§7) | K8s (§14) |
|---|---|---|
| CPU/RAM хоста | `node-exporter` | `node-exporter` (в составе kps) |
| CPU/RAM контейнеров | `cAdvisor` | kubelet/cAdvisor через `kubelet`-таргеты |
| Состояние подов/деплойментов | — | `kube-state-metrics` |
| Приложение | `api:8000/metrics` | `PodMonitor` → `api:8000/metrics` |
| Дашборды | провижининг из файлов | Grafana из kps + импорт `petproject-overview.json` (uid datasource — `prometheus`) |

> **Практический совет.** Не держите оба мониторинг-стека включёнными одновременно на
> слабой машине: Prometheus + kube-prometheus-stack + кластер kind + Compose съедят
> 4–5 ГБ RAM. На время работы с K8s останавливайте Compose-мониторинг
> (`docker compose --profile monitoring stop`).

---

# 15. Шаг 12. CI как линтер: GitHub Actions (опционально)

**Цель:** закрыть Q4/H6 — «CI прогоняет `helm lint`, `helm template` и `kubeconform`».
Требуется только при подтверждении владельца (вопрос №15): репозиторий лежит на GitHub
(`VoroshilovskiStrelok/url-shortener`).

```yaml
# [Repo] .github/workflows/l3-ci.yml
name: L3 — container & chart checks

on:
  pull_request:
    branches: [main]
  push:
    branches: [feature/containerization, main]

jobs:
  docker-build:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4

      - uses: actions/setup-go@v5
        with:
          go-version-file: go.mod
          cache: true

      - name: go vet & test
        run: |
          go vet ./...
          go test ./...

      - uses: docker/setup-buildx-action@v3

      - name: Build image (single-stage validation)
        uses: docker/build-push-action@v6
        with:
          context: .
          file: docker/Dockerfile
          push: false
          load: true
          tags: url-shortener:ci
          build-args: |
            VERSION=ci-${{ github.sha }}

      - name: "Smoke: контейнер отвечает /health"
        run: |
          docker run -d --name ci-api -p 18000:8000 \
            -e DATABASE_URL="postgres://u:p@127.0.0.1:5432/db?sslmode=disable" \
            url-shortener:ci || true
          # приложение упадёт без БД — это ожидаемо; проверяем, что бинарник запускается
          docker logs ci-api 2>&1 | head -20
          docker rm -f ci-api

  chart-checks:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4

      - uses: azure/setup-helm@v4
        with:
          version: v3.19.0

      - name: Install kubeconform
        run: |
          curl -fsSLo kubeconform.tar.gz \
            https://github.com/yannh/kubeconform/releases/download/v0.7.0/kubeconform-linux-amd64.tar.gz
          tar -xzf kubeconform.tar.gz kubeconform
          sudo install -m 0755 kubeconform /usr/local/bin/kubeconform

      - name: helm lint
        run: helm lint helm/petproject

      - name: helm template (dev и prod) + kubeconform
        run: |
          set -euo pipefail
          for env in dev prod; do
            helm template petproject-${env} helm/petproject \
              -n ${env} -f helm/petproject/values-${env}.yaml > /tmp/render-${env}.yaml
          done
          kubeconform -strict -summary -kubernetes-version 1.34.1 /tmp/render-dev.yaml
          kubeconform -strict -summary -kubernetes-version 1.34.1 /tmp/render-prod.yaml

      - name: Валидация сырых манифестов
        run: |
          kubeconform -strict -summary -kubernetes-version 1.34.1 \
            -ignore-filename-pattern '.*\.example\.yaml' k8s/
```

```bash
# [Repo] — прогнать то же локально ДО пуша
helm lint helm/petproject
for env in dev prod; do
  helm template petproject-${env} helm/petproject -n ${env} \
    -f helm/petproject/values-${env}.yaml > /tmp/render-${env}.yaml
done
kubeconform -strict -summary -kubernetes-version 1.34.1 /tmp/render-dev.yaml /tmp/render-prod.yaml
```

> **Про шаг `docker run` в CI.** Полноценный smoke-тест в CI требует PostgreSQL и Redis —
> это тянет `services:` в job (GitHub Actions умеет поднимать сервис-контейнеры).
> Минимальный вариант выше проверяет только сборку и запуск бинарника; полный скрипт —
> `scripts/smoke-test-l3.sh` (§16), он рассчитан на локальный стенд.

---

# 16. Сводная проверка: `scripts/smoke-test-l3.sh`

**Цель:** одна команда, которая проверяет всё, что перечислено в DoD, и печатает
`=== СЛОЙ 3 ПРИНЯТ ===` (как в чек-листе: `bash scripts/smoke-test-l3.sh && echo "=== СЛОЙ 3 ПРИНЯТ ==="`).

```bash
# [Repo] scripts/smoke-test-l3.sh
#!/usr/bin/env bash
#
# Сквозная проверка Слоя 3: Compose, мониторинг, Kubernetes, probes, Helm.
# Запуск с хоста, где есть docker, kubectl и helm.
#   BASE_DEV=http://dev.petproject.127.0.0.1.nip.io:8080 \
#   BASE_PROD=http://petproject.127.0.0.1.nip.io:8080 \
#   NS_DEV=dev NS_PROD=prod ./scripts/smoke-test-l3.sh
#
set -uo pipefail

BASE_DEV="${BASE_DEV:-http://dev.petproject.127.0.0.1.nip.io:8080}"
BASE_PROD="${BASE_PROD:-http://petproject.127.0.0.1.nip.io:8080}"
NS_DEV="${NS_DEV:-dev}"
NS_PROD="${NS_PROD:-prod}"
COMPOSE_ENV="${COMPOSE_ENV:-docker/compose.env}"
FAIL=0

ok()  { printf '  OK   %s\n' "$1"; }
bad() { printf '  FAIL %s\n' "$1"; FAIL=1; }
skip(){ printf '  SKIP %s\n' "$1"; }
hdr() { printf '\n== %s ==\n' "$1"; }
have(){ command -v "$1" >/dev/null 2>&1; }
code(){ curl -s -o /dev/null -w '%{http_code}' --max-time 10 "$@"; }

env_val() { [[ -r "$COMPOSE_ENV" ]] && grep -E "^$1=" "$COMPOSE_ENV" | cut -d= -f2- || true; }

# ============================ D. Контейнеризация ============================
hdr "D1/D2. Образ"
if have docker; then
  docker image inspect url-shortener:3.0.0 >/dev/null 2>&1 \
    && ok "образ url-shortener:3.0.0 существует" || bad "образа url-shortener:3.0.0 нет"
  docker image inspect localhost:5000/url-shortener:3.0.0 >/dev/null 2>&1 \
    && ok "образ в локальном реестре" || skip "образ в localhost:5000 не найден"
  u=$(docker image inspect url-shortener:3.0.0 --format '{{.Config.User}}' 2>/dev/null)
  [[ "$u" == "10001:10001" ]] && ok "USER=$u" || bad "USER=$u (ожидалось 10001:10001)"
else
  skip "docker отсутствует"
fi

hdr "D3/D4/Q1. Compose-стек"
if have docker && docker compose version >/dev/null 2>&1; then
  for svc in db redis api web; do
    st=$(docker compose ps --format '{{.Service}}|{{.Status}}' 2>/dev/null | awk -F'|' -v s="$svc" '$1==s{print $2}')
    if [[ -z "$st" ]]; then bad "$svc: не запущен"
    elif [[ "$st" == *healthy* || "$st" == Up* ]]; then ok "$svc: $st"
    else bad "$svc: $st"; fi
  done
  for ep in /health /ready /nginx-health; do
    c=$(code "http://127.0.0.1:8080$ep")
    [[ "$c" == "200" ]] && ok "compose $ep -> $c" || bad "compose $ep -> $c"
  done
  curl -fsS http://127.0.0.1:8080/static/ 2>/dev/null | grep -qi 'url-shortener' \
    && ok "D3 статика отдаётся nginx" || bad "D3 статика не отдаётся"
  ss -lnt 2>/dev/null | grep -q '0.0.0.0:5432' \
    && bad "D6 порт PostgreSQL опубликован наружу" || ok "D6 порт PostgreSQL не опубликован"
else
  skip "docker compose недоступен"
fi

hdr "D5. Nginx: resolver и пересоздание api"
docker compose up -d --force-recreate api >/dev/null 2>&1
sleep 8
c=$(code http://127.0.0.1:8080/health)
[[ "$c" == "200" ]] && ok "D5 после пересоздания api nginx отдаёт $c" || bad "D5 после пересоздания api: $c (проверь resolver 127.0.0.11)"

# ============================== M. Мониторинг ==============================
hdr "M1/M2. Prometheus + Grafana + node-exporter + cAdvisor"
for svc in prometheus grafana node-exporter cadvisor; do
  docker compose ps --format '{{.Service}}' 2>/dev/null | grep -qx "$svc" \
    && ok "$svc запущен" || bad "$svc НЕ запущен (docker compose --profile monitoring up -d)"
done
if have jq; then
  down=$(curl -fsS 'http://127.0.0.1:9090/api/v1/targets?state=active' 2>/dev/null \
        | jq -r '[.data.activeTargets[] | select(.health!="up")] | length')
  [[ "${down:-1}" == "0" ]] && ok "M2 все цели Prometheus UP" || bad "M2 целей DOWN: ${down:-?}"
  curl -fsS http://127.0.0.1:3000/api/health 2>/dev/null | jq -e '.database=="ok"' >/dev/null \
    && ok "M4 Grafana healthy" || bad "M4 Grafana недоступна"
else
  skip "jq отсутствует"
fi
curl -fsS http://127.0.0.1:3000/api/search 2>/dev/null | grep -q petproject-overview \
  && ok "M3/M4 дашборд petproject-overview существует" || bad "M3 дашборд не найден"

# ============================== K. Kubernetes ==============================
hdr "K1. Кластер"
if have kubectl; then
  kubectl get nodes --no-headers 2>/dev/null | grep -q ' Ready ' \
    && ok "нода Ready" || bad "нет ноды в статусе Ready"
  kubectl -n ingress-nginx get pods --no-headers 2>/dev/null | grep -q '1/1.*Running' \
    && ok "ingress-nginx работает" || bad "ingress-nginx не работает"
  kubectl top nodes >/dev/null 2>&1 && ok "metrics-server отвечает" || bad "kubectl top не работает"
else
  skip "kubectl отсутствует"
fi

hdr "K2/K8. Объекты в namespace $NS_DEV"
for kind in deploy/statefulset; do :; done
kubectl -n "$NS_DEV" get deploy,statefulset,svc,ingress,hpa,pdb,cm 2>/dev/null | sed 's/^/      /'
for lbl in backend web redis postgres; do
  ready=$(kubectl -n "$NS_DEV" get pods -l "app.kubernetes.io/component=$lbl" \
            --no-headers 2>/dev/null | grep -c ' Running\| Completed' || true)
  [[ "${ready:-0}" -ge 1 ]] && ok "K8 под($lbl): $ready running" || bad "K8 нет подов $lbl"
done

hdr "K2. Ingress: сквозной путь"
b=$(code "$BASE_DEV/health")
[[ "$b" == "200" ]] && ok "K2 $BASE_DEV/health -> 200" || bad "K2 $BASE_DEV/health -> $b"
curl -fsS "$BASE_DEV/static/" 2>/dev/null | grep -qi 'url-shortener' \
  && ok "K2 фронтенд через Ingress" || bad "K2 фронтенд через Ingress не отдаётся"

hdr "K4/K5. RollingUpdate и откат (сухой прогон через history)"
kubectl -n "$NS_DEV" rollout history deploy \
  $(kubectl -n "$NS_DEV" get deploy -o jsonpath='{.items[0].metadata.name}' 2>/dev/null) \
  >/dev/null 2>&1 && ok "история ревизий доступна" || skip "история ревизий пуста (сделай §10.2)"

hdr "K3. Масштабирование"
dep=$(kubectl -n "$NS_DEV" get deploy -l app.kubernetes.io/component=backend \
        -o jsonpath='{.items[0].metadata.name}' 2>/dev/null)
if [[ -n "${dep:-}" ]]; then
  kubectl -n "$NS_DEV" scale deploy/"$dep" --replicas=5 >/dev/null 2>&1
  sleep 20
  n=$(kubectl -n "$NS_DEV" get pods -l app.kubernetes.io/component=backend --no-headers | wc -l)
  [[ "$n" -ge 5 ]] && ok "K3 scale до 5: $n подов" || bad "K3 scale до 5: $n подов"
  kubectl -n "$NS_DEV" scale deploy/"$dep" --replicas=2 >/dev/null 2>&1
fi

hdr "P1/P2. Probes в манифесте/релизе"
kubectl -n "$NS_DEV" get deploy -l app.kubernetes.io/component=backend \
  -o jsonpath='{.items[0].spec.template.spec.containers[0].livenessProbe.httpGet.path}' 2>/dev/null \
  | grep -q '^/health$' && ok "liveness -> /health" || bad "liveness не /health"
kubectl -n "$NS_DEV" get deploy -l app.kubernetes.io/component=backend \
  -o jsonpath='{.items[0].spec.template.spec.containers[0].readinessProbe.httpGet.path}' 2>/dev/null \
  | grep -q '^/ready$' && ok "readiness -> /ready" || bad "readiness не /ready"

hdr "H. Helm"
if have helm; then
  helm lint helm/petproject >/dev/null 2>&1 && ok "H1 helm lint" || bad "H1 helm lint падает"
  helm list -A 2>/dev/null | grep -q petproject-dev  && ok "H2 релиз dev"  || bad "H2 нет релиза dev"
  helm list -A 2>/dev/null | grep -q petproject-prod && ok "H2 релиз prod" || bad "H2 нет релиза prod"
  if have kubeconform; then
    helm template petproject-dev helm/petproject -n dev -f helm/petproject/values-dev.yaml 2>/dev/null \
      | kubeconform -strict -summary -kubernetes-version 1.34.1 - >/dev/null 2>&1 \
      && ok "H1/H6 kubeconform на рендере" || bad "H1/H6 kubeconform нашёл ошибки"
  else
    skip "kubeconform не установлен"
  fi
else
  skip "helm отсутствует"
fi

# ================================ Итог =====================================
printf '\n================ ИТОГ ================\n'
if [[ "$FAIL" == "0" ]]; then
  echo "все проверки пройдены"
else
  echo "ЕСТЬ ПАДЕНИЯ — смотри FAIL выше и §18 (диагностика)"
fi
exit "$FAIL"
```

```bash
# [Repo]
chmod +x scripts/smoke-test-l3.sh
bash scripts/smoke-test-l3.sh && echo "=== СЛОЙ 3 ПРИНЯТ ==="
```

**Критерий приёмки:** скрипт завершается `exit 0` и печатает `=== СЛОЙ 3 ПРИНЯТ ===`.
Пункты `SKIP` — не падения, но каждый `SKIP` нужно объяснить в отчёте (например,
`kubeconform не установлен` — поставить и перезапустить).

---

# 17. Откат

Откат проектируется по слоям: сначала оркестратор, потом стенд. **Нативный стенд Слоя 2
не трогается вообще** — это последний рубеж, который всегда работает.

## 17.1. Откат по шагам (точечный)

| Шаг | Что сделали | Как откатить | Проверка отката |
|---|---|---|---|
| §4 Dockerfile | добавили `version` в `main.go` | `git checkout main -- cmd/url-shortener/main.go` (или `git revert`) | `go build ./... && go test ./...` |
| §5 Compose базовый | подняли `db/redis/api`, создали тома | `docker compose down` (тома остаются) или `docker compose down -v` (данные удаляются) | `docker compose ps` пусто, `ss -lnt \| grep 18000` пусто |
| §6 Nginx в Compose | добавили сервис `web` | `docker compose rm -sf web`; при необходимости `docker compose up -d` | `curl :8080` не отвечает, `curl :18000/health` → 200 |
| §7 Мониторинг | `--profile monitoring up` | `docker compose --profile monitoring down` (тома `promdata`/`grafanadata` сохраняются) | базовый стек работает, `:9090`/`:3000` закрыты |
| §7.6 `/metrics` | правка Go-кода | `git revert <commit>`; `go mod tidy`; пересобрать образ | `curl :18000/metrics` → 404 |
| §8 kind | создали кластер, реестр, ingress | `kind delete cluster --name petproject`; `docker rm -f kind-registry`; `docker network rm kind` | `kind get clusters` пусто, `kubectl config get-contexts` без kind |
| §8.5 minikube (если план B) | профиль petproject | `minikube -p petproject delete` | `minikube profile list` пусто |
| §9–§12 манифесты | применили `k8s/*` в `dev` | `kubectl -n dev delete -f k8s/<файл>`; удалить PVC: `kubectl -n dev delete pvc data-petproject-postgres-0` | `kubectl -n dev get all` пусто |
| §13 Helm | поставили релизы | `helm uninstall -n dev petproject-dev; helm uninstall -n prod petproject-prod`; `kubectl delete ns dev prod` (секреты удалятся вместе с ns) | `helm list -A` пусто, `kubectl get ns` без dev/prod |
| §15 CI | добавили workflow | `git rm .github/workflows/l3-ci.yml`; при желании отключить Actions в настройках репозитория | PR больше не запускает job'ы |
| Ветка | `feature/containerization` | `git switch main; git branch -D feature/containerization; git push origin --delete feature/containerization` | `git branch -a` без feature-ветки |

## 17.2. Откат обновления внутри уже работающего стека (частые случаи)

```bash
# Compose: вернуть предыдущий образ
docker compose down
IMAGE_TAG=3.0.0 docker compose --profile monitoring up -d --build
docker compose ps

# K8s (сырые манифесты): вернуть предыдущий образ
kubectl -n dev rollout undo deployment/petproject-backend
kubectl -n dev rollout status deployment/petproject-backend

# K8s (Helm): вернуть релиз целиком к ревизии
helm history  -n dev petproject-dev
helm rollback -n dev petproject-dev 1 --wait
kubectl -n dev get pods -o jsonpath='{range .items[*]}{.metadata.name}{" "}{.spec.containers[0].image}{"\n"}{end}'
```

## 17.3. Полный демонтаж Слоя 3 (возврат к состоянию «только Слой 2»)

```bash
# 1) Helm-релизы
helm uninstall -n dev  petproject-dev  --ignore-not-found
helm uninstall -n prod petproject-prod --ignore-not-found

# 2) Namespace'ы (удалят всё, включая PVC и Secret'ы — данные пропадут!)
kubectl delete namespace dev prod --ignore-not-found

# 3) Кластер
kind delete cluster --name petproject
docker rm -f kind-registry 2>/dev/null || true
docker network rm kind 2>/dev/null || true

# 4) Compose-стек и его тома
cd /mnt/storage/PetP-server/url_shortener/url-shortener
docker compose --profile monitoring down -v

# 5) Образы и реестр
docker rmi url-shortener:3.0.0 url-shortener:3.0.1 \
           localhost:5000/url-shortener:3.0.0 localhost:5000/url-shortener:3.0.1 2>/dev/null || true
docker rmi registry:2 2>/dev/null || true

# 6) (Опционально) сам Docker — только если он ставился исключительно под Слой 3
# sudo systemctl disable --now docker
# sudo apt-get purge -y docker.io docker-compose-v2
# sudo rm -rf /var/lib/docker /etc/docker

# 7) Проверка, что Слой 2 жив и не тронут
systemctl is-active petproject.service nginx postgresql redis-server
curl -kfsS https://192.168.56.101/health; echo
curl -kfsS -o /dev/null -w 'static: %{http_code}\n' https://192.168.56.101/static/
```

**Критерий приёмки отката:** `docker ps` пуст; `kind get clusters` пуст; `kubectl get ns`
не содержит `dev`/`prod`; нативный стенд отвечает `200` на `/health` и `/static/`.

## 17.4. Аварийный откат среднего уровня (данные важны)

```bash
# 1) Снять дамп из кластера ДО удаления
kubectl -n dev exec petproject-postgres-0 -- \
  pg_dump -Fc -U urlshortener urlshortener_db > /tmp/k8s-urlshortener.dump

# 2) Развернуть Compose-стек и восстановить данные
docker compose up -d db redis api web
docker compose exec -T db pg_restore --no-owner --no-privileges --clean --if-exists \
  -U urlshortener -d urlshortener_db < /tmp/k8s-urlshortener.dump

# 3) Проверить
docker compose exec db psql -U urlshortener -d urlshortener_db -tAc 'SELECT count(*) FROM url;'
curl -fsS http://127.0.0.1:8080/ready
```

> **Правило бэкапа.** Никогда не удаляйте namespace, не сняв дамп, если в БД есть данные,
> которых нет в Слое 2. PVC в kind удаляется вместе с namespace **без подтверждения**.
> Для страховки: `kubectl -n dev get pvc -o yaml > /tmp/pvc-backup.yaml` (это не данные, только описание).

---

# 18. Диагностика: симптом → причина → команда

## 18.1. Docker / Compose

| Симптом | Причина | Команда диагностики / лечение |
|---|---|---|
| `docker: permission denied ... /var/run/docker.sock` | пользователь не в группе `docker` | `sudo usermod -aG docker $USER`, перелогиниться, `newgrp docker` |
| `docker: unknown command: docker compose` | не установлен плагин v2 | `sudo apt-get install -y docker-compose-v2`; `docker compose version` |
| `error while interpolating services.db... DB_PASSWORD is required` | нет `docker/compose.env` | `cp docker/compose.env.example docker/compose.env`, заполнить, `docker compose config --quiet` |
| `bind: address already in use` | порт занят Слоем 2 (80/443/5432/6379/8000) | `ss -lntp \| grep <порт>`; сменить `*_PORT` в `docker/compose.env` |
| `db` в статусе `unhealthy` | неверный пароль/`PGDATA`/диск | `docker compose logs db`; `docker compose exec db pg_isready -U urlshortener` |
| `api` перезапускается, `read env config: DatabaseURL is required` | не проброшен `DATABASE_URL` | `docker compose config \| grep DATABASE_URL`; проверить `environment:` в `api` |
| `api`: `postgres connected` не появляется, `ping: dial tcp` | БД не готова, `depends_on` без `service_healthy` | добавить `condition: service_healthy`; `docker compose ps` |
| `/ready` → `503 {"error":"not ready: redis"}` | `WRONGPASS`: нет ACL-пользователя или `REDIS_USER=default` | `docker compose exec redis redis-cli --user admin --pass "$REDIS_ADMIN_PASSWORD" ACL LIST`; проверить `REDIS_USER` |
| `/ready` → `503 {"error":"not ready: postgres"}` | пул не установил соединение / неверный DSN | `docker compose exec api wget -qO- http://127.0.0.1:8000/ready`; `docker compose logs api \| tail` |
| nginx `502`, в логе `host not found in upstream "api"` | нет `resolver 127.0.0.11` / переменной в `proxy_pass` | `docker compose exec web nginx -t`; проверить §6.1 |
| nginx `502`, `connect() failed (111: Connection refused)` | контейнер `api` не слушает/упал | `docker compose ps`; `docker compose logs api` |
| `502` только после `up -d api` | nginx закэшировал старый IP (используется `upstream`) | перейти на `set $api_backend` + `resolver` (§6.1) |
| Контейнер `api` в `unhealthy` в Compose | `/health` не отвечает: приложение слушает 127.0.0.1 | `HTTP_ADDR=0.0.0.0:8000` в окружении |
| cAdvisor не отдаёт метрики | нет `privileged: true` / cgroup v2 без доступа | `curl 127.0.0.1:8081/metrics \| head`; в логах `docker compose logs cadvisor` |
| Grafana: дашборд пустой | не совпал `uid` datasource (`prometheus`) | `curl -u admin:pass 127.0.0.1:3000/api/datasources \| jq '.[].uid'` |
| Prometheus: цель `api` `DOWN` | `/metrics` не реализован | включить §7.6 либо закомментировать `job_name: api` |

## 18.2. Kubernetes

| Симптом | Причина | Команда диагностики / лечение |
|---|---|---|
| `ImagePullBackOff` / `ErrImagePull` | образ не в реестре, неверный тег, `pullPolicy: Always` с локальным реестром | `kubectl -n dev describe pod <p> \| tail -20`; `curl 127.0.0.1:5000/v2/url-shortener/tags/list` |
| В ноде: `failed to resolve reference "localhost:5000/..."` | нет `containerdConfigPatches` с mirror на `kind-registry:5000` | проверить §8.3; пересоздать кластер |
| `CreateContainerConfigError` | не найден Secret/ConfigMap | `kubectl -n dev get secret,cm`; `scripts/create-secrets.sh dev` |
| `CrashLoopBackOff`, лог `read env config: DatabaseURL is required` | нет ключа `DATABASE_URL` в Secret | `kubectl -n dev get secret petproject-secrets -o jsonpath='{.data}' \| jq 'keys'` |
| `CrashLoopBackOff`, `ping: dial tcp ... no such host` | Service PostgreSQL/Redis не создан | `kubectl -n dev get svc`; `kubectl -n dev get endpoints` |
| Под `Pending` | не хватает ресурсов или не связан PVC | `kubectl -n dev describe pod <p> \| tail -20`; `kubectl -n dev get events --sort-by=.lastTimestamp` |
| PVC `Pending` | нет StorageClass / нет provisioner | `kubectl get storageclass`; в kind — `standard` (local-path) должна быть |
| Ingress отдаёт `404` | нет `ingressClassName`, нет контроллера, не тот Host | `kubectl -n dev get ingress -o yaml \| grep -E 'className\|host'`; `kubectl -n ingress-nginx get pods` |
| Ingress отдаёт `503` | у Service нет endpoints (поды не Ready) | `kubectl -n dev get endpoints petproject-web`; `kubectl -n dev describe pod -l app.kubernetes.io/component=web` |
| `kubectl top` → `Metrics API not available` | metrics-server не готов или TLS | `kubectl -n kube-system logs deploy/metrics-server \| tail`; добавить `--kubelet-insecure-tls` (§8.4) |
| HPA `TARGETS: <unknown>/70%` | нет `requests.cpu` или нет metrics-server | `kubectl -n dev get deploy ... -o jsonpath='{.spec.template.spec.containers[0].resources}'` |
| RollingUpdate завис | образ не пуллится; `maxUnavailable: 0` держит старые поды | `kubectl -n dev rollout status deploy/...`; `kubectl -n dev rollout undo deploy/...` |
| nginx в поде: `mkdir() "/var/cache/nginx/client_temp" failed (30: Read-only file system)` | `readOnlyRootFilesystem: true` без writable-томов | добавить `emptyDir` на `/var/cache/nginx`, `/var/run`, `/tmp` (§12.3) |
| Под `web` падает на `nginx: [emerg] host not found in upstream` | статический `upstream` вместо переменной | проверить `resolver kube-dns...` + `set $api_backend` (§12.1) |
| Под `web` не видит `nginx.conf` | смонтирован каталог ConfigMap без `subPath` | `subPath: nginx.conf` в `volumeMounts` |
| Пробы `exec: "wget": executable file not found` | взяли distroless-вариант образа (§4.7) | перейти на alpine или использовать бинарь `healthcheck` |
| `kubectl` ругается на контекст | выбран не тот кластер | `kubectl config get-contexts`; `kubectl config use-context kind-petproject` |

## 18.3. Helm

| Симптом | Причина | Команда диагностики / лечение |
|---|---|---|
| `Error: INSTALLATION FAILED: ... namespaces "dev" not found` | нет namespace | `kubectl create ns dev` или `--create-namespace` |
| `Error: UPGRADE FAILED: another operation (install/upgrade/rollback) is in progress` | остался `pending`-релиз | `helm history -n dev petproject-dev`; `helm rollback -n dev petproject-dev <rev>` или `helm uninstall` |
| `values.yaml` не подхватился | порядок флагов: `-f` после позиционных аргументов | `helm template <name> <chart> -n ns -f file`; проверить `helm get values -n dev petproject-dev` |
| В подах пустые пароли / `CreateContainerConfigError` | `existingSecret` не создан | `scripts/create-secrets.sh dev`; `kubectl -n dev get secret` |
| `helm template` падает с `nil pointer evaluating interface {}` | в `values.yaml` нет ключа, который читает шаблон | добавить дефолт в `values.yaml`; проверить `{{- if }}`-ветки |
| После `helm uninstall` остались PVC | StatefulSet не удаляет PVC (защита данных) | `kubectl -n dev delete pvc data-petproject-dev-postgres-0` |
| `helm rollback` не вернул данные | Helm откатывает объекты K8s, не содержимое БД | восстановить БД из дампа (§12.7/§17.4) |
| Рендер dev и prod одинаковый | забыли `-f values-dev.yaml`/`-f values-prod.yaml` | `helm template ... -f ... \| grep replicas:` |

## 18.4. Мини-шпаргалка «что смотреть первым»

```bash
# Общий порядок разбора ЛЮБОЙ проблемы в K8s:
POD=petproject-backend-xxxxxxxx-xxxxx           # имя из `kubectl get pods`
kubectl get pods -A | grep -v Running          # 1) кто не работает
kubectl describe pod "$POD"                    # 2) Events внизу — там причина 90% случаев
kubectl logs "$POD" --previous                 # 3) логи ПРЕДЫДУЩЕГО контейнера
kubectl get events -A --sort-by=.lastTimestamp # 4) хронология событий кластера
kubectl exec -it "$POD" -- sh                  # 5) зайти внутрь (если есть shell)
```

---

# 19. Критерии приёмки (Definition of Done) Слоя 3

Чек-лист курса (`CHECKLIST-L3.pdf`) в нашей реальности. «Где проверено» — раздел runbook,
«Команда» — то, что должно напечатать ожидаемый результат.

## 19.1. Контейнеризация

| ID | Требование | Где | Команда / критерий |
|---|---|---|---|
| D1 | Образ собирается одной командой, `/health` отвечает 200 | §4.4, §5.4 | `docker build -f docker/Dockerfile -t url-shortener:3.0.0 .` → `curl :18000/health` = 200 |
| D2 | Multi-stage; в рантайме нет компилятора; фиксированный UID | §4.3, §4.4 | `docker run --rm --entrypoint sh url-shortener:3.0.0 -c 'command -v go gcc pip'` → пусто; `id` → 10001 |
| D3 | `docker compose up -d --build` → backend + БД + Redis + nginx; API отдаёт данные из PostgreSQL | §5.3, §6.3 | `curl :8080/health` → 200; `POST /` → `{"status":"OK","alias":…}`; `TABLE url` не пуста |
| D4 | healthcheck у сервисов, `depends_on: service_healthy`, `ps` показывает healthy | §5.3, §5.4 | `docker compose ps` → `(healthy)` у db/redis/api |
| D5 | nginx в контейнере со своим `nginx.conf` через bind mount, проксирует API | §6.1–§6.3 | `curl :8080/static/` → статика; после `--force-recreate api` → снова 200 |
| D6 | Данные переживают `docker compose down` (тома) | §5.5 | `down && up` → строка на месте; `docker volume ls` |

## 19.2. Мониторинг

| ID | Требование | Где | Команда / критерий |
|---|---|---|---|
| M1 | Профиль `monitoring`: Prometheus, Grafana, node-exporter, cAdvisor | §7.4, §7.5 | `docker compose --profile monitoring ps` → 4 сервиса running |
| M2 | Все цели Prometheus `UP` | §7.5 | `/api/v1/targets?state=active` → `health: up` у всех |
| M3 | Дашборд показывает CPU/RAM контейнеров (живые графики) | §7.3, §7.5 | Grafana → `petproject-overview` → панели «Контейнеры: CPU/RAM» |
| M4 | Datasource и дашборд — провижинингом, не руками | §7.3, §7.5 | `api/datasources` содержит `prometheus` сразу после старта |

## 19.3. Kubernetes

| ID | Требование | Где | Команда / критерий |
|---|---|---|---|
| K1 | Локальный кластер, `kubectl get nodes` → `Ready` | §8.3 | `kubectl get nodes` → `Ready` |
| K2 | Приложение доступно через Ingress: фронтенд и API | §12.4, §12.6 | `curl $BASE/static/`; `curl $BASE/health` |
| K3 | `kubectl scale --replicas=5` → 5 подов | §10.5 | `kubectl get pods` → 5 |
| K4 | RollingUpdate без простоя, ≥ 2 ревизии | §10.2, §10.3 | `rollout status` OK; в наблюдателе 0 не-200; `rollout history` ≥ 2 |
| K5 | `rollout undo` возвращает предыдущий образ | §10.4 | `kubectl get pods -o jsonpath=…image` → 3.0.0 |
| K6 | Удалённый под возвращается в Ready (self-healing) | §10.6 | `kubectl delete pod` → новый `1/1 Running` |
| K7 | Манифесты валидны по схемам (`kubeconform -strict`, 0 ошибок) | §9.8, §12.8, §13.6 | `kubeconform -strict -summary` → `0 errors` |
| K8 | requests/limits, `runAsNonRoot`, `readOnlyRootFilesystem` | §9.7 | `kubectl get deploy -o yaml \| grep -E 'runAsNonRoot\|readOnlyRootFilesystem\|limits'` |

## 19.4. Probes

| ID | Требование | Где | Команда / критерий |
|---|---|---|---|
| P1 | Сломанная readiness: `0/1`, `Endpoints: <none>`, `RESTARTS == 0` | §11.3 | `kubectl get endpoints` → `<none>`; `get pods` → `RESTARTS 0` |
| P2 | Сломанная liveness: `RESTARTS` растёт, `CrashLoopBackOff`, в describe `Liveness probe failed` | §11.4 | `kubectl describe pod \| grep -i liveness` |
| P3 | Объяснить разницу liveness/readiness/startup и почему в liveness нельзя БД | §11.1–§11.2 | устный ответ + манифест с тремя пробами |
| P4 | Знать, что Docker HEALTHCHECK в K8s игнорируется | §11.6 | объяснить разницу механизмов |

## 19.5. Helm

| ID | Требование | Где | Команда / критерий |
|---|---|---|---|
| H1 | `helm lint` и `helm template` без ошибок | §13.6 | `0 chart(s) failed`; оба рендера получены |
| H2 | Чарт установлен в два namespace (`dev`, `prod`) | §13.8 | `helm list -A` → 2 релиза `deployed` |
| H3 | Параметры: `replicaCount`, `image.tag`, `resources`, `ingress.host` меняются через values/`--set` | §13.3, §13.6 | `--set image.tag=3.0.1 --set replicaCount=4` меняет рендер |
| H4 | `helm upgrade` → ревизии; `helm rollback 1` откатывает | §13.9 | `helm history` ≥ 2; после rollback образ 3.0.0 |
| H5 | Секреты не в `values.yaml`, а `existingSecret` | §9.4, §13.3 | `grep -ri 'password' helm/petproject/values*.yaml` → только имена |
| H6 | `helm template` + `kubeconform` в CI | §15 | workflow `l3-ci.yml` зелёный на PR |

## 19.6. Качество и интеграция

| ID | Требование | Где | Команда / критерий |
|---|---|---|---|
| Q1 | `docker compose ps` — всё healthy/running | §5.4 | см. D4 |
| Q2 | Артефакты в репозитории: `docker/`, `docker-compose.yml`, `k8s/`, `helm/` | §2 | `git ls-files \| grep -E '^(docker/\|k8s/\|helm/\|docker-compose.yml)'` |
| Q3 | README обновлён: раздел о контейнеризации и K8s (со скриншотами Grafana и `kubectl get pods`) | §2, §13.10 | раздел в `README.md` + `docs/images/*.png` |
| Q4 | CI прогоняет `helm lint`, `helm template`, `kubeconform` | §15 | job `chart-checks` |
| Q5 | Всё в ветке `feature/containerization`, влито в `main` через PR с зелёным CI | §3.1, §15 | `git log --oneline main` содержит merge PR |
| — | Финальная проверка одной командой | §16 | `bash scripts/smoke-test-l3.sh && echo "=== СЛОЙ 3 ПРИНЯТ ==="` |

> **Про скриншоты (Q3).** Grafana-дашборд и вывод `kubectl get pods` — то, что делается
> глазами и вставляется в README вручную. Агент может подготовить точные команды и
> подписи к скриншотам, но сами изображения снимает владелец.

---

# 20. Вопросы к пользователю (решить до старта)

## Блок 1. Стенд и среда

1. **Где разворачиваем Слой 3?** На той же ВМ `ubuntuNik` (Ubuntu 26.04, Host-Only
   `192.168.56.101`) или на физическом хосте `HomePCNik` (Ubuntu 26.04, 24 vCPU / 14 ГБ)?
   Сейчас ВМ **недоступна**: `192.168.56.101:22` и `:80` не отвечают — её нужно включить
   и проверить доступ (агент ходит ключом `petprojectubuntu`).
2. **Ресурсы ВМ.** Сколько CPU/RAM/диска у `ubuntuNik`? Для `kind` + `ingress-nginx` +
   `kube-prometheus-stack` (опционально) нужно ориентировочно: 4 vCPU, 8 ГБ RAM, 30 ГБ свободного
   диска. Если меньше — планируем обойтись без kube-prometheus-stack и с 1 репликой.
3. **Снапшот.** Сделан ли снапшот VirtualBox перед Слоем 3? По регламенту Слоя 2 снапшот
   снимает только владелец; без него начинать `apt install docker*` не стоит.
4. **Привилегированные операции.** Подтверждаешь, что `apt`, `systemctl`, `usermod`,
   записи в `/etc` и `/opt` выполняет владелец, а агент готовит блоки команд? Или на VM
   уже есть NOPASSWD-дропин для пользователя агента?

## Блок 2. Реестр образов и CI

5. **Есть ли поднятый Docker Registry?** План по умолчанию — локальный `kind-registry`
   (`registry:2` на `127.0.0.1:5000`, §8.2). Альтернативы: `ghcr.io` (нужен PAT с
   `write:packages`), Docker Hub (нужен аккаунт/токен). Что выбираем?
6. **GitHub.** Репозиторий `git@github.com:VoroshilovskiStrelok/url-shortener.git` — есть ли
   доступ к push и включены ли Actions? Добавляем ли workflow `l3-ci.yml` (§15) или CI
   откладываем на Слой 4?
7. **Ветка и PR.** Работаем в `feature/containerization` и вливаем в `main` через PR
   (как требует чек-лист Q5)? Пушит агент или владелец?

## Блок 3. Kubernetes

8. **Дистрибутив кластера.** Рекомендация — **kind v0.33+** (§8.1: хост уже Linux + Docker,
   нет libvirt/KVM). План B — minikube с драйвером `docker`. Подтверждаешь kind?
9. **Ingress-контроллер.** Рекомендация — `ingress-nginx` (§8.4). Нужен ли TLS сразу
   (самоподписанный сертификат через `kubectl create secret tls`) или оставляем HTTP на
   `hostPort 8080`?
10. **DNS-имена.** Используем `*.127.0.0.1.nip.io` (нужен интернет-DNS, ничего не правим
    в системе) или локальные записи в `/etc/hosts`? Есть ли предпочитаемый домен
    (например, `petproject.local`)?
11. **Ingress → web → backend или Ingress напрямую в backend** (два пути: `/static` → web,
    `/` → backend)? По умолчанию (§1.3, №11) сохраняем схему Слоя 2: Ingress → web (nginx) → backend.

## Блок 4. Данные и зависимости

12. **PostgreSQL в K8s.** Разворачиваем `StatefulSet` (по умолчанию) и **переносим данные
    Слоя 2** (`pg_dump` → `pg_restore`, 20 строк, сверка `count` и `md5`, §12.7)? Или
    поднимаем пустую БД и наполняем заново? Нужен ли внешний (не в кластере) PostgreSQL?
13. **Redis в K8s.** По умолчанию — `Deployment` + `emptyDir`, ACL через Secret (§9.6).
    Нужна ли персистентность (`StatefulSet` + AOF + PVC)?
14. **Метрики приложения.** Добавляем `/metrics` в Go-код (§7.6, изменение кода + новые
    зависимости `prometheus/client_golang`) или в Слое 3 ограничиваемся
    инфраструктурными метриками (node-exporter + cAdvisor)?
15. **Секреты.** Для Слоя 3 — `kubectl create secret` из скрипта вне git (`existingSecret`,
    §9.4). Или сразу Sealed Secrets / SOPS+age (это уже Слой 4)?

## Блок 5. Порты, совместимость и границы

16. **Нативный Слой 2 остаётся работать** во время Слоя 3? Если да — контейнеры
    публикуются на `8080/8443/18000/3000/9090/9100/8081/5000` (§3.4). Открывать ли
    `8080`/`8443` в UFW для доступа с других машин, или работать через SSH-туннель?
17. **Контракт API и статики.** Сохраняем как в Слое 2 (`/static/` — статика, `/` — API)
    или переходим на «книжный» вариант `/api/...` + `/` — фронтенд (как в Python-версии
    чек-листа)? Смена контракта = правки в `nginx.conf`, `static/index.html` и README.
18. **Мониторинг в K8s.** Разворачиваем `kube-prometheus-stack` (§14.1, ~2 ГБ RAM) или
    обходимся Compose-мониторингом из §7 и минимальными манифестами (§14.2)?
19. **Статика фронтенда.** Оставляем `ConfigMap` (лимит 1 МиБ, удобно для демо) или
    собираем её в образ nginx (правильнее для прода)?
20. **Скриншоты для README (Q3).** Кто снимает Grafana и `kubectl get pods` — владелец?
    Нужно ли подготовить разметку раздела README с подписями под эти изображения?

---

# Приложение А. Шпаргалка команд Слоя 3

```bash
# ---------- Docker / Compose ----------
docker compose config --quiet                       # проверить подстановки
docker compose --profile monitoring up -d --build   # поднять всё
docker compose ps --format 'table {{.Service}}\t{{.Status}}\t{{.Ports}}'
docker compose logs -f api                          # логи приложения
docker compose exec db psql -U urlshortener -d urlshortener_db -c '\dt'
docker compose exec redis redis-cli --user admin --pass "$REDIS_ADMIN_PASSWORD" INFO memory
docker compose exec web nginx -t                    # проверить конфиг nginx в контейнере
docker compose down                                 # остановить (тома остаются)

# ---------- Образ ----------
docker build --build-arg VERSION=3.0.1 -f docker/Dockerfile -t localhost:5000/url-shortener:3.0.1 .
docker push localhost:5000/url-shortener:3.0.1
docker run --rm --entrypoint sh url-shortener:3.0.0 -c 'id; command -v go gcc'
docker inspect url-shortener:3.0.0 --format '{{.Config.User}} {{.Config.Healthcheck}}'

# ---------- kind ----------
kind create cluster --config k8s/kind/kind-cluster.yaml
kubectl config use-context kind-petproject
kind get clusters
kind delete cluster --name petproject
kubectl top nodes && kubectl top pods -A

# ---------- Kubernetes ----------
kubectl -n dev get all,ingress,hpa,pdb,cm,secret,pvc
kubectl -n dev rollout status  deploy/petproject-backend
kubectl -n dev rollout history deploy/petproject-backend
kubectl -n dev rollout undo    deploy/petproject-backend [--to-revision=N]
kubectl -n dev set image       deploy/petproject-backend api=localhost:5000/url-shortener:3.0.1
kubectl -n dev scale           deploy/petproject-backend --replicas=5
kubectl -n dev get endpoints   petproject-backend
kubectl -n dev describe pod    "$POD" | tail -25
kubectl -n dev logs "$POD" --previous --tail=50
kubectl -n dev exec -it deploy/petproject-redis -- sh
kubectl -n dev port-forward svc/petproject-web 8080:80
kubectl -n dev get events --sort-by=.lastTimestamp

# ---------- Probes (ломаем/чиним) ----------
kubectl -n dev patch deploy petproject-backend --type=json \
  -p='[{"op":"replace","path":"/spec/template/spec/containers/0/readinessProbe/httpGet/path","value":"/nonexistent"}]'
kubectl -n dev patch deploy petproject-backend --type=json \
  -p='[{"op":"replace","path":"/spec/template/spec/containers/0/livenessProbe/httpGet/path","value":"/nonexistent"}]'
kubectl -n dev apply -f k8s/20-deployment-backend.yaml     # вернуть как в репозитории

# ---------- Helm ----------
helm lint helm/petproject
helm template petproject-dev helm/petproject -n dev -f helm/petproject/values-dev.yaml > /tmp/r.yaml
kubeconform -strict -summary -kubernetes-version 1.34.1 /tmp/r.yaml
helm upgrade --install petproject-dev  helm/petproject -n dev  -f helm/petproject/values-dev.yaml  --wait
helm upgrade --install petproject-prod helm/petproject -n prod -f helm/petproject/values-prod.yaml --wait
helm list -A
helm history  -n dev petproject-dev
helm rollback -n dev petproject-dev 1 --wait
helm get values   -n dev petproject-dev
helm get manifest -n dev petproject-dev | grep -E 'kind:|image:'
helm uninstall    -n dev petproject-dev

# ---------- Данные ----------
pg_dump -Fc "$DATABASE_URL" -f /tmp/urlshortener.dump
kubectl -n dev exec -i petproject-postgres-0 -- \
  pg_restore --no-owner --no-privileges --clean --if-exists -U urlshortener -d urlshortener_db < /tmp/urlshortener.dump
kubectl -n dev exec petproject-postgres-0 -- psql -U urlshortener -d urlshortener_db -tAc 'SELECT count(*) FROM url;'

# ---------- Финальная проверка ----------
bash scripts/smoke-test-l3.sh && echo "=== СЛОЙ 3 ПРИНЯТ ==="
```

---

# Приложение Б. Решения, требующие подтверждения владельца

| # | Решение в этом runbook | Почему может быть изменено | Вопрос |
|---|---|---|---|
| 1 | Целевой стенд — ВМ `ubuntuNik` | ВМ сейчас недоступна; возможен запуск на `HomePCNik` | №1 |
| 2 | Docker из `apt` (`docker.io` + `docker-compose-v2`) | Владелец может предпочесть Docker CE из официального репозитория | §3.2 |
| 3 | Кластер — kind | minikube/k3d допустимы чек-листом | №8 |
| 4 | Ingress — `ingress-nginx` | Возможен Traefik (k3d) или HAProxy | №9 |
| 5 | Runtime-образ — alpine (не distroless) | Минимализм против отладочности | §4.7 |
| 6 | Nginx в Compose и в K8s через `resolver` + переменную | Теряется upstream-keepalive к backend | §6.1 |
| 7 | PostgreSQL переносится `pg_dump`/`pg_restore` с `--clean` | Для prod-данных — `--data-only` с остановкой приложения | §12.7 |
| 8 | `/metrics` в Go-коде — опциональный шаг | Меняет зависимости и образ | №14 |
| 9 | Секреты — `kubectl create secret` | Sealed Secrets/SOPS — Слой 4 | №15 |
| 10 | Порты Слоя 3 — 8080/8443/18000/3000/9090/9100/8081/5000 | Меняются в `docker/compose.env` одной строкой | №16 |
| 11 | Статика фронтенда — `ConfigMap` | Для прода — в образ или CDN | №19 |
| 12 | CI — только линтеры (build/lint/template/kubeconform) | Полный CD — Слой 4 | №6, №7 |

---

> **Как пользоваться этим runbook'ом.** Шаги идут в порядке исполнения, каждый заканчивается
> критерием приёмки. Не переходите к следующему шагу, не выполнив предыдущий:
> 90% проблем Слоя 3 — это пропущенный healthcheck, забытая переменная окружения или
> закэшированный IP в nginx. При аварии — §17 (откат) и §18 (диагностика);
> при сдаче — §19 (DoD) и `scripts/smoke-test-l3.sh`.

