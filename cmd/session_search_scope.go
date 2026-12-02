package cmd

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/corymhall/quarry/pkg/session"
)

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
