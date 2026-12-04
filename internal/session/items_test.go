package session

import (
	"reflect"
	"slices"
	"testing"
)

// TestSharedItemsRoundTrip checks identical list, search, and read identities.
func TestSharedItemsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := writePiFixture(t, dir)
	catalog := NewCatalog(NewPiAdapter(dir))
	listed, err := catalog.ListItems(t.Context(), path, ListItemsOptions{Limit: 100, PreviewChars: 1000})
	if err != nil {
		t.Fatal(err)
	}
	searched, err := catalog.Search(t.Context(), path, SearchOptions{Query: "session", Limit: 100, ExcerptChars: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Items) != len(searched.Matches) {
		t.Fatalf("listed %d, searched %d", len(listed.Items), len(searched.Matches))
	}
	for index, preview := range listed.Items {
		match := searched.Matches[index]
		read, readErr := catalog.ReadItem(t.Context(), path, ReadOptions{ItemID: preview.ID, LimitChars: 1000})
		if readErr != nil {
			t.Fatal(readErr)
		}
		if read.ItemID != match.ItemID || read.ItemID != preview.ID || read.Content != preview.Content || read.Content != match.Excerpt || read.EntryID != match.EntryID || read.Position != preview.Position {
			t.Fatalf("inconsistent item: %#v, %#v, %#v", preview, match, read)
		}
	}
}

// TestSharedItemFilters checks list/search agreement and reverse ordering.
func TestSharedItemFilters(t *testing.T) {
	dir := t.TempDir()
	path := writePiFixture(t, dir)
	catalog := NewCatalog(NewPiAdapter(dir))
	for _, filter := range []ItemFilter{
		{},
		{RecentFirst: true},
		{Field: "assistant", FromTurn: 2, ToTurn: 2},
		{Field: "tool-result", Tool: "READ", Turn: 2, RecentFirst: true},
		{Turn: 99},
	} {
		listed, err := catalog.ListItems(t.Context(), path, ListItemsOptions{ItemFilter: filter, Limit: 1, PreviewChars: 3})
		if err != nil {
			t.Fatal(err)
		}
		searched, err := catalog.Search(t.Context(), path, SearchOptions{Query: "session", Limit: 1, ExcerptChars: 3, Field: filter.Field, Tool: filter.Tool, Turn: filter.Turn, FromTurn: filter.FromTurn, ToTurn: filter.ToTurn, RecentFirst: filter.RecentFirst})
		if err != nil {
			t.Fatal(err)
		}
		checkItemFilterAgreement(t, listed, searched)
	}
}

func checkItemFilterAgreement(t *testing.T, listed ItemsResult, searched SearchResult) {
	t.Helper()
	if len(listed.Items) != len(searched.Matches) || listed.Truncated != searched.Truncated {
		t.Fatalf("list %#v, search %#v", listed, searched)
	}
	if len(listed.Items) > 0 && (listed.Items[0].ID != searched.Matches[0].ItemID || !listed.Items[0].ContentTruncated) {
		t.Fatalf("list %#v, search %#v", listed, searched)
	}
}

// TestItemIdentitySurvivesAppend checks immutable IDs and abandoned branches.
func TestItemIdentitySurvivesAppend(t *testing.T) {
	dir := t.TempDir()
	path := writePiFixture(t, dir)
	catalog := NewCatalog(NewPiAdapter(dir))
	before, err := catalog.ListItems(t.Context(), path, ListItemsOptions{Limit: 100, PreviewChars: 100})
	if err != nil {
		t.Fatal(err)
	}
	appendSessionBytes(t, path, []byte("{\"type\":\"message\",\"id\":\"new-user\",\"parentId\":\"info0001\",\"message\":{\"role\":\"user\",\"content\":\"new\"}}\n"))
	after, err := catalog.ListItems(t.Context(), path, ListItemsOptions{Limit: 100, PreviewChars: 100})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before.Items, after.Items[:len(before.Items)]) {
		t.Fatal("appending changed existing items")
	}
	appendSessionBytes(t, path, []byte("{\"type\":\"message\",\"id\":\"branch-user\",\"parentId\":\"asst0001\",\"message\":{\"role\":\"user\",\"content\":\"branch\"}}\n"))
	_, err = catalog.ReadItem(t.Context(), path, ReadOptions{ItemID: before.Items[len(before.Items)-1].ID, LimitChars: 10})
	if err == nil {
		t.Fatal("abandoned item remained readable")
	}
	retained, err := catalog.ReadItem(t.Context(), path, ReadOptions{ItemID: before.Items[0].ID, LimitChars: 100})
	if err != nil || retained.Content != before.Items[0].Content {
		t.Fatalf("retained %#v, %v", retained, err)
	}
}

// TestPendingItemListing does not invent results for incomplete calls.
func TestPendingItemListing(t *testing.T) {
	dir := t.TempDir()
	path := writePiFixture(t, dir)
	appendSessionBytes(t, path, []byte(`{"type":"message","id":"pending-entry","parentId":"info0001","message":{"role":"assistant","content":[{"type":"toolCall","id":"pending-call","name":"bash","arguments":{"command":"pending"}}]}}
`))
	catalog := NewCatalog(NewPiAdapter(dir))
	listed, err := catalog.ListItems(t.Context(), path, ListItemsOptions{ItemFilter: ItemFilter{Tool: "bash"}, Limit: 10, PreviewChars: 100})
	if err != nil || len(listed.Items) != 1 || listed.Items[0].Kind != "tool_arguments" {
		t.Fatalf("listed %#v, %v", listed, err)
	}
	read, err := catalog.ReadItem(t.Context(), path, ReadOptions{ItemID: listed.Items[0].ID, LimitChars: 100})
	if err != nil || read.Content != listed.Items[0].Content {
		t.Fatalf("read %#v, %v", read, err)
	}
	if _, err := catalog.ReadItem(t.Context(), path, ReadOptions{CallID: "pending-call", Field: "result", LimitChars: 100}); err == nil {
		t.Fatal("pending result readable")
	}
}

// TestToolErrorStatusSurvivesRetrieval checks failures across item views.
func TestToolErrorStatusSurvivesRetrieval(t *testing.T) {
	dir := t.TempDir()
	path := writePiFixture(t, dir)
	appendSessionBytes(t, path, []byte(`{"type":"message","id":"failing-call-entry","parentId":"info0001","message":{"role":"assistant","content":[{"type":"toolCall","id":"failing-call","name":"bash","arguments":{"command":"test"}}]}}
{"type":"message","id":"failed-result","parentId":"failing-call-entry","message":{"role":"toolResult","toolCallId":"failing-call","content":"failed","isError":true}}
`))
	catalog := NewCatalog(NewPiAdapter(dir))
	listed, err := catalog.ListItems(t.Context(), path, ListItemsOptions{ItemFilter: ItemFilter{Field: "tool-result", Tool: "bash"}, Limit: 1, PreviewChars: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Items) != 1 || !listed.Items[0].IsError {
		t.Fatalf("listing lost error: %#v", listed)
	}
	searched, err := catalog.Search(t.Context(), path, SearchOptions{Query: "failed", Field: "tool-result", Limit: 1, ExcerptChars: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(searched.Matches) != 1 || !searched.Matches[0].IsError {
		t.Fatalf("search lost error: %#v", searched)
	}
	read, err := catalog.ReadItem(t.Context(), path, ReadOptions{ItemID: listed.Items[0].ID, LimitChars: 1})
	if err != nil || !read.IsError {
		t.Fatalf("read lost error: %#v, %v", read, err)
	}
}

// TestItemResultOrdering checks actual result positions across user turns.
func TestItemResultOrdering(t *testing.T) {
	dir := t.TempDir()
	path := writePiFixture(t, dir)
	appendSessionBytes(t, path, []byte(`{"type":"message","id":"u3","parentId":"info0001","message":{"role":"user","content":"marker"}}
{"type":"message","id":"a4","parentId":"u3","message":{"role":"assistant","content":[{"type":"text","text":"marker"},{"type":"toolCall","id":"c1","name":"bash","arguments":{"command":"marker"}},{"type":"toolCall","id":"c2","name":"bash","arguments":{"command":"marker"}}]}}
{"type":"message","id":"a5","parentId":"a4","message":{"role":"assistant","content":"marker still running"}}
{"type":"message","id":"r2","parentId":"a5","message":{"role":"toolResult","toolCallId":"c2","content":"marker second result"}}
{"type":"message","id":"u4","parentId":"r2","message":{"role":"user","content":"marker next request"}}
{"type":"message","id":"r1","parentId":"u4","message":{"role":"toolResult","toolCallId":"c1","content":"marker first result"}}
`))
	catalog := NewCatalog(NewPiAdapter(dir))
	listed, err := catalog.ListItems(t.Context(), path, ListItemsOptions{ItemFilter: ItemFilter{FromTurn: 3}, Limit: 100, PreviewChars: 100})
	if err != nil {
		t.Fatal(err)
	}
	var refs []string
	seen := map[string]bool{}
	for _, item := range listed.Items {
		if seen[item.ID] {
			t.Fatalf("duplicate ID %s", item.ID)
		}
		seen[item.ID] = true
		refs = append(refs, item.EntryID+":"+item.Kind)
	}
	want := []string{"u3:user", "a4:assistant", "a4:tool_arguments", "a4:tool_arguments", "a5:assistant", "r2:tool_result", "u4:user", "r1:tool_result"}
	if !slices.Equal(refs, want) {
		t.Fatalf("got %v, want %v", refs, want)
	}
	recent, err := catalog.Search(t.Context(), path, SearchOptions{Query: "marker", Limit: 1, ExcerptChars: 100, RecentFirst: true})
	if err != nil || len(recent.Matches) != 1 || recent.Matches[0].EntryID != "r1" || recent.Matches[0].Turn != 3 {
		t.Fatalf("recent %#v, %v", recent, err)
	}
}

// TestPositionBoundsAndSharedEntryPosition checks inclusive position bounds
// across multiple fields sharing one entry position.
func TestPositionBoundsAndSharedEntryPosition(t *testing.T) {
	dir := t.TempDir()
	path := writePiFixture(t, dir)
	appendSessionBytes(t, path, []byte(`{"type":"message","id":"u-pos","parentId":"info0001","message":{"role":"user","content":"posmarker before"}}
{"type":"message","id":"a-shared","parentId":"u-pos","message":{"role":"assistant","content":[{"type":"text","text":"posmarker shared text"},{"type":"toolCall","id":"c-shared-1","name":"bash","arguments":{"command":"posmarker shared 1"}},{"type":"toolCall","id":"c-shared-2","name":"read","arguments":{"path":"posmarker-shared-2"}}]}}
{"type":"message","id":"a-after","parentId":"a-shared","message":{"role":"assistant","content":"posmarker after"}}
`))
	catalog := NewCatalog(NewPiAdapter(dir))
	allShared, err := catalog.ListItems(t.Context(), path, ListItemsOptions{
		ItemFilter:   ItemFilter{FromTurn: 3},
		Limit:        100,
		PreviewChars: 100,
	})
	if err != nil || len(allShared.Items) != 5 {
		t.Fatalf("allShared = %#v, %v", allShared, err)
	}
	sharedPos := allShared.Items[1].Position
	for _, item := range allShared.Items[1:4] {
		if item.EntryID != "a-shared" || item.Position != sharedPos {
			t.Fatalf("expected shared entry at position %d, got %#v", sharedPos, item)
		}
	}

	assertPositionFilterCases(t, catalog, path, sharedPos)
	assertPositionValidationErrors(t, catalog, path)
}

func assertPositionFilterCases(t *testing.T, catalog *Catalog, path string, sharedPos int) {
	t.Helper()

	cases := []struct {
		name   string
		filter ItemFilter
		want   []string
	}{
		{
			name:   "exact shared position",
			filter: ItemFilter{FromPosition: sharedPos, ToPosition: sharedPos},
			want:   []string{"a-shared:assistant", "a-shared:tool_arguments:c-shared-1", "a-shared:tool_arguments:c-shared-2"},
		},
		{
			name:   "exact shared position reversed",
			filter: ItemFilter{FromPosition: sharedPos, ToPosition: sharedPos, RecentFirst: true},
			want:   []string{"a-shared:tool_arguments:c-shared-2", "a-shared:tool_arguments:c-shared-1", "a-shared:assistant"},
		},
		{
			name:   "tail from shared position",
			filter: ItemFilter{FromPosition: sharedPos},
			want:   []string{"a-shared:assistant", "a-shared:tool_arguments:c-shared-1", "a-shared:tool_arguments:c-shared-2", "a-after:assistant"},
		},
		{
			name:   "prefix up to shared position within turn 3",
			filter: ItemFilter{Turn: 3, ToPosition: sharedPos},
			want:   []string{"u-pos:user", "a-shared:assistant", "a-shared:tool_arguments:c-shared-1", "a-shared:tool_arguments:c-shared-2"},
		},
	}

	for _, tc := range cases {
		listed, err := catalog.ListItems(t.Context(), path, ListItemsOptions{
			ItemFilter:   tc.filter,
			Limit:        100,
			PreviewChars: 100,
		})
		if err != nil {
			t.Fatalf("%s ListItems error = %v", tc.name, err)
		}
		searched, err := catalog.Search(t.Context(), path, SearchOptions{
			Query:        "posmarker",
			Limit:        100,
			ExcerptChars: 100,
			Field:        tc.filter.Field,
			Tool:         tc.filter.Tool,
			Turn:         tc.filter.Turn,
			FromTurn:     tc.filter.FromTurn,
			ToTurn:       tc.filter.ToTurn,
			FromPosition: tc.filter.FromPosition,
			ToPosition:   tc.filter.ToPosition,
			RecentFirst:  tc.filter.RecentFirst,
		})
		if err != nil {
			t.Fatalf("%s Search error = %v", tc.name, err)
		}
		gotList := itemRefs(listed.Items)
		gotSearch := matchRefs(searched.Matches)
		if !slices.Equal(gotList, tc.want) || !slices.Equal(gotSearch, tc.want) {
			t.Fatalf("%s list=%v search=%v, want %v", tc.name, gotList, gotSearch, tc.want)
		}
	}
}

func assertPositionValidationErrors(t *testing.T, catalog *Catalog, path string) {
	t.Helper()

	for _, filter := range []ItemFilter{
		{FromPosition: -1},
		{ToPosition: -1},
		{FromPosition: 5, ToPosition: 3},
	} {
		if _, err := catalog.ListItems(t.Context(), path, ListItemsOptions{
			ItemFilter:   filter,
			Limit:        10,
			PreviewChars: 100,
		}); err == nil {
			t.Fatalf("ListItems(%#v) expected error", filter)
		}
		if _, err := catalog.Search(t.Context(), path, SearchOptions{
			Query:        "posmarker",
			Limit:        10,
			ExcerptChars: 100,
			FromPosition: filter.FromPosition,
			ToPosition:   filter.ToPosition,
		}); err == nil {
			t.Fatalf("Search(%#v) expected error", filter)
		}
	}
}

func itemRef(entryID, kind, callID string) string {
	if callID != "" {
		return entryID + ":" + kind + ":" + callID
	}
	return entryID + ":" + kind
}

func itemRefs(items []ItemPreview) []string {
	refs := make([]string, 0, len(items))
	for _, item := range items {
		refs = append(refs, itemRef(item.EntryID, item.Kind, item.CallID))
	}
	return refs
}

func matchRefs(matches []SearchMatch) []string {
	refs := make([]string, 0, len(matches))
	for _, match := range matches {
		refs = append(refs, itemRef(match.EntryID, match.Field, match.CallID))
	}
	return refs
}
