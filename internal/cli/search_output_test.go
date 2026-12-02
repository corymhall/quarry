package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/corymhall/quarry/internal/session"
)

func searchOutputFixture() session.SearchResult {
	scope := &session.CorpusSearchScope{
		Filter:                session.ListFilter{Repository: "/repo"},
		SessionsSearched:      24,
		ExcludedNonRepository: 98,
		UnresolvedRepository:  2,
	}
	for index := range 100 {
		file := session.SkippedFile{Path: fmt.Sprintf("/sessions/file-%d.jsonl", index), CWD: "/scratch", Kind: "not_repository", Reason: "not a Git repository"}
		if index >= 98 {
			file.CWD, file.Kind, file.Reason = "/removed", "unresolved_repository", "directory is missing"
		}
		scope.SkippedFiles = append(scope.SkippedFiles, file)
	}
	first := session.SearchMatch{
		SessionID:             "session-a",
		CWD:                   "/repo/.worktrees/branch",
		FilePath:              "/sessions/a.jsonl",
		ActiveLeafID:          "leaf",
		LastActivityAt:        time.Date(2026, 9, 4, 12, 0, 0, 0, time.UTC),
		ItemID:                "item-a",
		Turn:                  1,
		Field:                 "user",
		EntryID:               "entry-a",
		Excerpt:               "needle context",
		ExcerptTruncated:      true,
		ExcerptStartTruncated: true,
		ExcerptEndTruncated:   true,
	}
	second := first
	second.ItemID, second.EntryID, second.Turn = "item-b", "entry-b", 2
	return session.SearchResult{Scope: scope, Matches: []session.SearchMatch{first, second}}
}

// TestSearchTextEvidenceFirst checks compact, grouped, readable locations.
func TestSearchTextEvidenceFirst(t *testing.T) {
	result := searchOutputFixture()
	var output bytes.Buffer
	if err := writeSearch(&output, searchOptions{Format: "text", MaxOutputBytes: 2000}, result); err != nil {
		t.Fatal(err)
	}
	text := output.String()
	if strings.Count(text, "Session: session-a") != 1 || strings.Count(text, "/repo/.worktrees/branch") != 1 {
		t.Fatalf("metadata not grouped: %s", text)
	}
	for _, expected := range []string{"last active 2026-09-04", "turn 1 · user · item-a", "turn 2 · user · item-b", "…needle context…", "98 sessions in non-repository directories", "membership unknown for 2 sessions"} {
		if !strings.Contains(text, expected) {
			t.Fatalf("missing %q: %s", expected, text)
		}
	}
	if strings.Contains(text, "file-0.jsonl") || strings.Index(text, "needle") > strings.Index(text, "Coverage warning") {
		t.Fatalf("diagnostics dominate evidence: %s", text)
	}
	if len(result.Scope.SkippedFiles) != 100 {
		t.Fatal("render mutated caller diagnostics")
	}
}

// TestSearchJSONDefault checks references without repeated session metadata.
func TestSearchJSONDefault(t *testing.T) {
	var output bytes.Buffer
	if err := writeSearch(&output, searchOptions{Format: "json", MaxOutputBytes: 2000}, searchOutputFixture()); err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		session.SearchResult
		Sessions    []searchSessionOutput `json:"sessions"`
		Diagnostics []searchDiagnostic    `json:"diagnostics"`
	}
	if err := json.Unmarshal(output.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Truncated || len(decoded.Matches) != 2 || len(decoded.Sessions) != 1 || len(decoded.Diagnostics) != 0 {
		t.Fatalf("output = %s", output.String())
	}
	if decoded.Scope.UnresolvedRepository != 2 || decoded.Scope.ExcludedNonRepository != 98 || decoded.Scope.OmittedSkippedFiles != 0 {
		t.Fatalf("coverage = %#v", decoded.Scope)
	}
	if decoded.Matches[0].SessionID != decoded.Sessions[0].SessionID || decoded.Sessions[0].FilePath != "/sessions/a.jsonl" {
		t.Fatalf("missing read references: %s", output.String())
	}
	if strings.Count(output.String(), `"cwd"`) != 1 || strings.Contains(output.String(), "file-0.jsonl") || strings.Contains(output.String(), `"session_id": ""`) {
		t.Fatalf("repeated metadata: %s", output.String())
	}
}

// TestSearchDiagnosticsGroupsFiles checks opt-in details without repetition.
func TestSearchDiagnosticsGroupsFiles(t *testing.T) {
	for _, format := range []string{"text", "json"} {
		var output bytes.Buffer
		if err := writeSearch(&output, searchOptions{Format: format, MaxOutputBytes: 16000, Diagnostics: true}, searchOutputFixture()); err != nil {
			t.Fatal(err)
		}
		text := output.String()
		if strings.Count(text, "not a Git repository") != 1 || !strings.Contains(text, "file-99.jsonl") {
			t.Fatalf("diagnostics not grouped: %s", text)
		}
		if strings.Index(text, "needle") > strings.Index(text, "file-0.jsonl") {
			t.Fatal("file diagnostics precede matches")
		}
	}
}

// TestSearchJSONBudgetPrunesSessions checks metadata for omitted matches.
func TestSearchJSONBudgetPrunesSessions(t *testing.T) {
	result := searchOutputFixture()
	result.Matches[1].SessionID = "omitted-session"
	result.Matches[1].Excerpt = strings.Repeat("large", 1000)
	var output bytes.Buffer
	if err := writeSearch(&output, searchOptions{Format: "json", MaxOutputBytes: 1800}, result); err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		session.SearchResult
		Sessions []searchSessionOutput `json:"sessions"`
	}
	if err := json.Unmarshal(output.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	if !decoded.Truncated || len(decoded.Matches) != 1 || len(decoded.Sessions) != 1 || strings.Contains(output.String(), "omitted-session") {
		t.Fatalf("output = %s", output.String())
	}
}

// TestCrossSessionSearchBudget checks bounds for skipped files and matches.
func TestCrossSessionSearchBudget(t *testing.T) {
	for _, format := range []string{"text", "json"} {
		result := session.SearchResult{
			Scope: &session.CorpusSearchScope{
				SessionsSearched: 1,
				UnreadableFiles:  1,
				SkippedFiles:     []session.SkippedFile{{Path: "bad.jsonl", Reason: strings.Repeat("bad", 1000)}},
			},
			Matches: []session.SearchMatch{{SessionID: "session", ItemID: "item", Excerpt: strings.Repeat("large", 1000)}},
		}
		var output bytes.Buffer
		if err := writeSearch(&output, searchOptions{Format: format, MaxOutputBytes: 512, Diagnostics: true}, result); err != nil {
			t.Fatal(err)
		}
		if output.Len() > 512 {
			t.Fatalf("output size = %d", output.Len())
		}
		checkCrossSearchBudgetOutput(t, format, output.Bytes())
	}
}

func checkCrossSearchBudgetOutput(t *testing.T, format string, data []byte) {
	t.Helper()
	if format == "json" {
		var decoded session.SearchResult
		if err := json.Unmarshal(data, &decoded); err != nil {
			t.Fatal(err)
		}
		if !decoded.Truncated || decoded.Scope.OmittedSkippedFiles != 1 {
			t.Fatalf("result = %#v", decoded)
		}
		return
	}
	if !strings.Contains(string(data), "1 files unreadable") || !strings.Contains(string(data), "Results truncated") {
		t.Fatalf("output = %s", data)
	}
}
