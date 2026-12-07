#!/usr/bin/env bash
set -euo pipefail

# Telemetry wrapper around `quarry` for evals.
# Pins all four QUARRY_* environment variables when QUARRY_EVAL_CORPUS is set
# so eval runs never leak into live user session directories, and appends one
# JSONL telemetry record per invocation to QUARRY_EVAL_TRACE (or
# $PWD/.quarry-eval-trace.jsonl when QUARRY_EVAL_TRACE is unset).

resolve_script_path() {
  python3 - "$1" <<'PY'
import os, sys
print(os.path.realpath(sys.argv[1]))
PY
}

SCRIPT_PATH="$(resolve_script_path "${BASH_SOURCE[0]}")"
REPO_ROOT="$(cd "$(dirname "$SCRIPT_PATH")/../.." && pwd)"
QUARRY_BIN="${QUARRY_BIN:-$REPO_ROOT/bin/quarry}"

if [ ! -x "$QUARRY_BIN" ]; then
  echo "error: QUARRY_BIN is missing or not executable: $QUARRY_BIN" >&2
  exit 127
fi

if [ -n "${QUARRY_EVAL_CORPUS:-}" ]; then
  if [ -f "$QUARRY_EVAL_CORPUS/env.sh" ]; then
    # shellcheck disable=SC1091
    source "$QUARRY_EVAL_CORPUS/env.sh"
  else
    export QUARRY_PI_SESSIONS_DIR="$QUARRY_EVAL_CORPUS/pi"
    export QUARRY_CODEX_DIR="$QUARRY_EVAL_CORPUS/codex"
    export QUARRY_OPENCODE_DB="$QUARRY_EVAL_CORPUS/opencode/opencode.db"
    export QUARRY_AGY_DIR="$QUARRY_EVAL_CORPUS/agy"
  fi
  export QUARRY_REPO_CACHE="${QUARRY_REPO_CACHE:-}"
fi

TRACE_TARGET="${QUARRY_EVAL_TRACE:-$PWD/.quarry-eval-trace.jsonl}"

exec python3 - "$QUARRY_BIN" "$TRACE_TARGET" "$@" <<'PY'
import fcntl
import json
import os
import re
import subprocess
import sys
import time
from datetime import datetime, timezone
from pathlib import Path

quarry_bin = sys.argv[1]
trace_path = sys.argv[2]
args = sys.argv[3:]

def extract_sessions_searched(argv: list[str], stdout_bytes: bytes, returncode: int):
    if returncode != 0 or "search" not in argv:
        return None
    text = stdout_bytes.decode("utf-8", errors="replace").strip()
    if text.startswith("{"):
        try:
            payload = json.loads(text)
            scope = payload.get("scope")
            if isinstance(scope, dict) and isinstance(scope.get("sessions_searched"), int):
                return scope["sessions_searched"]
        except json.JSONDecodeError:
            pass
    match = re.search(r"sessions searched:\s*(\d+)", text)
    if match:
        return int(match.group(1))
    return None

start_ns = time.monotonic_ns()
proc = subprocess.run([quarry_bin, *args], capture_output=True)
duration_ms = round((time.monotonic_ns() - start_ns) / 1_000_000, 3)

sys.stdout.buffer.write(proc.stdout)
sys.stdout.buffer.flush()
sys.stderr.buffer.write(proc.stderr)
sys.stderr.buffer.flush()

if trace_path:
    trace_file = Path(trace_path)
    trace_file.parent.mkdir(parents=True, exist_ok=True)
    record = {
        "ts": datetime.now(timezone.utc).isoformat(),
        "cwd": os.getcwd(),
        "args": args,
        "exit_code": proc.returncode,
        "stdout_bytes": len(proc.stdout),
        "stderr_bytes": len(proc.stderr),
        "duration_ms": duration_ms,
        "sessions_searched": extract_sessions_searched(args, proc.stdout, proc.returncode),
        "corpus": os.environ.get("QUARRY_EVAL_CORPUS", ""),
    }
    line = json.dumps(record) + "\n"
    with trace_file.open("a", encoding="utf-8") as handle:
        fcntl.flock(handle.fileno(), fcntl.LOCK_EX)
        handle.write(line)
        handle.flush()
        fcntl.flock(handle.fileno(), fcntl.LOCK_UN)

sys.exit(proc.returncode)
PY
