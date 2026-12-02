package session

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestNewCatalogUsesConfiguredPiSessionsDir checks the corpus override.
func TestNewCatalogUsesConfiguredPiSessionsDir(t *testing.T) {
	t.Setenv(PiSessionsDirEnv, "/tmp/frozen-pi-sessions")
	if actual := NewCatalog().PiSessionsDir; actual != "/tmp/frozen-pi-sessions" {
		t.Fatalf("PiSessionsDir = %q", actual)
	}
}

// TestCatalogUsesActivePiBranch checks branch selection and normalization.
//
//nolint:gocognit // The assertions verify one complete normalized record.
func TestCatalogUsesActivePiBranch(t *testing.T) {
	sessionsDir := t.TempDir()
	path := writePiFixture(t, sessionsDir)
	catalog := &Catalog{PiSessionsDir: sessionsDir}

	detail, err := catalog.Get(context.Background(), "11111111")
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}

	summary := detail.Summary
	if summary.ID != "11111111-2222-3333-4444-555555555555" {
		t.Fatalf("ID = %q", summary.ID)
	}
	if summary.Name != "Session evidence study" || summary.Title != summary.Name {
		t.Fatalf("name/title = %q/%q", summary.Name, summary.Title)
	}
	if summary.Repository != "toolkit" || summary.CWD != "/work/toolkit" {
		t.Fatalf("repository/cwd = %q/%q", summary.Repository, summary.CWD)
	}
	if summary.UserTurnCount != 2 || summary.AssistantMessageCount != 3 || summary.ToolCallCount != 1 {
		t.Fatalf("counts = users %d, assistants %d, tools %d", summary.UserTurnCount, summary.AssistantMessageCount, summary.ToolCallCount)
	}
	if len(summary.ToolNames) != 1 || summary.ToolNames[0] != "read" {
		t.Fatalf("tool names = %#v", summary.ToolNames)
	}
	if summary.ModelProvider != "openai-codex" || summary.ModelID != "gpt-test" {
		t.Fatalf("model = %s/%s", summary.ModelProvider, summary.ModelID)
	}
	if summary.ActiveLeafID != "info0001" || summary.SHA256 == "" || summary.FilePath != path {
		t.Fatalf("provenance = %#v", summary)
	}
	if summary.Usage.ContextTokens != 690 {
		t.Fatalf("context tokens = %d, want 690", summary.Usage.ContextTokens)
	}
	if len(detail.Entries) != 9 || detail.Entries[6].ID != "compact1" {
		t.Fatalf("active entries = %#v", detail.Entries)
	}

	if len(detail.Turns) != 2 {
		t.Fatalf("turn count = %d", len(detail.Turns))
	}
	second := detail.Turns[1]
	if strings.Contains(second.User.Text, "abandoned") {
		t.Fatalf("active branch contains abandoned prompt: %q", second.User.Text)
	}
	if second.User.Text != "Inspect the selected session." {
		t.Fatalf("second prompt = %q", second.User.Text)
	}
	if len(second.ToolCalls) != 1 || second.ToolCalls[0].Name != "read" || second.ToolCalls[0].Output != "session evidence" {
		t.Fatalf("active tool call = %#v", second.ToolCalls)
	}
	if second.ToolCalls[0].OutputBytes != 16 || second.ToolCalls[0].OutputCharacters != 16 {
		t.Fatalf("tool result sizes = %#v", second.ToolCalls[0])
	}
	if len(second.Assistants) != 1 || second.Assistants[0].Text != "The session asked about file search." {
		t.Fatalf("assistant messages = %#v", second.Assistants)
	}
	if len(second.ModelSteps) != 3 || second.ModelSteps[1].Kind != "compaction" {
		t.Fatalf("model steps = %#v", second.ModelSteps)
	}
}

// TestCatalogListFiltersPiMetadata checks catalog filters and limits.
func TestCatalogListFiltersPiMetadata(t *testing.T) {
	sessionsDir := t.TempDir()
	writePiFixture(t, sessionsDir)
	catalog := &Catalog{PiSessionsDir: sessionsDir}
	since := time.Date(2026, 8, 14, 12, 0, 5, 0, time.UTC)

	summaries, err := catalog.List(context.Background(), ListFilter{
		Repository: "toolkit",
		Since:      &since,
		Tool:       "read",
		Named:      true,
		Limit:      10,
	})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(summaries) != 1 || summaries[0].Title != "Session evidence study" {
		t.Fatalf("summaries = %#v", summaries)
	}

	summaries, err = catalog.List(context.Background(), ListFilter{Repository: "another", Limit: 10})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(summaries) != 0 {
		t.Fatalf("unexpected summaries = %#v", summaries)
	}
}

func writePiFixture(t *testing.T, sessionsDir string) string {
	t.Helper()
	dir := filepath.Join(sessionsDir, "--work-toolkit--")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	path := filepath.Join(dir, "2026-08-14T12-00-00-000Z_11111111-2222-3333-4444-555555555555.jsonl")
	lines := []string{
		`{"type":"session","version":3,"id":"11111111-2222-3333-4444-555555555555","timestamp":"2026-08-14T12:00:00Z","cwd":"/work/toolkit"}`,
		`{"type":"model_change","id":"model001","parentId":null,"timestamp":"2026-08-14T12:00:01Z","provider":"openai-codex","modelId":"gpt-test"}`,
		`{"type":"message","id":"user0001","parentId":"model001","timestamp":"2026-08-14T12:00:02Z","message":{"role":"user","content":[{"type":"text","text":"Find examples of session queries."}]}}`,
		`{"type":"message","id":"asst0001","parentId":"user0001","timestamp":"2026-08-14T12:00:03Z","message":{"role":"assistant","content":[{"type":"text","text":"I will inspect the sessions."}],"provider":"openai-codex","model":"gpt-test","usage":{"input":100,"output":10,"cacheRead":20,"cacheWrite":0,"totalTokens":130}}}`,
		`{"type":"message","id":"olduser1","parentId":"asst0001","timestamp":"2026-08-14T12:00:04Z","message":{"role":"user","content":[{"type":"text","text":"Inspect the abandoned branch."}]}}`,
		`{"type":"message","id":"oldasst1","parentId":"olduser1","timestamp":"2026-08-14T12:00:05Z","message":{"role":"assistant","content":[{"type":"text","text":"Abandoned answer."},{"type":"toolCall","id":"old-call","name":"bash","arguments":{"command":"scan raw files"}}],"usage":{"input":999,"output":1,"cacheRead":999,"totalTokens":1999}}}`,
		`{"type":"message","id":"oldtool1","parentId":"oldasst1","timestamp":"2026-08-14T12:00:06Z","message":{"role":"toolResult","toolCallId":"old-call","toolName":"bash","content":[{"type":"text","text":"abandoned evidence"}],"isError":false}}`,
		`{"type":"message","id":"user0002","parentId":"asst0001","timestamp":"2026-08-14T12:00:07Z","message":{"role":"user","content":[{"type":"text","text":"Inspect the selected session."}]}}`,
		`{"type":"message","id":"asst0002","parentId":"user0002","timestamp":"2026-08-14T12:00:08Z","message":{"role":"assistant","content":[{"type":"toolCall","id":"read-call","name":"read","arguments":{"path":"session.jsonl"}}],"usage":{"input":200,"output":10,"cacheRead":50,"totalTokens":260}}}`,
		`{"type":"message","id":"tool0001","parentId":"asst0002","timestamp":"2026-08-14T12:00:09Z","message":{"role":"toolResult","toolCallId":"read-call","toolName":"read","content":[{"type":"text","text":"session evidence"}],"isError":false}}`,
		`{"type":"compaction","id":"compact1","parentId":"tool0001","timestamp":"2026-08-14T12:00:09.500Z","usage":{"input":30,"output":5,"cacheRead":10,"totalTokens":45}}`,
		`{"type":"message","id":"asst0003","parentId":"compact1","timestamp":"2026-08-14T12:00:10Z","message":{"role":"assistant","content":[{"type":"text","text":"The session asked about file search."}],"usage":{"input":220,"output":20,"cacheRead":60,"totalTokens":300}}}`,
		`{"type":"session_info","id":"info0001","parentId":"asst0003","timestamp":"2026-08-14T12:00:11Z","name":"Session evidence study"}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	return path
}
