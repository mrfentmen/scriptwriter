#!/usr/bin/env bash
#
# backup.sh — safe, one-command backup of the ScriptWriter SQLite database.
#
# SQLite backups must never be a plain `cp` while the app is running: a copy
# taken mid-write can be corrupt. This script uses the sqlite3 `.backup`
# command, which produces a consistent snapshot even under load, then keeps
# only the newest N backups.
#
# Usage:
#   ./scripts/backup.sh [DB_PATH] [BACKUP_DIR] [KEEP]
#
# Defaults:
#   DB_PATH    $SCRIPTWRITER_DB or ./scriptwriter.db
#   BACKUP_DIR ./backups
#   KEEP       14
#
# Cron example (daily at 3am, from the project directory):
#   0 3 * * * /path/to/scriptwriter/scripts/backup.sh >> /var/log/scriptwriter-backup.log 2>&1
#
# Restore:
#   sqlite3 /path/to/scriptwriter.db ".restore '/path/to/backups/scriptwriter-2026-08-20T030000.db'"

set -euo pipefail

DB_PATH="${1:-${SCRIPTWRITER_DB:-./scriptwriter.db}}"
BACKUP_DIR="${2:-./backups}"
KEEP="${3:-14}"

if ! command -v sqlite3 >/dev/null 2>&1; then
  echo "error: sqlite3 CLI is required (install via your package manager, e.g. brew install sqlite3 / apt install sqlite3)" >&2
  exit 1
fi

if [ ! -f "$DB_PATH" ]; then
  echo "error: database not found at $DB_PATH" >&2
  exit 1
fi

mkdir -p "$BACKUP_DIR"

STAMP="$(date +%Y-%m-%dT%H%M%S)"
OUT="$BACKUP_DIR/scriptwriter-$STAMP.db"

sqlite3 "$DB_PATH" ".backup '$OUT'"

# Sanity check: the snapshot must be a readable SQLite file.
if ! sqlite3 "$OUT" "PRAGMA integrity_check;" >/dev/null 2>&1; then
  echo "error: backup failed integrity check; removing $OUT" >&2
  rm -f "$OUT"
  exit 1
fi

echo "backup written: $OUT ($(du -h "$OUT" | cut -f1))"

# Retention: keep only the newest KEEP backups.
ls -1t "$BACKUP_DIR"/scriptwriter-*.db 2>/dev/null | tail -n +$((KEEP + 1)) | while read -r old; do
  rm -f "$old"
  echo "pruned: $old"
done
