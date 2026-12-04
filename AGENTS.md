# Agents


## Local installation

- Work that changes Go code (`*.go`, `go.mod`, or `go.sum`) is not done until `mise run install-quarry` succeeds and installs the updated binary to `$HOME/.local/bin/quarry`.
- Verify the installed `quarry` on `PATH` reflects the change before reporting completion.


## hk

- Before changing files, inspect the project with `hk run check --safe --format json`.
- Scope checks to the files you changed. For exact filenames, write a NUL-delimited list and use `--files0-from`; use `--cd` instead of changing hk's process-wide directory.
- Inspect each planned command's effect. Prefer `--safe`; never run an unknown or destructive command without explicit user approval.
- Consume normalized diagnostics from JSON/JSONL, preserve raw tool output for debugging, and review the resulting diff after fixes.
- Use `hk run check --safe --format jsonl` for streaming lifecycle events. A final summary is emitted even when a step fails.
