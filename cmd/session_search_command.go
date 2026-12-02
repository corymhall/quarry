package cmd

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"
)

// NewSessionSearchCmd builds literal search over saved session active branches.
func NewSessionSearchCmd(run SessionSearchRunner) *cobra.Command {
	options := SessionSearchOptions{}
	command := &cobra.Command{
		Use: "search [session]", Short: "Find literal text in saved session active branches",
		Long:    "Search user and assistant text, tool arguments, and tool results. Omit the session reference to search across sessions, with optional repository, directory, time, and model filters. Sessions are ordered by newest activity first. Matching is case-insensitive by default. Returns one excerpt per matching field. Within a session, default order is source-entry order, shared with session items. Tool results use their own entry position. --recent-first reverses local item order. Limits apply to the complete response. Read a match with session read <session> --item. Use session show --turn to read surrounding context.",
		Example: "  quarry search <session> --query 'connection refused'\n  quarry search --repo ~/work/toolkit --query microvm",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			if err := validateTurnFlags(command); err != nil {
				return err
			}
			if err := options.validate(); err != nil {
				return err
			}
			if run == nil {
				return errors.New("session search is not implemented")
			}
			reference := ""
			if len(args) == 1 {
				reference = args[0]
				if err := rejectSearchScopeFlags(command); err != nil {
					return err
				}
			}
			if err := run(command.Context(), reference, options, command.OutOrStdout()); err != nil {
				return fmt.Errorf("search session: %w", err)
			}
			return nil
		},
	}
	flags := command.Flags()
	flags.StringVar(&options.Scope.Agent, "agent", "", "filter by agent: pi, codex, or opencode")
	flags.StringVar(&options.Scope.Repository, "repo", "", "filter by Git repository path or name, including linked worktrees")
	flags.StringVar(&options.Scope.CWD, "cwd", "", "filter by exact working directory")
	flags.StringVar(&options.Scope.CWDTree, "cwd-tree", "", "filter by working directory and its descendants")
	flags.StringVar(&options.Scope.Since, "since", "", "include sessions active at or after this time (RFC 3339 or relative, such as 30d)")
	flags.StringVar(&options.Scope.Until, "until", "", "include sessions active at or before this time (RFC 3339 or relative, such as 30d)")
	flags.StringVar(&options.Scope.Model, "model", "", "filter by model ID")
	flags.BoolVar(&options.Scope.Named, "named", false, "include only sessions with an explicit name")
	flags.StringVar(&options.Query, "query", "", "literal text to find (required; no regex)")
	flags.BoolVar(&options.CaseSensitive, "case-sensitive", false, "match letter case exactly")
	flags.IntVar(&options.Limit, "limit", 20, "maximum matching fields")
	flags.IntVar(&options.ExcerptChars, "excerpt-chars", 240, "maximum Unicode characters per excerpt")
	flags.IntVar(&options.MaxOutputBytes, "max-output-bytes", 16000, "maximum total response bytes, including metadata (minimum 512)")
	flags.StringVar(&options.Format, "format", outputFormatText, "output format: text or json")
	flags.BoolVar(&options.Diagnostics, "diagnostics", false, "include file diagnostics grouped by directory and reason")
	flags.StringVar(&options.Field, "field", "", "search field: user, assistant, tool-arguments, or tool-result (default all)")
	flags.StringVar(&options.Tool, "tool", "", "filter tool fields by tool name (case-insensitive)")
	flags.IntVar(&options.Turn, "turn", 0, "search one user turn (1-based)")
	flags.IntVar(&options.FromTurn, "from-turn", 0, "first user turn to include (inclusive)")
	flags.IntVar(&options.ToTurn, "to-turn", 0, "last user turn to include (inclusive)")
	flags.BoolVar(&options.RecentFirst, "recent-first", false, "return latest source entries first")
	command.MarkFlagsMutuallyExclusive("turn", "from-turn")
	command.MarkFlagsMutuallyExclusive("turn", "to-turn")
	_ = command.MarkFlagRequired("query")
	return command
}

func rejectSearchScopeFlags(command *cobra.Command) error {
	for _, flag := range []string{"agent", "repo", "cwd", "cwd-tree", "since", "until", "model", "named"} {
		if command.Flags().Changed(flag) {
			return fmt.Errorf("--%s cannot be combined with a session reference", flag)
		}
	}
	return nil
}
