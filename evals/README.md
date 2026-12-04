# Quarry Evals

Quarry uses a two-layer evaluation setup:

1. **Layer 1 (`eval_test.go`)**: Fast, deterministic Go tests and benchmarks for retrieval scent, ordering, error flags, and latency across both the checked-in public corpus and a frozen local snapshot of real sessions.
2. **Layer 2 (`eval.yaml` + `cases/`)**: Closed-loop agent evaluations using [`alibaba/skill-up`](https://github.com/alibaba/skill-up) to test `quarry` together with [`skills/quarry/SKILL.md`](../skills/quarry/SKILL.md).

---

## 1. Layer 1: Deterministic Go evals & benchmarks

Run against the checked-in synthetic corpus (`evals/public/corpus/`):

```sh
go test -v ./evals/...
go test -bench=. -benchtime=5x ./evals/...
```

## 2. Freeze a local real-session snapshot

Never benchmark or compare features against live `~/.pi` / `~/.codex` / `~/.gemini/antigravity-cli` directories, because ongoing work changes the corpus between runs. Freeze a read-only snapshot outside the repo (defaults to `${XDG_DATA_HOME:-$HOME/.local/share}/quarry-evals/<timestamp>`):

```sh
./evals/scripts/snapshot-corpus.sh --days 60
```

This copies Pi and Codex `.jsonl` files, backs up `opencode.db` and `agy`'s `conversation_summaries.db` safely via `sqlite3 .backup` (capturing WAL frames), copies only `agy`'s `brain/*/.system_generated/logs/transcript*.jsonl`, and writes `env.sh` + `manifest.json`.

Then profile that frozen snapshot with Layer 1:

```sh
QUARRY_EVAL_CORPUS="$HOME/.local/share/quarry-evals/<timestamp>" \
  go test -count=1 -v -run TestLocalCorpusProfile ./evals/...
```

This reports per-agent session counts, `list_ms`, per-query `first_ms` / `repeat_ms`, unresolved/unreadable coverage, and how many top-20 matches came from a single noisy session. Set `QUARRY_EVAL_REPO` optionally to profile Git-scoped queries.

## 3. Layer 2: Agent evals with `skill-up`

`skill-up` is managed in [`mise.toml`](../mise.toml). Install it with:

```sh
mise install
```

Build `bin/quarry`, expose `evals/scripts/quarry-shim.sh` as `quarry` on `PATH`, and pin `QUARRY_EVAL_CORPUS`. Leave `QUARRY_EVAL_TRACE` unset for multi-case runs so the shim writes `.quarry-eval-trace.jsonl` inside each case's isolated workspace (avoiding trace accumulation across cases or `--baseline` arms). Set `QUARRY_EVAL_TRACE` only when tracing a single standalone command.

```sh
go build -o bin/quarry .

mkdir -p evals/runs/bin
ln -sf "$PWD/evals/scripts/quarry-shim.sh" evals/runs/bin/quarry

export PATH="$PWD/evals/runs/bin:$PATH"
export QUARRY_BIN="$PWD/bin/quarry"
export QUARRY_EVAL_CORPUS="$PWD/evals/public/corpus"

mise exec -- skill-up validate evals/eval.yaml
mise exec -- skill-up run evals/eval.yaml --output-dir evals/runs/public
```

(`REQUIRE_QUARRY_CALL` defaults to `1` in `evals/scripts/grade-case.sh`; set `REQUIRE_QUARRY_CALL=0` only when allowing zero-call runs.)

To run an A/B comparison with vs. without `SKILL.md`:

```sh
mise exec -- skill-up run evals/eval.yaml --baseline --output-dir evals/runs/public-ab
```

### Private local cases

Keep real-session eval configs and tasks out of git (under `evals/local/` — gitignored — or directly inside your snapshot directory under `~/.local/share/quarry-evals/<snapshot>/`). Start from [`evals/local.example.yaml`](local.example.yaml) and point `QUARRY_EVAL_CORPUS` at your frozen snapshot before running `skill-up`.
