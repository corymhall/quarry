package session

import (
	"context"
	"errors"
	"fmt"
)

// ReadOptions selects a shared item by ID or a legacy entry/call selector.
// OffsetChars and LimitChars count Unicode code points, not bytes.
type ReadOptions struct {
	ItemID      string
	EntryID     string
	CallID      string
	Field       string
	OffsetChars int
	LimitChars  int
}

// Validate checks exact-item selection and character range constraints.
func (options ReadOptions) Validate() error {
	selectors := 0
	for _, id := range []string{options.ItemID, options.EntryID, options.CallID} {
		if id != "" {
			selectors++
		}
	}
	if selectors != 1 {
		return errors.New("specify exactly one of item, entry, or call")
	}
	if options.OffsetChars < 0 || options.LimitChars < 1 {
		return errors.New("offset-chars must be nonnegative and limit-chars must be positive")
	}
	if options.ItemID != "" {
		if options.Field != "" {
			return errors.New("item reads do not accept a field; the item ID identifies the field")
		}
		return nil
	}
	if options.EntryID != "" {
		if options.Field != "" && options.Field != "text" {
			return errors.New("entry reads support only field text; use --call for tool fields")
		}
	} else if options.Field != "arguments" && options.Field != "result" {
		return errors.New("call reads require field arguments or result")
	}
	return nil
}

// ItemRead contains a bounded normalized field with source and range metadata.
// NextOffsetChars is the first character not returned; HasMore enables paging.
type ItemRead struct {
	ItemID            string `json:"item_id"`
	Position          int    `json:"position"`
	CallEntryID       string `json:"call_entry_id,omitempty"`
	SessionID         string `json:"session_id"`
	ActiveLeafID      string `json:"active_leaf_id"`
	SourceSHA256      string `json:"source_sha256"`
	Turn              int    `json:"turn"`
	EntryID           string `json:"entry_id"`
	CallID            string `json:"call_id,omitempty"`
	ResultEntryID     string `json:"result_entry_id,omitempty"`
	Field             string `json:"field"`
	Tool              string `json:"tool,omitempty"`
	Content           string `json:"content"`
	OffsetChars       int    `json:"offset_chars"`
	ReturnedChars     int    `json:"returned_chars"`
	NextOffsetChars   int    `json:"next_offset_chars"`
	TotalChars        int    `json:"total_chars"`
	HasMore           bool   `json:"has_more"`
	SourceTruncated   bool   `json:"source_truncated,omitempty"`
	IsError           bool   `json:"is_error,omitempty"`
	ResponseTruncated bool   `json:"response_truncated"`
	IncompleteTail    bool   `json:"incomplete_tail,omitempty"`
}

// ReadItem resolves an exact ID on the active branch and reads its text range.
func (catalog *Catalog) ReadItem(ctx context.Context, reference string, options ReadOptions) (ItemRead, error) {
	if err := options.Validate(); err != nil {
		return ItemRead{}, err
	}
	detail, err := catalog.Get(ctx, reference)
	if err != nil {
		return ItemRead{}, err
	}
	item, err := findReadItem(ctx, detail, options)
	if err != nil {
		return ItemRead{}, err
	}
	item.SessionID, item.ActiveLeafID = detail.Summary.ID, detail.Summary.ActiveLeafID
	item.SourceSHA256, item.IncompleteTail = detail.Summary.SHA256, detail.Summary.IncompleteTail
	runes := []rune(item.Content)
	if options.OffsetChars > len(runes) {
		return ItemRead{}, fmt.Errorf("offset %d exceeds field length %d", options.OffsetChars, len(runes))
	}
	end := options.OffsetChars + min(options.LimitChars, len(runes)-options.OffsetChars)
	item.Content = string(runes[options.OffsetChars:end])
	item.OffsetChars, item.ReturnedChars = options.OffsetChars, end-options.OffsetChars
	item.NextOffsetChars, item.TotalChars = end, len(runes)
	item.HasMore = end < len(runes)
	return item, nil
}

func findReadItem(ctx context.Context, detail *Detail, options ReadOptions) (ItemRead, error) {
	callExists := false
	for _, item := range detail.Items {
		if err := ctx.Err(); err != nil {
			return ItemRead{}, err
		}
		if options.CallID != "" && item.CallID == options.CallID {
			callExists = true
		}
		if !options.matches(item) {
			continue
		}
		result := ItemRead{
			ItemID:          item.ID,
			Position:        item.Position,
			Turn:            item.Turn,
			EntryID:         item.EntryID,
			CallEntryID:     item.CallEntryID,
			CallID:          item.CallID,
			Tool:            item.Tool,
			Field:           item.Kind,
			Content:         item.Content,
			SourceTruncated: item.SourceTruncated,
			IsError:         item.IsError,
		}
		if item.Kind == "tool_result" {
			result.ResultEntryID = item.EntryID
		}
		return result, nil
	}
	if callExists && options.Field == "result" {
		return ItemRead{}, errors.New("tool result is not available in this session snapshot; retry after the call completes")
	}
	return ItemRead{}, errors.New("item not found as a readable field on the active branch; IDs must match exactly")
}

func (options ReadOptions) matches(item Item) bool {
	if options.ItemID != "" {
		return options.ItemID == item.ID
	}
	if options.EntryID != "" {
		return options.EntryID == item.EntryID && (item.Kind == "user" || item.Kind == "assistant")
	}
	return options.CallID == item.CallID && item.Kind == "tool_"+options.Field
}
