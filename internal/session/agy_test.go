package session

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDefaultCatalogUsesConfiguredAgyDir checks the QUARRY_AGY_DIR override.
func TestDefaultCatalogUsesConfiguredAgyDir(t *testing.T) {
	t.Setenv(AgyDirEnv, "/tmp/frozen-agy-dir")
	catalog := DefaultCatalog()
	found := false
	for _, adapter := range catalog.adapters {
		if agy, ok := adapter.(*AgyAdapter); ok {
			found = true
			if agy.Dir != "/tmp/frozen-agy-dir" {
				t.Fatalf("AgyAdapter.Dir = %q, want /tmp/frozen-agy-dir", agy.Dir)
			}
		}
	}
	if !found {
		t.Fatal("DefaultCatalog() did not register AgyAdapter")
	}
}

// TestAgyTranscriptAndMetadata verifies agy discovery, metadata DB loading,
// tool-call pairing, usage accounting, thinking/checkpoint exclusion, and live
// partial-tail snapshots.
//
//nolint:gocognit // End-to-end assertions for one normalized agy session.
func TestAgyTranscriptAndMetadata(t *testing.T) {
	appDir := t.TempDir()
	sessionID := "aaaa1111-2222-3333-4444-555555555555"
	writeAgySummariesDB(t, appDir, []agySummaryRow{
		{
			id:            sessionID,
			title:         "Investigate cache behavior",
			workspaceURIs: `["file:///work/my%20project","file:///work/secondary"]`,
		},
	})
	records := []string{
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-02T15:00:00Z","content":"<USER_REQUEST>\nCheck café cache & logs\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nThe current local time is: 2026-12-02T10:00:00-05:00.\n</ADDITIONAL_METADATA>\n<USER_SETTINGS_CHANGE>\nModel changed\n</USER_SETTINGS_CHANGE>"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-02T15:00:01Z","model":"gemini-test-high","input_tokens":1000,"cache_read_tokens":200,"output_tokens":50,"thinking":"secret internal reasoning","content":"Checking files now.","tool_calls":[{"name":"read_file","args":{"Path":"app.go"}},{"name":"run_command","args":{"CommandLine":"go test ./..."}}]}`,
		`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"ERROR","error":"file does not exist","created_at":"2026-12-02T15:00:02Z","content":"Encountered error: file does not exist"}`,
		`{"step_index":3,"source":"MODEL","type":"GENERIC","status":"RUNNING","created_at":"2026-12-02T15:00:03Z","content":"Tool is running as a background task with task id: task-1"}`,
		`{"step_index":4,"source":"SYSTEM","type":"SYSTEM_MESSAGE","status":"DONE","created_at":"2026-12-02T15:00:04Z","content":"The following is a <SYSTEM_MESSAGE> not actually sent by the user.\n<SYSTEM_MESSAGE>\nBackground task task-1 finished.\n</SYSTEM_MESSAGE>"}`,
		`{"step_index":5,"source":"SYSTEM","type":"CHECKPOINT","status":"DONE","created_at":"2026-12-02T15:00:05Z","input_tokens":100,"cache_read_tokens":300,"output_tokens":20,"content":"compaction summary hidden from search"}`,
		`{"step_index":6,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-02T15:00:06Z","model":"gemini-test-high","input_tokens":400,"cache_read_tokens":900,"output_tokens":30,"content":"All done with café cache."}`,
	}
	fullPath := writeAgyTranscript(t, appDir, sessionID, agyFullTranscript, strings.Join(records, "\n")+"\n")
	// Compact transcript should be ignored when transcript_full.jsonl exists.
	writeAgyTranscript(t, appDir, sessionID, agyCompactTranscript, `{"step_index":0,"type":"USER_INPUT","created_at":"2026-12-02T15:00:00Z","content":"compact version"}`+"\n")

	catalog := NewCatalog(NewPiAdapter(""), NewCodexAdapter(""), NewOpenCodeAdapter(""), NewAgyAdapter(appDir))

	listed, err := catalog.List(t.Context(), ListFilter{
		Agent: agyAgent,
		CWD:   "/work/my project",
		Model: "gemini-test-high",
		Tool:  "run_command",
		Named: true,
	})
	if err != nil || len(listed) != 1 || listed[0].ID != sessionID {
		t.Fatalf("List() = %+v, %v", listed, err)
	}

	detail, err := catalog.Get(t.Context(), "aaaa1111")
	if err != nil {
		t.Fatalf("Get() by prefix error = %v", err)
	}
	if detail.Summary.Agent != agyAgent || detail.Summary.Name != "Investigate cache behavior" || detail.Summary.CWD != "/work/my project" {
		t.Fatalf("summary = %+v", detail.Summary)
	}
	if detail.Summary.FilePath != fullPath || detail.Summary.ActiveLeafID != "step_6" {
		t.Fatalf("provenance = %+v", detail.Summary)
	}
	// ContextTokens = (1000+200) + (100+300) + (400+900) = 2900; Output = 50+20+30 = 100.
	if detail.Summary.Usage.ContextTokens != 2900 || detail.Summary.Usage.Output != 100 || detail.Summary.Usage.TotalTokens != 3000 {
		t.Fatalf("usage = %+v", detail.Summary.Usage)
	}
	if len(detail.Turns) != 1 {
		t.Fatalf("turns = %d, want 1", len(detail.Turns))
	}
	turn := detail.Turns[0]
	if turn.User.Text != "Check café cache & logs" {
		t.Fatalf("user text = %q", turn.User.Text)
	}
	if len(turn.Assistants) != 2 || turn.Assistants[0].Text != "Checking files now." || turn.Assistants[1].Text != "All done with café cache." {
		t.Fatalf("assistants = %+v", turn.Assistants)
	}
	if len(turn.ToolCalls) != 2 {
		t.Fatalf("tool calls = %+v", turn.ToolCalls)
	}
	if call0 := turn.ToolCalls[0]; call0.ID != "step_1:call_0" || call0.Name != "read_file" || !call0.IsError || call0.ResultEntryID != "step_2" {
		t.Fatalf("call0 = %+v", call0)
	}
	if call1 := turn.ToolCalls[1]; call1.ID != "step_1:call_1" || call1.Name != "run_command" || call1.IsError || !strings.Contains(call1.Output, "task-1") {
		t.Fatalf("call1 = %+v", call1)
	}

	// Thinking, metadata wrappers, and checkpoint text must stay excluded.
	for _, hidden := range []string{"secret internal reasoning", "ADDITIONAL_METADATA", "compaction summary"} {
		res, searchErr := catalog.Search(t.Context(), sessionID, SearchOptions{Query: hidden, Limit: 10, ExcerptChars: 80})
		if searchErr != nil || len(res.Matches) != 0 {
			t.Fatalf("hidden query %q matched %+v, %v", hidden, res, searchErr)
		}
	}

	// Direct file path reference resolves metadata from sibling conversation_summaries.db.
	direct, err := catalog.Get(t.Context(), fullPath)
	if err != nil || direct.Summary.ID != sessionID || direct.Summary.CWD != "/work/my project" || direct.Summary.Name != "Investigate cache behavior" {
		t.Fatalf("direct Get() = %+v, %v", direct, err)
	}

	// Live partial tail is tolerated while keeping item IDs stable.
	found, err := catalog.Search(t.Context(), fullPath, SearchOptions{Query: "café cache", Field: "user", Limit: 5, ExcerptChars: 80})
	if err != nil || len(found.Matches) != 1 {
		t.Fatalf("search = %+v, %v", found, err)
	}
	appendSessionBytes(t, fullPath, []byte(`{"step_index":7,"type":"PLANNER_RESPONSE","content":"in progress`))
	read, err := catalog.ReadItem(t.Context(), fullPath, ReadOptions{ItemID: found.Matches[0].ItemID, LimitChars: 10})
	if err != nil || !read.IncompleteTail || read.Content != "Check café" || !read.HasMore {
		t.Fatalf("live read = %+v, %v", read, err)
	}
}

// TestAgySubagentExclusionAndCompactFallback verifies that agy subagents (both
// DB-linked and SYSTEM_MESSAGE-led transcripts) are excluded from catalog
// discovery and ID lookup, while compact transcript fallback, empty brain dirs,
// and corrupt metadata DB resilience continue to work.
//
//nolint:gocognit // Exercises exclusion, fallback, and resilience behaviors together.
func TestAgySubagentExclusionAndCompactFallback(t *testing.T) {
	t.Parallel()

	appDir := t.TempDir()
	parentID := "parent-0001"
	childID := "child-0001"
	orphanSubagentID := "orphan-subagent-0001"
	writeAgySummariesDB(t, appDir, []agySummaryRow{
		{id: parentID, title: "Parent coordinator", workspaceURIs: `["file:///work/toolkit"]`},
		{id: childID, title: "Worker analysis", workspaceURIs: `[]`, parentID: parentID},
	})
	// Empty brain directory without logs should be skipped cleanly.
	if err := os.MkdirAll(filepath.Join(appDir, "brain", "empty-conv"), 0o700); err != nil {
		t.Fatal(err)
	}

	parentRecords := []string{
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-02T16:00:00Z","content":"<USER_REQUEST>\nInspect adapter boundaries.\n</USER_REQUEST>"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-02T16:00:01Z","model":"gemini-test","tool_calls":[{"name":"read_file","args":{"Path":"adapter.go"}}]}`,
		`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-02T16:00:02Z","content":"truncated snippet","truncated_fields":["content"]}`,
		`{"step_index":3,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-02T16:00:03Z","model":"gemini-test","content":"Boundary looks clean."}`,
	}
	subagentRecords := []string{
		`{"step_index":0,"source":"SYSTEM","type":"SYSTEM_MESSAGE","status":"DONE","created_at":"2026-12-02T16:00:00Z","content":"<SYSTEM_MESSAGE>\nWorker task.\n</SYSTEM_MESSAGE>"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-02T16:00:01Z","model":"gemini-test","content":"Worker reply."}`,
	}
	compactPath := writeAgyTranscript(t, appDir, parentID, agyCompactTranscript, strings.Join(parentRecords, "\n")+"\n")
	writeAgyTranscript(t, appDir, childID, agyCompactTranscript, strings.Join(subagentRecords, "\n")+"\n")
	writeAgyTranscript(t, appDir, orphanSubagentID, agyCompactTranscript, strings.Join(subagentRecords, "\n")+"\n")

	catalog := NewCatalog(NewAgyAdapter(appDir))
	listed, err := catalog.List(t.Context(), ListFilter{})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(listed) != 1 || listed[0].ID != parentID {
		t.Fatalf("List() = %+v, want only %s", listed, parentID)
	}
	if _, err := catalog.Get(t.Context(), childID); err == nil {
		t.Fatal("expected child subagent ID lookup to fail")
	}
	if _, err := catalog.Get(t.Context(), orphanSubagentID); err == nil {
		t.Fatal("expected SYSTEM_MESSAGE subagent ID lookup to fail")
	}

	searched, err := catalog.SearchAcross(t.Context(), ListFilter{}, SearchOptions{Query: "Worker", Limit: 10, ExcerptChars: 80})
	if err != nil {
		t.Fatalf("SearchAcross() error = %v", err)
	}
	if len(searched.Matches) != 0 || searched.Scope.SessionsSearched != 1 {
		t.Fatalf("SearchAcross() = %+v, scope = %+v", searched, searched.Scope)
	}

	detail, err := catalog.Get(t.Context(), parentID)
	if err != nil {
		t.Fatalf("Get(parent) error = %v", err)
	}
	if detail.Summary.FilePath != compactPath || detail.Summary.CWD != "/work/toolkit" {
		t.Fatalf("summary = %+v", detail.Summary)
	}
	if len(detail.Turns) != 1 || detail.Turns[0].User.Text != "Inspect adapter boundaries." {
		t.Fatalf("turns = %+v", detail.Turns)
	}
	if len(detail.Turns[0].ToolCalls) != 1 || !detail.Turns[0].ToolCalls[0].Truncated || detail.Turns[0].ToolCalls[0].Output != "truncated snippet" {
		t.Fatalf("tool calls = %+v", detail.Turns[0].ToolCalls)
	}

	// Corrupt metadata DB must not prevent reading non-subagent transcripts.
	writeFormatFile(t, filepath.Join(appDir, agySummariesDB), "not a sqlite db")
	reloaded, err := catalog.Get(t.Context(), parentID)
	if err != nil || len(reloaded.Turns) != 1 || reloaded.Summary.CWD != "" {
		t.Fatalf("corrupt-db Get() = %+v, %v", reloaded, err)
	}
}

// TestAgyCompactTruncationAndSystemNotifications verifies that compact
// transcript truncation flags propagate to user, assistant, tool-argument, and
// tool-result items (ignoring thinking-only truncation), and that mid-run
// SYSTEM_MESSAGE notifications do not start new turns.
//
//nolint:gocognit // Exercises truncation propagation and turn grouping together.
func TestAgyCompactTruncationAndSystemNotifications(t *testing.T) {
	t.Parallel()

	appDir := t.TempDir()
	sessionID := "compact-trunc-0001"
	records := []string{
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-02T16:00:00Z","content":"<USER_REQUEST>\nInvestigate the issue.\n</USER_REQUEST>","truncated_fields":["content"]}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-02T16:00:01Z","model":"gemini-test","thinking":"clipped thinking","content":"Starting check.","tool_calls":[{"name":"run_command","args":{"CommandLine":"partial command"}}],"truncated_fields":["thinking","tool_calls"]}`,
		`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"RUNNING","created_at":"2026-12-02T16:00:02Z","content":"Tool is running as a background task with task id: task-1"}`,
		`{"step_index":3,"source":"SYSTEM","type":"SYSTEM_MESSAGE","status":"DONE","created_at":"2026-12-02T16:00:03Z","content":"<SYSTEM_MESSAGE>\nBackground task task-1 finished.\n</SYSTEM_MESSAGE>"}`,
		`{"step_index":4,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-02T16:00:04Z","model":"gemini-test","content":"Final answer clipped","truncated_fields":["content"]}`,
	}
	compactPath := writeAgyTranscript(t, appDir, sessionID, agyCompactTranscript, strings.Join(records, "\n")+"\n")

	catalog := NewCatalog(NewAgyAdapter(appDir))
	detail, err := catalog.Get(t.Context(), compactPath)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if len(detail.Turns) != 1 {
		t.Fatalf("turns = %d, want 1 (mid-run notification must not start a turn)", len(detail.Turns))
	}
	if !detail.Turns[0].User.Truncated || len(detail.Turns[0].Assistants) != 2 {
		t.Fatalf("turn 1 = %+v", detail.Turns[0])
	}
	if detail.Turns[0].Assistants[0].Truncated || !detail.Turns[0].Assistants[1].Truncated {
		t.Fatalf("assistant truncation flags = [%v, %v], want [false, true]",
			detail.Turns[0].Assistants[0].Truncated, detail.Turns[0].Assistants[1].Truncated)
	}
	if !detail.Turns[0].ToolCalls[0].ArgumentsTruncated || detail.Turns[0].ToolCalls[0].Truncated {
		t.Fatalf("tool call truncation = %+v", detail.Turns[0].ToolCalls[0])
	}

	listed, err := catalog.ListItems(t.Context(), compactPath, ListItemsOptions{Limit: 10, PreviewChars: 200})
	if err != nil {
		t.Fatalf("ListItems() error = %v", err)
	}
	wantTruncated := map[string]bool{
		"user:step_0":           true,
		"assistant:step_1":      false,
		"tool_arguments:step_1": true,
		"tool_result:step_2":    false,
		"assistant:step_4":      true,
	}
	if len(listed.Items) != len(wantTruncated) {
		t.Fatalf("items = %+v, want %d items", listed.Items, len(wantTruncated))
	}
	for _, item := range listed.Items {
		if item.Turn != 1 {
			t.Fatalf("item %s turn = %d, want 1", item.Kind, item.Turn)
		}
		key := item.Kind + ":" + item.EntryID
		if want, ok := wantTruncated[key]; !ok || item.SourceTruncated != want {
			t.Fatalf("item %s SourceTruncated = %v, want %v", key, item.SourceTruncated, want)
		}
	}

	// Notification text must not appear in --field user searches.
	notifySearch, err := catalog.Search(t.Context(), compactPath, SearchOptions{
		Query: "Background task task-1 finished", Field: "user", Limit: 5, ExcerptChars: 80,
	})
	if err != nil || len(notifySearch.Matches) != 0 {
		t.Fatalf("notification matched user field: %+v, %v", notifySearch, err)
	}

	// ReadItem preserves source_truncated on truncated tool arguments and assistant text.
	readArgs, err := catalog.ReadItem(t.Context(), compactPath, ReadOptions{
		CallID: "step_1:call_0", Field: "arguments", LimitChars: 200,
	})
	if err != nil || !readArgs.SourceTruncated {
		t.Fatalf("ReadItem(arguments) = %+v, %v", readArgs, err)
	}
}

// TestAgyNoWorkspaceClassifiedAsNotRepository verifies that agy sessions in
// conversation_summaries.db with empty workspace_uris are excluded as
// non-repository rather than reported as unresolved, while sessions without DB
// metadata remain unresolved.
func TestAgyNoWorkspaceClassifiedAsNotRepository(t *testing.T) {
	t.Parallel()

	repoDir, _, _ := scopeRepositories(t)
	appDir := t.TempDir()
	writeAgySummariesDB(t, appDir, []agySummaryRow{
		{id: "in-repo", title: "In repo", workspaceURIs: `["file://` + filepath.ToSlash(repoDir) + `"]`},
		{id: "no-ws", title: "Global chat", workspaceURIs: `[]`},
	})
	step := `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-02T16:00:00Z","content":"<USER_REQUEST>\nneedle\n</USER_REQUEST>"}` + "\n"
	writeAgyTranscript(t, appDir, "in-repo", agyFullTranscript, step)
	writeAgyTranscript(t, appDir, "no-ws", agyFullTranscript, step)
	writeAgyTranscript(t, appDir, "orphan-no-db", agyFullTranscript, step)

	catalog := NewCatalog(NewAgyAdapter(appDir))
	result, err := catalog.SearchAcross(t.Context(), ListFilter{Repository: repoDir}, SearchOptions{
		Query: "needle", Limit: 10, ExcerptChars: 80,
	})
	if err != nil {
		t.Fatalf("SearchAcross() error = %v", err)
	}
	if result.Scope.SessionsSearched != 1 || result.Scope.ExcludedNonRepository != 1 || result.Scope.UnresolvedRepository != 1 {
		t.Fatalf("scope = %+v, want searched=1 excluded_non_repo=1 unresolved=1", result.Scope)
	}
	if len(result.Matches) != 1 || result.Matches[0].SessionID != "in-repo" {
		t.Fatalf("matches = %+v, want only in-repo", result.Matches)
	}
}

// TestAgyInaccessibleTranscriptReportedInCoverage checks that permission errors
// traversing a logs directory surface as unreadable files in search coverage.
func TestAgyInaccessibleTranscriptReportedInCoverage(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("chmod 000 does not restrict root")
	}
	appDir := t.TempDir()
	writeAgyTranscript(t, appDir, "ok-session", agyFullTranscript,
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-02T16:00:00Z","content":"hello world"}`+"\n")
	blockedPath := writeAgyTranscript(t, appDir, "blocked-session", agyCompactTranscript,
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-02T16:00:00Z","content":"secret"}`+"\n")
	blockedLogs := filepath.Dir(blockedPath)
	if err := os.Chmod(blockedLogs, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(blockedLogs, 0o700) }) //nolint:gosec // Restore owner-only directory permissions for cleanup.

	catalog := NewCatalog(NewAgyAdapter(appDir))
	result, err := catalog.SearchAcross(t.Context(), ListFilter{Agent: agyAgent}, SearchOptions{
		Query: "hello", Limit: 10, ExcerptChars: 80,
	})
	if err != nil {
		t.Fatalf("SearchAcross() error = %v", err)
	}
	if len(result.Matches) != 1 || result.Scope == nil || result.Scope.SessionsSearched != 1 || result.Scope.UnreadableFiles != 1 {
		t.Fatalf("result = %+v, scope = %+v", result, result.Scope)
	}
	if len(result.Scope.SkippedFiles) != 1 || result.Scope.SkippedFiles[0].Kind != "unreadable_file" {
		t.Fatalf("skipped = %+v", result.Scope.SkippedFiles)
	}
}

type agySummaryRow struct {
	id            string
	title         string
	workspaceURIs string
	parentID      string
}

func writeAgySummariesDB(t *testing.T, appDir string, rows []agySummaryRow) {
	t.Helper()
	dbPath := filepath.Join(appDir, agySummariesDB)
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	_, err = db.Exec(`CREATE TABLE conversation_summaries (
		conversation_id TEXT PRIMARY KEY,
		title TEXT NOT NULL DEFAULT '',
		workspace_uris TEXT NOT NULL DEFAULT '[]',
		parent_conversation_id TEXT NOT NULL DEFAULT ''
	)`)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if _, err := db.Exec(
			`INSERT INTO conversation_summaries (conversation_id, title, workspace_uris, parent_conversation_id) VALUES (?, ?, ?, ?)`,
			row.id, row.title, row.workspaceURIs, row.parentID,
		); err != nil {
			t.Fatal(err)
		}
	}
}

func writeAgyTranscript(t *testing.T, appDir, sessionID, filename, content string) string {
	t.Helper()
	dir := filepath.Join(appDir, "brain", sessionID, ".system_generated", "logs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, filename)
	writeFormatFile(t, path, content)
	return path
}

// TestAgyAdapterMultipleDirs verifies that NewAgyAdapter scans separated roots
// in order, ignores missing roots, and lets earlier roots win on ID conflicts.
func TestAgyAdapterMultipleDirs(t *testing.T) {
	t.Parallel()

	dir1 := t.TempDir()
	dir2 := t.TempDir()
	missingDir := filepath.Join(t.TempDir(), "does-not-exist")

	writeAgySummariesDB(t, dir1, []agySummaryRow{
		{id: "shared-id", title: "From First Root", workspaceURIs: `["file:///work/first"]`},
		{id: "only-first", title: "First Session", workspaceURIs: `["file:///work/one"]`},
	})
	writeAgySummariesDB(t, dir2, []agySummaryRow{
		{id: "shared-id", title: "From Second Root", workspaceURIs: `["file:///work/second"]`},
		{id: "only-second", title: "Second Session", workspaceURIs: `["file:///work/two"]`},
	})

	step := func(ts, text string) string {
		return `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"` + ts + `","content":"<USER_REQUEST>\n` + text + `\n</USER_REQUEST>"}` + "\n"
	}
	writeAgyTranscript(t, dir1, "shared-id", agyFullTranscript, step("2026-12-07T10:00:00Z", "shared from first"))
	writeAgyTranscript(t, dir1, "only-first", agyFullTranscript, step("2026-12-07T10:01:00Z", "first root session"))
	writeAgyTranscript(t, dir2, "shared-id", agyFullTranscript, step("2026-12-07T10:02:00Z", "shared from second"))
	writeAgyTranscript(t, dir2, "only-second", agyFullTranscript, step("2026-12-07T10:03:00Z", "second root session"))

	joined := strings.Join([]string{dir1, missingDir, dir2}, string(os.PathListSeparator))
	catalog := NewCatalog(NewAgyAdapter(joined))
	listed, err := catalog.List(t.Context(), ListFilter{Agent: agyAgent})
	if err != nil {
		t.Fatalf("List() failed: %v", err)
	}
	if len(listed) != 3 {
		t.Fatalf("List() returned %d sessions, want 3: %#v", len(listed), listed)
	}
	byID := make(map[string]Summary, len(listed))
	for _, s := range listed {
		byID[s.ID] = s
	}
	if byID["shared-id"].Name != "From First Root" {
		t.Errorf("shared-id Name = %q, want From First Root", byID["shared-id"].Name)
	}
	if byID["only-first"].Name != "First Session" {
		t.Errorf("only-first Name = %q, want First Session", byID["only-first"].Name)
	}
	if byID["only-second"].Name != "Second Session" {
		t.Errorf("only-second Name = %q, want Second Session", byID["only-second"].Name)
	}
}

// TestLoadAgyMetadataReadOnlyWALDir checks metadata loading from a WAL-mode
// DB inside a read-only directory where no -shm file can be created.
func TestLoadAgyMetadataReadOnlyWALDir(t *testing.T) {
	t.Parallel()

	appDir := t.TempDir()
	dbPath := filepath.Join(appDir, agySummariesDB)
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA journal_mode=WAL`); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE conversation_summaries (
		conversation_id TEXT PRIMARY KEY,
		title TEXT NOT NULL DEFAULT '',
		workspace_uris TEXT NOT NULL DEFAULT '[]',
		parent_conversation_id TEXT NOT NULL DEFAULT ''
	)`); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if _, err := db.Exec(
		`INSERT INTO conversation_summaries (conversation_id, title, workspace_uris) VALUES (?, ?, ?)`,
		"wal-ro-id", "WAL Session Title", `["file:///work/providertest"]`,
	); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	_ = os.Remove(dbPath + "-wal")
	_ = os.Remove(dbPath + "-shm")
	if err := os.Chmod(dbPath, 0o444); err != nil { // #nosec G302 -- simulate read-only mount
		t.Fatal(err)
	}
	if err := os.Chmod(appDir, 0o555); err != nil { // #nosec G302 -- simulate read-only mount
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(appDir, 0o700) // #nosec G302 -- restore writable temp dir for cleanup
		_ = os.Chmod(dbPath, 0o600) // #nosec G302 -- restore writable temp file for cleanup
	})

	meta, err := loadAgyMetadata(t.Context(), dbPath)
	if err != nil {
		t.Fatalf("loadAgyMetadata() failed: %v", err)
	}
	got := meta["wal-ro-id"]
	if got.title != "WAL Session Title" || got.cwd != "/work/providertest" {
		t.Fatalf("got metadata %+v, want title=%q cwd=%q", got, "WAL Session Title", "/work/providertest")
	}
}
