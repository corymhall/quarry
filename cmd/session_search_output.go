package cmd

import (
	"io"
	"time"

	"github.com/corymhall/quarry/pkg/session"
)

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

// Session metadata appears once; each match retains its session and item IDs.
func writeSearchJSON(output io.Writer, result session.SearchResult) error {
	if result.Scope == nil {
		return writeJSON(output, result, true)
	}
	sessions := []searchSessionOutput{}
	matches := make([]session.SearchMatch, len(result.Matches))
	seen := make(map[string]bool)
	for index, match := range result.Matches {
		if match.SessionID != "" && !seen[match.SessionID] {
			sessions = append(sessions, searchSessionOutput{SessionID: match.SessionID, CWD: match.CWD, FilePath: match.FilePath, LastActivityAt: match.LastActivityAt, ActiveLeafID: match.ActiveLeafID})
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
