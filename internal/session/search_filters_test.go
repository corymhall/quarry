package session

import (
	"reflect"
	"testing"
)

// TestSearchFilters checks combined filters before matching and limits.
func TestSearchFilters(t *testing.T) {
	dir := t.TempDir()
	path := writePiFixture(t, dir)
	catalog := NewCatalog(NewPiAdapter(dir))
	for _, test := range []struct {
		name           string
		field          string
		tool           string
		turn, from, to int
		want           []string
	}{
		{name: "user", field: "user", want: []string{"user0001:user", "user0002:user"}},
		{name: "assistant", field: "assistant", want: []string{"asst0001:assistant", "asst0003:assistant"}},
		{name: "arguments", field: "tool-arguments", want: []string{"asst0002:tool_arguments"}},
		{name: "result", field: "tool_result", want: []string{"tool0001:tool_result"}},
		{name: "tool", tool: "READ", want: []string{"asst0002:tool_arguments", "tool0001:tool_result"}},
		{name: "combined", tool: "read", field: "tool-result", from: 2, to: 2, want: []string{"tool0001:tool_result"}},
		{name: "first turn", field: "assistant", turn: 1, want: []string{"asst0001:assistant"}},
		{name: "lower bound", field: "user", from: 2, want: []string{"user0002:user"}},
		{name: "upper bound", field: "user", to: 1, want: []string{"user0001:user"}},
		{name: "outside", turn: 99},
		{name: "outside range", from: 99},
		{name: "unknown tool", tool: "missing"},
		{name: "disjoint filters", tool: "read", field: "user"},
	} {
		t.Run(test.name, func(t *testing.T) {
			options := SearchOptions{Query: "session", Limit: 20, ExcerptChars: 80, Field: test.field, Tool: test.tool, Turn: test.turn, FromTurn: test.from, ToTurn: test.to}
			result, err := catalog.Search(t.Context(), path, options)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, match := range result.Matches {
				got = append(got, match.EntryID+":"+match.Field)
			}
			if !reflect.DeepEqual(got, test.want) || result.Truncated {
				t.Fatalf("got %v (truncated %v), want %v", got, result.Truncated, test.want)
			}
		})
	}
}

// TestSearchRecentFirst checks latest evidence within a long user turn.
func TestSearchRecentFirst(t *testing.T) {
	dir := t.TempDir()
	path := writePiFixture(t, dir)
	catalog := NewCatalog(NewPiAdapter(dir))
	options := SearchOptions{Query: "session", Limit: 20, ExcerptChars: 80, RecentFirst: true}
	result, err := catalog.Search(t.Context(), path, options)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, match := range result.Matches {
		got = append(got, match.EntryID+":"+match.Field)
	}
	want := []string{"asst0003:assistant", "tool0001:tool_result", "asst0002:tool_arguments", "user0002:user", "asst0001:assistant", "user0001:user"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	options.Limit = 1
	result, err = catalog.Search(t.Context(), path, options)
	if err != nil || !result.Truncated || len(result.Matches) != 1 || result.Matches[0].EntryID != "asst0003" {
		t.Fatalf("result = %#v, %v", result, err)
	}
	options.Field, options.Tool = "tool-result", "read"
	result, err = catalog.Search(t.Context(), path, options)
	if err != nil || result.Truncated || len(result.Matches) != 1 || result.Matches[0].CallID != "read-call" {
		t.Fatalf("result = %#v, %v", result, err)
	}
}

// TestSearchFilterValidation checks library callers as well as CLI callers.
func TestSearchFilterValidation(t *testing.T) {
	for _, options := range []SearchOptions{
		{Field: "thinking"},
		{Turn: -1},
		{FromTurn: -1},
		{ToTurn: -1},
		{Turn: 1, FromTurn: 1},
		{Turn: 1, ToTurn: 2},
		{FromTurn: 3, ToTurn: 2},
	} {
		options.Query, options.Limit, options.ExcerptChars = "x", 1, 80
		if err := options.Validate(); err == nil {
			t.Fatalf("accepted %#v", options)
		}
	}
}
