package cmd

import (
	"context"
	"io"

	"github.com/spf13/cobra"
)

// SessionListRunner runs the session list operation with parsed CLI options.
type SessionListRunner func(context.Context, SessionListOptions, io.Writer) error

// SessionShowRunner runs the session show operation with parsed CLI options.
type SessionShowRunner func(context.Context, string, SessionShowOptions, io.Writer) error

// Dependencies contains command actions supplied by the application.
type Dependencies struct {
	ListSessions  SessionListRunner
	ShowSession   SessionShowRunner
	SearchSession SessionSearchRunner
	ReadSession   SessionReadRunner
	ListItems     SessionItemsRunner
}

// NewRootCmd builds a new Quarry command tree.
func NewRootCmd(dependencies Dependencies) *cobra.Command {
	root := &cobra.Command{
		Use:   "quarry",
		Short: "Query local coding-agent sessions",
		Long: "Query normalized records from local agent sessions. " +
			"Supports Pi, Codex, and OpenCode v2.",
		SilenceErrors: true,
		SilenceUsage:  true,
	}

	root.AddCommand(
		NewSessionListCmd(dependencies.ListSessions),
		NewSessionShowCmd(dependencies.ShowSession),
		NewSessionSearchCmd(dependencies.SearchSession),
		NewSessionReadCmd(dependencies.ReadSession),
		NewSessionItemsCmd(dependencies.ListItems),
	)
	return root
}
