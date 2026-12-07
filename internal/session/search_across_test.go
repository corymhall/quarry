package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// TestSearchAcrossScopeAndEvidence checks limits, order, and item references.
//
//nolint:gocognit // Assertions cover one search and its filtered variants.
func TestSearchAcrossScopeAndEvidence(t *testing.T) {
	main, nested, external := scopeRepositories(t)
	corpus := t.TempDir()
	for id, cwd := range map[string]string{"a": main, "b": nested, "c": external} {
		writeScopedFixture(t, corpus, id, cwd)
	}
	catalog := NewCatalog(NewPiAdapter(corpus))
	options := SearchOptions{Query: "session", Field: "assistant", Limit: 20, ExcerptChars: 100}
	result, err := catalog.SearchAcross(t.Context(), ListFilter{Repository: main, Model: "gpt-test", Tool: "read"}, options)
	if err != nil {
		t.Fatal(err)
	}
	if result.Scope.SessionsSearched != 3 || len(result.Matches) != 6 || result.Truncated || len(result.Scope.SkippedFiles) != 0 {
		t.Fatalf("result = %#v", result)
	}
	for _, match := range result.Matches {
		if match.SessionID == "" || match.CWD == "" || match.LastActivityAt.IsZero() || match.ActiveLeafID == "" {
			t.Fatalf("missing provenance: %#v", match)
		}
		detail, err := catalog.Get(t.Context(), match.SessionID)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, item := range detail.Items {
			if item.ID == match.ItemID {
				found = true
			}
		}
		if !found {
			t.Fatalf("unknown item %s", match.ItemID)
		}
	}
	options.Limit = 1
	limited, err := catalog.SearchAcross(t.Context(), ListFilter{Repository: main, Limit: 1}, options)
	if err != nil {
		t.Fatal(err)
	}
	if len(limited.Matches) != 1 || !limited.Truncated || limited.Scope.SessionsSearched != 3 || limited.Matches[0].SessionID != "a" {
		t.Fatalf("limited = %#v", limited)
	}
	options.RecentFirst = true
	reversed, err := catalog.SearchAcross(t.Context(), ListFilter{Repository: main}, options)
	if err != nil {
		t.Fatal(err)
	}
	if reversed.Matches[0].Position <= limited.Matches[0].Position {
		t.Fatal("recent-first did not reverse local item order")
	}
	since := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	empty, err := catalog.SearchAcross(t.Context(), ListFilter{Since: &since}, options)
	if err != nil || len(empty.Matches) != 0 || empty.Scope.SessionsSearched != 0 {
		t.Fatalf("time filter = %#v, %v", empty, err)
	}
}

// TestSearchAcrossReportsSkippedFiles checks partial failure reporting.
func TestSearchAcrossReportsSkippedFiles(t *testing.T) {
	main, _, _ := scopeRepositories(t)
	corpus := t.TempDir()
	writeScopedFixture(t, corpus, "valid", main)
	writeScopedFixture(t, corpus, "missing", filepath.Join(t.TempDir(), "toolkit-removed-worktree"))
	writeScopedFixture(t, corpus, "unrelated-missing", filepath.Join(t.TempDir(), "other-repo"))
	writeScopedFixture(t, corpus, "non-repository", t.TempDir())
	if err := os.WriteFile(filepath.Join(corpus, "corrupt.jsonl"), []byte("invalid\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	catalog := NewCatalog(NewPiAdapter(corpus))
	result, err := catalog.SearchAcross(t.Context(), ListFilter{Repository: main}, SearchOptions{Query: "session", Limit: 20, ExcerptChars: 100})
	if err != nil {
		t.Fatal(err)
	}
	if result.Scope.SessionsSearched != 1 || len(result.Scope.SkippedFiles) != 3 || len(result.Matches) == 0 {
		t.Fatalf("result = %#v", result)
	}
	if result.Scope.UnresolvedRepository != 1 || result.Scope.ExcludedNonRepository != 1 || result.Scope.UnreadableFiles != 1 {
		t.Fatalf("coverage = %#v", result.Scope)
	}
	if _, err := catalog.Get(t.Context(), result.Matches[0].FilePath); err != nil {
		t.Fatalf("direct match reference is not readable: %v", err)
	}
	for _, skipped := range result.Scope.SkippedFiles {
		if skipped.Path == "" || skipped.Reason == "" {
			t.Fatalf("skipped = %#v", skipped)
		}
	}
}

// TestSearchAcrossCancellationAndInvalidRepository checks fatal scope errors.
func TestSearchAcrossCancellationAndInvalidRepository(t *testing.T) {
	catalog := NewCatalog(NewPiAdapter(t.TempDir()))
	options := SearchOptions{Query: "session", Limit: 20, ExcerptChars: 100}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := catalog.SearchAcross(ctx, ListFilter{}, options); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation = %v", err)
	}
	if _, err := catalog.SearchAcross(t.Context(), ListFilter{Repository: filepath.Join(t.TempDir(), "missing")}, options); err == nil {
		t.Fatal("missing repository accepted")
	}
	if _, err := gitCommonDir(ctx, t.TempDir()); !errors.Is(err, context.Canceled) {
		t.Fatalf("Git cancellation = %v", err)
	}
}

// TestSearchAcrossActivityOrder checks global order before the match limit.
func TestSearchAcrossActivityOrder(t *testing.T) {
	corpus := t.TempDir()
	for _, fixture := range []struct{ id, date, text string }{
		{"a-old", "2024-01-01", "needle"},
		{"y-new", "2025-01-01", "needle"},
		{"z-new", "2025-01-01", "needle"},
		{"unmatched", "2026-01-01", "unrelated"},
	} {
		data := fmt.Sprintf(`{"type":"session","version":3,"id":%q,"timestamp":"%sT00:00:00Z","cwd":"/work/test"}
{"type":"message","id":"user","parentId":null,"message":{"role":"user","content":%q}}
`, fixture.id, fixture.date, fixture.text)
		if err := os.WriteFile(filepath.Join(corpus, fixture.id+".jsonl"), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	catalog := NewCatalog(NewPiAdapter(corpus))
	for _, recentFirst := range []bool{false, true} {
		options := SearchOptions{Query: "needle", Limit: 2, ExcerptChars: 100, RecentFirst: recentFirst}
		result, err := catalog.SearchAcross(t.Context(), ListFilter{Limit: 1}, options)
		if err != nil {
			t.Fatal(err)
		}
		ids := []string{}
		for _, match := range result.Matches {
			ids = append(ids, match.SessionID)
		}
		if !slices.Equal(ids, []string{"y-new", "z-new"}) || !result.Truncated || result.Scope.SessionsSearched != 4 {
			t.Fatalf("recent-first=%v: IDs=%v, scope=%#v, truncated=%v", recentFirst, ids, result.Scope, result.Truncated)
		}
	}
}

// TestSearchAcrossMaxPerSession checks per-session caps, truncation, and
// validation.
func TestSearchAcrossMaxPerSession(t *testing.T) {
	corpus := t.TempDir()
	writeMaxPerSessionFixtures(t, corpus)
	catalog := NewCatalog(NewPiAdapter(corpus))

	capped, err := catalog.SearchAcross(t.Context(), ListFilter{}, SearchOptions{
		Query:         "needle",
		Limit:         4,
		MaxPerSession: 2,
		ExcerptChars:  100,
	})
	if err != nil {
		t.Fatalf("SearchAcross(capped) error = %v", err)
	}
	gotIDs := make([]string, 0, len(capped.Matches))
	for _, match := range capped.Matches {
		gotIDs = append(gotIDs, match.SessionID)
	}
	if !slices.Equal(gotIDs, []string{"new-noisy", "new-noisy", "old-exact", "old-exact"}) || !capped.Truncated {
		t.Fatalf("capped = %v, truncated=%v", gotIDs, capped.Truncated)
	}

	exactCap, err := catalog.SearchAcross(t.Context(), ListFilter{}, SearchOptions{
		Query:         "onlyold",
		Limit:         10,
		MaxPerSession: 2,
		ExcerptChars:  100,
	})
	if err != nil {
		t.Fatalf("SearchAcross(exactCap) error = %v", err)
	}
	if len(exactCap.Matches) != 2 || exactCap.Truncated {
		t.Fatalf("exactCap len=%d truncated=%v, want len=2 truncated=false", len(exactCap.Matches), exactCap.Truncated)
	}

	unlimited, err := catalog.SearchAcross(t.Context(), ListFilter{}, SearchOptions{
		Query:        "needle",
		Limit:        10,
		ExcerptChars: 100,
	})
	if err != nil {
		t.Fatalf("SearchAcross(unlimited) error = %v", err)
	}
	if len(unlimited.Matches) != 6 || unlimited.Truncated {
		t.Fatalf("unlimited len=%d truncated=%v, want len=6 truncated=false", len(unlimited.Matches), unlimited.Truncated)
	}

	if _, err := catalog.SearchAcross(t.Context(), ListFilter{}, SearchOptions{
		Query:         "needle",
		Limit:         10,
		MaxPerSession: -1,
		ExcerptChars:  100,
	}); err == nil {
		t.Fatal("expected negative MaxPerSession error")
	}
	if _, err := catalog.Search(t.Context(), "old-exact", SearchOptions{
		Query:         "needle",
		Limit:         10,
		MaxPerSession: 2,
		ExcerptChars:  100,
	}); err == nil {
		t.Fatal("expected single-session MaxPerSession error")
	}
}

func writeMaxPerSessionFixtures(t *testing.T, corpus string) {
	t.Helper()

	noisy := `{"type":"session","version":3,"id":"new-noisy","timestamp":"2026-02-01T00:00:00Z","cwd":"/work/test"}
{"type":"message","id":"n1","parentId":null,"message":{"role":"user","content":"needle 1"}}
{"type":"message","id":"n2","parentId":"n1","message":{"role":"assistant","content":[{"type":"text","text":"needle 2"}]}}
{"type":"message","id":"n3","parentId":"n2","message":{"role":"user","content":"needle 3"}}
{"type":"message","id":"n4","parentId":"n3","message":{"role":"assistant","content":[{"type":"text","text":"needle 4"}]}}
`
	old := `{"type":"session","version":3,"id":"old-exact","timestamp":"2026-01-01T00:00:00Z","cwd":"/work/test"}
{"type":"message","id":"o1","parentId":null,"message":{"role":"user","content":"needle onlyold 1"}}
{"type":"message","id":"o2","parentId":"o1","message":{"role":"assistant","content":[{"type":"text","text":"needle onlyold 2"}]}}
`
	for name, body := range map[string]string{"new-noisy.jsonl": noisy, "old-exact.jsonl": old} {
		if err := os.WriteFile(filepath.Join(corpus, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
