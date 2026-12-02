package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/corymhall/quarry/pkg/session"
)

// TestCrossSessionSearchFlags checks cross-session scope flag routing.
func TestCrossSessionSearchFlags(t *testing.T) {
	var actual SessionSearchOptions
	root := NewRootCmd(Dependencies{SearchSession: func(_ context.Context, reference string, options SessionSearchOptions, _ io.Writer) error {
		if reference != "" {
			t.Fatalf("reference = %q", reference)
		}
		actual = options
		return nil
	}})
	root.SetArgs([]string{"search", "--query", "needle", "--agent", "codex", "--repo", "toolkit", "--cwd", "/work/toolkit", "--cwd-tree", "/work", "--since", "30d", "--until", "1d", "--model", "model", "--named", "--tool", "read", "--diagnostics"})
	if err := root.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := SessionListOptions{Agent: "codex", Repository: "toolkit", CWD: "/work/toolkit", CWDTree: "/work", Since: "30d", Until: "1d", Model: "model", Named: true}
	if actual.Scope != want || actual.Tool != "read" || !actual.Diagnostics {
		t.Fatalf("options = %#v", actual)
	}
}

// TestSearchRejectsScopeWithReference prevents ignored scope flags.
func TestSearchRejectsScopeWithReference(t *testing.T) {
	for _, flag := range []string{"agent", "repo", "cwd", "cwd-tree", "since", "until", "model", "named"} {
		t.Run(flag, func(t *testing.T) {
			root := NewRootCmd(Dependencies{SearchSession: func(context.Context, string, SessionSearchOptions, io.Writer) error {
				t.Fatal("runner called")
				return nil
			}})
			value := "x"
			if flag == "named" {
				value = "true"
			}
			root.SetArgs([]string{"search", "abc", "--query", "x", "--" + flag + "=" + value})
			if err := root.ExecuteContext(t.Context()); err == nil {
				t.Fatal("scope accepted with reference")
			}
		})
	}
}

// TestCrossSessionSearchCommand checks catalog search through the command root.
func TestCrossSessionSearchCommand(t *testing.T) {
	corpus := t.TempDir()
	data := `{"type":"session","version":3,"id":"test-session","timestamp":"2026-08-14T12:00:00Z","cwd":"/work/test"}
{"type":"message","id":"user1","parentId":null,"message":{"role":"user","content":"Connection refused"}}
`
	if err := os.WriteFile(filepath.Join(corpus, "test.jsonl"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	root := NewRootCmd(Dependencies{SearchSession: NewSessionSearchRunner(&session.Catalog{PiSessionsDir: corpus})})
	var output bytes.Buffer
	root.SetOut(&output)
	root.SetArgs([]string{"search", "--query", "connection", "--cwd-tree", "/work", "--since", "2026-08-01T00:00:00Z", "--format", "json"})
	if err := root.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	var result session.SearchResult
	if err := json.Unmarshal(output.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Scope == nil || result.Scope.SessionsSearched != 1 || len(result.Matches) != 1 || result.Matches[0].SessionID != "test-session" {
		t.Fatalf("result = %#v", result)
	}
}

// TestCrossSessionSearchBudget checks bounds for skipped files and matches.
//
//nolint:gocognit // Both output formats must preserve distinct omission signals.
func TestCrossSessionSearchBudget(t *testing.T) {
	for _, format := range []string{"text", "json"} {
		result := session.SearchResult{Scope: &session.CorpusSearchScope{SessionsSearched: 1, UnreadableFiles: 1, SkippedFiles: []session.SkippedFile{{Path: "bad.jsonl", Reason: strings.Repeat("bad", 1000)}}}, Matches: []session.SearchMatch{{SessionID: "session", ItemID: "item", Excerpt: strings.Repeat("large", 1000)}}}
		var output bytes.Buffer
		if err := writeSessionSearch(&output, SessionSearchOptions{Format: format, MaxOutputBytes: 512, Diagnostics: true}, result); err != nil {
			t.Fatal(err)
		}
		if output.Len() > 512 {
			t.Fatalf("output size = %d", output.Len())
		}
		if format == "json" {
			var decoded session.SearchResult
			if err := json.Unmarshal(output.Bytes(), &decoded); err != nil {
				t.Fatal(err)
			}
			if !decoded.Truncated || decoded.Scope.OmittedSkippedFiles != 1 {
				t.Fatalf("result = %#v", decoded)
			}
		} else if !strings.Contains(output.String(), "1 files unreadable") || !strings.Contains(output.String(), "Results truncated") {
			t.Fatalf("output = %s", output.String())
		}
	}
}

// TestCrossSessionSearchTimeValidation checks shared boundary validation.
func TestCrossSessionSearchTimeValidation(t *testing.T) {
	run := NewSessionSearchRunner(&session.Catalog{PiSessionsDir: t.TempDir()})
	for _, scope := range []SessionListOptions{{Since: "bad"}, {Until: "bad"}, {Since: "2026-09-01T00:00:00Z", Until: "2026-08-01T00:00:00Z"}} {
		options := SessionSearchOptions{Scope: scope, SearchOptions: session.SearchOptions{Query: "x", Limit: 20, ExcerptChars: 100}, Format: "json", MaxOutputBytes: 16000}
		if err := run(t.Context(), "", options, io.Discard); err == nil {
			t.Fatalf("accepted %#v", scope)
		}
	}
}
