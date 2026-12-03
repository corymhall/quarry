package session

import (
	"context"
	"sort"
)

// CorpusSearchScope reports the filters and coverage of a cross-session search.
type CorpusSearchScope struct {
	Filter                ListFilter    `json:"filter"`
	SessionsSearched      int           `json:"sessions_searched"`
	ExcludedNonRepository int           `json:"excluded_non_repository"`
	UnresolvedRepository  int           `json:"unresolved_repository"`
	UnreadableFiles       int           `json:"unreadable_files"`
	SkippedFiles          []SkippedFile `json:"-"`
	OmittedSkippedFiles   int           `json:"omitted_skipped_files,omitempty"`
}

func (scope *CorpusSearchScope) setSkippedFiles(files []SkippedFile) {
	scope.SkippedFiles = files
	for _, file := range files {
		switch file.Kind {
		case "not_repository":
			scope.ExcludedNonRepository++
		case "unresolved_repository":
			scope.UnresolvedRepository++
		default:
			scope.UnreadableFiles++
		}
	}
}

// SearchAcross searches each selected active branch. Sessions are ordered by
// newest activity, then ID; item ordering remains local to each session.
// options.Limit applies to the complete result; filter.Limit is ignored.
// File inspection failures are reported in Scope rather than stopping the
// search. Scope setup, catalog discovery, and cancellation errors remain fatal.
func (catalog *Catalog) SearchAcross(ctx context.Context, filter ListFilter, options SearchOptions) (SearchResult, error) {
	if err := options.Validate(); err != nil {
		return SearchResult{}, err
	}
	filter.Limit = 0 // Session selection must not hide older matching sessions.
	result := SearchResult{Matches: []SearchMatch{}, Scope: &CorpusSearchScope{Filter: filter}}
	type group struct {
		summary Summary
		result  SearchResult
	}
	groups := make([]group, 0)
	perSession := perSessionSearchOptions(options)
	skipped, err := catalog.scan(ctx, filter, true, func(detail *Detail) error {
		result.Scope.SessionsSearched++
		found, err := searchDetail(ctx, detail, perSession)
		if err != nil {
			return err
		}
		result.IncompleteTail = result.IncompleteTail || found.IncompleteTail
		if len(found.Matches) > 0 {
			groups = append(groups, group{detail.Summary, found})
		}
		return nil
	})
	if err != nil {
		return SearchResult{}, err
	}
	result.Scope.setSkippedFiles(skipped)
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].summary.LastActivityAt.Equal(groups[j].summary.LastActivityAt) {
			return groups[i].summary.ID < groups[j].summary.ID
		}
		return groups[i].summary.LastActivityAt.After(groups[j].summary.LastActivityAt)
	})
	for _, group := range groups {
		result.Truncated = result.Truncated || group.result.Truncated
		matches := group.result.Matches
		remaining := options.Limit - len(result.Matches)
		if len(matches) > remaining {
			result.Truncated = true
			matches = matches[:remaining]
		}
		for _, match := range matches {
			match.SessionID = group.summary.ID
			match.CWD = group.summary.CWD
			match.FilePath = group.summary.FilePath
			match.LastActivityAt = group.summary.LastActivityAt
			match.ActiveLeafID = group.summary.ActiveLeafID
			result.Matches = append(result.Matches, match)
		}
	}
	return result, nil
}

func perSessionSearchOptions(options SearchOptions) SearchOptions {
	if options.MaxPerSession > 0 {
		options.Limit = min(options.Limit, options.MaxPerSession)
	}
	return options
}
