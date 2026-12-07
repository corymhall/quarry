package session

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCodexTranscript verifies tool pairing across turns, event mirrors, usage,
// and stable item references while a rollout is growing.
func TestCodexTranscript(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	records := []string{
		`{"type":"session_meta","timestamp":"2026-10-16T12:00:00Z","payload":{"id":"codex-123","cwd":"/work/project","model_provider":"openai"}}`,
		`{"type":"turn_context","timestamp":"2026-10-16T12:00:01Z","payload":{"model":"gpt-test"}}`,
		`{"type":"response_item","timestamp":"2026-10-16T12:00:02Z","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Find café"}]}}`,
		`{"type":"event_msg","timestamp":"2026-10-16T12:00:02Z","payload":{"type":"user_message","message":"Find café"}}`,
		`{"type":"response_item","timestamp":"2026-10-16T12:00:03Z","payload":{"type":"function_call","call_id":"call1","name":"shell","arguments":"{\"cmd\":\"pwd\"}"}}`,
		`{"type":"response_item","timestamp":"2026-10-16T12:00:04Z","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Next turn"}]}}`,
		`{"type":"response_item","timestamp":"2026-10-16T12:00:05Z","payload":{"type":"function_call_output","call_id":"call1","output":"café result"}}`,
		`{"type":"response_item","timestamp":"2026-10-16T12:00:06Z","payload":{"type":"custom_tool_call","call_id":"call2","name":"patch","input":"raw patch text"}}`,
		`{"type":"response_item","timestamp":"2026-10-16T12:00:07Z","payload":{"type":"custom_tool_call_output","call_id":"call2","output":"done"}}`,
		`{"type":"response_item","timestamp":"2026-10-16T12:00:08Z","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Finished"}]}}`,
		`{"type":"event_msg","timestamp":"2026-10-16T12:00:08Z","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":100,"cached_input_tokens":40,"output_tokens":10,"total_tokens":110}}}}`,
	}
	writeFormatFile(t, path, strings.Join(records, "\n")+"\n")
	catalog := NewCatalog(NewPiAdapter(""), NewCodexAdapter(""), NewOpenCodeAdapter(""))
	detail, err := catalog.Get(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Summary.Agent != "codex" || len(detail.Turns) != 2 || detail.Summary.ModelID != "gpt-test" || detail.Summary.ModelProvider != "openai" {
		t.Fatalf("summary = %+v", detail.Summary)
	}
	if detail.Summary.Usage.ContextTokens != 100 || detail.Summary.Usage.TotalTokens != 110 {
		t.Fatalf("usage = %+v", detail.Summary.Usage)
	}
	if call := detail.Turns[0].ToolCalls[0]; call.Output != "café result" || call.ResultEntryID != "line_7" {
		t.Fatalf("call = %+v", call)
	}
	if got := string(detail.Turns[1].ToolCalls[0].Arguments); got != `"raw patch text"` {
		t.Fatalf("custom args = %s", got)
	}
	found, err := catalog.Search(t.Context(), path, SearchOptions{Query: "café result", Limit: 10, ExcerptChars: 100})
	if err != nil || len(found.Matches) != 1 {
		t.Fatalf("search = %+v, %v", found, err)
	}
	itemID := found.Matches[0].ItemID
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600) //nolint:gosec // Path belongs to the test fixture.
	if err != nil {
		t.Fatal(err)
	}
	_, err = file.WriteString(`{"type":"response_item","payload":`)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	read, err := catalog.ReadItem(t.Context(), path, ReadOptions{ItemID: itemID, LimitChars: 4})
	if err != nil || !read.IncompleteTail || read.Content != "café" || !read.HasMore {
		t.Fatalf("read = %+v, %v", read, err)
	}
}

// TestOpenCodeV2Snapshot exercises the actual v2 database layout, including
// failed, truncated and pending tools, Unicode paging, and mutable snapshots.
//
//nolint:gocognit // Assertions exercise a complete mutable database snapshot.
func TestOpenCodeV2Snapshot(t *testing.T) {
	path := openCodeFixture(t)
	catalog := NewCatalog(NewOpenCodeAdapter(path))
	detail, err := catalog.Get(t.Context(), "ses_test")
	if err != nil {
		t.Fatal(err)
	}
	if detail.Summary.Agent != "opencode" || detail.Summary.Name != "Test session" || len(detail.Turns) != 1 {
		t.Fatalf("summary = %+v", detail.Summary)
	}
	if detail.Summary.ModelID != "test-model" || detail.Summary.Usage.ContextTokens != 25 {
		t.Fatalf("usage/model = %+v", detail.Summary)
	}
	calls := detail.Turns[0].ToolCalls
	if len(calls) != 3 || calls[0].Output != "café output" || !calls[0].Truncated || !calls[1].IsError || calls[2].ResultEntryID != "" {
		t.Fatalf("calls = %+v", calls)
	}
	found, err := catalog.Search(t.Context(), "ses_test", SearchOptions{Query: "café", Limit: 10, ExcerptChars: 100})
	if err != nil || len(found.Matches) != 1 {
		t.Fatalf("search = %+v, %v", found, err)
	}
	read, err := catalog.ReadItem(t.Context(), detail.Summary.FilePath, ReadOptions{ItemID: found.Matches[0].ItemID, OffsetChars: 3, LimitChars: 2})
	if err != nil || read.Content != "é " || !read.SourceTruncated {
		t.Fatalf("read = %+v, %v", read, err)
	}
	_, err = catalog.ReadItem(t.Context(), "ses_test", ReadOptions{CallID: "pending", Field: "result", LimitChars: 100})
	if err == nil || !strings.Contains(err.Error(), "not available") {
		t.Fatalf("pending result error = %v", err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(`INSERT INTO session_message VALUES ('user2','ses_test','user',3,2000,'{"text":"Follow up"}')`); err != nil {
		t.Fatal(err)
	}
	after, err := catalog.Get(t.Context(), "ses_test")
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Turns) != 2 || after.Summary.SHA256 == detail.Summary.SHA256 || after.Items[0].ID != detail.Items[0].ID {
		t.Fatalf("snapshot did not advance consistently")
	}
	if _, err := db.Exec(`UPDATE session_v2 SET revert='{"messageID":"user2"}'`); err != nil {
		t.Fatal(err)
	}
	reverted, err := catalog.Get(t.Context(), "ses_test")
	if err != nil || len(reverted.Turns) != 1 {
		t.Fatalf("reverted = %+v, %v", reverted, err)
	}
}

// TestMixedCatalog verifies discovery, archived Codex sessions, shared filters,
// cross-session search, and ambiguous references across agent sources.
func TestMixedCatalog(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "archived_sessions")
	if err := os.MkdirAll(archive, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(archive, "rollout.jsonl")
	writeFormatFile(t, path, `{"type":"session_meta","timestamp":"2026-10-16T12:00:00Z","payload":{"id":"ses_codex","cwd":"/work/project"}}`+"\n"+`{"type":"response_item","timestamp":"2026-10-16T12:00:01Z","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"café"}]}}`+"\n")
	writeFormatFile(t, filepath.Join(dir, "session_index.jsonl"), `{"id":"ses_codex","thread_name":"Archived task"}`+"\n")
	catalog := NewCatalog(NewCodexAdapter(dir), NewOpenCodeAdapter(openCodeFixture(t)))
	list, err := catalog.List(t.Context(), ListFilter{CWD: "/work/project"})
	if err != nil || len(list) != 2 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	named, err := catalog.List(t.Context(), ListFilter{Agent: codexAgent, Named: true})
	if err != nil || len(named) != 1 || named[0].Name != "Archived task" {
		t.Fatalf("named = %+v, %v", named, err)
	}
	list, err = catalog.List(t.Context(), ListFilter{Agent: "opencode", Tool: "shell", Model: "test-model"})
	if err != nil || len(list) != 1 || list[0].ID != "ses_test" {
		t.Fatalf("filtered list = %+v, %v", list, err)
	}
	_, err = catalog.Get(t.Context(), "ses_")
	if err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("ambiguous error = %v", err)
	}
	result, err := catalog.SearchAcross(t.Context(), ListFilter{}, SearchOptions{Query: "café", Limit: 10, ExcerptChars: 100})
	if err != nil || len(result.Matches) != 2 || result.Scope.SessionsSearched != 2 {
		t.Fatalf("search = %+v, %v", result, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := catalog.List(ctx, ListFilter{}); err == nil {
		t.Fatal("cancellation ignored")
	}
}

func openCodeFixture(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "opencode.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for _, query := range []string{
		`CREATE TABLE session_v2 (id TEXT, directory TEXT, title TEXT, parent_id TEXT, time_created INTEGER, time_updated INTEGER, revert TEXT)`,
		`CREATE TABLE session_message (id TEXT, session_id TEXT, type TEXT, seq INTEGER, time_created INTEGER, data TEXT)`,
		`INSERT INTO session_v2 VALUES ('ses_test','/work/project','Test session',NULL,1000,2000,NULL)`,
		`INSERT INTO session_message VALUES ('user1','ses_test','user',1,1000,'{"text":"Run tools"}')`,
	} {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	message := `{"model":{"id":"test-model","providerID":"openai"},"tokens":{"input":20,"output":3,"cache":{"read":5,"write":0}},"content":[{"type":"text","text":"Done"},{"type":"tool","id":"call1","name":"shell","state":{"status":"completed","input":{"cmd":"pwd"},"content":[{"type":"text","text":"café output"}],"metadata":{"truncated":true}}},{"type":"tool","id":"call2","name":"read","state":{"status":"error","input":{},"error":{"type":"UnknownError","message":"missing file"}}},{"type":"tool","id":"pending","name":"shell","state":{"status":"running","input":{}}}]}`
	if !json.Valid([]byte(message)) {
		t.Fatal("invalid fixture")
	}
	if _, err := db.Exec(`INSERT INTO session_message VALUES ('assistant1','ses_test','assistant',2,1500,?)`, message); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeFormatFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestCodexUsageAndRollback prevents event mirrors and repeated response usage
// from inflating totals, and excludes rolled-back transcript evidence.
func TestCodexUsageAndRollback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	records := []string{
		`{"type":"session_meta","timestamp":"2026-10-16T12:00:00Z","payload":{"id":"usage-test"}}`,
		`{"type":"response_item","timestamp":"2026-10-16T12:00:00Z","payload":{"type":"message","role":"user","content":"Keep this turn"}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":100,"output_tokens":10,"total_tokens":110}}}}`,
		`{"type":"token_usage_record","payload":{"response_id":"response1","usage":{"input_tokens":100,"cached_input_tokens":30,"output_tokens":10,"total_tokens":110}}}`,
		`{"type":"token_usage_record","payload":{"response_id":"response1","usage":{"input_tokens":100,"cached_input_tokens":30,"output_tokens":10,"total_tokens":110}}}`,
		`{"type":"response_item","timestamp":"2026-10-16T12:00:01Z","payload":{"type":"message","role":"user","content":"Abandoned turn"}}`,
		`{"type":"token_usage_record","payload":{"response_id":"response2","usage":{"input_tokens":200,"output_tokens":20,"total_tokens":220}}}`,
		`{"type":"event_msg","payload":{"type":"thread_rolled_back","num_turns":1}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":100,"output_tokens":10,"total_tokens":110}}}}`,
	}
	writeFormatFile(t, path, strings.Join(records, "\n")+"\n")
	detail, err := NewCatalog(NewPiAdapter(""), NewCodexAdapter(""), NewOpenCodeAdapter("")).Get(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Turns) != 1 || detail.Summary.Usage.TotalTokens != 110 || detail.Summary.Usage.ContextTokens != 100 {
		t.Fatalf("summary = %+v", detail.Summary)
	}
	for _, item := range detail.Items {
		if strings.Contains(item.Content, "Abandoned") {
			t.Fatal("rolled-back evidence remains visible")
		}
	}
	writeFormatFile(t, path, strings.Join(records, "\n")+"\n{invalid}\n")
	if _, err := NewCatalog(NewPiAdapter(""), NewCodexAdapter(""), NewOpenCodeAdapter("")).Get(t.Context(), path); err == nil {
		t.Fatal("malformed complete record accepted")
	}
}

// TestAgentSelectionSkipsOtherStores checks frozen corpus isolation.
func TestAgentSelectionSkipsOtherStores(t *testing.T) {
	brokenDB := filepath.Join(t.TempDir(), "broken.db")
	writeFormatFile(t, brokenDB, "not a database")
	catalog := NewCatalog(NewPiAdapter(t.TempDir()), NewOpenCodeAdapter(brokenDB))
	if _, err := catalog.List(t.Context(), ListFilter{Agent: piAgent}); err != nil {
		t.Fatal(err)
	}
	if _, err := catalog.List(t.Context(), ListFilter{}); err == nil {
		t.Fatal("corrupt selected database was silently ignored")
	}
}

// TestSubagentExclusionCodexOpenCodeAndPiFork confirms Codex and OpenCode
// subagent sessions are excluded from scans and ID lookups while Pi /fork
// sessions with parentSession remain visible.
//
//nolint:gocognit // Verifies subagent exclusion across three adapters in one test.
func TestSubagentExclusionCodexOpenCodeAndPiFork(t *testing.T) {
	t.Parallel()

	codexDir := t.TempDir()
	sessionsDir := filepath.Join(codexDir, "sessions")
	if err := os.MkdirAll(sessionsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFormatFile(t, filepath.Join(sessionsDir, "cli.jsonl"),
		`{"type":"session_meta","timestamp":"2026-10-16T12:00:00Z","payload":{"id":"codex-cli","cwd":"/work/repo","source":"cli"}}`+"\n"+
			`{"type":"response_item","timestamp":"2026-10-16T12:00:01Z","payload":{"type":"message","role":"user","content":"needle"}}`+"\n")
	writeFormatFile(t, filepath.Join(sessionsDir, "sub-review.jsonl"),
		`{"type":"session_meta","timestamp":"2026-10-16T12:00:00Z","payload":{"id":"codex-sub-review","cwd":"/work/repo","source":{"subagent":"review"}}}`+"\n"+
			`{"type":"response_item","timestamp":"2026-10-16T12:00:01Z","payload":{"type":"message","role":"user","content":"needle"}}`+"\n")
	writeFormatFile(t, filepath.Join(sessionsDir, "sub-spawn.jsonl"),
		`{"type":"session_meta","timestamp":"2026-10-16T12:00:00Z","payload":{"id":"codex-sub-spawn","cwd":"/work/repo","source":{"subagent":{"thread_spawn":{"parent_thread_id":"codex-cli"}}}}}`+"\n"+
			`{"type":"response_item","timestamp":"2026-10-16T12:00:01Z","payload":{"type":"message","role":"user","content":"needle"}}`+"\n")

	ocDB := openCodeFixture(t)
	db, err := sql.Open("sqlite", ocDB)
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`INSERT INTO session_v2 VALUES ('ses_subagent','/work/project','Subagent task','ses_test',1200,2200,NULL)`,
		`INSERT INTO session_message VALUES ('u_sub','ses_subagent','user',1,1200,'{"text":"needle"}')`,
	} {
		if _, err := db.Exec(query); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	piDir := t.TempDir()
	writeFormatFile(t, filepath.Join(piDir, "parent.jsonl"),
		`{"type":"session","version":3,"id":"pi-parent","timestamp":"2026-10-16T12:00:00Z","cwd":"/work/repo"}`+"\n"+
			`{"type":"message","id":"m1","parentId":null,"message":{"role":"user","content":"needle"}}`+"\n")
	writeFormatFile(t, filepath.Join(piDir, "fork.jsonl"),
		`{"type":"session","version":3,"id":"pi-fork","timestamp":"2026-10-16T12:01:00Z","cwd":"/work/repo","parentSession":"pi-parent"}`+"\n"+
			`{"type":"message","id":"m2","parentId":null,"message":{"role":"user","content":"needle"}}`+"\n")

	catalog := NewCatalog(NewPiAdapter(piDir), NewCodexAdapter(codexDir), NewOpenCodeAdapter(ocDB))
	listed, err := catalog.List(t.Context(), ListFilter{})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	gotIDs := make(map[string]bool, len(listed))
	for _, s := range listed {
		gotIDs[s.ID] = true
	}
	for _, want := range []string{"codex-cli", "ses_test", "pi-parent", "pi-fork"} {
		if !gotIDs[want] {
			t.Fatalf("missing expected session %q in %v", want, gotIDs)
		}
	}
	for _, unwanted := range []string{"codex-sub-review", "codex-sub-spawn", "ses_subagent"} {
		if gotIDs[unwanted] {
			t.Fatalf("unexpected subagent session %q in List()", unwanted)
		}
		if _, err := catalog.Get(t.Context(), unwanted); err == nil {
			t.Fatalf("expected Get(%q) to fail for subagent", unwanted)
		}
	}

	searched, err := catalog.SearchAcross(t.Context(), ListFilter{}, SearchOptions{Query: "needle", Limit: 10, ExcerptChars: 80})
	if err != nil {
		t.Fatalf("SearchAcross() error = %v", err)
	}
	if searched.Scope.SessionsSearched != 4 {
		t.Fatalf("SessionsSearched = %d, want 4", searched.Scope.SessionsSearched)
	}
}
