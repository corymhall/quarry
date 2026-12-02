package cmd

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"
)

// NewSessionItemsCmd builds filtered listing of readable history items.
func NewSessionItemsCmd(run SessionItemsRunner) *cobra.Command {
	options := SessionItemsOptions{}
	command := &cobra.Command{
		Use: "items <session>", Short: "List readable history items with bounded previews",
		Long:    "List active-branch items in source-entry order. Results have their own entry position, not their calling assistant's position. --recent-first reverses item order. Use a returned item_id with session read --item.",
		Example: "  quarry items <session> --turn 4\n  quarry items <session> --field tool-result --recent-first --format json",
		Args:    cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			if err := validateTurnFlags(command); err != nil {
				return err
			}
			if err := options.validate(); err != nil {
				return err
			}
			if run == nil {
				return errors.New("session item listing is not implemented")
			}
			if err := run(command.Context(), args[0], options, command.OutOrStdout()); err != nil {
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
	flags.BoolVar(&options.RecentFirst, "recent-first", false, "return latest source entries first")
	flags.IntVar(&options.Limit, "limit", 20, "maximum items to return")
	flags.IntVar(&options.PreviewChars, "preview-chars", 240, "maximum Unicode characters per content preview")
	flags.IntVar(&options.MaxOutputBytes, "max-output-bytes", 16000, "maximum total response bytes including metadata (minimum 512)")
	flags.StringVar(&options.Format, "format", outputFormatText, "output format: text or json")
	command.MarkFlagsMutuallyExclusive("turn", "from-turn")
	command.MarkFlagsMutuallyExclusive("turn", "to-turn")
	return command
}

func validateTurnFlags(command *cobra.Command) error {
	for _, name := range []string{"turn", "from-turn", "to-turn"} {
		value, err := command.Flags().GetInt(name)
		if err != nil {
			return err
		}
		if command.Flags().Changed(name) && value < 1 {
			return fmt.Errorf("--%s must be greater than zero", name)
		}
	}
	return nil
}
