#!/usr/bin/env bash
#
# Сквозная проверка сервиса url-shortener.
#
# Запуск (на ВМ):
#   ./smoke-test.sh                            # напрямую к приложению: http://127.0.0.1:8000
#   ./smoke-test.sh https://192.168.56.101     # снаружи, через Nginx
#   ./smoke-test.sh --with-cache  https://192.168.56.101
#   ./smoke-test.sh --with-degradation https://192.168.56.101
#
# Креды BasicAuth берутся из окружения HTTP_USER/HTTP_PASSWORD, иначе из
# /opt/petproject/.env (файл 600 appsvc — при необходимости читается через sudo -n).
#
# Скрипт безвреден: ничего не перезапускает, кроме явного --with-degradation,
# который на время останавливает redis-server и возвращает его обратно.

set -uo pipefail

BASE="http://127.0.0.1:8000"
WITH_CACHE=0
WITH_DEGRADATION=0
FAIL=0

while [[ $# -gt 0 ]]; do
  case "$1" in
    --with-cache)       WITH_CACHE=1; shift ;;
    --with-degradation) WITH_DEGRADATION=1; WITH_CACHE=1; shift ;;
    -h|--help)          sed -n '2,15p' "$0"; exit 0 ;;
    *)                  BASE="$1"; shift ;;
  esac
done
BASE="${BASE%/}"

ok()  { printf '  OK   %s\n' "$1"; }
bad() { printf '  FAIL %s\n' "$1"; FAIL=1; }
hdr() { printf '\n== %s ==\n' "$1"; }
code() { curl -s -o /dev/null -w '%{http_code}' --max-time 10 "$@"; }

# --- креды BasicAuth ---
ENV_FILE="${ENV_FILE:-/opt/petproject/.env}"
read_env() {
  if [[ -r "$ENV_FILE" ]]; then
    cat "$ENV_FILE"
  elif sudo -n true 2>/dev/null; then
    sudo -n cat "$ENV_FILE"
  fi
}

if [[ -z "${HTTP_USER:-}" || -z "${HTTP_PASSWORD:-}" ]]; then
  ENV_CONTENT="$(read_env || true)"
  if [[ -n "$ENV_CONTENT" ]]; then
    HTTP_USER="${HTTP_USER:-$(printf '%s\n' "$ENV_CONTENT" | sed -n 's/^HTTP_USER=//p' | head -1)}"
    HTTP_PASSWORD="${HTTP_PASSWORD:-$(printf '%s\n' "$ENV_CONTENT" | sed -n 's/^HTTP_PASSWORD=//p' | head -1)}"
  fi
fi

AUTH=()
if [[ -n "${HTTP_USER:-}" && -n "${HTTP_PASSWORD:-}" ]]; then
  AUTH=(-u "$HTTP_USER:$HTTP_PASSWORD")
else
  echo "ВНИМАНИЕ: креды BasicAuth не найдены — проверки с аутентификацией будут пропущены"
fi

ALIAS="smk$(date +%s | tail -c 6)"
echo "Цель: $BASE    alias: $ALIAS"

hdr "1. Служебные эндпоинты"
C="$(code "$BASE/health")"; [[ "$C" == "200" ]] && ok "/health -> 200" || bad "/health -> $C"
C="$(code "$BASE/ready")";  [[ "$C" == "200" ]] && ok "/ready -> 200"  || bad "/ready -> $C"
if [[ "$BASE" != *":8000"* ]]; then
  C="$(code "$BASE/nginx-health")"
  [[ "$C" == "200" ]] && ok "/nginx-health -> 200" || bad "/nginx-health -> $C"
fi

hdr "2. Аутентификация"
if [[ ${#AUTH[@]} -gt 0 ]]; then
  C="$(curl -s -o /dev/null -w '%{http_code}' --max-time 10 -X POST "$BASE/" \
        -H 'Content-Type: application/json' -d "{\"url\":\"https://example.com/noauth\",\"alias\":\"no$ALIAS\"}")"
  [[ "$C" == "401" ]] && ok "POST без креденшелов -> 401" || bad "POST без креденшелов -> $C"
fi

hdr "3. Создание ссылки"
BODY="$(curl -s --max-time 10 -X POST "$BASE/" "${AUTH[@]}" \
        -H 'Content-Type: application/json' \
        -d "{\"url\":\"https://example.com/smoke\",\"alias\":\"$ALIAS\"}")"
if printf '%s' "$BODY" | grep -q "$ALIAS"; then
  ok "POST / -> alias $ALIAS"
else
  bad "POST / -> $BODY"
fi

hdr "4. Редирект"
RES="$(curl -s -o /dev/null -w '%{http_code} %{redirect_url}' --max-time 10 "$BASE/$ALIAS")"
[[ "$RES" == "302 https://example.com/smoke" ]] \
  && ok "GET /{alias} -> 302 на исходный URL" \
  || bad "GET /{alias} -> $RES"

C="$(code "$BASE/$ALIAS")"
[[ "$C" == "302" ]] && ok "повторный GET -> 302 (путь попадания в кэш)" || bad "повторный GET -> $C"

hdr "5. Удаление и инвалидация"
C="$(curl -s -o /dev/null -w '%{http_code}' --max-time 10 -X DELETE "$BASE/$ALIAS" "${AUTH[@]}")"
[[ "$C" == "200" ]] && ok "DELETE -> 200" || bad "DELETE -> $C"
C="$(code "$BASE/$ALIAS")"
[[ "$C" == "404" ]] && ok "GET после удаления -> 404" || bad "GET после удаления -> $C"

if [[ "$WITH_CACHE" == "1" ]]; then
  hdr "6. Кэш в Redis"
  ADMIN_PASS="$(sudo -n sed -n 's/^user admin on >\([^ ]*\).*/\1/p' /etc/redis/redis.conf 2>/dev/null || true)"
  if [[ -z "$ADMIN_PASS" ]]; then
    bad "не удалось получить пароль admin из /etc/redis/redis.conf (нужен sudo -n)"
  else
    KEY="cache:$ALIAS"
    curl -s -o /dev/null --max-time 10 -X POST "$BASE/" "${AUTH[@]}" \
      -H 'Content-Type: application/json' -d "{\"url\":\"https://example.com/cache\",\"alias\":\"$ALIAS\"}"
    curl -s -o /dev/null --max-time 10 "$BASE/$ALIAS"
    EXISTS="$(REDISCLI_AUTH="$ADMIN_PASS" redis-cli --user admin --scan --pattern "$KEY" 2>/dev/null | grep -c .)"
    [[ "$EXISTS" == "1" ]] && ok "ключ $KEY создан после GET" || bad "ключ $KEY не найден"

    curl -s -o /dev/null --max-time 10 -X DELETE "$BASE/$ALIAS" "${AUTH[@]}"
    EXISTS="$(REDISCLI_AUTH="$ADMIN_PASS" redis-cli --user admin --scan --pattern "$KEY" 2>/dev/null | grep -c .)"
    [[ "$EXISTS" == "0" ]] && ok "ключ $KEY удалён после DELETE" || bad "ключ $KEY остался"
  fi
fi

if [[ "$WITH_DEGRADATION" == "1" ]]; then
  hdr "7. Деградация без Redis"
  if sudo -n systemctl stop redis-server; then
    sleep 1
    C="$(curl -s -o /dev/null -w '%{http_code}' --max-time 10 -X POST "$BASE/" "${AUTH[@]}" \
          -H 'Content-Type: application/json' -d "{\"url\":\"https://example.com/noredis\",\"alias\":\"nr$ALIAS\"}")"
    [[ "$C" == "200" ]] && ok "POST без Redis -> 200 (работает через PostgreSQL)" || bad "POST без Redis -> $C"
    C="$(code "$BASE/nr$ALIAS")"
    [[ "$C" == "302" ]] && ok "GET без Redis -> 302" || bad "GET без Redis -> $C"
    curl -s -o /dev/null --max-time 10 -X DELETE "$BASE/nr$ALIAS" "${AUTH[@]}"
    sudo -n systemctl start redis-server || bad "не удалось вернуть redis-server"
    sleep 1
    C="$(code "$BASE/ready")"
    [[ "$C" == "200" ]] && ok "/ready после возврата Redis -> 200" || bad "/ready после возврата Redis -> $C"
  else
    bad "не удалось остановить redis-server (нужен sudo -n)"
  fi
fi

echo
if [[ "$FAIL" == "0" ]]; then
  echo "SMOKE: PASS ($BASE)"
else
  echo "SMOKE: FAIL ($BASE)"
  exit 1
fi
