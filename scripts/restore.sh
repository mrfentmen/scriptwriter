#!/usr/bin/env bash
#
# restore.sh — restore the ScriptWriter database from a backup.
#
# Restoring replaces the live database, so it is deliberately careful:
# - refuses to run while the app process is still using the DB file,
# - requires an explicit --yes flag,
# - snapshots the current (pre-restore) DB next to the backup first, so the
#   restore itself is reversible.
#
# Usage:
#   ./scripts/restore.sh BACKUP_FILE [DB_PATH] [--yes]
#
#   BACKUP_FILE  a scriptwriter-*.db file produced by backup.sh
#   DB_PATH      $SCRIPTWRITER_DB or ./scriptwriter.db
#
# Example:
#   ./scripts/restore.sh ./backups/scriptwriter-2026-08-20T030000.db --yes
#
# After restoring, restart the app:  systemctl restart scriptwriter

set -euo pipefail

BACKUP="$1"
DB_PATH="${2:-${SCRIPTWRITER_DB:-./scriptwriter.db}}"
CONFIRM="${3:-}"

if [ $# -lt 1 ]; then
  echo "usage: $0 BACKUP_FILE [DB_PATH] [--yes]" >&2
  exit 2
fi

if [ ! -f "$BACKUP" ]; then
  echo "error: backup not found: $BACKUP" >&2
  exit 1
fi

if ! command -v sqlite3 >/dev/null 2>&1; then
  echo "error: sqlite3 CLI is required (install via your package manager)" >&2
  exit 1
fi

# Sanity: the backup must be a real, intact SQLite database before we trust it.
if ! sqlite3 "$BACKUP" "PRAGMA integrity_check;" | grep -q "^ok$"; then
  echo "error: $BACKUP failed integrity check; refusing to restore" >&2
  exit 1
fi

# Refuse to restore over a database the running app is actively writing to.
# An open WAL means live traffic; restoring under it would corrupt both.
if [ -f "$DB_PATH-wal" ] && [ -s "$DB_PATH-wal" ]; then
  echo "error: the app appears to be running (WAL file present). Stop it first:" >&2
  echo "  systemctl stop scriptwriter   # or docker stop scriptwriter" >&2
  exit 1
fi

if [ "$CONFIRM" != "--yes" ]; then
  echo "This will REPLACE $DB_PATH with $BACKUP."
  echo "Re-run with --yes to proceed."
  exit 1
fi

# Pre-restore safety net: keep a copy of what is about to be replaced.
STAMP="$(date +%Y-%m-%dT%H%M%S)"
PRE="$DB_PATH.pre-restore-$STAMP"
if [ -f "$DB_PATH" ]; then
  sqlite3 "$DB_PATH" ".backup '$PRE'"
  echo "current database preserved as: $PRE"
fi

sqlite3 "$DB_PATH" ".restore '$BACKUP'"
echo "restored: $DB_PATH <- $BACKUP"
echo "restart the app to pick up the restored database"
