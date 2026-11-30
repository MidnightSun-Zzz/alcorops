#!/usr/bin/env bash
set -euo pipefail

# WAL-safe SQLite backup & restore helper for AlcorOps control plane.
# Usage:
#   ./backup-sqlite.sh backup [db_path] [backup_dir]
#   ./backup-sqlite.sh restore <backup_file> [db_path]

usage() {
  cat <<'EOF'
Usage:
  backup-sqlite.sh backup [db_path] [backup_dir]
      Default db_path:    /data/alcorops/data/alcorops.db (or ./data/alcorops.db if present)
      Default backup_dir: ./backups

  backup-sqlite.sh restore <backup_file> [db_path]
      Verifies backup_file integrity first, saves a WAL-safe .pre-restore-<timestamp>
      backup of db_path, and restores via SQLite's online backup API.
      Stop alcorops-server before running restore.
EOF
}

default_db_path() {
  if [ -n "${ALCOROPS_DB_PATH:-}" ]; then
    echo "$ALCOROPS_DB_PATH"
  elif [ -f /data/alcorops/data/alcorops.db ]; then
    echo "/data/alcorops/data/alcorops.db"
  else
    echo "./data/alcorops.db"
  fi
}

sqlite_online_backup() {
  local src="$1"
  local dst="$2"
  if command -v sqlite3 >/dev/null 2>&1; then
    sqlite3 -batch -bail "$src" ".backup '${dst}'"
  elif command -v python3 >/dev/null 2>&1; then
    python3 - "$src" "$dst" <<'PY'
import sqlite3, sys
src = sqlite3.connect(sys.argv[1])
dst = sqlite3.connect(sys.argv[2])
try:
    src.backup(dst)
finally:
    dst.close()
    src.close()
PY
  else
    echo "ERROR: neither 'sqlite3' nor 'python3' is available for safe WAL online backup." >&2
    exit 1
  fi
}

sqlite_verify_db() {
  local db="$1"
  if [ ! -s "$db" ]; then
    echo "ERROR: SQLite file is missing or empty: $db" >&2
    return 1
  fi
  if command -v sqlite3 >/dev/null 2>&1; then
    local uri="file:${db}?immutable=1"
    local integrity table_count
    integrity="$(sqlite3 -batch -bail -list -noheader "$uri" "PRAGMA integrity_check;" 2>/dev/null | head -n 1 || true)"
    if [ "$integrity" != "ok" ]; then
      echo "ERROR: SQLite integrity_check failed for $db (got: ${integrity:-empty})" >&2
      return 1
    fi
    table_count="$(sqlite3 -batch -bail -list -noheader "$uri" "SELECT COUNT(*) FROM sqlite_master WHERE type='table';" 2>/dev/null | tr -d '[:space:]' || echo 0)"
    if ! [[ "${table_count:-0}" =~ ^[0-9]+$ ]] || [ "${table_count:-0}" -lt 1 ]; then
      echo "ERROR: SQLite file contains no tables: $db" >&2
      return 1
    fi
  elif command -v python3 >/dev/null 2>&1; then
    python3 - "$db" <<'PY'
import sqlite3, sys
path = sys.argv[1]
conn = sqlite3.connect(f"file:{path}?immutable=1", uri=True)
try:
    row = conn.execute("PRAGMA integrity_check;").fetchone()
    if not row or row[0] != "ok":
        raise SystemExit(f"integrity_check failed: {row}")
    cnt = conn.execute("SELECT COUNT(*) FROM sqlite_master WHERE type='table';").fetchone()
    if not cnt or cnt[0] < 1:
        raise SystemExit("database contains no tables")
finally:
    conn.close()
PY
  else
    echo "ERROR: neither 'sqlite3' nor 'python3' is available to verify SQLite file." >&2
    return 1
  fi
}

cmd="${1:-}"
case "$cmd" in
  backup)
    DB_PATH="${2:-$(default_db_path)}"
    BACKUP_DIR="${3:-./backups}"
    if [ ! -f "$DB_PATH" ]; then
      echo "ERROR: SQLite database not found at $DB_PATH" >&2
      exit 1
    fi
    mkdir -p "$BACKUP_DIR"
    TS="$(date -u +%Y%m%d-%H%M%S)"
    OUT_FILE="${BACKUP_DIR%/}/alcorops-${TS}.db"

    sqlite_online_backup "$DB_PATH" "$OUT_FILE"
    sqlite_verify_db "$OUT_FILE"

    SIZE="$(wc -c < "$OUT_FILE" | tr -d ' ')"
    if command -v sha256sum >/dev/null 2>&1; then
      SUM="$(sha256sum "$OUT_FILE" | awk '{print $1}')"
    elif command -v shasum >/dev/null 2>&1; then
      SUM="$(shasum -a 256 "$OUT_FILE" | awk '{print $1}')"
    else
      SUM="unavailable"
    fi
    echo "Backup written: ${OUT_FILE} (${SIZE} bytes, sha256=${SUM})"
    ;;

  restore)
    BACKUP_FILE="${2:-}"
    DB_PATH="${3:-$(default_db_path)}"
    if [ -z "$BACKUP_FILE" ] || [ ! -f "$BACKUP_FILE" ]; then
      echo "ERROR: backup_file is required and must exist" >&2
      usage
      exit 1
    fi
    if pgrep -x alcorops-server >/dev/null 2>&1; then
      echo "ERROR: alcorops-server is running; stop it before restoring $DB_PATH" >&2
      exit 1
    fi

    sqlite_verify_db "$BACKUP_FILE"

    mkdir -p "$(dirname "$DB_PATH")"
    TS="$(date -u +%Y%m%d-%H%M%S)"
    if [ -f "$DB_PATH" ]; then
      PRE_RESTORE="${DB_PATH}.pre-restore-${TS}"
      sqlite_online_backup "$DB_PATH" "$PRE_RESTORE"
      echo "Saved WAL-safe pre-restore copy: ${PRE_RESTORE}"
    fi

    TMP_RESTORE="${DB_PATH}.restoring-${TS}.$$"
    trap 'rm -f "$TMP_RESTORE"' EXIT
    sqlite_online_backup "$BACKUP_FILE" "$TMP_RESTORE"
    sqlite_verify_db "$TMP_RESTORE"
    rm -f "${DB_PATH}-wal" "${DB_PATH}-shm"
    mv -f "$TMP_RESTORE" "$DB_PATH"
    trap - EXIT
    chmod 0640 "$DB_PATH" || true
    echo "Restored ${DB_PATH} from ${BACKUP_FILE}"
    ;;

  *)
    usage
    exit 1
    ;;
esac
