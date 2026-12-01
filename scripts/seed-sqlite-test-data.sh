#!/usr/bin/env bash
#
# Наполняет SQLite тестовыми записями для проверки миграции SQLite -> PostgreSQL.
#
# Записи подобраны так, чтобы проверить самое хрупкое место миграции — экранирование CSV:
# запятые, двойные и одинарные кавычки, кириллица, эмодзи, амперсанд, знаки = + % # ;
# и |, пробелы, скобки, обратный слэш, userinfo в URL, порт и кавычки внутри значения.
#
# Скрипт идемпотентен: повторный запуск ничего не дублирует (INSERT OR IGNORE по alias).
#
# Запуск: ./seed-sqlite-test-data.sh /path/to/storage.db

set -euo pipefail

DB="${1:?usage: seed-sqlite-test-data.sh <path-to-sqlite.db>}"
[[ -f "$DB" ]] || { echo "FATAL: нет файла $DB"; exit 1; }
command -v sqlite3 >/dev/null || { echo "FATAL: нужен sqlite3 (sudo apt install -y sqlite3)"; exit 1; }

sqlite3 "$DB" <<'SQL'
INSERT OR IGNORE INTO url(id, alias, url) VALUES
 (10, 'test-comma',     'https://example.com/path,a,b'),
 (11, 'test-dquote',    'https://example.com/say"hello"'),
 (12, 'test-squote',    'https://example.com/it''s'),
 (13, 'test-cyrillic',  'https://пример.рф/страница'),
 (14, 'test-emoji',     'https://example.com/🚀/rocket'),
 (15, 'test-amp',       'https://example.com/search?q=a&b=c'),
 (16, 'test-equals',    'https://example.com/x=1&y=2'),
 (17, 'test-plus',      'https://example.com/a+b'),
 (18, 'test-percent',   'https://example.com/100%25'),
 (19, 'test-hash',      'https://example.com/page#section'),
 (20, 'test-semicolon', 'https://example.com/a;b'),
 (21, 'test-pipe',      'https://example.com/a|b'),
 (22, 'test-space',     'https://example.com/path with space'),
 (23, 'test-brackets',  'https://example.com/a[b]c{d}'),
 (24, 'test-backslash', 'https://example.com/a\b'),
 (25, 'test-userinfo',  'https://user:pass@example.com/secret'),
 (26, 'test-utf8mix',   'https://example.com/Ω≈ç√∫˜µ'),
 (27, 'test-port',      'https://example.com:8443/api/v1?x=1');
SQL

echo "всего строк: $(sqlite3 "$DB" 'SELECT count(*) FROM url;')"
sqlite3 -header -column "$DB" 'SELECT id, alias, substr(url,1,45) AS url FROM url ORDER BY id;'
