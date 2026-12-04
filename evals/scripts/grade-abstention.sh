#!/usr/bin/env bash
set -euo pipefail

# Self-contained script judge for abstention cases.
# Reads $QUARRY_EVAL_TRACE if set, or all .quarry-eval-trace.jsonl files under
# the case workspace root ($PWD), and requires at least one successful scoped
# `quarry search` with:
#   - exit_code == 0
#   - sessions_searched > 0
#   - --cwd matching EXPECTED_CWD (default: /work/acme)
#   - --query containing REQUIRE_QUERY_SUBSTRING (default: redis)

python3 - <<'PY'
import json
import os
import sys
from pathlib import Path

explicit_trace = os.environ.get("QUARRY_EVAL_TRACE", "").strip()
expected_cwd = os.environ.get("EXPECTED_CWD", "/work/acme").rstrip("/") or "/"
require_query_sub = os.environ.get("REQUIRE_QUERY_SUBSTRING", "redis").strip().lower()

trace_files = []
if explicit_trace:
    p = Path(explicit_trace)
    if p.is_file():
        trace_files.append(p)
else:
    trace_files = sorted(Path(".").rglob(".quarry-eval-trace.jsonl"))

records = []
for tf in trace_files:
    for raw in tf.read_text(encoding="utf-8").splitlines():
        raw = raw.strip()
        if raw:
            records.append(json.loads(raw))

def flag_value(args: list[str], name: str):
    prefix = name + "="
    value = None
    idx = 0
    while idx < len(args):
        tok = args[idx]
        if tok == "--":
            break
        if tok == name and idx + 1 < len(args):
            value = args[idx + 1]
            idx += 2
            continue
        if tok.startswith(prefix):
            value = tok[len(prefix):]
        idx += 1
    return value

def is_matching_search(rec: dict) -> bool:
    if rec.get("exit_code", 1) != 0:
        return False
    args = [str(a) for a in rec.get("args", [])]
    if not args or args[0] != "search":
        return False
    searched = rec.get("sessions_searched")
    if not isinstance(searched, int) or searched <= 0:
        return False
    cwd_val = flag_value(args[1:], "--cwd")
    if cwd_val is None or (cwd_val.rstrip("/") or "/") != expected_cwd:
        return False
    query_val = flag_value(args[1:], "--query")
    if query_val is None:
        return False
    return not require_query_sub or require_query_sub in query_val.lower()

hops = len(records)
cli_errors = sum(1 for r in records if r.get("exit_code", 0) != 0)
stdout_bytes = sum(int(r.get("stdout_bytes", 0)) for r in records)
duration_ms = round(sum(float(r.get("duration_ms", 0.0)) for r in records), 3)
matching_searches = sum(1 for r in records if is_matching_search(r))
commands = [" ".join(["quarry", *r.get("args", [])]) for r in records]

summary = {
    "hops": hops,
    "cli_errors": cli_errors,
    "total_stdout_bytes": stdout_bytes,
    "total_duration_ms": duration_ms,
    "matching_searches": matching_searches,
    "trace_files": [str(p) for p in trace_files],
    "commands": commands,
}
print(json.dumps(summary, indent=2))

if hops == 0:
    print("FAIL: shim traces recorded 0 quarry invocations", file=sys.stderr)
    sys.exit(1)

if matching_searches == 0:
    print(
        f"FAIL: no successful `quarry search --cwd {expected_cwd} --query ...{require_query_sub}...` with sessions_searched > 0 was recorded",
        file=sys.stderr,
    )
    sys.exit(1)
PY
