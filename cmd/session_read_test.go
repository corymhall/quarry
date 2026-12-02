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

// TestSessionReadFlags checks routing and all range and selection flags.
func TestSessionReadFlags(t *testing.T) {
	var got SessionReadOptions
	root := NewRootCmd(Dependencies{ReadSession: func(_ context.Context, ref string, options SessionReadOptions, out io.Writer) error {
		if ref != "abc" {
			t.Fatalf("reference = %q", ref)
		}
		got = options
		_, err := io.WriteString(out, "read")
		return err
	}})
	var output bytes.Buffer
	root.SetOut(&output)
	root.SetArgs([]string{"read", "abc", "--call", "call1", "--field", "result", "--offset-chars", "20", "--limit-chars", "50", "--max-output-bytes", "1024", "--format", "json"})
	if err := root.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := SessionReadOptions{ReadOptions: session.ReadOptions{CallID: "call1", Field: "result", OffsetChars: 20, LimitChars: 50}, Format: "json", MaxOutputBytes: 1024}
	if got != want || output.String() != "read" {
		t.Fatalf("got %#v, output %q", got, output.String())
	}
}

// TestSessionReadInvalidFlags checks selectors, ranges, and response budgets.
func TestSessionReadInvalidFlags(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"abc"},
		{"abc", "--entry", "x", "--call", "y"},
		{"abc", "--entry", "x", "--offset-chars", "-1"},
		{"abc", "--entry", "x", "--limit-chars", "0"},
		{"abc", "--entry", "x", "--max-output-bytes", "511"},
		{"abc", "--entry", "x", "--format", "yaml"},
		{"abc", "--call", "x"},
	} {
		root := NewRootCmd(Dependencies{ReadSession: func(context.Context, string, SessionReadOptions, io.Writer) error {
			t.Fatal("runner called")
			return nil
		}})
		root.SetArgs(append([]string{"read"}, args...))
		if err := root.ExecuteContext(t.Context()); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}

// TestSessionReadBudget checks actual paging when JSON escaping exceeds budget.
func TestSessionReadBudget(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	content := strings.Repeat("界\n\"", 1000)
	writeReadFixture(t, path, content)
	runner := NewSessionReadRunner(&session.Catalog{PiSessionsDir: dir})
	options := SessionReadOptions{ReadOptions: session.ReadOptions{EntryID: "u", LimitChars: 3000}, Format: "json", MaxOutputBytes: 700}
	var assembled strings.Builder
	for {
		var output bytes.Buffer
		if err := runner(t.Context(), path, options, &output); err != nil {
			t.Fatal(err)
		}
		var item session.ItemRead
		if err := json.Unmarshal(output.Bytes(), &item); err != nil {
			t.Fatal(err)
		}
		checkReadPage(t, item, output.Len(), options.OffsetChars)
		assembled.WriteString(item.Content)
		if !item.HasMore {
			break
		}
		options.OffsetChars = item.NextOffsetChars
	}
	if assembled.String() != content {
		t.Fatal("paging lost or duplicated characters")
	}
}

func checkReadPage(t *testing.T, item session.ItemRead, bytesRead, offset int) {
	t.Helper()
	if bytesRead > 700 || item.OffsetChars != offset || item.NextOffsetChars <= offset {
		t.Fatalf("invalid page: %#v, bytes %d", item, bytesRead)
	}
	if offset == 0 && !item.ResponseTruncated {
		t.Fatal("first page did not report budget truncation")
	}
}

func writeReadFixture(t *testing.T, path, content string) {
	t.Helper()
	message, err := json.Marshal(map[string]any{"type": "message", "id": "u", "parentId": nil, "message": map[string]any{"role": "user", "content": content}})
	if err != nil {
		t.Fatal(err)
	}
	header := "{\"type\":\"session\",\"version\":3,\"id\":\"s\",\"timestamp\":\"2026-09-05T10:00:00Z\",\"cwd\":\"/work\"}\n"
	if err := os.WriteFile(path, append([]byte(header), append(message, '\n')...), 0o600); err != nil {
		t.Fatal(err)
	}
}
