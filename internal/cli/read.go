package cli

import (
	"errors"
	"fmt"
	"io"
	"unicode/utf8"

	"github.com/corymhall/quarry/internal/session"
	"github.com/spf13/cobra"
)

type readOptions struct {
	session.ReadOptions
	Format         string
	MaxOutputBytes int
}

func (options readOptions) validate() error {
	if options.MaxOutputBytes < minOutputBytes {
		return errors.New("--max-output-bytes must be at least 512")
	}
	if options.Format != outputFormatText && options.Format != outputFormatJSON {
		return errors.New("--format must be text or json")
	}
	return options.Validate()
}

func newReadCmd(catalog *session.Catalog) *cobra.Command {
	options := readOptions{}
	command := &cobra.Command{
		Use:   "read <session>",
		Short: "Read one message or tool-call field by exact ID",
		Long: "Read normalized visible text on the active branch. Use --item for a shared item ID. " +
			"Compatibility selectors are --entry for a user or assistant message, or --call with --field arguments|result. " +
			"Offsets count Unicode characters and are zero-based. Use the returned next_offset_chars to continue a JSON read. " +
			"IDs come from `quarry items`, `quarry search`, or `quarry show` and must match exactly.",
		Example: "  quarry read <session> --item <item-id>\n  quarry read <session> --entry <entry-id>\n  quarry read <session> --call <call-id> --field result --offset-chars 100 --limit-chars 3000",
		Args:    cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			if err := options.validate(); err != nil {
				return err
			}
			item, err := catalog.ReadItem(command.Context(), args[0], options.ReadOptions)
			if err != nil {
				return fmt.Errorf("read session item: %w", err)
			}
			if err := writeBoundedResponse(command.OutOrStdout(), options.MaxOutputBytes, func(out io.Writer) error {
				return writeItem(out, options.Format, item)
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
			}); err != nil {
				return fmt.Errorf("read session item: %w", err)
			}
			return nil
		},
	}

	flags := command.Flags()
	flags.StringVar(&options.ItemID, "item", "", "exact shared item ID from `quarry items` or `quarry search`")
	flags.StringVar(&options.EntryID, "entry", "", "exact user or assistant message entry ID")
	flags.StringVar(&options.CallID, "call", "", "exact tool call ID")
	flags.StringVar(&options.Field, "field", "", "field: text for messages; arguments or result required for calls")
	flags.IntVar(&options.OffsetChars, "offset-chars", 0, "zero-based Unicode character offset")
	flags.IntVar(&options.LimitChars, "limit-chars", 3000, "maximum Unicode characters to read")
	flags.IntVar(&options.MaxOutputBytes, "max-output-bytes", defaultMaxBytes, "maximum total response bytes, including metadata (minimum 512)")
	flags.StringVar(&options.Format, "format", outputFormatText, "output format: text or json")
	command.MarkFlagsOneRequired("item", "entry", "call")
	command.MarkFlagsMutuallyExclusive("item", "entry", "call")
	return command
}

func writeItem(output io.Writer, format string, item session.ItemRead) error {
	if format == outputFormatJSON {
		return writeJSON(output, item, true)
	}
	if _, err := fmt.Fprintf(output, "Item: %s\nSession: %s\nActive leaf: %s\nSHA-256: %s\nTurn: %d\nPosition: %d\nEntry: %s\nCall: %s\nResult entry: %s\nField: %s\nTool: %s\nCharacters: [%d, %d) of %d\nHas more: %t\nResponse truncated: %t\nSource truncated: %t\nTool error: %t\n",
		item.ItemID, item.SessionID, item.ActiveLeafID, item.SourceSHA256, item.Turn, item.Position, item.EntryID, item.CallID, item.ResultEntryID, item.Field, item.Tool, item.OffsetChars, item.NextOffsetChars, item.TotalChars, item.HasMore, item.ResponseTruncated, item.SourceTruncated, item.IsError); err != nil {
		return err
	}
	if err := writeIncompleteTailWarning(output, item.IncompleteTail); err != nil {
		return err
	}
	_, err := fmt.Fprintf(output, "\n%s\n", item.Content)
	return err
}
