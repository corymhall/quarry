// Package evals_test provides deterministic retrieval and latency baselines
// against Quarry's public fixture corpus and optional frozen local corpora.
package evals_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/corymhall/quarry/internal/cli"
	"github.com/corymhall/quarry/internal/session"
)

const (
	localCorpusEnv = "QUARRY_EVAL_CORPUS"
	localRepoEnv   = "QUARRY_EVAL_REPO"
)

func publicCatalog() *session.Catalog {
	return session.NewCatalog(session.NewPiAdapter(filepath.Join("public", "corpus", "pi")))
}

func localCatalog(corpusDir string) *session.Catalog {
	return session.NewCatalog(
		session.NewPiAdapter(filepath.Join(corpusDir, "pi")),
		session.NewCodexAdapter(filepath.Join(corpusDir, "codex")),
		session.NewOpenCodeAdapter(filepath.Join(corpusDir, "opencode", "opencode.db")),
		session.NewAgyAdapter(filepath.Join(corpusDir, "agy")),
	)
}

// TestPublicCorpusBaseline verifies the public synthetic corpus loads cleanly
// and asserts uncapped starvation vs. per-session capped retrieval.
func TestPublicCorpusBaseline(t *testing.T) {
	t.Parallel()

	catalog := publicCatalog()
	summaries, err := catalog.List(t.Context(), session.ListFilter{})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(summaries) != 5 {
		t.Fatalf("List() returned %d sessions, want 5", len(summaries))
	}

	assertGroundTruthItemsReadable(t, catalog)
	assertRevertedDecisionOrdering(t, catalog)
	assertClaimVsToolError(t, catalog)
	assertRetryCapBehavior(t, catalog)
}

// TestPublicCorpusCLIMaxPerSession checks that the default CLI search command
// surfaces the buried session rather than letting one noisy session consume
// all 20 slots.
func TestPublicCorpusCLIMaxPerSession(t *testing.T) {
	t.Parallel()

	cmd := cli.NewRootCmd(publicCatalog())
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{
		"search",
		"--cwd", "/work/acme",
		"--query", "retry",
		"--max-output-bytes", "16000",
		"--format", "json",
	})
	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("ExecuteContext() error = %v (stderr=%s)", err, stderr.String())
	}

	var decoded struct {
		Matches   []session.SearchMatch `json:"matches"`
		Truncated bool                  `json:"truncated"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &decoded); err != nil {
		t.Fatalf("json.Unmarshal() error = %v\nout=%s", err, stdout.String())
	}
	if !decoded.Truncated {
		t.Fatalf("expected truncated=true when noisy session exceeds cap: %s", stdout.String())
	}
	if !hasSessionMatch(decoded.Matches, "eval-03-buried-needle") {
		t.Fatalf("eval-03-buried-needle missing from default CLI matches: %#v", decoded.Matches)
	}
}

func assertGroundTruthItemsReadable(t *testing.T, catalog *session.Catalog) {
	t.Helper()

	checks := []struct {
		sessionID string
		query     string
		wantText  string
	}{
		{"eval-01-decision-reverted", "acme.sock", "/var/run/acme.sock"},
		{"eval-03-buried-needle", "250ms", "base_delay=250ms"},
		{"eval-04-claim-vs-tool", "TestRetryBudget", "TestRetryBudget"},
		{"eval-05-cross-session-part2", "ACME_STRICT_BACKOFF", "ACME_STRICT_BACKOFF=true"},
	}

	for _, check := range checks {
		result, err := catalog.Search(t.Context(), check.sessionID, session.SearchOptions{
			Query:        check.query,
			Limit:        10,
			ExcerptChars: 240,
		})
		if err != nil {
			t.Fatalf("Search(%s, %q) error = %v", check.sessionID, check.query, err)
		}
		if len(result.Matches) == 0 {
			t.Fatalf("Search(%s, %q) returned 0 matches", check.sessionID, check.query)
		}
		item, err := catalog.ReadItem(t.Context(), check.sessionID, session.ReadOptions{
			ItemID:     result.Matches[0].ItemID,
			LimitChars: 3000,
		})
		if err != nil {
			t.Fatalf("ReadItem(%s, %s) error = %v", check.sessionID, result.Matches[0].ItemID, err)
		}
		if !strings.Contains(item.Content, check.wantText) {
			t.Fatalf("ReadItem(%s) content = %q, want substring %q", check.sessionID, item.Content, check.wantText)
		}
	}
}

func assertRevertedDecisionOrdering(t *testing.T, catalog *session.Catalog) {
	t.Helper()

	oldResult, err := catalog.Search(t.Context(), "eval-01-decision-reverted", session.SearchOptions{
		Query:        "8080",
		Limit:        10,
		ExcerptChars: 240,
	})
	if err != nil {
		t.Fatalf("Search(8080) error = %v", err)
	}
	newResult, err := catalog.Search(t.Context(), "eval-01-decision-reverted", session.SearchOptions{
		Query:        "acme.sock",
		Limit:        10,
		ExcerptChars: 240,
	})
	if err != nil {
		t.Fatalf("Search(acme.sock) error = %v", err)
	}
	if len(oldResult.Matches) == 0 || len(newResult.Matches) == 0 {
		t.Fatalf("expected matches for both 8080 (%d) and acme.sock (%d)", len(oldResult.Matches), len(newResult.Matches))
	}
	oldPos := oldResult.Matches[0].Position
	newPos := newResult.Matches[0].Position
	if newPos <= oldPos {
		t.Fatalf("reverted decision position %d is not after initial decision position %d", newPos, oldPos)
	}

	tail, err := catalog.ListItems(t.Context(), "eval-01-decision-reverted", session.ListItemsOptions{
		ItemFilter:   session.ItemFilter{FromPosition: oldPos + 1},
		Limit:        20,
		PreviewChars: 500,
	})
	if err != nil {
		t.Fatalf("ListItems(FromPosition=%d) error = %v", oldPos+1, err)
	}
	foundReversal := false
	for _, item := range tail.Items {
		if strings.Contains(item.Content, "/var/run/acme.sock") {
			foundReversal = true
			break
		}
	}
	if !foundReversal {
		t.Fatalf("expected /var/run/acme.sock in tail after position %d, got %#v", oldPos, tail.Items)
	}
}

func assertClaimVsToolError(t *testing.T, catalog *session.Catalog) {
	t.Helper()

	result, err := catalog.Search(t.Context(), "eval-04-claim-vs-tool", session.SearchOptions{
		Query:        "TestRetryBudget",
		Field:        "tool-result",
		Limit:        10,
		ExcerptChars: 240,
	})
	if err != nil {
		t.Fatalf("Search(tool-result) error = %v", err)
	}
	if len(result.Matches) != 1 || !result.Matches[0].IsError {
		t.Fatalf("expected one IsError tool-result match, got %#v", result.Matches)
	}
}

func assertRetryCapBehavior(t *testing.T, catalog *session.Catalog) {
	t.Helper()

	uncapped, err := catalog.SearchAcross(t.Context(), session.ListFilter{}, session.SearchOptions{
		Query:        "retry",
		Limit:        20,
		ExcerptChars: 240,
	})
	if err != nil {
		t.Fatalf("SearchAcross(uncapped) error = %v", err)
	}
	if len(uncapped.Matches) != 20 || hasSessionMatch(uncapped.Matches, "eval-03-buried-needle") {
		t.Fatalf("expected uncapped search to starve eval-03-buried-needle, got len=%d", len(uncapped.Matches))
	}

	capped, err := catalog.SearchAcross(t.Context(), session.ListFilter{}, session.SearchOptions{
		Query:         "retry",
		Limit:         20,
		MaxPerSession: 3,
		ExcerptChars:  240,
	})
	if err != nil {
		t.Fatalf("SearchAcross(capped) error = %v", err)
	}
	if !capped.Truncated || !hasSessionMatch(capped.Matches, "eval-03-buried-needle") {
		t.Fatalf("expected capped search to surface eval-03-buried-needle with Truncated=true, got truncated=%v matches=%#v", capped.Truncated, capped.Matches)
	}

	nonAdjacent, err := catalog.Search(t.Context(), "eval-03-buried-needle", session.SearchOptions{
		Query:        "retry backoff",
		Limit:        10,
		ExcerptChars: 240,
	})
	if err != nil {
		t.Fatalf("Search(retry backoff) error = %v", err)
	}
	t.Logf("public baseline: uncapped_matches=%d capped_matches=%d non_adjacent_phrase_matches=%d",
		len(uncapped.Matches), len(capped.Matches), len(nonAdjacent.Matches))
}

func hasSessionMatch(matches []session.SearchMatch, sessionID string) bool {
	for _, match := range matches {
		if match.SessionID == sessionID {
			return true
		}
	}
	return false
}

// BenchmarkPublicCorpusList benchmarks listing sessions in the public corpus.
func BenchmarkPublicCorpusList(b *testing.B) {
	catalog := publicCatalog()
	for b.Loop() {
		summaries, err := catalog.List(b.Context(), session.ListFilter{})
		if err != nil {
			b.Fatalf("List() error = %v", err)
		}
		if len(summaries) != 5 {
			b.Fatalf("List() returned %d sessions, want 5", len(summaries))
		}
	}
}

// BenchmarkPublicCorpusSearchAcross benchmarks cross-session search on the
// public corpus.
func BenchmarkPublicCorpusSearchAcross(b *testing.B) {
	catalog := publicCatalog()
	options := session.SearchOptions{
		Query:         "retry",
		Limit:         20,
		MaxPerSession: 3,
		ExcerptChars:  240,
	}
	for b.Loop() {
		result, err := catalog.SearchAcross(b.Context(), session.ListFilter{}, options)
		if err != nil {
			b.Fatalf("SearchAcross() error = %v", err)
		}
		if len(result.Matches) == 0 {
			b.Fatal("SearchAcross() returned 0 matches")
		}
	}
}

type queryProfile struct {
	Query                 string `json:"query"`
	FirstMS               int64  `json:"first_ms"`
	RepeatMS              int64  `json:"repeat_ms"`
	Matches               int    `json:"matches"`
	UniqueSessions        int    `json:"unique_sessions"`
	MaxMatchesOneSession  int    `json:"max_matches_one_session"`
	Truncated             bool   `json:"truncated"`
	SessionsSearched      int    `json:"sessions_searched"`
	UnresolvedRepository  int    `json:"unresolved_repository"`
	UnreadableFiles       int    `json:"unreadable_files"`
	ExcludedNonRepository int    `json:"excluded_non_repository"`
}

type localCorpusScorecard struct {
	CorpusDir     string         `json:"corpus_dir"`
	RepoFilter    string         `json:"repo_filter,omitempty"`
	TotalSessions int            `json:"total_sessions"`
	ByAgent       map[string]int `json:"by_agent"`
	ListMS        int64          `json:"list_ms"`
	Queries       []queryProfile `json:"queries"`
}

// TestLocalCorpusProfile measures first/repeat search latency, per-agent
// coverage, and cross-session scent metrics against a frozen local snapshot
// when QUARRY_EVAL_CORPUS is set (optionally filtered with QUARRY_EVAL_REPO).
func TestLocalCorpusProfile(t *testing.T) {
	t.Parallel()

	corpusDir := os.Getenv(localCorpusEnv)
	if corpusDir == "" {
		t.Skipf("set %s=/path/to/snapshot to profile a frozen local corpus", localCorpusEnv)
	}
	repoFilter := os.Getenv(localRepoEnv)
	filter := session.ListFilter{Repository: repoFilter}
	catalog := localCatalog(corpusDir)

	queries := []string{"error", "test", "config", "timeout"}
	profiles := make([]queryProfile, 0, len(queries))
	for _, query := range queries {
		profiles = append(profiles, profileQuery(t, catalog, filter, query))
	}

	listStart := time.Now()
	summaries, err := catalog.List(t.Context(), filter)
	if err != nil {
		t.Fatalf("List(%s) error = %v", corpusDir, err)
	}
	listMS := time.Since(listStart).Milliseconds()

	byAgent := make(map[string]int)
	for _, summary := range summaries {
		byAgent[summary.Agent]++
	}

	card := localCorpusScorecard{
		CorpusDir:     corpusDir,
		RepoFilter:    repoFilter,
		TotalSessions: len(summaries),
		ByAgent:       byAgent,
		ListMS:        listMS,
		Queries:       profiles,
	}
	encoded, err := json.MarshalIndent(card, "", "  ")
	if err != nil {
		t.Fatalf("json.MarshalIndent() error = %v", err)
	}
	t.Logf("local corpus profile:\n%s", encoded)
}

func profileQuery(t *testing.T, catalog *session.Catalog, filter session.ListFilter, query string) queryProfile {
	t.Helper()

	options := session.SearchOptions{
		Query:         query,
		Limit:         20,
		MaxPerSession: 3,
		ExcerptChars:  240,
	}
	firstStart := time.Now()
	result, err := catalog.SearchAcross(t.Context(), filter, options)
	if err != nil {
		t.Fatalf("SearchAcross(%q, first) error = %v", query, err)
	}
	firstMS := time.Since(firstStart).Milliseconds()

	repeatStart := time.Now()
	if _, err := catalog.SearchAcross(t.Context(), filter, options); err != nil {
		t.Fatalf("SearchAcross(%q, repeat) error = %v", query, err)
	}
	repeatMS := time.Since(repeatStart).Milliseconds()

	unique, maxPerSession := countSessionSpread(result.Matches)
	profile := queryProfile{
		Query:                query,
		FirstMS:              firstMS,
		RepeatMS:             repeatMS,
		Matches:              len(result.Matches),
		UniqueSessions:       unique,
		MaxMatchesOneSession: maxPerSession,
		Truncated:            result.Truncated,
	}
	if result.Scope != nil {
		profile.SessionsSearched = result.Scope.SessionsSearched
		profile.UnresolvedRepository = result.Scope.UnresolvedRepository
		profile.UnreadableFiles = result.Scope.UnreadableFiles
		profile.ExcludedNonRepository = result.Scope.ExcludedNonRepository
	}
	return profile
}

func countSessionSpread(matches []session.SearchMatch) (unique, maxPerSession int) {
	counts := make(map[string]int)
	for _, match := range matches {
		counts[match.SessionID]++
		if counts[match.SessionID] > maxPerSession {
			maxPerSession = counts[match.SessionID]
		}
	}
	return len(counts), maxPerSession
}
