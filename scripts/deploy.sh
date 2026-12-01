#!/usr/bin/env bash
#
# Выкладка новой версии url-shortener на ВМ.
#
# Запуск (на ВМ, с правами root):
#   sudo ./deploy.sh /tmp/url-shortener                 # выкладка + smoke-test
#   sudo ./deploy.sh /tmp/url-shortener --no-smoke      # без проверки (не рекомендуется)
#
# Порядок: проверка артефакта -> бэкап текущего бинарника -> атомарная подмена ->
# рестарт unit -> проверка активности -> smoke-test -> ротация бэкапов.

set -euo pipefail

APP_DIR="${APP_DIR:-/opt/petproject/app}"
UNIT="${UNIT:-petproject}"
BIN_DST="$APP_DIR/url-shortener"

BIN_SRC=""
NO_SMOKE=0
for arg in "$@"; do
  case "$arg" in
    --no-smoke) NO_SMOKE=1 ;;
    -*)         echo "FATAL: неизвестный флаг $arg"; exit 1 ;;
    *)          BIN_SRC="$arg" ;;
  esac
done

if [[ -z "$BIN_SRC" ]]; then
  sed -n '2,10p' "$0"
  exit 1
fi

echo "== 1. Проверка артефакта =="
[[ -f "$BIN_SRC" ]] || { echo "FATAL: нет файла $BIN_SRC"; exit 1; }
if ! file "$BIN_SRC" | grep -q 'ELF 64-bit'; then
  echo "FATAL: $BIN_SRC не является ELF-бинарником Linux"
  exit 1
fi
sha256sum "$BIN_SRC"
STAMP="$(date +%Y%m%d-%H%M%S)"

echo "== 2. Бэкап текущей версии =="
if [[ -f "$BIN_DST" ]]; then
  cp -a "$BIN_DST" "$BIN_DST.bak-$STAMP"
  echo "бэкап: $BIN_DST.bak-$STAMP"
else
  echo "текущего бинарника нет — первый деплой"
fi

# Атомарность: сначала кладём рядом, затем mv в пределах одной ФС (rename атомарен),
# поэтому окна, в котором на месте бинарника лежит недописанный файл, не возникает.
echo "== 3. Атомарная подмена =="
install -o appsvc -g appsvc -m 0755 "$BIN_SRC" "$APP_DIR/.url-shortener.new"
mv -f "$APP_DIR/.url-shortener.new" "$BIN_DST"
ls -l "$BIN_DST"

echo "== 4. Перезапуск unit =="
systemctl restart "$UNIT"
sleep 2
if ! systemctl is-active --quiet "$UNIT"; then
  echo "FATAL: $UNIT не активен после перезапуска"
  journalctl -u "$UNIT" -n 25 --no-pager
  exit 1
fi
systemctl status "$UNIT" --no-pager | head -6

echo "== 5. Smoke-test =="
if [[ "$NO_SMOKE" == "1" ]]; then
  echo "пропущен по флагу --no-smoke"
else
  # --insecure: сертификат стенда самоподписанный, без -k curl падает с кодом 60
  "$APP_DIR/smoke-test.sh" --insecure "https://192.168.56.101"
fi

echo "== 6. Ротация бэкапов (оставляем 5) =="
ls -1t "$BIN_DST".bak-* 2>/dev/null | tail -n +6 | xargs -r rm -f || true
ls -1t "$BIN_DST".bak-* 2>/dev/null | head -5 || true

echo
echo "DEPLOY OK: $(sha256sum "$BIN_DST" | cut -c1-12) at $STAMP"
