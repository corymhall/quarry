package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"

	"github.com/corymhall/quarry/pkg/session"
)

func writeIncompleteTailWarning(output io.Writer, incomplete bool) error {
	if !incomplete {
		return nil
	}
	_, err := fmt.Fprintln(output, "Warning: incomplete final session record ignored; retry after the writer completes it.")
	return err
}

func writeBudgetWarning(output io.Writer, truncated bool) error {
	if !truncated {
		return nil
	}
	_, err := fmt.Fprintln(output, "Response truncated to fit --max-output-bytes. Increase the limit, select a turn, or use session read for exact evidence.")
	return err
}

// Render before writing so response limits never produce partial JSON.
func writeBoundedResponse(output io.Writer, limit int, render func(io.Writer) error, shrink func() bool) error {
	if limit < 512 {
		return errors.New("--max-output-bytes must be at least 512")
	}
	for {
		var buffer bytes.Buffer
		if err := render(&buffer); err != nil {
			return err
		}
		if buffer.Len() <= limit {
			_, err := output.Write(buffer.Bytes())
			return err
		}
		if !shrink() {
			return errors.New("response metadata exceeds --max-output-bytes; increase the limit")
		}
	}
}

func writeBoundedSessionIndex(output io.Writer, options SessionShowOptions, detail *session.Detail) error {
	selected := *detail
	omitted := 0
	return writeBoundedResponse(output, options.MaxOutputBytes, func(out io.Writer) error {
		return writeSessionIndex(out, options.Format, &selected, omitted)
	}, func() bool {
		if len(selected.Turns) == 0 {
			return false
		}
		keep := len(selected.Turns) / 2
		omitted += len(selected.Turns) - keep
		selected.Turns = selected.Turns[:keep]
		return true
	})
}

func writeBoundedSessionTurn(output io.Writer, options SessionShowOptions, selected sessionTurnOutput) error {
	// Selection shares messages with the catalog; shortening must not mutate it.
	selected.Turn.Assistants = append([]session.Message(nil), selected.Turn.Assistants...)
	selected.Turn.ToolCalls = append([]session.Call(nil), selected.Turn.ToolCalls...)
	return writeBoundedResponse(output, options.MaxOutputBytes, func(out io.Writer) error {
		return writeSessionTurn(out, options.Format, selected)
	}, func() bool { return shrinkSessionTurn(&selected) })
}

func shrinkSessionTurn(selected *sessionTurnOutput) bool {
	selected.Truncated = true
	turn := &selected.Turn
	// Remove tool details first; their stable call IDs remain available through
	// search. Aggregate tool counts remain unless they alone exhaust the budget.
	if len(turn.ToolCalls) > 0 {
		selected.OmittedToolCalls++
		turn.ToolCalls = turn.ToolCalls[:len(turn.ToolCalls)-1]
		return true
	}
	if len(turn.Assistants) > 1 {
		selected.OmittedAssistantMessages++
		turn.Assistants = turn.Assistants[1:]
		return true
	}
	if len(turn.Assistants) == 1 && len(turn.Assistants[0].Text) > len(turn.User.Text) {
		message := &turn.Assistants[0]
		message.Text = halfText(message.Text)
		message.Truncated = true
		return true
	}
	if turn.User.Text != "" {
		turn.User.Text = halfText(turn.User.Text)
		turn.User.Truncated = true
		return true
	}
	if len(turn.Assistants) > 0 {
		selected.OmittedAssistantMessages++
		turn.Assistants = nil
		return true
	}
	if len(selected.ToolSummary) > 0 {
		selected.ToolSummary = selected.ToolSummary[:len(selected.ToolSummary)-1]
		selected.ToolSummaryTruncated = true
		return true
	}
	return false
}

func halfText(text string) string {
	return string([]rune(text)[:utf8.RuneCountInString(text)/2])
}
