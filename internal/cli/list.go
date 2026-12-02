package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/corymhall/quarry/internal/session"
	"github.com/spf13/cobra"
)

type listOptions struct {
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

func (options listOptions) validate() error {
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

func (options listOptions) scopeFilter(catalog *session.Catalog) (session.ListFilter, error) {
	if err := validateAgent(catalog, options.Agent); err != nil {
		return session.ListFilter{}, err
	}
	now := time.Now()
	since, err := parseSessionBoundary(options.Since, now)
	if err != nil {
		return session.ListFilter{}, fmt.Errorf("parse --since: %w", err)
	}
	until, err := parseSessionBoundary(options.Until, now)
	if err != nil {
		return session.ListFilter{}, fmt.Errorf("parse --until: %w", err)
	}
	if since != nil && until != nil && since.After(*until) {
		return session.ListFilter{}, errors.New("--since must not be after --until")
	}
	return session.ListFilter{
		Agent:      options.Agent,
		Repository: options.Repository,
		CWD:        options.CWD,
		CWDTree:    options.CWDTree,
		Since:      since,
		Until:      until,
		Model:      options.Model,
		Tool:       options.Tool,
		Named:      options.Named,
		Limit:      options.Limit,
	}, nil
}

func newListCmd(catalog *session.Catalog) *cobra.Command {
	options := listOptions{}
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
			if err := options.validate(); err != nil {
				return err
			}
			filter, err := options.scopeFilter(catalog)
			if err != nil {
				return err
			}
			summaries, err := catalog.List(command.Context(), filter)
			if err != nil {
				return fmt.Errorf("list sessions: %w", err)
			}
			if err := writeSessionList(command.OutOrStdout(), options.Format, summaries); err != nil {
				return fmt.Errorf("list sessions: %w", err)
			}
			return nil
		},
	}

	flags := command.Flags()
	flags.StringVar(&options.Agent, "agent", "", "filter by agent: "+formatAgentList(catalog))
	flags.StringVar(&options.Repository, "repo", "", "filter by Git repository path or name, including linked worktrees")
	flags.StringVar(&options.CWD, "cwd", "", "filter by exact working directory")
	flags.StringVar(&options.CWDTree, "cwd-tree", "", "filter by working directory and its descendants")
	flags.StringVar(&options.Since, "since", "", "include sessions active at or after this time (RFC 3339 or relative, such as 30d)")
	flags.StringVar(&options.Until, "until", "", "include sessions active at or before this time (RFC 3339 or relative, such as 30d)")
	flags.StringVar(&options.Model, "model", "", "filter by model ID")
	flags.StringVar(&options.Tool, "tool", "", "include sessions that called this tool")
	flags.BoolVar(&options.Named, "named", false, "include only sessions with an explicit name")
	flags.IntVar(&options.Limit, "limit", defaultListLimit, "maximum number of sessions to return")
	flags.StringVar(&options.Format, "format", outputFormatText, "output format: text, json, or jsonl")

	_ = command.RegisterFlagCompletionFunc("format", func(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
		return []string{outputFormatText, outputFormatJSON, outputFormatJSONL}, cobra.ShellCompDirectiveNoFileComp
	})
	return command
}

func writeSessionList(output io.Writer, format string, summaries []session.Summary) error {
	switch format {
	case outputFormatJSON:
		return writeJSON(output, summaries, true)
	case outputFormatJSONL:
		encoder := json.NewEncoder(output)
		encoder.SetEscapeHTML(false)
		for _, summary := range summaries {
			if err := encoder.Encode(summary); err != nil {
				return err
			}
		}
		return nil
	case outputFormatText:
		references := uniqueSessionReferences(summaries)
		writer := tabwriter.NewWriter(output, 0, 4, 2, ' ', 0)
		if _, err := fmt.Fprintln(writer, "ID\tAGENT\tLAST ACTIVITY\tREPOSITORY\tTURNS\tTOOLS\tMODEL\tTITLE"); err != nil {
			return err
		}
		for index, summary := range summaries {
			if _, err := fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%d\t%d\t%s\t%s\n",
				references[index], summary.Agent, summary.LastActivityAt.UTC().Format("2006-01-02 15:04"),
				summary.Repository, summary.UserTurnCount, summary.ToolCallCount, summary.ModelID,
				oneLine(summary.Title, 80)); err != nil {
				return err
			}
		}
		if err := writer.Flush(); err != nil {
			return err
		}
		return writeSessionListWarnings(output, summaries)
	default:
		return fmt.Errorf("unsupported output format %q", format)
	}
}

func writeSessionListWarnings(output io.Writer, summaries []session.Summary) error {
	for _, summary := range summaries {
		if !summary.IncompleteTail {
			continue
		}
		if _, err := fmt.Fprintf(output, "Session %s: ", summary.ID); err != nil {
			return err
		}
		if err := writeIncompleteTailWarning(output, true); err != nil {
			return err
		}
	}
	return nil
}

func parseSessionBoundary(value string, now time.Time) (*time.Time, error) {
	if value == "" {
		return nil, nil
	}
	if dayCount, ok := strings.CutSuffix(value, "d"); ok {
		days, err := strconv.Atoi(dayCount)
		if err != nil || days < 0 {
			return nil, fmt.Errorf("invalid day duration %q", value)
		}
		boundary := now.Add(-time.Duration(days) * 24 * time.Hour)
		return &boundary, nil
	}
	if duration, err := time.ParseDuration(value); err == nil {
		boundary := now.Add(-duration)
		return &boundary, nil
	}
	if parsed, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return &parsed, nil
	}
	if parsed, err := time.Parse("2006-01-02", value); err == nil {
		return &parsed, nil
	}
	return nil, fmt.Errorf("%q is not RFC 3339, YYYY-MM-DD, or a relative duration", value)
}

func uniqueSessionReferences(summaries []session.Summary) []string {
	references := make([]string, len(summaries))
	for index, summary := range summaries {
		length := min(8, len(summary.ID))
		for length < len(summary.ID) {
			prefix := summary.ID[:length]
			unique := true
			for otherIndex, other := range summaries {
				if otherIndex != index && strings.HasPrefix(other.ID, prefix) {
					unique = false
					break
				}
			}
			if unique {
				break
			}
			length++
		}
		references[index] = summary.ID[:length]
	}
	return references
}
