package session

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

// SearchOptions controls literal search on the active branch of one session.
// MaxPerSession caps per-session matches during cross-session search
// (0 means unlimited and is required for single-session Search).
type SearchOptions struct {
	Query         string
	CaseSensitive bool
	Limit         int
	MaxPerSession int
	ExcerptChars  int
	Field         string
	Tool          string
	Turn          int
	FromTurn      int
	ToTurn        int
	FromPosition  int
	ToPosition    int
	RecentFirst   bool
}

// Validate checks search parameters independently of the CLI.
func (options SearchOptions) Validate() error {
	if options.Query == "" {
		return errors.New("query must not be empty")
	}
	if options.Limit < 1 || options.ExcerptChars < 1 {
		return errors.New("search limits must be greater than zero")
	}
	if options.MaxPerSession < 0 {
		return errors.New("max-per-session must not be negative")
	}
	return options.itemFilter().Validate()
}

func (options SearchOptions) itemFilter() ItemFilter {
	return ItemFilter{
		Field:        options.Field,
		Tool:         options.Tool,
		Turn:         options.Turn,
		FromTurn:     options.FromTurn,
		ToTurn:       options.ToTurn,
		FromPosition: options.FromPosition,
		ToPosition:   options.ToPosition,
		RecentFirst:  options.RecentFirst,
	}
}

// SearchMatch identifies a matching item. EntryID is its actual source entry,
// including the result entry for tool results. ItemID is accepted by ReadItem.
type SearchMatch struct {
	SessionID             string    `json:"session_id,omitempty"`
	CWD                   string    `json:"cwd,omitempty"`
	FilePath              string    `json:"file_path,omitempty"`
	LastActivityAt        time.Time `json:"last_activity_at,omitzero"`
	ActiveLeafID          string    `json:"active_leaf_id,omitempty"`
	ItemID                string    `json:"item_id"`
	Position              int       `json:"position"`
	Turn                  int       `json:"turn"`
	EntryID               string    `json:"entry_id"`
	CallID                string    `json:"call_id,omitempty"`
	CallEntryID           string    `json:"call_entry_id,omitempty"`
	Tool                  string    `json:"tool,omitempty"`
	Field                 string    `json:"field"`
	Excerpt               string    `json:"excerpt"`
	ExcerptTruncated      bool      `json:"excerpt_truncated"`
	ExcerptStartTruncated bool      `json:"excerpt_start_truncated,omitempty"`
	ExcerptEndTruncated   bool      `json:"excerpt_end_truncated,omitempty"`
	SourceTruncated       bool      `json:"source_truncated,omitempty"`
	IsError               bool      `json:"is_error,omitempty"`
}

// SearchResult contains ordered matches. Truncated means matching items
// were omitted, not clipped.
type SearchResult struct {
	SessionID      string             `json:"session_id"`
	ActiveLeafID   string             `json:"active_leaf_id"`
	Matches        []SearchMatch      `json:"matches"`
	Truncated      bool               `json:"truncated"`
	IncompleteTail bool               `json:"incomplete_tail,omitempty"`
	Scope          *CorpusSearchScope `json:"scope,omitempty"`
}

// Search scans shared history items, returning one excerpt per matching item.
// It uses the same identities, content, filters, and ordering as ListItems.
func (catalog *Catalog) Search(ctx context.Context, reference string, options SearchOptions) (SearchResult, error) {
	if err := options.Validate(); err != nil {
		return SearchResult{}, err
	}
	if options.MaxPerSession != 0 {
		return SearchResult{}, errors.New("max-per-session applies only to cross-session search")
	}
	detail, err := catalog.Get(ctx, reference)
	if err != nil {
		return SearchResult{}, err
	}
	return searchDetail(ctx, detail, options)
}

func searchDetail(ctx context.Context, detail *Detail, options SearchOptions) (SearchResult, error) {
	selected, err := selectItems(ctx, detail.Items, options.itemFilter())
	if err != nil {
		return SearchResult{}, err
	}
	result := SearchResult{
		SessionID:      detail.Summary.ID,
		ActiveLeafID:   detail.Summary.ActiveLeafID,
		IncompleteTail: detail.Summary.IncompleteTail,
		Matches:        []SearchMatch{},
	}
	for _, item := range selected {
		if err := ctx.Err(); err != nil {
			return SearchResult{}, err
		}
		excerpt, startClipped, endClipped, found := searchExcerpt(item.Content, options)
		if !found {
			continue
		}
		if len(result.Matches) == options.Limit {
			result.Truncated = true
			break
		}
		result.Matches = append(result.Matches, SearchMatch{
			ItemID:                item.ID,
			Position:              item.Position,
			Turn:                  item.Turn,
			EntryID:               item.EntryID,
			CallEntryID:           item.CallEntryID,
			CallID:                item.CallID,
			Tool:                  item.Tool,
			Field:                 item.Kind,
			Excerpt:               excerpt,
			ExcerptTruncated:      startClipped || endClipped,
			ExcerptStartTruncated: startClipped,
			ExcerptEndTruncated:   endClipped,
			SourceTruncated:       item.SourceTruncated,
			IsError:               item.IsError,
		})
	}
	return result, nil
}

func searchExcerpt(text string, options SearchOptions) (excerpt string, startClipped, endClipped, found bool) {
	haystack, needle := text, options.Query
	if !options.CaseSensitive {
		haystack, needle = strings.ToLower(haystack), strings.ToLower(needle)
	}
	index := strings.Index(haystack, needle)
	if index < 0 {
		return "", false, false, false
	}
	// Lowercasing can change byte lengths, but preserves rune counts.
	start := utf8.RuneCountInString(haystack[:index])
	runes := []rune(text)
	matchLength := utf8.RuneCountInString(needle)
	before := max(0, (options.ExcerptChars-matchLength)/2)
	start = max(0, start-before)
	end := start + min(len(runes)-start, options.ExcerptChars)
	return string(runes[start:end]), start > 0, end < len(runes), true
}
