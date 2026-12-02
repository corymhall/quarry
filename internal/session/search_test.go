package session

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

// TestCatalogSearch checks fields, references, ordering, and branch scope.
func TestCatalogSearch(t *testing.T) {
	dir := t.TempDir()
	path := writePiFixture(t, dir)
	catalog := NewCatalog(NewPiAdapter(dir))
	options := SearchOptions{Query: "SESSION", Limit: 20, ExcerptChars: 240}
	result, err := catalog.Search(t.Context(), path, options)
	if err != nil {
		t.Fatal(err)
	}
	var fields []string
	for _, match := range result.Matches {
		fields = append(fields, match.Field)
		if match.EntryID == "" || match.Turn == 0 {
			t.Fatalf("missing reference: %#v", match)
		}
	}
	want := []string{"user", "assistant", "user", "tool_arguments", "tool_result", "assistant"}
	if !reflect.DeepEqual(fields, want) || result.Truncated || result.ActiveLeafID != "info0001" {
		t.Fatalf("result = %#v", result)
	}
	if result.Matches[4].CallID != "read-call" {
		t.Fatalf("missing call ID: %#v", result)
	}
	options.Query = "abandoned"
	result, err = catalog.Search(t.Context(), "11111111", options)
	if err != nil || len(result.Matches) != 0 {
		t.Fatalf("abandoned result = %#v, %v", result, err)
	}
	options.Query, options.CaseSensitive = "SESSION", true
	result, err = catalog.Search(t.Context(), path, options)
	if err != nil || len(result.Matches) != 0 {
		t.Fatalf("case-sensitive result = %#v, %v", result, err)
	}
}

// TestSearchLimits checks omitted fields, exact limits, and clipped evidence.
func TestSearchLimits(t *testing.T) {
	detail := &Detail{Items: []Item{{Turn: 1, Kind: "user", Content: "hit hit"}, {Turn: 1, Kind: "tool_result", Content: "hit", SourceTruncated: true}}}
	options := SearchOptions{Query: "hit", Limit: 1, ExcerptChars: 3}
	result, err := searchDetail(t.Context(), detail, options)
	if err != nil || !result.Truncated || len(result.Matches) != 1 || !result.Matches[0].ExcerptTruncated {
		t.Fatalf("result = %#v, %v", result, err)
	}
	options.Limit = 2
	result, err = searchDetail(t.Context(), detail, options)
	if err != nil || result.Truncated || len(result.Matches) != 2 || !result.Matches[1].SourceTruncated {
		t.Fatalf("result = %#v, %v", result, err)
	}
}

// TestSearchExcerpt checks literal matching and Unicode-safe excerpt offsets.
func TestSearchExcerpt(t *testing.T) {
	for _, test := range []struct {
		text, query, want        string
		limit                    int
		startClipped, endClipped bool
	}{
		{"İİ前面ERROR後面", "error", "ERROR", 5, true, true},
		{"before [a.*] after", "[a.*]", "[a.*]", 5, true, true},
		{strings.Repeat("x", 500) + "needle", "needle", "needle", 6, true, false},
		{"你好世界", "好世", "好世", 2, true, true},
		{"needle", "needle", "needle", 6, false, false},
		{"needle after", "needle", "needle", 6, false, true},
	} {
		excerpt, startClipped, endClipped, found := searchExcerpt(test.text, SearchOptions{Query: test.query, ExcerptChars: test.limit})
		if startClipped != test.startClipped || endClipped != test.endClipped {
			t.Fatalf("boundaries = %v/%v, want %v/%v", startClipped, endClipped, test.startClipped, test.endClipped)
		}
		if !found || excerpt != test.want || !utf8.ValidString(excerpt) {
			t.Fatalf("excerpt = %q, found %v; want %q", excerpt, found, test.want)
		}
	}
}

// TestSearchErrors checks validation, lookup errors, and cancellation.
func TestSearchErrors(t *testing.T) {
	catalog := NewCatalog(NewPiAdapter(t.TempDir()))
	for _, options := range []SearchOptions{{}, {Query: "x", Limit: 0, ExcerptChars: 1}, {Query: "x", Limit: 1, ExcerptChars: 0}, {Query: "x", Limit: 1, ExcerptChars: 1}} {
		if _, err := catalog.Search(t.Context(), "missing", options); err == nil {
			t.Fatal("expected error")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := searchDetail(ctx, &Detail{Items: []Item{{}}}, SearchOptions{Query: "x", Limit: 1, ExcerptChars: 1})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v", err)
	}
}
