#!/usr/bin/env bash
#
# Drill восстановления резервной копии PostgreSQL для url-shortener.
#
# Запуск (на ВМ, через sudo: pg_dump/pg_restore работают под ролью postgres):
#   sudo ./restore-drill.sh                 # снять свежий дамп и проверить его восстановление
#   sudo ./restore-drill.sh --dump FILE     # проверить восстановление уже готового дампа
#   sudo ./restore-drill.sh --keep          # не удалять временную базу (осмотреть руками)
#
# Порядок: pg_dump -Fc -> pg_restore --exit-on-error в ОТДЕЛЬНУЮ базу <DB>_restore ->
# сверка количества строк, диапазона id и md5 содержимого -> удаление временной базы.
#
# Рабочую базу не меняет: pg_dump только читает, восстановление идёт в копию.
# Дамп остаётся на диске; путь и sha256 печатаются в отчёте.
# Успех — последняя строка "DRILL: PASS", код возврата 0.
#
# Оговорка: сверка честна, пока в базу никто не пишет параллельно. Если отпечатки
# разошлись, повтори прогон на спокойном стенде, прежде чем искать ошибку в дампе.

set -euo pipefail

DB="${DB:-urlshortener_db}"
RESTORE_DB="${RESTORE_DB:-${DB}_restore}"
BACKUP_DIR="${BACKUP_DIR:-/var/backups}"
KEEP=0
DUMP=""
FAIL=0

usage() { sed -n '2,20p' "$0"; }

while [[ $# -gt 0 ]]; do
  case "$1" in
    --dump)
      DUMP="${2:-}"
      [[ -n "$DUMP" ]] || { echo "FATAL: --dump без имени файла"; exit 1; }
      shift 2
      ;;
    --keep)    KEEP=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *)         echo "FATAL: неизвестный аргумент $1"; usage; exit 1 ;;
  esac
done

# Пароль приложения здесь не нужен и не хранится: всё делается под ролью postgres.
[[ "$(id -u)" == "0" ]] || { echo "FATAL: нужен root — запусти через sudo"; exit 1; }

# Предохранитель от опечатки: dropdb разрешён только для базы с суффиксом _restore.
if [[ "$RESTORE_DB" != *_restore ]]; then
  echo "FATAL: RESTORE_DB='$RESTORE_DB' не заканчивается на _restore — отказываюсь, чтобы не снести рабочую базу"
  exit 1
fi

psql_q() { sudo -u postgres psql -tAq -d "$1" -c "$2"; }

# Отпечаток содержимого: строки | min(id) | max(id) | md5 по парам alias|url.
# ORDER BY делает результат независимым от физического порядка строк.
fingerprint() {
  psql_q "$1" "
    SELECT count(*) || '|' || coalesce(min(id)::text, '-') || '|' || coalesce(max(id)::text, '-')
           || '|' || coalesce(md5(string_agg(alias || '|' || url, ',' ORDER BY alias)), '-')
    FROM url;"
}

hdr() { printf '\n== %s ==\n' "$1"; }
ok()  { printf '  OK   %s\n' "$1"; }
bad() { printf '  FAIL %s\n' "$1"; FAIL=1; }

hdr "0. Параметры"
echo "  база-источник : $DB"
echo "  база-копия    : $RESTORE_DB"
echo "  каталог дампов: $BACKUP_DIR"
psql_q "$DB" 'SELECT 1' >/dev/null && ok "рабочая база доступна" || bad "рабочая база недоступна"

hdr "1. Резервная копия"
if [[ -n "$DUMP" ]]; then
  [[ -f "$DUMP" ]] || { bad "нет файла $DUMP"; echo; echo "DRILL: FAIL"; exit 1; }
  echo "  используем готовый дамп: $DUMP"
else
  # Каталог трогаем только если его нет: не меняем права существующего /var/backups.
  [[ -d "$BACKUP_DIR" ]] || install -d -m 0700 "$BACKUP_DIR"
  DUMP="$BACKUP_DIR/${DB}-$(date +%F_%H%M%S).dump"
  sudo -u postgres pg_dump -Fc -d "$DB" -f "$DUMP"
  ok "дамп создан: $DUMP ($(du -h "$DUMP" | cut -f1))"
fi
echo "  sha256: $(sha256sum "$DUMP" | cut -d' ' -f1)"
if pg_restore -l "$DUMP" >/dev/null 2>&1; then
  ok "оглавление дампа читается (pg_restore -l)"
else
  bad "дамп не читается — файл повреждён"
fi

# Отпечаток источника снимаем ПОСЛЕ дампа: так окно гонки минимально.
SRC_FP="$(fingerprint "$DB")"

hdr "2. Восстановление в чистую базу"
sudo -u postgres dropdb --if-exists "$RESTORE_DB"
sudo -u postgres createdb -O urlshortener "$RESTORE_DB"
ok "создана $RESTORE_DB (владелец urlshortener)"
if sudo -u postgres pg_restore --exit-on-error -d "$RESTORE_DB" "$DUMP"; then
  ok "pg_restore завершился без ошибок (--exit-on-error)"
else
  bad "pg_restore вернул ошибку"
fi

hdr "3. Сверка с источником"
if [[ -n "$(psql_q "$RESTORE_DB" "SELECT to_regclass('public.url')")" ]]; then
  ok "таблица url на месте"
else
  bad "таблицы url в восстановленной базе нет"
fi
DST_FP="$(fingerprint "$RESTORE_DB")"
echo "  отпечаток src : $SRC_FP"
echo "  отпечаток dst : $DST_FP"
[[ "$SRC_FP" == "$DST_FP" ]] && ok "count/min/max/md5 совпадают со источником" || bad "содержимое разошлось"

SAMPLE="$(psql_q "$RESTORE_DB" "SELECT alias || ' -> ' || url FROM url ORDER BY alias LIMIT 1")"
[[ -n "$SAMPLE" ]] && ok "контрольное чтение: $SAMPLE" || bad "восстановленная база пуста"

hdr "4. Уборка"
if [[ "$KEEP" == "1" ]]; then
  echo "  --keep: база $RESTORE_DB оставлена для ручного осмотра"
else
  sudo -u postgres dropdb "$RESTORE_DB"
  ok "временная база $RESTORE_DB удалена"
fi
echo "  дамп оставлен: $DUMP"

echo
if [[ "$FAIL" == "0" ]]; then
  echo "DRILL: PASS ($DB <- $DUMP)"
else
  echo "DRILL: FAIL ($DB)"
  exit 1
fi
