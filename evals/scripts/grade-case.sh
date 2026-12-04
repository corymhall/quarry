#!/usr/bin/env bash
set -euo pipefail

# Reusable script-judge helper for skill-up.
# Reads $QUARRY_EVAL_TRACE if set, or all .quarry-eval-trace.jsonl files under
# the case workspace root ($PWD).
#
# Optional gate:
#   REQUIRE_QUARRY_CALL=1   Fail if shim traces recorded 0 quarry calls (default: 1; set 0 to disable).

python3 - <<'PY'
import json
import os
import sys
from pathlib import Path

explicit_trace = os.environ.get("QUARRY_EVAL_TRACE", "").strip()
require_call = os.environ.get("REQUIRE_QUARRY_CALL", "1") == "1"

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

hops = len(records)
cli_errors = sum(1 for r in records if r.get("exit_code", 0) != 0)
stdout_bytes = sum(int(r.get("stdout_bytes", 0)) for r in records)
duration_ms = round(sum(float(r.get("duration_ms", 0.0)) for r in records), 3)
commands = [" ".join(["quarry", *r.get("args", [])]) for r in records]

summary = {
    "hops": hops,
    "cli_errors": cli_errors,
    "total_stdout_bytes": stdout_bytes,
    "total_duration_ms": duration_ms,
    "trace_files": [str(p) for p in trace_files],
    "commands": commands,
}
print(json.dumps(summary, indent=2))

if require_call and hops == 0:
    print("FAIL: REQUIRE_QUARRY_CALL=1 but shim traces recorded 0 quarry invocations", file=sys.stderr)
    sys.exit(1)
PY
