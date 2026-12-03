#!/usr/bin/env bash
set -euo pipefail

usage() {
  cat <<'EOF'
Usage: snapshot-corpus.sh [--out DIR] [--days N]

Freeze a read-only local snapshot of Pi, Codex, OpenCode v2, and agy session
stores so Quarry evals and benchmarks run against a stable corpus.

Options:
  --out DIR   Output snapshot directory
              (default: ${XDG_DATA_HOME:-$HOME/.local/share}/quarry-evals/<timestamp>)
  --days N    Only copy JSONL files modified within the last N days
              (SQLite databases are still backed up in full)
  -h, --help  Show this help text

Environment source overrides (for testing or custom store locations):
  PI_SRC            Default: ~/.pi/agent/sessions
  CODEX_SRC         Default: ${CODEX_HOME:-~/.codex}
  OPENCODE_DB_SRC   Default: ${XDG_DATA_HOME:-~/.local/share}/opencode/opencode.db
  AGY_SRC           Default: ~/.gemini/antigravity-cli
EOF
}

OUT=""
DAYS=""

while [ "$#" -gt 0 ]; do
  case "$1" in
    --out)
      [ "$#" -ge 2 ] || { echo "error: --out requires a directory" >&2; exit 2; }
      OUT="$2"
      shift 2
      ;;
    --days)
      [ "$#" -ge 2 ] || { echo "error: --days requires an integer" >&2; exit 2; }
      DAYS="$2"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "error: unknown argument: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

if [ -n "$DAYS" ] && ! [[ "$DAYS" =~ ^[0-9]+$ ]]; then
  echo "error: --days must be a non-negative integer, got '$DAYS'" >&2
  exit 2
fi

DATA_HOME="${XDG_DATA_HOME:-$HOME/.local/share}"
if [ -z "$OUT" ]; then
  OUT="$DATA_HOME/quarry-evals/$(date +%Y-%m-%d-%H%M%S)"
fi

PI_SRC="${PI_SRC:-$HOME/.pi/agent/sessions}"
CODEX_SRC="${CODEX_SRC:-${CODEX_HOME:-$HOME/.codex}}"
OPENCODE_DB_SRC="${OPENCODE_DB_SRC:-$DATA_HOME/opencode/opencode.db}"
AGY_SRC="${AGY_SRC:-$HOME/.gemini/antigravity-cli}"

mkdir -p "$OUT/pi" "$OUT/codex/sessions" "$OUT/codex/archived_sessions" "$OUT/opencode" "$OUT/agy/brain"
OUT="$(cd "$OUT" && pwd)"

copy_jsonl_tree() {
  local src_dir="$1"
  local dst_dir="$2"
  local days="$3"
  local path_glob="${4:-}"
  [ -d "$src_dir" ] || return 0

  local -a find_args=(-type f -name '*.jsonl')
  if [ -n "$path_glob" ]; then
    find_args+=(-path "$path_glob")
  fi
  if [ -n "$days" ]; then
    find_args+=(-mtime "-$days")
  fi

  (
    cd "$src_dir"
    while IFS= read -r -d '' rel; do
      rel="${rel#./}"
      mkdir -p -- "$dst_dir/$(dirname -- "$rel")"
      cp -p -- "$rel" "$dst_dir/$rel"
    done < <(find . "${find_args[@]}" -print0)
  )
}

backup_sqlite() {
  local src_db="$1"
  local dst_db="$2"
  [ -f "$src_db" ] || return 0
  if ! command -v sqlite3 >/dev/null 2>&1; then
    echo "error: sqlite3 is required to safely snapshot $src_db" >&2
    exit 1
  fi
  mkdir -p "$(dirname "$dst_db")"
  rm -f "$dst_db"
  sqlite3 "$src_db" ".backup '$dst_db'"
}

copy_jsonl_tree "$PI_SRC" "$OUT/pi" "$DAYS"
copy_jsonl_tree "$CODEX_SRC/sessions" "$OUT/codex/sessions" "$DAYS"
copy_jsonl_tree "$CODEX_SRC/archived_sessions" "$OUT/codex/archived_sessions" "$DAYS"
backup_sqlite "$OPENCODE_DB_SRC" "$OUT/opencode/opencode.db"
copy_jsonl_tree "$AGY_SRC/brain" "$OUT/agy/brain" "$DAYS" "*/.system_generated/logs/transcript*.jsonl"
backup_sqlite "$AGY_SRC/conversation_summaries.db" "$OUT/agy/conversation_summaries.db"

cat >"$OUT/env.sh" <<EOF
# Source this file before running quarry against this frozen snapshot:
#   source "$OUT/env.sh"
export QUARRY_EVAL_CORPUS="$OUT"
export QUARRY_PI_SESSIONS_DIR="$OUT/pi"
export QUARRY_CODEX_DIR="$OUT/codex"
export QUARRY_OPENCODE_DB="$OUT/opencode/opencode.db"
export QUARRY_AGY_DIR="$OUT/agy"
EOF

python3 - "$OUT" "$DAYS" "$PI_SRC" "$CODEX_SRC" "$OPENCODE_DB_SRC" "$AGY_SRC" <<'PY'
import json
import os
import sys
from datetime import datetime, timezone
from pathlib import Path

out_dir = Path(sys.argv[1])
days_raw = sys.argv[2]
pi_src, codex_src, opencode_src, agy_src = sys.argv[3:7]

def tree_stats(path: Path) -> dict:
    if not path.exists():
        return {"files": 0, "bytes": 0}
    if path.is_file():
        return {"files": 1, "bytes": path.stat().st_size}
    files = 0
    total_bytes = 0
    for root, _, names in os.walk(path):
        for name in names:
            fp = Path(root) / name
            if fp.is_file():
                files += 1
                total_bytes += fp.stat().st_size
    return {"files": files, "bytes": total_bytes}

manifest = {
    "created_at": datetime.now(timezone.utc).isoformat(),
    "snapshot_dir": str(out_dir),
    "days": int(days_raw) if days_raw else None,
    "sources": {
        "pi": {"src": pi_src, **tree_stats(out_dir / "pi")},
        "codex": {"src": codex_src, **tree_stats(out_dir / "codex")},
        "opencode": {"src": opencode_src, **tree_stats(out_dir / "opencode" / "opencode.db")},
        "agy": {"src": agy_src, **tree_stats(out_dir / "agy")},
    },
}
(out_dir / "manifest.json").write_text(json.dumps(manifest, indent=2) + "\n")
print(json.dumps(manifest, indent=2))
PY
