# Quarry Reference

Detailed behavioral contract for Quarry's session discovery, repository scoping, search, pagination, output budgets, and live-session parsing.

> Looking for the quickstart? See [README.md](../README.md).
> Using Quarry from a coding agent? See [skills/quarry/SKILL.md](../skills/quarry/SKILL.md).

---

## Session corpus and overrides

Quarry reads Pi JSONL sessions, Codex rollouts, OpenCode v2 SQLite sessions, and Antigravity CLI (`agy`) transcripts. All sources support `list`, `show`, `search`, `items`, and `read`. Use `--agent pi|codex|opencode|agy` on `list` or cross-session `search` to select one source.

| Agent | Default location | Override |
| --- | --- | --- |
| Pi | `~/.pi/agent/sessions` | `QUARRY_PI_SESSIONS_DIR` |
| Codex | `$CODEX_HOME/sessions` and `$CODEX_HOME/archived_sessions` (`~/.codex` default) | `QUARRY_CODEX_DIR` |
| OpenCode v2 | `$XDG_DATA_HOME/opencode/opencode.db` (`~/.local/share` default) | `QUARRY_OPENCODE_DB` |
| Antigravity CLI (`agy`) | `~/.gemini/antigravity-cli` (`brain/<id>/.system_generated/logs/` and `conversation_summaries.db`) | `QUARRY_AGY_DIR` (`:`-separated) |

- **Repository identity cache:** `$XDG_CACHE_HOME/quarry/repo-cache.json` (defaults to `~/.cache/quarry/repo-cache.json`; override or set to `""` to disable via `QUARRY_REPO_CACHE`).
- Overrides affect only the named source. For an isolated corpus (e.g., a frozen Pi fixture directory), select the agent explicitly:

```sh
QUARRY_PI_SESSIONS_DIR=/path/to/sessions quarry list --agent pi
```

---

## Repository and directory scoping

```sh
quarry list --repo /path/to/repo
quarry list --cwd-tree /path/to/repo
quarry search --repo /path/to/repo --query microvm
```

- `--repo` accepts a Git repository path (including a worktree or subdirectory) or a repository name. Paths compare canonical Git common directories, so linked worktrees outside the main checkout are included while unrelated repositories sharing the same basename are excluded. Git must be installed. Use `./name` to force a relative path.
- Names match the Git common directory's repository name. When Git identity is unavailable, names fall back to a recorded Git remote URL or the saved working directory's basename (inferring the repository name before `.worktrees/` when missing). Because names can match multiple unrelated repositories, prefer a path for precision.
- `--cwd` matches one exact normalized absolute directory. `--cwd-tree` matches that directory and its descendants, not sibling path prefixes. Directory filters do not resolve symlinks. Scope filters combine with AND.

### Deleted working directory resolution

When a session's saved working directory no longer exists, `--repo` resolves membership in order:

1. **Cached Git identity** (`QUARRY_REPO_CACHE`), matching either the recorded Git common directory or a normalized Git remote URL (so moved or re-cloned repositories still match).
2. **Nearest existing ancestor directory** (covering deleted nested worktrees under `<repo>/.worktrees/<branch>`).
3. **Recorded Git remote URLs** in session metadata (such as Codex's `git.repository_url`).
4. **Deleted-path heuristic** comparing the inferred repository directory name against the target repository's directory name and remote repository names: exact matches are included, clearly unrelated deleted repositories are excluded, and ambiguous prefix siblings (such as `<repo>-foo`) remain `unresolved_repository`.

### Pre-filtering and subagent exclusions

- `--since` and `--until` pre-filter out-of-window sessions before repository resolution so older deleted checkouts do not trigger unresolved-repository warnings.
- `agy` sessions whose `conversation_summaries.db` entry records no workspace (`workspace_uris` empty) are excluded as `not_repository` rather than `unresolved_repository`.
- Subagent sessions (`agy` child/system-led sessions, Codex `source` subagents, and OpenCode sessions with `parent_id`) are skipped by catalog scans and ID lookups. Pi `/fork` sessions with `parentSession` remain included.

---

## Search semantics

```sh
quarry search <session> --query "connection refused"
quarry search <session> --query "ERROR" --case-sensitive --format json
quarry search <session> --query "CS0542" --field tool-result --recent-first
quarry search <session> --query "mapping" --field assistant --from-turn 7 --to-turn 10
```

### Session references

A session reference can be an ID, an unambiguous ID prefix, a Pi/Codex/agy JSONL file path, or an OpenCode database reference such as `/path/opencode.db#ses_123`. The `agent` field in JSON and the `AGENT` column in text identify the source.

### Cross-session search

Omit the session reference to search across sessions. Cross-session search accepts `--agent`, `--repo`, `--cwd`, `--cwd-tree`, `--since`, `--until`, `--model`, `--named`, and `--max-per-session` (none of which can be combined with a session reference). `--tool` retains its tool-item filter and restricts sessions to those that called the tool.

- Sessions are ordered by newest activity first, with session ID as tie-breaker.
- Within each session, items retain source order; `--recent-first` reverses only that local order.
- Matches per session are capped at 3 by default (`--max-per-session`, `0` for unlimited), setting `truncated: true` if any session had additional matches. The overall match limit and response byte budget apply to the complete response, not per session.
- Text groups session metadata once per session, followed by compact turn, field, and item references with excerpts. Dates are labeled **last active**, not the dates of matching messages.
- JSON keeps flat `matches` with exact item and source references, storing cross-session metadata once in `sessions` (joined by `session_id`), including working directory, file path, active leaf, and last activity date.
- ID lookup skips unreadable unrelated files; you can also pass the file path directly to `quarry read --item`. Text includes that fallback path when unreadable files are reported or `--diagnostics` is set.

### Coverage and diagnostics

- A short coverage summary follows text matches. JSON reports coverage in `scope`: `sessions_searched`, `excluded_non_repository`, `unresolved_repository`, and `unreadable_files`.
- Existing non-Git directories are normal exclusions, not read failures. Missing or inaccessible directories leave repository membership unknown (which does not establish membership).
- Individual file diagnostics are off by default. Pass `--diagnostics` to show them grouped by directory and reason in text or JSON (`diagnostics`). The response budget removes diagnostic file details before matches and reports `omitted_skipped_files` when requested details were omitted. Default suppression of diagnostics is not result truncation.
- Corrupt or unreadable sessions do not prevent cross-session search of other files; single-session reads and `list` still report parsing errors. Search is uncached and parses each selected active branch on demand.

### Matching, filtering, and ordering

- Search scans the saved active branch (including history before compaction) across user text, assistant text, tool arguments, and tool results using case-insensitive literal matching by default (no regex). It does not search abandoned branches, images, or compaction summaries.
- Each matching item returns its first matching excerpt with a shared `item_id` and turn number. JSON also retains session ID, source entry ID, source position, and tool call ID where applicable.
- Filter with `--field user|assistant|tool-arguments|tool-result` (underscore spellings also accepted), `--tool` (case-insensitive, excludes non-tool fields), `--turn`, `--from-turn`/`--to-turn` (cannot be combined with `--turn`), and `--from-position`/`--to-position` (inclusive 1-based branch entry positions; multiple fields from one entry share that position). Filters combine with AND; out-of-range selections return no matches.
- `--recent-first` reverses source item order. Tool results use their **own result-entry position**, not their calling assistant's position. Within one entry, assistant text precedes tool arguments and calls retain their original order; reversing items reverses those ties too. Ordering uses persisted branch position, not timestamps. A result remains a member of its call's user turn even if another user message arrived before the result. Filtering and ordering happen before match and output limits.
- For tool results, `entry_id` identifies the result entry and `call_entry_id` preserves the calling assistant reference. Tool failures retain `is_error` across listing, search, and reads, including partial reads.

### Limits and truncation

- Defaults: `20` matching fields (`--limit`), `240` Unicode characters per excerpt (`--excerpt-chars`), and `16,000` bytes for the complete response (`--max-output-bytes`, minimum `512`).
- To respect the byte budget, search omits trailing matches rather than emitting incomplete JSON.
- Output distinguishes clipped excerpts, omitted matches, and tool output already truncated in the source. Text marks clipped excerpt boundaries with `…` (additional to the source-character limit). JSON keeps the source excerpt unchanged and reports `excerpt_start_truncated`, `excerpt_end_truncated`, and `excerpt_truncated`. A query longer than the excerpt limit can be clipped; increase `--excerpt-chars` to read the full match.

---

## Shared items (`quarry items`)

```sh
quarry items <session> --turn 4
quarry items <session> --field tool-result --recent-first --format json
```

- Items represent user text, assistant text, tool arguments, or saved tool results. Listing supports the same `--field`, `--tool`, turn, and position filters as search.
- Defaults: `20` items (`--limit`), `240` Unicode characters per preview (`--preview-chars`), and `16,000` total response bytes (`--max-output-bytes`). Each result includes `item_id`, `kind`, source references, branch `position`, content preview, total character count, and truncation status.
- Item IDs are deterministic hashes of session ID, item kind, source entry ID, and call ID. Appending history does not change existing IDs. IDs are not turn numbers, file hashes, or array positions.
- Abandoned-branch items are not exposed. Calls without results have argument items but no result items. No context-window indexing is implied.

---

## Exact-item reads (`quarry read`)

```sh
quarry read <session> --item <item-id> --format json
quarry read <session> --entry <entry-id>
quarry read <session> --call '<full-call-id>' --field result --format json
quarry read <session> --call '<full-call-id>' --field arguments \
  --offset-chars 100 --limit-chars 3000
```

- Specify exactly one selector:
  - `--item <item-id>`: exact item ID from `items` or `search` (no `--field` needed).
  - `--entry <entry-id>`: reads a user or assistant message (`--field text` is optional).
  - `--call <call-id>`: requires `--field arguments` or `--field result`.
- All selectors return normalized visible fields (not raw JSONL records) and include the shared `item_id`. Missing or abandoned IDs produce an error; a call without a saved result reports that the result is not yet available.
- Ranges use zero-based Unicode character offsets. Reads return total and returned character counts, `next_offset_chars`, `has_more`, session ID, branch leaf, and source SHA-256. An offset at the end returns an empty page; an offset beyond the end is an error.
- Defaults: `3,000` characters (`--limit-chars`) and `16,000` total response bytes (`--max-output-bytes`). When the byte budget shortens a page, `response_truncated` is `true` and `next_offset_chars` still provides the exact continuation offset. `source_truncated` separately identifies already-truncated tool output. Arguments are returned as text, so a range may slice across their JSON representation.

---

## Bounded turn and index output (`quarry show`)

- `quarry show` defaults to a `16,000`-byte total response limit (including metadata) for both text and JSON (`--max-output-bytes`, minimum `512`). `--tool-output full` removes the per-tool preview limit, not the total response limit. Turn-based `quarry show` stays grouped by user turn.
- When a turn exceeds the budget, `show` omits trailing tool details first, then earlier assistant messages, then shortens remaining message text, and finally omits aggregate tool-summary rows if needed.
- JSON retains valid structure and reports `truncated`, omitted-item counts, per-message truncation, and `tool_summary_truncated`. Aggregate usage and counts in the session summary describe the source, not just the returned content.
- Index responses omit trailing turns and report `omitted_turns`; select a turn directly or raise the budget to retrieve them. Oversized metadata returns an error rather than invalid or oversized output.

---

## Live-session snapshots and per-agent notes

- **Pi, Codex, and agy:** `list`, `items`, `show`, `search`, and `read` parse a snapshot bounded to the file size observed at open time. An incomplete JSON value at an unterminated tail is ignored, setting `incomplete_tail: true` in JSON and emitting a warning in text; retry once the writer flushes the record. Complete final records without a trailing newline are accepted. Invalid tokens, malformed complete records, incomplete newline-terminated records, and incomplete headers remain errors.
- **Source SHA-256:** Covers the observed bytes (including any ignored partial tail). It identifies that snapshot without locking the writer, assuming append-only writes. Response limits bound emitted output, not parsing memory or CPU.
- **OpenCode v2:** Uses read-only SQLite transactions, including uncheckpointed WAL data. Its SHA-256 covers logical session metadata and ordered message rows rather than the raw database file. Completed and failed tools expose result items, pending tools expose arguments only, source truncation is preserved, and reverted messages are excluded. Earlier OpenCode storage formats are not supported.
- **Codex:** Reads response items rather than their event mirrors to prevent duplicate messages. Function calls and custom tool calls retain paired results, with custom tool inputs as JSON strings. Token records are preferred over legacy token-count events when present to avoid double counting. Reasoning, images, and compaction summaries are excluded from searchable visible text.
- **Antigravity CLI (`agy`):** Prefers `transcript_full.jsonl` and falls back to `transcript.jsonl` (marking `source_truncated` when `content` or `tool_calls` were truncated). Titles and workspace working directories are read from `conversation_summaries.db` when available; missing or unreadable summary metadata does not hide top-level transcript evidence. Model thinking blocks and checkpoint compaction summaries are excluded from searchable visible text, while checkpoint token usage is preserved.
