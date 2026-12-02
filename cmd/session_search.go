package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/corymhall/quarry/pkg/session"
)

// SessionSearchOptions controls session text search and bounded rendering.
type SessionSearchOptions struct {
	session.SearchOptions
	Scope          SessionListOptions
	Format         string
	MaxOutputBytes int
	Diagnostics    bool
}

// SessionSearchRunner searches a session or catalog with CLI options.
type SessionSearchRunner func(context.Context, string, SessionSearchOptions, io.Writer) error

func (options SessionSearchOptions) validate() error {
	switch {
	case options.Query == "":
		return errors.New("--query must not be empty")
	case options.Limit < 1:
		return errors.New("--limit must be greater than zero")
	case options.ExcerptChars < 1:
		return errors.New("--excerpt-chars must be greater than zero")
	case options.MaxOutputBytes < 512:
		return errors.New("--max-output-bytes must be at least 512")
	case options.Format != outputFormatText && options.Format != outputFormatJSON:
		return errors.New("--format must be text or json")
	default:
		return options.Validate()
	}
}

// NewSessionSearchRunner connects search to the local session catalog.
func NewSessionSearchRunner(catalog *session.Catalog) SessionSearchRunner {
	return func(ctx context.Context, reference string, options SessionSearchOptions, output io.Writer) error {
		if err := options.validate(); err != nil {
			return err
		}
		var result session.SearchResult
		var err error
		if reference == "" {
			options.Scope.Tool = options.Tool
			filter, filterErr := options.Scope.scopeFilter()
			if filterErr != nil {
				return filterErr
			}
			result, err = catalog.SearchAcross(ctx, filter, options.SearchOptions)
		} else {
			result, err = catalog.Search(ctx, reference, options.SearchOptions)
		}
		if err != nil {
			return err
		}
		return writeSessionSearch(output, options, result)
	}
}

func writeSessionSearch(output io.Writer, options SessionSearchOptions, result session.SearchResult) error {
	if result.Scope != nil {
		scope := *result.Scope
		if !options.Diagnostics {
			scope.SkippedFiles = nil
		}
		result.Scope = &scope
	}
	return writeBoundedResponse(output, options.MaxOutputBytes, func(out io.Writer) error {
		return renderSessionSearch(out, options, result)
	}, func() bool {
		if result.Scope != nil && len(result.Scope.SkippedFiles) > 0 {
			result.Scope.SkippedFiles = result.Scope.SkippedFiles[:len(result.Scope.SkippedFiles)-1]
			result.Scope.OmittedSkippedFiles++
			return true
		}
		if len(result.Matches) == 0 {
			return false
		}
		result.Matches = result.Matches[:len(result.Matches)-1]
		result.Truncated = true
		return true
	})
}

func writeSearchMatch(output io.Writer, match session.SearchMatch) error {
	if _, err := fmt.Fprintf(output, "\nturn %d · %s · %s", match.Turn, match.Field, match.ItemID); err != nil {
		return err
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

func renderSessionSearch(output io.Writer, options SessionSearchOptions, result session.SearchResult) error {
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
		_, err := fmt.Fprintln(output, "Results truncated: matching fields omitted. Increase --limit or --max-output-bytes, or narrow --query.")
		return err
	}
	return nil
}

func writeSearchMatches(output io.Writer, options SessionSearchOptions, result session.SearchResult) error {
	previousSession := ""
	for _, match := range result.Matches {
		if match.SessionID != "" && match.SessionID != previousSession {
			if err := writeSearchSession(output, match, options.Diagnostics || (result.Scope != nil && result.Scope.UnreadableFiles > 0)); err != nil {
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
