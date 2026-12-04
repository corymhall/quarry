package session

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// Item is one normalized readable field. Position is its source branch-entry
// position; fields in the same entry retain deterministic content order.
// IDs depend on source identity, not the current turn number or file digest.
type Item struct {
	ID              string `json:"item_id"`
	Turn            int    `json:"turn"`
	Kind            string `json:"kind"`
	Content         string `json:"content"`
	Position        int    `json:"position"`
	EntryID         string `json:"entry_id"`
	CallID          string `json:"call_id,omitempty"`
	CallEntryID     string `json:"call_entry_id,omitempty"`
	Tool            string `json:"tool,omitempty"`
	SourceTruncated bool   `json:"source_truncated,omitempty"`
	IsError         bool   `json:"is_error,omitempty"`
}

// ItemFilter applies the same scope and ordering to listing and searching.
// Zero turn and position bounds are unrestricted. RecentFirst reverses branch
// item order.
type ItemFilter struct {
	Field        string
	Tool         string
	Turn         int
	FromTurn     int
	ToTurn       int
	FromPosition int
	ToPosition   int
	RecentFirst  bool
}

// Validate checks field names and inclusive turn and position bounds.
func (filter ItemFilter) Validate() error {
	switch {
	case filter.Turn < 0 || filter.FromTurn < 0 || filter.ToTurn < 0:
		return errors.New("turn numbers must not be negative")
	case filter.Turn != 0 && (filter.FromTurn != 0 || filter.ToTurn != 0):
		return errors.New("turn cannot be combined with from-turn or to-turn")
	case filter.ToTurn != 0 && filter.FromTurn > filter.ToTurn:
		return errors.New("from-turn must not exceed to-turn")
	case filter.FromPosition < 0 || filter.ToPosition < 0:
		return errors.New("position bounds must not be negative")
	case filter.ToPosition != 0 && filter.FromPosition > filter.ToPosition:
		return errors.New("from-position must not exceed to-position")
	}
	switch strings.ReplaceAll(filter.Field, "-", "_") {
	case "", "all", "user", "assistant", "tool_arguments", "tool_result":
		return nil
	default:
		return fmt.Errorf("unknown item field %q; use user, assistant, tool-arguments, or tool-result", filter.Field)
	}
}

func (filter ItemFilter) includes(item Item) bool {
	field := strings.ReplaceAll(filter.Field, "-", "_")
	return (filter.Turn == 0 || item.Turn == filter.Turn) &&
		(filter.FromTurn == 0 || item.Turn >= filter.FromTurn) &&
		(filter.ToTurn == 0 || item.Turn <= filter.ToTurn) &&
		(filter.FromPosition == 0 || item.Position >= filter.FromPosition) &&
		(filter.ToPosition == 0 || item.Position <= filter.ToPosition) &&
		(field == "" || field == "all" || field == item.Kind) &&
		(filter.Tool == "" || (item.Tool != "" && strings.EqualFold(filter.Tool, item.Tool)))
}

func selectItems(ctx context.Context, items []Item, filter ItemFilter) ([]Item, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	selected := make([]Item, 0)
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if filter.includes(item) {
			selected = append(selected, item)
		}
	}
	if filter.RecentFirst {
		slices.Reverse(selected)
	}
	return selected, nil
}

// ListItemsOptions controls filtered item listing with bounded previews.
type ListItemsOptions struct {
	ItemFilter
	Limit        int
	PreviewChars int
}

// Validate checks listing limits and the shared item filters.
func (options ListItemsOptions) Validate() error {
	if options.Limit < 1 || options.PreviewChars < 1 {
		return errors.New("item limits must be greater than zero")
	}
	return options.ItemFilter.Validate()
}

// ItemPreview carries a stable reference and a bounded prefix of item content.
type ItemPreview struct {
	Item
	TotalChars       int  `json:"total_chars"`
	ContentTruncated bool `json:"content_truncated"`
}

// ItemsResult contains ordered previews, source metadata, and omission status.
type ItemsResult struct {
	SessionID      string        `json:"session_id"`
	ActiveLeafID   string        `json:"active_leaf_id"`
	Items          []ItemPreview `json:"items"`
	Truncated      bool          `json:"truncated"`
	IncompleteTail bool          `json:"incomplete_tail,omitempty"`
}

// ListItems lists independently readable evidence without loading a whole turn
// into the response. Every returned item ID can be passed to ReadItem.
func (catalog *Catalog) ListItems(ctx context.Context, reference string, options ListItemsOptions) (ItemsResult, error) {
	if err := options.Validate(); err != nil {
		return ItemsResult{}, err
	}
	detail, err := catalog.Get(ctx, reference)
	if err != nil {
		return ItemsResult{}, err
	}
	selected, err := selectItems(ctx, detail.Items, options.ItemFilter)
	if err != nil {
		return ItemsResult{}, err
	}
	result := ItemsResult{
		SessionID:      detail.Summary.ID,
		ActiveLeafID:   detail.Summary.ActiveLeafID,
		IncompleteTail: detail.Summary.IncompleteTail,
		Items:          []ItemPreview{},
		Truncated:      len(selected) > options.Limit,
	}
	for _, item := range selected[:min(len(selected), options.Limit)] {
		total := utf8.RuneCountInString(item.Content)
		if total > options.PreviewChars {
			item.Content = string([]rune(item.Content)[:options.PreviewChars])
		}
		result.Items = append(result.Items, ItemPreview{Item: item, TotalChars: total, ContentTruncated: total > options.PreviewChars})
	}
	return result, nil
}
