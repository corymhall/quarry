package cli

import (
	"errors"
	"fmt"
	"io"

	"github.com/corymhall/quarry/internal/session"
	"github.com/spf13/cobra"
)

type itemsOptions struct {
	session.ListItemsOptions
	Format         string
	MaxOutputBytes int
}

func (options itemsOptions) validate() error {
	if err := options.Validate(); err != nil {
		return err
	}
	if options.MaxOutputBytes < minOutputBytes {
		return errors.New("--max-output-bytes must be at least 512")
	}
	if options.Format != outputFormatText && options.Format != outputFormatJSON {
		return errors.New("--format must be text or json")
	}
	return nil
}

func newItemsCmd(catalog *session.Catalog) *cobra.Command {
	options := itemsOptions{}
	command := &cobra.Command{
		Use:   "items <session>",
		Short: "List readable history items with bounded previews",
		Long: "List active-branch items in source-entry order. Results have their own entry position, not their calling assistant's position. " +
			"--recent-first reverses item order. Use a returned item_id with `quarry read --item`.",
		Example: "  quarry items <session> --turn 4\n  quarry items <session> --field tool-result --recent-first --format json",
		Args:    cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			if err := validateTurnFlags(command); err != nil {
				return err
			}
			if err := validatePositionFlags(command); err != nil {
				return err
			}
			if err := options.validate(); err != nil {
				return err
			}
			result, err := catalog.ListItems(command.Context(), args[0], options.ListItemsOptions)
			if err != nil {
				return fmt.Errorf("list session items: %w", err)
			}
			allItems := result.Items
			wasTruncated := result.Truncated
			if err := writeBoundedPrefix(command.OutOrStdout(), options.MaxOutputBytes, len(allItems), func(out io.Writer, keep int) error {
				candidate := result
				candidate.Items = allItems[:keep]
				candidate.Truncated = wasTruncated || keep < len(allItems)
				return writeItems(out, options.Format, candidate)
			}); err != nil {
				return fmt.Errorf("list session items: %w", err)
			}
			return nil
		},
	}

	flags := command.Flags()
	flags.StringVar(&options.Field, "field", "", "item kind: user, assistant, tool-arguments, or tool-result (default all)")
	flags.StringVar(&options.Tool, "tool", "", "filter tool fields by tool name (case-insensitive)")
	flags.IntVar(&options.Turn, "turn", 0, "select one user turn (1-based)")
	flags.IntVar(&options.FromTurn, "from-turn", 0, "first user turn to include (inclusive)")
	flags.IntVar(&options.ToTurn, "to-turn", 0, "last user turn to include (inclusive)")
	flags.IntVar(&options.FromPosition, "from-position", 0, "first branch entry position to include (inclusive, 1-based)")
	flags.IntVar(&options.ToPosition, "to-position", 0, "last branch entry position to include (inclusive, 1-based)")
	flags.BoolVar(&options.RecentFirst, "recent-first", false, "return latest source entries first")
	flags.IntVar(&options.Limit, "limit", 20, "maximum items to return")
	flags.IntVar(&options.PreviewChars, "preview-chars", 240, "maximum Unicode characters per content preview")
	flags.IntVar(&options.MaxOutputBytes, "max-output-bytes", defaultMaxBytes, "maximum total response bytes including metadata (minimum 512)")
	flags.StringVar(&options.Format, "format", outputFormatText, "output format: text or json")
	command.MarkFlagsMutuallyExclusive("turn", "from-turn")
	command.MarkFlagsMutuallyExclusive("turn", "to-turn")
	return command
}

func writeItems(output io.Writer, format string, result session.ItemsResult) error {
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
	if _, err := fmt.Fprintf(output, "\n%s · turn %d · %s · entry %s · position %d\nTool: %s · call %s\nContent%s (%d total characters):\n%s\n",
		item.ID, item.Turn, item.Kind, item.EntryID, item.Position, item.Tool, item.CallID, truncatedLabel(item.ContentTruncated), item.TotalChars, item.Content); err != nil {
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
