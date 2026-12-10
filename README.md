<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/banner-dark.jpg">
    <source media="(prefers-color-scheme: light)" srcset="assets/banner-light.jpg">
    <img alt="Quarry — Local-first CLI for mining coding-agent sessions" src="assets/banner-dark.jpg" width="100%">
  </picture>
</p>

# Quarry

Quarry is a local-first CLI for mining and inspecting saved coding-agent sessions across Pi, Codex, OpenCode v2, and Antigravity CLI (`agy`). It supports repository-scoped discovery, literal cross-session search, deterministic item listing, bounded turn views, and paginated exact-item reads.

## Agent skill

The [`quarry`](skills/quarry/SKILL.md) skill teaches coding agents how to run bounded session queries and answer questions about past work from evidence.

## Build and install

```sh
mise run build
mise run install-quarry
```

Or with Go:

```sh
go install github.com/corymhall/quarry@latest
```

## Session corpus

Quarry reads Pi JSONL sessions, Codex rollouts, OpenCode v2 SQLite sessions, and Antigravity CLI (`agy`) transcripts. All sources support `list`, `show`, `search`, `items`, and `read`. Use `--agent pi|codex|opencode|agy` on `list` or cross-session `search` to select one source.

```sh
quarry list --agent codex
quarry search --agent opencode --query "connection refused"
```

Default locations and overrides:

| Agent | Default | Override |
| --- | --- | --- |
| Pi | `~/.pi/agent/sessions` | `QUARRY_PI_SESSIONS_DIR` |
| Codex | `$CODEX_HOME/sessions` and `$CODEX_HOME/archived_sessions`, with `~/.codex` as the default home | `QUARRY_CODEX_DIR` |
| OpenCode v2 | `$XDG_DATA_HOME/opencode/opencode.db`, with `~/.local/share` as the default data home | `QUARRY_OPENCODE_DB` |
| agy | `~/.gemini/antigravity-cli` (`brain/<id>/.system_generated/logs/` and `conversation_summaries.db`) | `QUARRY_AGY_DIR` (supports `:`-separated directories) |

Repository identity cache: `$XDG_CACHE_HOME/quarry/repo-cache.json` (defaults to `~/.cache/quarry/repo-cache.json`; override or set to `""` to disable via `QUARRY_REPO_CACHE`).

Overrides change only the named source. For a frozen Pi corpus, select Pi explicitly.

```sh
QUARRY_PI_SESSIONS_DIR=/path/to/sessions quarry list --agent pi
```

## Repository and directory scope

```sh
quarry list --repo /path/to/repo
quarry list --cwd-tree /path/to/repo
quarry search --repo /path/to/repo --query microvm
```

`--repo` accepts a Git repository path (including a worktree or a subdirectory) or a repository name. Paths compare canonical Git common directories, so they include linked worktrees outside the main repository directory and exclude unrelated repositories with the same name. Git must be installed. Use `./name` to select a relative path explicitly.

Names match the Git common directory's repository name. For compatibility, when Git identity is unavailable, names fall back to a recorded Git remote URL or the saved working directory's basename (inferring the repository name before `.worktrees/` when missing). Names can select multiple unrelated repositories; use a path for precise selection.

When a session's saved working directory has been deleted, `--repo` resolves membership in order:

1. Cached Git identity (`QUARRY_REPO_CACHE`), matching either the recorded Git common directory or a normalized Git remote URL (so moved or re-cloned repositories still match).
2. Nearest existing ancestor directory (covering deleted nested worktrees under `<repo>/.worktrees/<branch>`).
3. Recorded Git remote URLs in session metadata (such as Codex's `git.repository_url`).
4. Deleted-path heuristic comparing the inferred repository directory name against the target repository's directory name and remote repository names: exact matches are included, clearly unrelated deleted repositories are excluded, and ambiguous prefix siblings (such as `<repo>-foo`) remain `unresolved_repository`.

`--since` and `--until` pre-filter out-of-window sessions before repository resolution so older deleted checkouts do not trigger unresolved-repository warnings. `agy` sessions whose `conversation_summaries.db` entry records no workspace (`workspace_uris` empty) are excluded as `not_repository` rather than `unresolved_repository`. Subagent sessions (`agy` child/system-led sessions, Codex `source` subagents, and OpenCode sessions with `parent_id`) are skipped by catalog scans and ID lookups (Pi `/fork` sessions with `parentSession` remain included).

`--cwd` matches one exact normalized absolute directory. `--cwd-tree` matches that directory and its descendants, not sibling path prefixes. These directory filters do not resolve symlinks. Scope filters combine with AND.

## Search session contents

```sh
quarry search <session> --query "connection refused"
quarry search <session> --query "ERROR" --case-sensitive --format json
quarry search <session> --query "CS0542" --field tool-result --recent-first
quarry search <session> --query "mapping" --field assistant --from-turn 7 --to-turn 10
quarry show <session> --turn 4
```

Omit the session reference to search across sessions. Cross-session search accepts `--agent`, `--repo`, `--cwd`, `--cwd-tree`, `--since`, `--until`, `--model`, `--named`, and `--max-per-session`. These flags cannot be combined with a session reference. `--tool` retains its existing tool-item filter and also restricts sessions to those that called the tool.

Cross-session results group sessions by newest activity first, with session ID as the tie-breaker. Within each session, items retain source order; `--recent-first` reverses only that local order. Cross-session search caps matches per session at 3 by default (`--max-per-session`, `0` for unlimited), setting `truncated: true` if any session had additional matches. The match limit and response byte budget apply to the complete response, not to each session.

Search is a locator: use its session and item IDs with `quarry read <session> --item <item-id>`, then read a turn only when you need surrounding context. Text shows session metadata once per group, followed by compact turn, field, and item references with excerpts. Dates are labeled **last active**; they are not dates of the matching messages. JSON keeps flat `matches` with exact item and source references; cross-session metadata is stored once in `sessions`, joined by `session_id`. Each session record includes its working directory, file path, active leaf, and last activity date. ID lookup skips unreadable unrelated files, and you can also pass the file path directly to `quarry read --item`. Text includes that fallback path when unreadable files are reported, or when `--diagnostics` is set.

A short coverage summary follows text matches. JSON reports coverage in `scope`: `sessions_searched`, `excluded_non_repository`, `unresolved_repository`, and `unreadable_files`. Existing non-Git directories are normal exclusions, not read failures. Missing or inaccessible directories leave repository membership unknown. These counts describe the scan; unknown membership does not establish that a session belongs to the requested repository.

Individual file diagnostics are off by default. Add `--diagnostics` to show them grouped by directory and reason, in text or JSON (`diagnostics`). The response budget removes diagnostic file details before matches and reports `omitted_skipped_files` when requested details were omitted. Default suppression of diagnostics is not result truncation. Corrupt or unreadable sessions do not prevent cross-session search of other files; single-session reads and list still report parsing errors. Search is uncached and reads each selected active branch.

A session reference can be an ID, an unambiguous ID prefix, a Pi, Codex, or agy JSONL file path, or an OpenCode database reference such as `/path/opencode.db#ses_123`. The `agent` field in JSON and the AGENT column in text identify the source. Search scans the saved active branch, including history before compaction. It searches user text, assistant text, tool arguments, and tool results with case-insensitive literal matching by default (no regex).

Each matching item returns its first matching excerpt with a shared `item_id` and turn number. JSON also retains session ID, source entry ID, source position, and tool call ID where applicable. Listing, search, and reads share the same item content and identities. Results use active-branch source-entry order. Use `quarry show --turn` to read surrounding context.

Use `--field user|assistant|tool-arguments|tool-result` to select evidence types (underscore spellings also work). `--tool` matches tool names case-insensitively and excludes non-tool fields. Filters combine with AND. Select one turn with `--turn`, or an inclusive range with `--from-turn` and/or `--to-turn`; these cannot be combined with `--turn`. Use `--from-position` and/or `--to-position` (inclusive, 1-based branch entry positions) to read a tail after a match or bound a span; multiple fields from one entry share that entry's position. Selections with no existing turns or positions return no matches.

`--recent-first` reverses source item order. Tool results use their **own result-entry position**, not their calling assistant's position. Within one entry, assistant text precedes tool arguments, and calls retain their original order; reversing items reverses these ties too. Ordering uses persisted branch position, not timestamps. A result remains a member of its call's user turn even if another user message arrived before the result. Filtering and ordering happen before match and output limits.

For tool results, `entry_id` identifies the result entry and `call_entry_id` preserves the calling assistant reference. Tool failures retain `is_error` across listing, search, and reads, including partial reads. Turn-based `quarry show` remains grouped by user turn.

Defaults are 20 matching fields, 240 Unicode characters per excerpt, and 16,000 bytes for the complete response. Adjust these with `--limit`, `--excerpt-chars`, and `--max-output-bytes` (minimum 512). To meet the response limit, search omits trailing matches rather than emitting incomplete JSON. Output distinguishes clipped excerpts, omitted matches, and tool output already truncated in the source. Text marks clipped excerpt boundaries with `…`; these display markers are additional to the source-character limit. JSON keeps the source excerpt unchanged and supplies `excerpt_start_truncated` and `excerpt_end_truncated` alongside `excerpt_truncated`. A query longer than the excerpt limit can be clipped; increase `--excerpt-chars` to read the full match.

Search reads and parses the session on each call. It does not search abandoned branches, images, or compaction summaries.

### List shared items

```sh
quarry items <session> --turn 4
quarry items <session> --field tool-result --recent-first --format json
```

Items are user text, assistant text, tool arguments, or saved tool results. Listing supports the same field, tool, turn, and position filters as search. Defaults are 20 items, 240 Unicode characters per preview (`--preview-chars`), and 16,000 total response bytes (`--max-output-bytes`). Each result includes `item_id`, `kind`, source references, branch `position`, content preview, total character count, and truncation status. The byte budget can omit trailing items; increase `--limit`/`--max-output-bytes` or narrow filters to retrieve them.

Item IDs are deterministic hashes of session ID, item kind, source entry ID, and call ID. Appending history does not change existing IDs. IDs are not turn numbers, file hashes, or array positions. Abandoned-branch items are not exposed. Calls without results have argument items but no result items. The catalog builds this view from normalized source fields while retaining the turn view. No context-window indexing is implied.

### Exact-item reads

```sh
quarry read <session> --item <item-id> --format json
quarry read <session> --entry <entry-id>
quarry read <session> --call '<full-call-id>' --field result --format json
quarry read <session> --call '<full-call-id>' --field arguments \
  --offset-chars 100 --limit-chars 3000
```

Use `--item` with an exact item ID returned by listing or search; no field selector is needed. The existing selectors remain available: `--entry` reads a user or assistant message (`--field text` is optional), and `--call` requires `--field arguments` or `--field result`. Specify exactly one selector. All selectors read the shared item content and return its item ID. Tool results include their result entry ID; use the item ID or call ID to read them. These are normalized visible fields, not raw JSONL records. Missing or abandoned IDs produce an error. A call without a saved result reports that the result is not yet available.

Ranges use zero-based Unicode character offsets. Reads return total and returned character counts, `next_offset_chars`, and `has_more`, plus the session ID, branch leaf, and source SHA-256. An offset at the end returns an empty page; an offset beyond the end is an error. Default limits are 3,000 characters and 16,000 total response bytes. If the byte budget shortens a page, `response_truncated` is true and `next_offset_chars` still gives the correct continuation point. `source_truncated` separately identifies already-truncated tool output. Arguments are returned as text; a range can be a fragment of their JSON representation.

### Bounded turn and index output

`quarry show` defaults to a 16,000-byte total response limit, including metadata, for both text and JSON. `--max-output-bytes` changes this limit (minimum 512). `--tool-output full` removes the per-tool preview limit, not the total response limit.

When a turn exceeds the budget, `show` omits trailing tool details first, then earlier assistant messages, then shortens the remaining message text. If necessary, it omits aggregate tool-summary rows too. JSON retains valid structure and reports `truncated`, omitted-item counts, per-message truncation, and `tool_summary_truncated`. Aggregate usage and counts in the session summary describe the source, not just the returned content. Text includes a truncation notice. Index responses omit trailing turns and report `omitted_turns`; select a turn directly or increase the budget to retrieve omitted turns. Oversized metadata produces an error rather than an invalid or oversized response.

### Live-session snapshots

For Pi, Codex, and agy, `list`, `items`, `show`, `search`, and `read` parse a snapshot bounded to the file size observed at opening. An incomplete JSON value at the unterminated end is ignored, with `incomplete_tail: true` in JSON and a warning in text. Retry after the writer finishes the record. Complete final records without a newline are accepted. Invalid tokens, malformed complete records, incomplete newline-terminated records, and incomplete headers remain errors.

The source SHA-256 covers the observed bytes, including any ignored partial tail. It identifies that snapshot, not a promise that the live file has stopped changing. These reads assume append-only logging during a query; they do not lock the writer. Response limits bound emitted output, not the memory or work required to parse a session. OpenCode v2 reads use read-only SQLite transactions, including uncheckpointed WAL data. Its SHA-256 identifies the logical session metadata and ordered message rows, rather than the database file. Completed and failed tools expose result items, pending tools expose arguments only, and source truncation is preserved. Reverted messages are excluded. Earlier OpenCode storage formats are not supported.

Codex reads response items rather than their event mirrors, preventing duplicate messages. Function calls and custom tool calls retain their paired results. Custom tool inputs are JSON strings. Token records are preferred over legacy token-count events when present, avoiding double counting. Reasoning, images, and compaction summaries are excluded from searchable visible text.

Antigravity CLI (`agy`) prefers `transcript_full.jsonl` and falls back to `transcript.jsonl` (marking `source_truncated` when `content` or `tool_calls` were truncated). Titles and workspace working directories are read from `conversation_summaries.db` when available; missing or unreadable summary metadata does not hide top-level transcript evidence. Model thinking blocks and checkpoint compaction summaries are excluded from searchable visible text, while checkpoint token usage is preserved. Subagent sessions are excluded from catalog scans and ID lookups.

## Test

```sh
go test ./...
```
