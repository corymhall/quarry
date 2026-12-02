package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/corymhall/quarry/pkg/session"
)

// SessionItemsOptions controls bounded item listing.
type SessionItemsOptions struct {
	session.ListItemsOptions
	Format         string
	MaxOutputBytes int
}

// SessionItemsRunner lists shared history item references and previews.
type SessionItemsRunner func(context.Context, string, SessionItemsOptions, io.Writer) error

func (options SessionItemsOptions) validate() error {
	if err := options.Validate(); err != nil {
		return err
	}
	if options.MaxOutputBytes < 512 {
		return errors.New("--max-output-bytes must be at least 512")
	}
	if options.Format != outputFormatText && options.Format != outputFormatJSON {
		return errors.New("--format must be text or json")
	}
	return nil
}

// NewSessionItemsRunner connects item listing to the catalog.
func NewSessionItemsRunner(catalog *session.Catalog) SessionItemsRunner {
	return func(ctx context.Context, reference string, options SessionItemsOptions, output io.Writer) error {
		if err := options.validate(); err != nil {
			return err
		}
		result, err := catalog.ListItems(ctx, reference, options.ListItemsOptions)
		if err != nil {
			return err
		}
		return writeBoundedResponse(output, options.MaxOutputBytes, func(out io.Writer) error {
			return writeSessionItems(out, options.Format, result)
		}, func() bool {
			if len(result.Items) == 0 {
				return false
			}
			result.Items = result.Items[:len(result.Items)-1]
			result.Truncated = true
			return true
		})
	}
}

func writeSessionItems(output io.Writer, format string, result session.ItemsResult) error {
	if format == outputFormatJSON {
		return writeJSON(output, result, true)
	}
	if _, err := fmt.Fprintf(output, "Session: %s\nActive leaf: %s\nItems returned: %d\n", result.SessionID, result.ActiveLeafID, len(result.Items)); err != nil {
		return err
	}
	if err := writeIncompleteTailWarning(output, result.IncompleteTail); err != nil {
		return err
	}
	for _, item := range result.Items {
		if err := writeItemPreview(output, item); err != nil {
			return err
		}
	}
	if result.Truncated {
		_, err := fmt.Fprintln(output, "Items omitted: increase --limit or --max-output-bytes, or narrow the filters.")
		return err
	}
	return nil
}

func writeItemPreview(output io.Writer, item session.ItemPreview) error {
	if _, err := fmt.Fprintf(output, "\n%s · turn %d · %s · entry %s · position %d\nTool: %s · call %s\nContent%s (%d total characters):\n%s\n", item.ID, item.Turn, item.Kind, item.EntryID, item.Position, item.Tool, item.CallID, truncatedLabel(item.ContentTruncated), item.TotalChars, item.Content); err != nil {
		return err
	}
	if item.IsError {
		if _, err := fmt.Fprintln(output, "Status: error"); err != nil {
			return err
		}
	}
	if item.SourceTruncated {
		_, err := fmt.Fprintln(output, "Source tool output was truncated.")
		return err
	}
	return nil
}
