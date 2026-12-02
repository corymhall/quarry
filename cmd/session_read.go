package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"

	"github.com/corymhall/quarry/pkg/session"
)

// SessionReadOptions controls exact-item selection and bounded output.
type SessionReadOptions struct {
	session.ReadOptions
	Format         string
	MaxOutputBytes int
}

// SessionReadRunner reads a single session field with parsed options.
type SessionReadRunner func(context.Context, string, SessionReadOptions, io.Writer) error

func (options SessionReadOptions) validate() error {
	if options.MaxOutputBytes < 512 {
		return errors.New("--max-output-bytes must be at least 512")
	}
	if options.Format != outputFormatText && options.Format != outputFormatJSON {
		return errors.New("--format must be text or json")
	}
	return options.Validate()
}

// NewSessionReadRunner connects exact-item reads to the catalog.
func NewSessionReadRunner(catalog *session.Catalog) SessionReadRunner {
	return func(ctx context.Context, reference string, options SessionReadOptions, output io.Writer) error {
		if err := options.validate(); err != nil {
			return err
		}
		item, err := catalog.ReadItem(ctx, reference, options.ReadOptions)
		if err != nil {
			return err
		}
		return writeBoundedResponse(output, options.MaxOutputBytes, func(out io.Writer) error {
			return writeSessionItem(out, options.Format, item)
		}, func() bool {
			// Do not emit a non-progressing page when metadata consumes the budget.
			if utf8.RuneCountInString(item.Content) <= 1 {
				return false
			}
			item.Content = halfText(item.Content)
			item.ReturnedChars = utf8.RuneCountInString(item.Content)
			item.NextOffsetChars = item.OffsetChars + item.ReturnedChars
			item.HasMore, item.ResponseTruncated = true, true
			return true
		})
	}
}

func writeSessionItem(output io.Writer, format string, item session.ItemRead) error {
	if format == outputFormatJSON {
		return writeJSON(output, item, true)
	}
	if _, err := fmt.Fprintf(output, "Item: %s\nSession: %s\nActive leaf: %s\nSHA-256: %s\nTurn: %d\nEntry: %s\nCall: %s\nResult entry: %s\nField: %s\nTool: %s\nCharacters: [%d, %d) of %d\nHas more: %t\nResponse truncated: %t\nSource truncated: %t\nTool error: %t\n", item.ItemID, item.SessionID, item.ActiveLeafID, item.SourceSHA256, item.Turn, item.EntryID, item.CallID, item.ResultEntryID, item.Field, item.Tool, item.OffsetChars, item.NextOffsetChars, item.TotalChars, item.HasMore, item.ResponseTruncated, item.SourceTruncated, item.IsError); err != nil {
		return err
	}
	if err := writeIncompleteTailWarning(output, item.IncompleteTail); err != nil {
		return err
	}
	_, err := fmt.Fprintf(output, "\n%s\n", item.Content)
	return err
}
