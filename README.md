<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/banner-dark.jpg">
    <source media="(prefers-color-scheme: light)" srcset="assets/banner-light.jpg">
    <img alt="Quarry — Local-first CLI for mining coding-agent sessions" src="assets/banner-dark.jpg" width="100%">
  </picture>
</p>

<p align="center">
  <strong>Mine your local coding-agent sessions like code search.</strong><br>
  Local-first CLI for Pi, Codex, OpenCode v2, and Antigravity CLI (<code>agy</code>).
</p>

<p align="center">
  <a href="#paste-this-into-your-coding-agent">Get started</a> ·
  <a href="#how-it-works">How it works</a> ·
  <a href="#supported-agents">Supported agents</a> ·
  <a href="#install">Install</a> ·
  <a href="skills/quarry/SKILL.md">Agent skill</a> ·
  <a href="docs/reference.md">Reference</a>
</p>

## Paste this into your coding agent

```text
Install Quarry (https://github.com/corymhall/quarry) so you can search my past coding-agent sessions:
1. Install the `quarry` CLI (`go install github.com/corymhall/quarry@latest`, or build from source) and make sure `quarry` is on PATH.
2. Install the `quarry` agent skill from `skills/quarry/SKILL.md` in that repo into my agent skills directory.
3. Verify it works by running `quarry list --limit 5` and summarize which agent sessions it found.
```

> [!TIP]
> **Already set up?** Point your coding agent straight at [`skills/quarry/SKILL.md`](skills/quarry/SKILL.md) instead of this README—the skill teaches the bounded *locate → inspect → read* workflow directly.

---

## Why Quarry?

Coding agents leave behind gold mines of context—decisions, dead ends, stack traces, and exact command outputs—scattered across JSONL logs, rollouts, and SQLite databases in four different tools and long-deleted Git worktrees.

Grepping raw session logs returns walls of escaped JSON, and pasting whole transcripts into a new chat burns your context window. **Quarry** turns your local session history into a fast, bounded search-and-read tool: locate the exact turn or tool result across repos and agents, then pull only the slice you need.

---

## How it works

Quarry treats session archaeology like a three-step dig:

1. **Survey (`quarry list`)** — Discover sessions scoped to a Git repository (including linked and deleted worktrees), directory tree, agent, or time window.
2. **Prospect (`quarry search`)** — Run literal cross-session search across user prompts, assistant replies, tool arguments, and tool outputs.
3. **Extract (`quarry read` / `quarry show` / `quarry items`)** — Pull an exact paginated item by its stable ID, or inspect a single bounded turn for surrounding context.

### Quickstart

```sh
# 1. List recent sessions for a repository (works across linked & deleted worktrees)
quarry list --repo /path/to/repo

# 2. Search across all sessions for that repo
quarry search --repo /path/to/repo --query "connection refused"

# 3. Narrow to tool outputs or a single agent
quarry search --agent codex --field tool-result --query "CS0542" --recent-first

# 4. Read the exact item returned by search (paginated, bounded)
quarry read <session-id> --item <item-id>

# 5. Pull surrounding context for a turn when you need the bigger picture
quarry show <session-id> --turn 4
```

Every command supports `--format json` for scripts and agent tool calls.

---

## Designed for humans and agents

- **One CLI, four agents** — Normalizes Pi, Codex, OpenCode v2, and Antigravity CLI (`agy`) behind the same five commands and shared item model.
- **Worktree-aware scoping** — `--repo` resolves canonical Git common directories, recorded remote URLs, and a local identity cache so history still matches after worktrees are deleted.
- **Bounded by default** — Responses enforce a 16 KB output budget with explicit truncation metadata, preventing runaway terminal dumps or context blowups.
- **Stable item IDs & paging** — Search, listing, and reads share deterministic item hashes with zero-based character-offset pagination (`--offset-chars`, `--limit-chars`).
- **Local-first & live-session safe** — Reads active append-only logs and SQLite WAL databases read-only. No daemon, no indexing step, nothing leaves your machine.

---

## Supported agents

| Agent | `--agent` | Default location | Override |
| --- | --- | --- | --- |
| **Pi** | `pi` | `~/.pi/agent/sessions` | `QUARRY_PI_SESSIONS_DIR` |
| **Codex** | `codex` | `$CODEX_HOME/{sessions,archived_sessions}` (`~/.codex`) | `QUARRY_CODEX_DIR` |
| **OpenCode v2** | `opencode` | `$XDG_DATA_HOME/opencode/opencode.db` | `QUARRY_OPENCODE_DB` |
| **Antigravity CLI** | `agy` | `~/.gemini/antigravity-cli` | `QUARRY_AGY_DIR` (`:`-separated) |

See [docs/reference.md](docs/reference.md) for per-agent parsing notes, `QUARRY_REPO_CACHE`, and snapshot guarantees.

---

## Install

With Go:

```sh
go install github.com/corymhall/quarry@latest
```

From source with [`mise`](https://mise.jdx.dev/):

```sh
mise run build
mise run install-quarry
```

---

## Commands at a glance

| Command | What it does |
| --- | --- |
| `quarry list` | List sessions filtered by `--repo`, `--cwd`, `--cwd-tree`, `--agent`, or date range |
| `quarry search` | Literal search across sessions or within one session, returning excerpts and item IDs |
| `quarry items` | List normalized items (user, assistant, tool arguments, tool results) for a session |
| `quarry read` | Paginated read of an exact item (`--item`), message (`--entry`), or tool call (`--call`) |
| `quarry show` | Bounded turn index or single-turn context view with recorded token usage |

Run `quarry <command> --help` for full flag lists.

---

## Documentation & development

- **For coding agents:** [`skills/quarry/SKILL.md`](skills/quarry/SKILL.md) — ready-to-install agent skill for querying past sessions from evidence.
- **Full specification:** [`docs/reference.md`](docs/reference.md) — repository resolution order, coverage diagnostics, truncation budgets, live-session snapshots, and JSON contracts.
- **Run tests:**
  ```sh
  go test ./...
  ```
