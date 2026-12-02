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

// writeBoundedPrefix writes the largest prefix count in [0, total] whose
// rendered output fits within limit bytes, using binary search in O(log N)
// renders. It returns an error without writing if even count 0 exceeds limit.
func writeBoundedPrefix(output io.Writer, limit, total int, render func(io.Writer, int) error) error {
	if limit < minOutputBytes {
		return errors.New("--max-output-bytes must be at least 512")
	}
	var buffer bytes.Buffer
	if err := render(&buffer, total); err != nil {
		return err
	}
	if buffer.Len() <= limit {
		_, err := output.Write(buffer.Bytes())
		return err
	}
	low, high := 0, total-1
	best := -1
	var bestBytes []byte
	for low <= high {
		mid := low + (high-low)/2
		buffer.Reset()
		if err := render(&buffer, mid); err != nil {
			return err
		}
		if buffer.Len() <= limit {
			best = mid
			bestBytes = append(bestBytes[:0], buffer.Bytes()...)
			low = mid + 1
		} else {
			high = mid - 1
		}
	}
	if best < 0 {
		return errors.New("response metadata exceeds --max-output-bytes; increase the limit")
	}
	_, err := output.Write(bestBytes)
	return err
}

func renderFits(limit int, render func(io.Writer) error) ([]byte, bool, error) {
	var buffer bytes.Buffer
	if err := render(&buffer); err != nil {
		return nil, false, err
	}
	if buffer.Len() <= limit {
		return buffer.Bytes(), true, nil
	}
	return nil, false, nil
}

func halfText(text string) string {
	return string([]rune(text)[:utf8.RuneCountInString(text)/2])
}
