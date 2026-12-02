package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/corymhall/quarry/pkg/session"
)

// TestSessionSearchFlags checks root routing and search option bindings.
func TestSessionSearchFlags(t *testing.T) {
	var actual SessionSearchOptions
	root := NewRootCmd(Dependencies{SearchSession: func(_ context.Context, reference string, options SessionSearchOptions, out io.Writer) error {
		if reference != "abc" {
			t.Fatalf("reference = %q", reference)
		}
		actual = options
		_, err := io.WriteString(out, "found")
		return err
	}})
	var output bytes.Buffer
	root.SetOut(&output)
	root.SetArgs([]string{"search", "abc", "--query", "needle", "--case-sensitive", "--limit", "3", "--excerpt-chars", "80", "--max-output-bytes", "1024", "--format", "json", "--field", "tool-result", "--tool", "bash", "--from-turn", "2", "--to-turn", "5", "--recent-first"})
	if err := root.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := SessionSearchOptions{SearchOptions: session.SearchOptions{Query: "needle", CaseSensitive: true, Limit: 3, ExcerptChars: 80, Field: "tool-result", Tool: "bash", FromTurn: 2, ToTurn: 5, RecentFirst: true}, Format: "json", MaxOutputBytes: 1024}
	if actual != want || output.String() != "found" {
		t.Fatalf("options = %#v, output = %q", actual, output.String())
	}
}

// TestSessionSearchValidation checks defaults and invalid arguments.
func TestSessionSearchValidation(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"abc"},
		{"abc", "--query", ""},
		{"abc", "extra", "--query", "x"},
		{"abc", "--query", "x", "--limit", "0"},
		{"abc", "--query", "x", "--excerpt-chars", "0"},
		{"abc", "--query", "x", "--max-output-bytes", "511"},
		{"abc", "--query", "x", "--format", "yaml"},
		{"abc", "--query", "x", "--field", "thinking"},
		{"abc", "--query", "x", "--turn", "0"},
		{"abc", "--query", "x", "--turn", "-1"},
		{"abc", "--query", "x", "--from-turn", "0"},
		{"abc", "--query", "x", "--to-turn", "-1"},
		{"abc", "--query", "x", "--from-turn", "3", "--to-turn", "2"},
		{"abc", "--query", "x", "--turn", "1", "--to-turn", "2"},
		{"abc", "--query", "x", "--turn", "1", "--from-turn", "1"},
	} {
		root := NewRootCmd(Dependencies{SearchSession: func(context.Context, string, SessionSearchOptions, io.Writer) error {
			t.Fatal("runner called")
			return nil
		}})
		root.SetArgs(append([]string{"search"}, args...))
		if err := root.ExecuteContext(t.Context()); err == nil {
			t.Fatalf("accepted %q", args)
		}
	}
	root := NewRootCmd(Dependencies{SearchSession: func(_ context.Context, _ string, options SessionSearchOptions, _ io.Writer) error {
		want := SessionSearchOptions{SearchOptions: session.SearchOptions{Query: "x", Limit: 20, ExcerptChars: 240}, MaxOutputBytes: 16000, Format: "text"}
		if options != want {
			t.Fatalf("defaults = %#v", options)
		}
		return nil
	}})
	root.SetArgs([]string{"search", "abc", "--query", "x"})
	if err := root.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// TestSessionSearchOutputBudget checks bounded, complete output.
func TestSessionSearchOutputBudget(t *testing.T) {
	for _, format := range []string{"text", "json"} {
		result := session.SearchResult{SessionID: "session", ActiveLeafID: "leaf", Matches: []session.SearchMatch{
			{Turn: 1, EntryID: "entry", Field: "user", Excerpt: "small"},
			{Turn: 2, EntryID: "entry2", Field: "tool_result", Excerpt: strings.Repeat("界", 2000)},
		}}
		var output bytes.Buffer
		options := SessionSearchOptions{Format: format, MaxOutputBytes: 512}
		if err := writeSessionSearch(&output, options, result); err != nil {
			t.Fatal(err)
		}
		if output.Len() > 512 {
			t.Fatalf("output too large: %d", output.Len())
		}
		if format == "json" {
			checkSearchJSON(t, output.Bytes())
		} else if !strings.Contains(output.String(), "Results truncated") || !strings.Contains(output.String(), "small") {
			t.Fatalf("output = %q", output.String())
		}
	}
}

func checkSearchJSON(t *testing.T, data []byte) {
	t.Helper()
	var decoded session.SearchResult
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if !decoded.Truncated || len(decoded.Matches) != 1 {
		t.Fatalf("result = %#v", decoded)
	}
}

// TestSessionSearchCatalog checks the complete command with a saved session.
func TestSessionSearchCatalog(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	data := `{"type":"session","version":3,"id":"test-session","timestamp":"2026-08-14T12:00:00Z","cwd":"/work/test"}
{"type":"message","id":"user1","parentId":null,"message":{"role":"user","content":"Connection refused"}}
`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	root := NewRootCmd(Dependencies{SearchSession: NewSessionSearchRunner(&session.Catalog{PiSessionsDir: dir})})
	var output bytes.Buffer
	root.SetOut(&output)
	root.SetArgs([]string{"search", path, "--query", "connection", "--format", "json", "--turn", "1", "--field", "user", "--recent-first"})
	if err := root.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	var result session.SearchResult
	if err := json.Unmarshal(output.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.SessionID != "test-session" || len(result.Matches) != 1 || result.Matches[0].EntryID != "user1" {
		t.Fatalf("result = %#v", result)
	}
}

// TestSessionSearchRunnerErrors checks catalog and runner errors.
func TestSessionSearchRunnerErrors(t *testing.T) {
	root := NewRootCmd(Dependencies{SearchSession: NewSessionSearchRunner(&session.Catalog{PiSessionsDir: t.TempDir()})})
	root.SetArgs([]string{"search", "missing", "--query", "x"})
	if err := root.ExecuteContext(t.Context()); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("error = %v", err)
	}
	sentinel := errors.New("search failed")
	root = NewRootCmd(Dependencies{SearchSession: func(context.Context, string, SessionSearchOptions, io.Writer) error { return sentinel }})
	root.SetArgs([]string{"search", "abc", "--query", "x"})
	if err := root.ExecuteContext(t.Context()); !errors.Is(err, sentinel) {
		t.Fatalf("error = %v", err)
	}
}
