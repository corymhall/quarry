package cmd

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"
)

// NewSessionReadCmd builds bounded reads of exact message or tool-call IDs.
func NewSessionReadCmd(run SessionReadRunner) *cobra.Command {
	options := SessionReadOptions{}
	command := &cobra.Command{
		Use: "read <session>", Short: "Read one message or tool-call field by exact ID",
		Long:    "Read normalized visible text on the active branch. Use --item for a shared item ID. Compatibility selectors are --entry for a user or assistant message, or --call with --field arguments|result. Offsets count Unicode characters and are zero-based. Use the returned next_offset_chars to continue a JSON read. IDs come from session items/search/show and must match exactly.",
		Example: "  quarry read <session> --item <item-id>\n  quarry read <session> --entry <entry-id>\n  quarry read <session> --call <call-id> --field result --offset-chars 100 --limit-chars 3000",
		Args:    cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			if err := options.validate(); err != nil {
				return err
			}
			if run == nil {
				return errors.New("session reading is not implemented")
			}
			if err := run(command.Context(), args[0], options, command.OutOrStdout()); err != nil {
				return fmt.Errorf("read session item: %w", err)
			}
			return nil
		},
	}
	flags := command.Flags()
	flags.StringVar(&options.ItemID, "item", "", "exact shared item ID from session items/search")
	flags.StringVar(&options.EntryID, "entry", "", "exact user or assistant message entry ID")
	flags.StringVar(&options.CallID, "call", "", "exact tool call ID")
	flags.StringVar(&options.Field, "field", "", "field: text for messages; arguments or result required for calls")
	flags.IntVar(&options.OffsetChars, "offset-chars", 0, "zero-based Unicode character offset")
	flags.IntVar(&options.LimitChars, "limit-chars", 3000, "maximum Unicode characters to read")
	flags.IntVar(&options.MaxOutputBytes, "max-output-bytes", 16000, "maximum total response bytes, including metadata (minimum 512)")
	flags.StringVar(&options.Format, "format", outputFormatText, "output format: text or json")
	command.MarkFlagsOneRequired("item", "entry", "call")
	command.MarkFlagsMutuallyExclusive("item", "entry", "call")
	return command
}
