package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"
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
	_, err := fmt.Fprintln(output, "Response truncated to fit --max-output-bytes. Increase the limit, select a turn, or use `quarry read` for exact evidence.")
	return err
}

// writeBoundedResponse renders into a buffer before writing so byte limits
// never emit partial JSON or truncated lines.
func writeBoundedResponse(output io.Writer, limit int, render func(io.Writer) error, shrink func() bool) error {
	if limit < minOutputBytes {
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

func halfText(text string) string {
	return string([]rune(text)[:utf8.RuneCountInString(text)/2])
}

// shrinkCount returns the reduced slice length: drops half for large slices to
// keep re-renders O(log N), and steps by 1 for small slices to preserve detail.
func shrinkCount(length int) int {
	if length > 8 {
		return length / 2
	}
	return length - 1
}
