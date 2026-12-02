package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/corymhall/quarry/pkg/session"
)

// TestSessionItemsFlags checks root routing and all listing options.
func TestSessionItemsFlags(t *testing.T) {
	var got SessionItemsOptions
	root := NewRootCmd(Dependencies{ListItems: func(_ context.Context, ref string, options SessionItemsOptions, out io.Writer) error {
		if ref != "abc" {
			t.Fatalf("reference %q", ref)
		}
		got = options
		_, err := io.WriteString(out, "items")
		return err
	}})
	var output bytes.Buffer
	root.SetOut(&output)
	root.SetArgs([]string{"items", "abc", "--field", "tool-result", "--tool", "bash", "--from-turn", "2", "--to-turn", "4", "--recent-first", "--limit", "5", "--preview-chars", "30", "--max-output-bytes", "1024", "--format", "json"})
	if err := root.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := SessionItemsOptions{ListItemsOptions: session.ListItemsOptions{ItemFilter: session.ItemFilter{Field: "tool-result", Tool: "bash", FromTurn: 2, ToTurn: 4, RecentFirst: true}, Limit: 5, PreviewChars: 30}, Format: "json", MaxOutputBytes: 1024}
	if got != want || output.String() != "items" {
		t.Fatalf("got %#v, output %q", got, output.String())
	}
}

// TestSessionItemsReadRoundTrip checks listing and reading through the CLI.
func TestSessionItemsReadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "items.jsonl")
	content := "hello 界"
	writeReadFixture(t, path, content)
	catalog := &session.Catalog{PiSessionsDir: dir}
	deps := Dependencies{ListItems: NewSessionItemsRunner(catalog), ReadSession: NewSessionReadRunner(catalog)}
	output := executeItemsCLI(t, deps, []string{"items", path, "--format", "json"})
	var listed session.ItemsResult
	if err := json.Unmarshal(output, &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Items) != 1 {
		t.Fatalf("listed %#v", listed)
	}
	output = executeItemsCLI(t, deps, []string{"read", path, "--item", listed.Items[0].ID, "--offset-chars", "6", "--limit-chars", "1", "--format", "json"})
	var read session.ItemRead
	if err := json.Unmarshal(output, &read); err != nil {
		t.Fatal(err)
	}
	if read.Content != "界" || read.ItemID != listed.Items[0].ID || read.NextOffsetChars != 7 {
		t.Fatalf("read %#v", read)
	}
}

func executeItemsCLI(t *testing.T, deps Dependencies, args []string) []byte {
	t.Helper()
	root := NewRootCmd(deps)
	var output bytes.Buffer
	root.SetOut(&output)
	root.SetArgs(args)
	if err := root.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}

// TestSessionItemsBudget checks valid JSON and omission metadata.
func TestSessionItemsBudget(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "items.jsonl")
	writeReadFixture(t, path, strings.Repeat("界\n\"", 1000))
	data := executeItemsCLI(t, Dependencies{ListItems: NewSessionItemsRunner(&session.Catalog{PiSessionsDir: dir})}, []string{"items", path, "--format", "json", "--preview-chars", "3000", "--max-output-bytes", "512"})
	var result session.ItemsResult
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	if len(data) > 512 || !result.Truncated {
		t.Fatalf("bytes %d, result %#v", len(data), result)
	}
}

// TestItemsOmissionGuidance distinguishes item limits from byte-only limits.
func TestItemsOmissionGuidance(t *testing.T) {
	var output bytes.Buffer
	if err := writeSessionItems(&output, "text", session.ItemsResult{Truncated: true}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "--limit or --max-output-bytes") {
		t.Fatalf("output = %q", output.String())
	}
}

// TestItemsInvalidOptions checks filters and conflicting read selectors.
func TestItemsInvalidOptions(t *testing.T) {
	for _, args := range [][]string{
		{"items"},
		{"items", "abc", "--turn", "0"},
		{"items", "abc", "--turn", "1", "--from-turn", "1"},
		{"items", "abc", "--from-turn", "3", "--to-turn", "2"},
		{"items", "abc", "--field", "unknown"},
		{"items", "abc", "--limit", "0"},
		{"items", "abc", "--preview-chars", "0"},
		{"items", "abc", "--max-output-bytes", "511"},
		{"items", "abc", "--format", "yaml"},
		{"read", "abc", "--item", "x", "--entry", "y"},
		{"read", "abc", "--item", "x", "--call", "y", "--field", "result"},
		{"read", "abc", "--item", "x", "--field", "text"},
	} {
		root := NewRootCmd(Dependencies{
			ListItems: func(context.Context, string, SessionItemsOptions, io.Writer) error {
				t.Fatal("invalid options reached runner")
				return nil
			},
			ReadSession: func(context.Context, string, SessionReadOptions, io.Writer) error {
				t.Fatal("invalid options reached runner")
				return nil
			},
		})
		root.SetArgs(args)
		if err := root.ExecuteContext(t.Context()); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}
