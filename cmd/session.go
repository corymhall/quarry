package cmd

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"
)

const (
	defaultSessionListLimit = 50
	outputFormatJSON        = "json"
	outputFormatJSONL       = "jsonl"
	outputFormatText        = "text"
)

// SessionListOptions contains filters and output settings for session list.
type SessionListOptions struct {
	Agent      string
	Repository string
	CWD        string
	CWDTree    string
	Since      string
	Until      string
	Model      string
	Tool       string
	Named      bool
	Limit      int
	Format     string
}

// Validate checks command-level session list constraints.
func (options SessionListOptions) Validate() error {
	if err := validateSessionAgent(options.Agent); err != nil {
		return err
	}
	if options.Limit < 1 {
		return errors.New("--limit must be greater than zero")
	}

	switch options.Format {
	case outputFormatText, outputFormatJSON, outputFormatJSONL:
		return nil
	default:
		return fmt.Errorf("--format must be one of text, json, or jsonl, got %q", options.Format)
	}
}

// NewSessionListCmd builds the command that lists available sessions.
func NewSessionListCmd(run SessionListRunner) *cobra.Command {
	options := SessionListOptions{}
	command := &cobra.Command{
		Use:   "list",
		Short: "List available agent sessions",
		Long: "List metadata for available agent sessions without printing their full transcripts. " +
			"Results are ordered by newest activity first.",
		Example: "  quarry list\n" +
			"  quarry list --repo toolkit --since 30d\n" +
			"  quarry list --tool github_search --format json",
		Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			if err := options.Validate(); err != nil {
				return err
			}
			if run == nil {
				return errors.New("session listing is not implemented")
			}
			if err := run(command.Context(), options, command.OutOrStdout()); err != nil {
				return fmt.Errorf("list sessions: %w", err)
			}
			return nil
		},
	}

	flags := command.Flags()
	flags.StringVar(&options.Agent, "agent", "", "filter by agent: pi, codex, or opencode")
	flags.StringVar(&options.Repository, "repo", "", "filter by Git repository path or name, including linked worktrees")
	flags.StringVar(&options.CWD, "cwd", "", "filter by exact working directory")
	flags.StringVar(&options.CWDTree, "cwd-tree", "", "filter by working directory and its descendants")
	flags.StringVar(&options.Since, "since", "", "include sessions active at or after this time (RFC 3339 or relative, such as 30d)")
	flags.StringVar(&options.Until, "until", "", "include sessions active at or before this time (RFC 3339 or relative, such as 30d)")
	flags.StringVar(&options.Model, "model", "", "filter by model ID")
	flags.StringVar(&options.Tool, "tool", "", "include sessions that called this tool")
	flags.BoolVar(&options.Named, "named", false, "include only sessions with an explicit name")
	flags.IntVar(&options.Limit, "limit", defaultSessionListLimit, "maximum number of sessions to return")
	flags.StringVar(&options.Format, "format", outputFormatText, "output format: text, json, or jsonl")

	_ = command.RegisterFlagCompletionFunc("format", completeSessionListFormat)
	return command
}

func completeSessionListFormat(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
	return []string{outputFormatText, outputFormatJSON, outputFormatJSONL}, cobra.ShellCompDirectiveNoFileComp
}

func validateSessionAgent(agent string) error {
	switch agent {
	case "", "pi", "codex", "opencode":
		return nil
	default:
		return fmt.Errorf("unknown agent %q; use pi, codex, or opencode", agent)
	}
}
