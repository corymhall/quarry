package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/corymhall/quarry/internal/session"
)

// TestShowTurnBudget covers tool arguments, messages, and source warnings.
func TestShowTurnBudget(t *testing.T) {
	for _, format := range []string{"json", "text"} {
		t.Run(format, func(t *testing.T) {
			original := strings.Repeat("界\n\"", 3000)
			arguments, _ := json.Marshal(map[string]string{"text": original})
			selected := sessionTurnOutput{
				Summary: session.Summary{ID: "s", IncompleteTail: true},
				Turn: session.ConversationTurn{
					Number:     1,
					User:       session.Message{EntryID: "u", Text: original},
					Assistants: []session.Message{{EntryID: "a", Text: original}},
					ToolCalls:  []session.Call{{ID: "c", Arguments: arguments, Output: original}},
				},
			}
			var output bytes.Buffer
			if err := writeBoundedTurn(&output, showOptions{Format: format, MaxOutputBytes: 1800}, selected); err != nil {
				t.Fatal(err)
			}
			if output.Len() > 1800 {
				t.Fatalf("bytes = %d", output.Len())
			}
			if selected.Turn.Assistants[0].Text != original || selected.Turn.User.Text != original {
				t.Fatal("mutated caller data")
			}
			checkTurnBudgetOutput(t, format, output.Bytes())
		})
	}
}

func checkTurnBudgetOutput(t *testing.T, format string, data []byte) {
	t.Helper()
	if format == "json" {
		var got sessionTurnOutput
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		if !got.Truncated || !got.Summary.IncompleteTail || got.OmittedToolCalls != 1 || !got.Turn.User.Truncated {
			t.Fatalf("got %#v", got)
		}
		return
	}
	if !strings.Contains(string(data), "Response truncated") || !strings.Contains(string(data), "incomplete final") {
		t.Fatalf("output = %s", data)
	}
}

// TestShowIndexBudget checks valid JSON, omitted counts, and exact size limits.
func TestShowIndexBudget(t *testing.T) {
	detail := &session.Detail{Summary: session.Summary{ID: "s"}}
	for number := 1; number <= 100; number++ {
		detail.Turns = append(detail.Turns, session.ConversationTurn{Number: number, User: session.Message{EntryID: "u", Text: strings.Repeat("x", 240)}})
	}
	var output bytes.Buffer
	if err := writeBoundedIndex(&output, showOptions{Format: "json", MaxOutputBytes: 1600}, detail); err != nil {
		t.Fatal(err)
	}
	var got sessionIndexOutput
	if err := json.Unmarshal(output.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if output.Len() > 1600 || !got.Truncated || got.OmittedTurns+len(got.Turns) != 100 || len(detail.Turns) != 100 {
		t.Fatalf("got %#v, bytes %d", got, output.Len())
	}
}

// TestItemsBudget checks valid JSON and omission metadata for `quarry items`.
func TestItemsBudget(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "items.jsonl")
	writeReadFixture(t, path, strings.Repeat("界\n\"", 1000))
	catalog := session.NewCatalog(session.NewPiAdapter(dir))
	out, err := executeCLI(t, catalog, "items", path, "--format", "json", "--preview-chars", "3000", "--max-output-bytes", "512")
	if err != nil {
		t.Fatal(err)
	}
	var result session.ItemsResult
	if err := json.Unmarshal(out, &result); err != nil {
		t.Fatal(err)
	}
	if len(out) > 512 || !result.Truncated {
		t.Fatalf("bytes %d, result %#v", len(out), result)
	}
}

// TestBoundedPrefixKeepsMaxFittingMatches checks binary-search prefix sizing.
func TestBoundedPrefixKeepsMaxFittingMatches(t *testing.T) {
	matches := make([]session.SearchMatch, 10)
	for index := range matches {
		matches[index] = session.SearchMatch{
			ItemID:  "item-" + string(rune('a'+index)),
			Turn:    index + 1,
			EntryID: "entry",
			Field:   "user",
			Excerpt: strings.Repeat("x", 80),
		}
	}
	eight := session.SearchResult{SessionID: "s", ActiveLeafID: "leaf", Matches: matches[:8], Truncated: true}
	var eightBuf bytes.Buffer
	if err := renderSearch(&eightBuf, searchOptions{Format: "json"}, eight); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	full := session.SearchResult{SessionID: "s", ActiveLeafID: "leaf", Matches: matches}
	if err := writeSearch(&output, searchOptions{Format: "json", MaxOutputBytes: eightBuf.Len()}, full); err != nil {
		t.Fatal(err)
	}
	var got session.SearchResult
	if err := json.Unmarshal(output.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Truncated || len(got.Matches) != 8 {
		t.Fatalf("matches = %d (truncated=%v), want 8", len(got.Matches), got.Truncated)
	}
}

// TestResponseBudgetErrors checks metadata overflow and writer errors.
func TestResponseBudgetErrors(t *testing.T) {
	var output bytes.Buffer
	detail := &session.Detail{Summary: session.Summary{ID: strings.Repeat("x", 2000)}}
	err := writeBoundedIndex(&output, showOptions{Format: "json", MaxOutputBytes: 512}, detail)
	if err == nil || output.Len() != 0 {
		t.Fatalf("error %v, bytes %d", err, output.Len())
	}
	sentinel := errors.New("write failed")
	err = writeBoundedResponse(failingWriter{err: sentinel}, 512, func(out io.Writer) error { _, writeErr := io.WriteString(out, "hello"); return writeErr }, func() bool { return false })
	if !errors.Is(err, sentinel) {
		t.Fatalf("error = %v", err)
	}
}

type failingWriter struct{ err error }

func (writer failingWriter) Write([]byte) (int, error) { return 0, writer.err }
