package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/corymhall/quarry/internal/session"
	"github.com/spf13/cobra"
)

const defaultMaxPerSession = 3

type searchOptions struct {
	session.SearchOptions
	Scope          listOptions
	Format         string
	MaxOutputBytes int
	Diagnostics    bool
}

func (options searchOptions) validate() error {
	if options.MaxOutputBytes < minOutputBytes {
		return errors.New("--max-output-bytes must be at least 512")
	}
	if options.Format != outputFormatText && options.Format != outputFormatJSON {
		return errors.New("--format must be text or json")
	}
	return options.Validate()
}

func newSearchCmd(catalog *session.Catalog) *cobra.Command {
	options := searchOptions{}
	command := &cobra.Command{
		Use:   "search [session]",
		Short: "Find literal text in saved session active branches",
		Long: "Search user and assistant text, tool arguments, and tool results. " +
			"Omit the session reference to search across sessions, with optional repository, directory, time, and model filters. " +
			"Sessions are ordered by newest activity first. Cross-session search caps matches per session with --max-per-session (default 3, 0 for unlimited). " +
			"Matching is case-insensitive by default. " +
			"Returns one excerpt per matching field. Within a session, default order is source-entry order, shared with `quarry items`. " +
			"Tool results use their own entry position. --recent-first reverses local item order. Limits apply to the complete response. " +
			"Read a match with `quarry read <session> --item`. Use `quarry show --turn` to read surrounding context.",
		Example: "  quarry search <session> --query 'connection refused'\n  quarry search --repo ~/work/toolkit --query microvm",
		Args:    cobra.MaximumNArgs(1),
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
			reference := ""
			if len(args) == 1 {
				reference = args[0]
				if err := rejectSearchScopeFlags(command); err != nil {
					return err
				}
			}
			if err := runSearch(command.Context(), catalog, reference, options, command.OutOrStdout()); err != nil {
				return fmt.Errorf("search session: %w", err)
			}
			return nil
		},
	}

	flags := command.Flags()
	flags.StringVar(&options.Scope.Agent, "agent", "", "filter by agent: "+formatAgentList(catalog))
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
	flags.IntVar(&options.MaxPerSession, "max-per-session", defaultMaxPerSession, "maximum matching fields per session in cross-session search (0 for unlimited)")
	flags.IntVar(&options.ExcerptChars, "excerpt-chars", 240, "maximum Unicode characters per excerpt")
	flags.IntVar(&options.MaxOutputBytes, "max-output-bytes", defaultMaxBytes, "maximum total response bytes, including metadata (minimum 512)")
	flags.StringVar(&options.Format, "format", outputFormatText, "output format: text or json")
	flags.BoolVar(&options.Diagnostics, "diagnostics", false, "include file diagnostics grouped by directory and reason")
	flags.StringVar(&options.Field, "field", "", "search field: user, assistant, tool-arguments, or tool-result (default all)")
	flags.StringVar(&options.Tool, "tool", "", "filter tool fields by tool name (case-insensitive)")
	flags.IntVar(&options.Turn, "turn", 0, "search one user turn (1-based)")
	flags.IntVar(&options.FromTurn, "from-turn", 0, "first user turn to include (inclusive)")
	flags.IntVar(&options.ToTurn, "to-turn", 0, "last user turn to include (inclusive)")
	flags.IntVar(&options.FromPosition, "from-position", 0, "first branch entry position to include (inclusive, 1-based)")
	flags.IntVar(&options.ToPosition, "to-position", 0, "last branch entry position to include (inclusive, 1-based)")
	flags.BoolVar(&options.RecentFirst, "recent-first", false, "return latest source entries first")
	command.MarkFlagsMutuallyExclusive("turn", "from-turn")
	command.MarkFlagsMutuallyExclusive("turn", "to-turn")
	_ = command.MarkFlagRequired("query")
	return command
}

func rejectSearchScopeFlags(command *cobra.Command) error {
	for _, flag := range []string{"agent", "repo", "cwd", "cwd-tree", "since", "until", "model", "named", "max-per-session"} {
		if command.Flags().Changed(flag) {
			return fmt.Errorf("--%s cannot be combined with a session reference", flag)
		}
	}
	return nil
}

func runSearch(ctx context.Context, catalog *session.Catalog, reference string, options searchOptions, output io.Writer) error {
	var result session.SearchResult
	var err error
	if reference == "" {
		options.Scope.Tool = options.Tool
		filter, filterErr := options.Scope.scopeFilter(catalog)
		if filterErr != nil {
			return filterErr
		}
		result, err = catalog.SearchAcross(ctx, filter, options.SearchOptions)
	} else {
		options.MaxPerSession = 0
		result, err = catalog.Search(ctx, reference, options.SearchOptions)
	}
	if err != nil {
		return err
	}
	return writeSearch(output, options, result)
}

func writeSearch(output io.Writer, options searchOptions, result session.SearchResult) error {
	if options.MaxOutputBytes < minOutputBytes {
		return errors.New("--max-output-bytes must be at least 512")
	}
	if result.Scope != nil {
		scope := *result.Scope
		if !options.Diagnostics {
			scope.SkippedFiles = nil
		}
		result.Scope = &scope
	}
	if data, fits, err := renderFits(options.MaxOutputBytes, func(out io.Writer) error {
		return renderSearch(out, options, result)
	}); err != nil {
		return err
	} else if fits {
		_, err = output.Write(data)
		return err
	}
	if result.Scope != nil && len(result.Scope.SkippedFiles) > 0 {
		allSkipped := result.Scope.SkippedFiles
		baseOmitted := result.Scope.OmittedSkippedFiles
		noSkipped := result
		scope := *result.Scope
		scope.SkippedFiles = nil
		scope.OmittedSkippedFiles = baseOmitted + len(allSkipped)
		noSkipped.Scope = &scope
		if _, fits, err := renderFits(options.MaxOutputBytes, func(out io.Writer) error {
			return renderSearch(out, options, noSkipped)
		}); err != nil {
			return err
		} else if fits {
			return writeBoundedPrefix(output, options.MaxOutputBytes, len(allSkipped), func(out io.Writer, keep int) error {
				candidate := result
				sc := *result.Scope
				sc.SkippedFiles = allSkipped[:keep]
				sc.OmittedSkippedFiles = baseOmitted + (len(allSkipped) - keep)
				candidate.Scope = &sc
				return renderSearch(out, options, candidate)
			})
		}
		result = noSkipped
	}
	allMatches := result.Matches
	wasTruncated := result.Truncated
	return writeBoundedPrefix(output, options.MaxOutputBytes, len(allMatches), func(out io.Writer, keep int) error {
		candidate := result
		candidate.Matches = allMatches[:keep]
		candidate.Truncated = wasTruncated || keep < len(allMatches)
		return renderSearch(out, options, candidate)
	})
}

func renderSearch(output io.Writer, options searchOptions, result session.SearchResult) error {
	if options.Format == outputFormatJSON {
		return writeSearchJSON(output, result)
	}
	if result.Scope == nil {
		if _, err := fmt.Fprintf(output, "Session: %s\n", result.SessionID); err != nil {
			return err
		}
	}
	if err := writeSearchMatches(output, options, result); err != nil {
		return err
	}
	if err := writeSearchScope(output, result.Scope, len(result.Matches)); err != nil {
		return err
	}
	if err := writeIncompleteTailWarning(output, result.IncompleteTail); err != nil {
		return err
	}
	if result.Truncated {
		if result.Scope != nil && options.MaxPerSession > 0 {
			_, err := fmt.Fprintln(output, "Results truncated: matching fields omitted. Increase --limit, --max-per-session, or --max-output-bytes, or narrow --query.")
			return err
		}
		_, err := fmt.Fprintln(output, "Results truncated: matching fields omitted. Increase --limit or --max-output-bytes, or narrow --query.")
		return err
	}
	return nil
}

func writeSearchMatches(output io.Writer, options searchOptions, result session.SearchResult) error {
	previousSession := ""
	includeFile := options.Diagnostics || (result.Scope != nil && result.Scope.UnreadableFiles > 0)
	for _, match := range result.Matches {
		if match.SessionID != "" && match.SessionID != previousSession {
			if err := writeSearchSession(output, match, includeFile); err != nil {
				return err
			}
			previousSession = match.SessionID
		}
		if err := writeSearchMatch(output, match); err != nil {
			return err
		}
	}
	return nil
}

func writeSearchSession(output io.Writer, match session.SearchMatch, includeFile bool) error {
	if _, err := fmt.Fprintf(output, "Session: %s · last active %s\nCWD: %s\n", match.SessionID, match.LastActivityAt.Format("2006-01-02T15:04:05Z07:00"), match.CWD); err != nil {
		return err
	}
	if includeFile {
		_, err := fmt.Fprintf(output, "File: %s\n", match.FilePath)
		return err
	}
	return nil
}

func writeSearchMatch(output io.Writer, match session.SearchMatch) error {
	if _, err := fmt.Fprintf(output, "\nturn %d · %s · %s", match.Turn, match.Field, match.ItemID); err != nil {
		return err
	}
	if match.Position > 0 {
		if _, err := fmt.Fprintf(output, " · position %d", match.Position); err != nil {
			return err
		}
	}
	if match.Tool != "" {
		if _, err := fmt.Fprintf(output, " · %s", match.Tool); err != nil {
			return err
		}
	}
	excerpt := match.Excerpt
	if match.ExcerptStartTruncated {
		excerpt = "…" + excerpt
	}
	if match.ExcerptEndTruncated {
		excerpt += "…"
	}
	if _, err := fmt.Fprintf(output, "\n%s\n", excerpt); err != nil {
		return err
	}
	if match.IsError {
		if _, err := fmt.Fprintln(output, "Status: error"); err != nil {
			return err
		}
	}
	if match.SourceTruncated {
		_, err := fmt.Fprintln(output, "Source tool output was truncated.")
		return err
	}
	return nil
}

func writeSearchScope(output io.Writer, scope *session.CorpusSearchScope, matches int) error {
	if scope == nil {
		_, err := fmt.Fprintf(output, "\nMatches returned: %d\n", matches)
		return err
	}
	filters, err := json.Marshal(scope.Filter)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(output, "\nMatches returned: %d · sessions searched: %d\nScope: %s\n", matches, scope.SessionsSearched, filters); err != nil {
		return err
	}
	if scope.ExcludedNonRepository > 0 {
		if _, err := fmt.Fprintf(output, "Excluded: %d sessions in non-repository directories.\n", scope.ExcludedNonRepository); err != nil {
			return err
		}
	}
	if scope.UnresolvedRepository+scope.UnreadableFiles > 0 {
		if _, err := fmt.Fprintf(output, "Coverage warning: repository membership unknown for %d sessions; %d files unreadable. Use --diagnostics for details.\n", scope.UnresolvedRepository, scope.UnreadableFiles); err != nil {
			return err
		}
	}
	return writeSearchDiagnostics(output, scope)
}

func writeSearchDiagnostics(output io.Writer, scope *session.CorpusSearchScope) error {
	for _, group := range searchDiagnostics(scope) {
		if _, err := fmt.Fprintf(output, "\n%s · %s · %d listed files\n%s\n", group.Kind, group.CWD, len(group.Files), group.Reason); err != nil {
			return err
		}
		for _, file := range group.Files {
			if _, err := fmt.Fprintf(output, "  %s\n", file); err != nil {
				return err
			}
		}
	}
	if scope.OmittedSkippedFiles > 0 {
		_, err := fmt.Fprintf(output, "Diagnostic file details omitted: %d. Increase --max-output-bytes to read them.\n", scope.OmittedSkippedFiles)
		return err
	}
	return nil
}

type searchSessionOutput struct {
	SessionID      string    `json:"session_id"`
	CWD            string    `json:"cwd"`
	FilePath       string    `json:"file_path"`
	LastActivityAt time.Time `json:"last_activity_at"`
	ActiveLeafID   string    `json:"active_leaf_id"`
}

type searchDiagnostic struct {
	CWD    string   `json:"cwd,omitempty"`
	Kind   string   `json:"kind"`
	Reason string   `json:"reason"`
	Files  []string `json:"files"`
}

// writeSearchJSON stores cross-session metadata once; each match retains its
// session and item IDs.
func writeSearchJSON(output io.Writer, result session.SearchResult) error {
	if result.Scope == nil {
		return writeJSON(output, result, true)
	}
	sessions := []searchSessionOutput{}
	matches := make([]session.SearchMatch, len(result.Matches))
	seen := make(map[string]bool)
	for index, match := range result.Matches {
		if match.SessionID != "" && !seen[match.SessionID] {
			sessions = append(sessions, searchSessionOutput{
				SessionID:      match.SessionID,
				CWD:            match.CWD,
				FilePath:       match.FilePath,
				LastActivityAt: match.LastActivityAt,
				ActiveLeafID:   match.ActiveLeafID,
			})
			seen[match.SessionID] = true
		}
		match.CWD, match.FilePath, match.ActiveLeafID = "", "", ""
		match.LastActivityAt = time.Time{}
		matches[index] = match
	}
	return writeJSON(output, struct {
		Matches        []session.SearchMatch      `json:"matches"`
		Sessions       []searchSessionOutput      `json:"sessions,omitempty"`
		Truncated      bool                       `json:"truncated"`
		IncompleteTail bool                       `json:"incomplete_tail,omitempty"`
		Scope          *session.CorpusSearchScope `json:"scope"`
		Diagnostics    []searchDiagnostic         `json:"diagnostics,omitempty"`
	}{matches, sessions, result.Truncated, result.IncompleteTail, result.Scope, searchDiagnostics(result.Scope)}, true)
}

func searchDiagnostics(scope *session.CorpusSearchScope) []searchDiagnostic {
	if scope == nil {
		return nil
	}
	type key struct{ cwd, kind, reason string }
	indexes := make(map[key]int)
	groups := []searchDiagnostic{}
	for _, file := range scope.SkippedFiles {
		identity := key{file.CWD, file.Kind, file.Reason}
		index, found := indexes[identity]
		if !found {
			index = len(groups)
			indexes[identity] = index
			groups = append(groups, searchDiagnostic{CWD: file.CWD, Kind: file.Kind, Reason: file.Reason})
		}
		groups[index].Files = append(groups[index].Files, file.Path)
	}
	return groups
}
