package session

import (
	"context"
	"errors"
	"testing"
)

// TestReadItem checks exact references and active-branch character ranges.
func TestReadItem(t *testing.T) {
	dir := t.TempDir()
	path := writePiFixture(t, dir)
	catalog := NewCatalog(NewPiAdapter(dir))
	for _, test := range []struct {
		name           string
		options        ReadOptions
		content, field string
		more           bool
	}{
		{name: "user", options: ReadOptions{EntryID: "user0001", LimitChars: 4}, content: "Find", field: "user", more: true},
		{name: "assistant", options: ReadOptions{EntryID: "asst0003", OffsetChars: 4, LimitChars: 7}, content: "session", field: "assistant", more: true},
		{name: "arguments", options: ReadOptions{CallID: "read-call", Field: "arguments", LimitChars: 100}, content: `{"path":"session.jsonl"}`, field: "tool_arguments"},
		{name: "result", options: ReadOptions{CallID: "read-call", Field: "result", OffsetChars: 8, LimitChars: 100}, content: "evidence", field: "tool_result"},
		{name: "end", options: ReadOptions{CallID: "read-call", Field: "result", OffsetChars: 16, LimitChars: 1}, content: "", field: "tool_result"},
	} {
		t.Run(test.name, func(t *testing.T) {
			item, err := catalog.ReadItem(t.Context(), path, test.options)
			if err != nil {
				t.Fatal(err)
			}
			if item.Content != test.content || item.Field != test.field || item.HasMore != test.more {
				t.Fatalf("item = %#v", item)
			}
			checkReadMetadata(t, item)
		})
	}
}

func checkReadMetadata(t *testing.T, item ItemRead) {
	t.Helper()
	if item.SessionID == "" || item.SourceSHA256 == "" || item.ActiveLeafID != "info0001" || item.NextOffsetChars != item.OffsetChars+item.ReturnedChars {
		t.Fatalf("metadata = %#v", item)
	}
	if item.Field == "tool_result" && item.ResultEntryID != "tool0001" {
		t.Fatalf("result entry = %q", item.ResultEntryID)
	}
}

// TestReadItemErrors checks unavailable items and invalid selectors.
func TestReadItemErrors(t *testing.T) {
	dir := t.TempDir()
	path := writePiFixture(t, dir)
	catalog := NewCatalog(NewPiAdapter(dir))
	for _, options := range []ReadOptions{
		{},
		{EntryID: "user0001", CallID: "read-call", LimitChars: 1},
		{EntryID: "user0001", Field: "result", LimitChars: 1},
		{CallID: "read-call", LimitChars: 1},
		{EntryID: "user0001", LimitChars: 1, OffsetChars: -1},
		{EntryID: "user0001", LimitChars: 1, OffsetChars: 1000},
		{EntryID: "olduser1", LimitChars: 1},
		{CallID: "old-call", Field: "result", LimitChars: 1},
		{EntryID: "user", LimitChars: 1},
		{EntryID: "tool0001", LimitChars: 1},
	} {
		if _, err := catalog.ReadItem(t.Context(), path, options); err == nil {
			t.Fatalf("accepted %#v", options)
		}
	}
	_, err := findReadItem(t.Context(), &Detail{Items: []Item{{CallID: "pending", Kind: "tool_arguments"}}}, ReadOptions{CallID: "pending", Field: "result"})
	if err == nil {
		t.Fatal("missing result reported as empty successful result")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = catalog.ReadItem(ctx, path, ReadOptions{EntryID: "user0001", LimitChars: 1})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v", err)
	}
}

// TestReadUnicodeAndTruncation checks source flags and Unicode-safe paging.
func TestReadUnicodeAndTruncation(t *testing.T) {
	dir := t.TempDir()
	path := writePiFixture(t, dir)
	appendSessionBytes(t, path, []byte("{\"type\":\"message\",\"id\":\"unicode\",\"parentId\":\"info0001\",\"message\":{\"role\":\"user\",\"content\":\"a界😀z\"}}\n"))
	item, err := NewCatalog(NewPiAdapter(dir)).ReadItem(t.Context(), path, ReadOptions{EntryID: "unicode", OffsetChars: 1, LimitChars: 2})
	if err != nil || item.Content != "界😀" || item.TotalChars != 4 || item.NextOffsetChars != 3 || !item.HasMore {
		t.Fatalf("item = %#v, %v", item, err)
	}
	item, err = findReadItem(t.Context(), &Detail{Items: []Item{{CallID: "call", EntryID: "result", Kind: "tool_result", Content: "partial", SourceTruncated: true}}}, ReadOptions{CallID: "call", Field: "result"})
	if err != nil || !item.SourceTruncated {
		t.Fatalf("item = %#v, %v", item, err)
	}
}
