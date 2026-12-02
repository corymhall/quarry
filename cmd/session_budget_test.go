package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/corymhall/quarry/pkg/session"
)

// TestShowTurnBudget covers tool arguments, messages, and source warnings.
func TestShowTurnBudget(t *testing.T) {
	for _, format := range []string{"json", "text"} {
		t.Run(format, func(t *testing.T) {
			original := strings.Repeat("界\n\"", 3000)
			arguments, _ := json.Marshal(map[string]string{"text": original})
			selected := sessionTurnOutput{Summary: session.Summary{ID: "s", IncompleteTail: true}, Turn: session.ConversationTurn{
				Number: 1, User: session.Message{EntryID: "u", Text: original},
				Assistants: []session.Message{{EntryID: "a", Text: original}},
				ToolCalls:  []session.Call{{ID: "c", Arguments: arguments, Output: original}},
			}}
			var output bytes.Buffer
			if err := writeBoundedSessionTurn(&output, SessionShowOptions{Format: format, MaxOutputBytes: 1800}, selected); err != nil {
				t.Fatal(err)
			}
			if output.Len() > 1800 {
				t.Fatalf("bytes = %d", output.Len())
			}
			if selected.Turn.Assistants[0].Text != original || selected.Turn.User.Text != original {
				t.Fatal("mutated caller data")
			}
			if format == "json" {
				checkBudgetJSON(t, output.Bytes())
			} else {
				checkBudgetText(t, output.String())
			}
		})
	}
}

func checkBudgetText(t *testing.T, text string) {
	t.Helper()
	if !strings.Contains(text, "Response truncated") || !strings.Contains(text, "incomplete final") {
		t.Fatalf("output = %s", text)
	}
}

func checkBudgetJSON(t *testing.T, data []byte) {
	t.Helper()
	var got sessionTurnOutput
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if !got.Truncated || !got.Summary.IncompleteTail || got.OmittedToolCalls != 1 || !got.Turn.User.Truncated {
		t.Fatalf("got %#v", got)
	}
}

// TestShowIndexBudget checks valid JSON, omitted counts, and exact size limits.
func TestShowIndexBudget(t *testing.T) {
	detail := &session.Detail{Summary: session.Summary{ID: "s"}}
	for number := 1; number <= 100; number++ {
		detail.Turns = append(detail.Turns, session.ConversationTurn{Number: number, User: session.Message{EntryID: "u", Text: strings.Repeat("x", 240)}})
	}
	var output bytes.Buffer
	if err := writeBoundedSessionIndex(&output, SessionShowOptions{Format: "json", MaxOutputBytes: 1600}, detail); err != nil {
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

// TestResponseBudgetErrors checks metadata overflow and writer errors.
func TestResponseBudgetErrors(t *testing.T) {
	var output bytes.Buffer
	detail := &session.Detail{Summary: session.Summary{ID: strings.Repeat("x", 2000)}}
	err := writeBoundedSessionIndex(&output, SessionShowOptions{Format: "json", MaxOutputBytes: 512}, detail)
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
