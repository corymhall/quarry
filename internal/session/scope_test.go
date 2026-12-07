package session

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func runScopeGit(t *testing.T, directory string, args ...string) {
	t.Helper()
	command := exec.Command("git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false", "-C", directory}, args...)...) //nolint:gosec // Arguments and directories come from test fixtures.
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
}

func scopeRepositories(t *testing.T) (string, string, string) {
	t.Helper()
	root := t.TempDir()
	main := filepath.Join(root, "toolkit")
	if err := os.Mkdir(main, 0o700); err != nil {
		t.Fatal(err)
	}
	runScopeGit(t, main, "init", "--quiet")
	runScopeGit(t, main, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "--allow-empty", "-m", "initial", "--quiet")
	nested := filepath.Join(main, ".worktrees", "nested")
	external := filepath.Join(root, "external")
	runScopeGit(t, main, "worktree", "add", "--quiet", "-b", "nested", nested)
	runScopeGit(t, main, "worktree", "add", "--quiet", "-b", "external", external)
	return main, nested, external
}

func writeScopedFixture(t *testing.T, corpus, id, cwd string) string {
	t.Helper()
	path := writePiFixture(t, t.TempDir())
	data, err := os.ReadFile(path) //nolint:gosec // Read the fixture created in this test.
	if err != nil {
		t.Fatal(err)
	}
	// Use JSON string encoding for paths, including spaces and backslashes.
	var header map[string]any
	lines := bytes.Split(bytes.TrimSpace(data), []byte{'\n'})
	if err := json.Unmarshal(lines[0], &header); err != nil {
		t.Fatal(err)
	}
	header["cwd"], header["id"] = cwd, id
	lines[0], err = json.Marshal(header)
	if err != nil {
		t.Fatal(err)
	}
	out := append(bytes.Join(lines, []byte{'\n'}), '\n')
	destination := filepath.Join(corpus, id+".jsonl")
	if err := os.WriteFile(destination, out, 0o600); err != nil { //nolint:gosec // Corpus and ID are test-controlled.
		t.Fatal(err)
	}
	return destination
}

// TestRepositoryScopeIncludesLinkedWorktrees checks Git and directory scope.
func TestRepositoryScopeIncludesLinkedWorktrees(t *testing.T) {
	main, nested, external := scopeRepositories(t)
	subdirectory := filepath.Join(external, "src")
	if err := os.Mkdir(subdirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "toolkit")
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	runScopeGit(t, other, "init", "--quiet")
	corpus := t.TempDir()
	for id, cwd := range map[string]string{"a": main, "b": nested, "c": external, "d": subdirectory, "e": other} {
		writeScopedFixture(t, corpus, id, cwd)
	}
	catalog := NewCatalog(NewPiAdapter(corpus))
	cases := []struct {
		name   string
		filter ListFilter
		ids    []string
	}{
		{"root path", ListFilter{Repository: main}, []string{"a", "b", "c", "d"}},
		{"worktree path", ListFilter{Repository: external}, []string{"a", "b", "c", "d"}},
		{"subdirectory path", ListFilter{Repository: subdirectory}, []string{"a", "b", "c", "d"}},
		{"name", ListFilter{Repository: "toolkit"}, []string{"a", "b", "c", "d", "e"}},
		{"exact cwd", ListFilter{CWD: main}, []string{"a"}},
		{"directory tree", ListFilter{CWDTree: main}, []string{"a", "b"}},
		{"combined", ListFilter{Repository: external, CWDTree: external}, []string{"c", "d"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			summaries, err := catalog.List(t.Context(), tc.filter)
			if err != nil {
				t.Fatal(err)
			}
			ids := []string{}
			for _, summary := range summaries {
				ids = append(ids, summary.ID)
			}
			if !slices.Equal(ids, tc.ids) {
				t.Fatalf("IDs = %v, want %v", ids, tc.ids)
			}
		})
	}
}

// TestRepositoryScopeSymlinkAndEnvironment checks canonical Git identity
// without caller environment overrides.
func TestRepositoryScopeSymlinkAndEnvironment(t *testing.T) {
	main, _, external := scopeRepositories(t)
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(main, alias); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_DIR", filepath.Join(t.TempDir(), "not-a-repository"))
	scope, err := newSessionScope(t.Context(), ListFilter{Repository: alias}, "")
	if err != nil {
		t.Fatal(err)
	}
	match, err := scope.matches(t.Context(), SessionHeader{CWD: external})
	if err != nil || !match {
		t.Fatalf("matches = %v, %v", match, err)
	}
}

// TestDirectoryTreeDoesNotMatchSiblingPrefix checks path-component boundaries.
func TestDirectoryTreeDoesNotMatchSiblingPrefix(t *testing.T) {
	for _, tc := range []struct {
		filter ListFilter
		cwd    string
	}{
		{ListFilter{CWDTree: "/work/toolkit"}, "/work/toolkit-other"},
		{ListFilter{CWD: "."}, ""},
		{ListFilter{CWDTree: "."}, ""},
	} {
		scope, err := newSessionScope(t.Context(), tc.filter, "")
		if err != nil {
			t.Fatal(err)
		}
		match, err := scope.matches(t.Context(), SessionHeader{CWD: tc.cwd})
		if err != nil || match {
			t.Fatalf("matches(%#v, %q) = %v, %v", tc.filter, tc.cwd, match, err)
		}
	}
}

// TestRepositoryScopeRecoversDeletedNestedWorktrees checks ancestor lookup.
func TestRepositoryScopeRecoversDeletedNestedWorktrees(t *testing.T) {
	main, nested, _ := scopeRepositories(t)
	corpus := t.TempDir()
	writeScopedFixture(t, corpus, "live", main)
	writeScopedFixture(t, corpus, "deleted-nested", nested)
	writeScopedFixture(t, corpus, "deleted-subdir", filepath.Join(main, ".worktrees", "gone", "pkg"))

	runScopeGit(t, main, "worktree", "remove", "--force", nested)
	if err := os.RemoveAll(filepath.Join(main, ".worktrees")); err != nil {
		t.Fatal(err)
	}

	catalog := NewCatalog(NewPiAdapter(corpus))
	summaries, err := catalog.List(t.Context(), ListFilter{Repository: main})
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(summaries))
	for _, summary := range summaries {
		ids = append(ids, summary.ID)
	}
	want := []string{"deleted-nested", "deleted-subdir", "live"}
	if !slices.Equal(ids, want) {
		t.Fatalf("IDs = %v, want %v", ids, want)
	}

	searched, err := catalog.SearchAcross(t.Context(), ListFilter{Repository: main}, SearchOptions{Query: "session", Limit: 20, ExcerptChars: 80})
	if err != nil {
		t.Fatal(err)
	}
	if searched.Scope.SessionsSearched != 3 || searched.Scope.UnresolvedRepository != 0 {
		t.Fatalf("scope = %#v", searched.Scope)
	}
}

// TestRepositoryScopeRemoteURLFallback checks Codex remote URL matching when
// the saved working directory no longer exists on disk.
func TestRepositoryScopeRemoteURLFallback(t *testing.T) {
	main, _, _ := scopeRepositories(t)
	runScopeGit(t, main, "remote", "add", "origin", "git@github.com:org/Toolkit.git")

	otherClone := filepath.Join(t.TempDir(), "other-clone")
	if err := os.Mkdir(otherClone, 0o700); err != nil {
		t.Fatal(err)
	}
	runScopeGit(t, otherClone, "init", "--quiet")
	runScopeGit(t, otherClone, "remote", "add", "origin", "https://github.com/org/toolkit.git")

	codexDir := t.TempDir()
	sessionsDir := filepath.Join(codexDir, "sessions")
	if err := os.MkdirAll(sessionsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeCodexRemoteFixture(t, filepath.Join(sessionsDir, "match.jsonl"), "codex-match", filepath.Join(t.TempDir(), "deleted-external"), "https://github.com/org/toolkit.git")
	writeCodexRemoteFixture(t, filepath.Join(sessionsDir, "other.jsonl"), "codex-other", filepath.Join(t.TempDir(), "deleted-other"), "https://github.com/org/different.git")
	writeCodexRemoteFixture(t, filepath.Join(sessionsDir, "clone.jsonl"), "codex-clone", otherClone, "https://github.com/org/toolkit.git")

	catalog := NewCatalog(NewCodexAdapter(codexDir))
	result, err := catalog.SearchAcross(t.Context(), ListFilter{Repository: main}, SearchOptions{Query: "needle", Limit: 10, ExcerptChars: 80})
	if err != nil {
		t.Fatal(err)
	}
	if result.Scope.SessionsSearched != 1 || result.Scope.UnresolvedRepository != 0 || len(result.Matches) != 1 || result.Matches[0].SessionID != "codex-match" {
		t.Fatalf("result = %#v", result)
	}

	// Repo-name mode should also resolve deleted sessions via recorded remote URL.
	byName, err := catalog.List(t.Context(), ListFilter{Repository: "toolkit"})
	if err != nil || len(byName) != 1 || byName[0].ID != "codex-match" {
		t.Fatalf("byName = %#v, %v", byName, err)
	}
}

func writeCodexRemoteFixture(t *testing.T, path, id, cwd, repoURL string) {
	t.Helper()
	meta, err := json.Marshal(map[string]any{
		"type":      "session_meta",
		"timestamp": "2026-10-16T12:00:00Z",
		"payload": map[string]any{
			"id":  id,
			"cwd": cwd,
			"git": map[string]any{"repository_url": repoURL},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	msg := `{"type":"response_item","timestamp":"2026-10-16T12:00:01Z","payload":{"type":"message","role":"user","content":"needle"}}`
	writeFormatFile(t, path, string(meta)+"\n"+msg+"\n")
}

// TestNormalizeGitRemoteURL checks SSH, SCP, and HTTPS canonicalization.
func TestNormalizeGitRemoteURL(t *testing.T) {
	for _, tc := range []struct {
		raw, want string
	}{
		{"https://github.com/Org/Repo.git", "github.com/org/repo"},
		{"https://github.com/Org/Repo.git/", "github.com/org/repo"},
		{"http://github.com/org/repo/", "github.com/org/repo"},
		{"ssh://git@github.com:22/org/repo.git", "github.com/org/repo"},
		{"git@github.com:org/repo.git", "github.com/org/repo"},
		{"C:\\work\\repo", ""},
		{"/local/path/repo", ""},
		{"", ""},
	} {
		if got := normalizeGitRemoteURL(tc.raw); got != tc.want {
			t.Fatalf("normalizeGitRemoteURL(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

// TestRepositoryScopeCachePersistsDeletedWorktreesAndMovedRepos checks that
// cached Git common-dir, remote URL, and non-repo entries resolve sessions
// after their directories are deleted or a repo is re-cloned elsewhere.
//
//nolint:gocognit // Exercises cache creation, deletion recovery, re-clone matching, and env overrides.
func TestRepositoryScopeCachePersistsDeletedWorktreesAndMovedRepos(t *testing.T) {
	main, _, external := scopeRepositories(t)
	runScopeGit(t, main, "remote", "add", "origin", "https://github.com/org/toolkit.git")

	scratchDir := filepath.Join(t.TempDir(), "scratch-note")
	if err := os.MkdirAll(scratchDir, 0o700); err != nil {
		t.Fatal(err)
	}

	movedClone := filepath.Join(t.TempDir(), "moved-checkout")
	if err := os.MkdirAll(movedClone, 0o700); err != nil {
		t.Fatal(err)
	}
	runScopeGit(t, movedClone, "init", "--quiet")
	runScopeGit(t, movedClone, "remote", "add", "origin", "https://github.com/org/toolkit.git")

	corpus := t.TempDir()
	writeScopedFixture(t, corpus, "live", main)
	writeScopedFixture(t, corpus, "deleted-ext", external)
	writeScopedFixture(t, corpus, "deleted-scratch", scratchDir)
	writeScopedFixture(t, corpus, "deleted-moved", movedClone)

	cachePath := filepath.Join(t.TempDir(), "quarry", "repo-cache.json")
	catalog := NewCatalog(NewPiAdapter(corpus))
	catalog.SetRepoCachePath(cachePath)

	// Warm the cache while directories still exist on disk.
	if _, err := catalog.SearchAcross(t.Context(), ListFilter{Repository: main}, SearchOptions{Query: "session", Limit: 10, ExcerptChars: 80}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cachePath); err != nil {
		t.Fatalf("expected repo cache file at %s: %v", cachePath, err)
	}

	// Delete the external worktree, scratch directory, and moved checkout.
	runScopeGit(t, main, "worktree", "remove", "--force", external)
	if err := os.RemoveAll(scratchDir); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(movedClone); err != nil {
		t.Fatal(err)
	}

	after, err := catalog.SearchAcross(t.Context(), ListFilter{Repository: main}, SearchOptions{Query: "session", Limit: 20, ExcerptChars: 80})
	if err != nil {
		t.Fatal(err)
	}
	if after.Scope.SessionsSearched != 3 || after.Scope.ExcludedNonRepository != 1 || after.Scope.UnresolvedRepository != 0 {
		t.Fatalf("after deletion scope = %+v, want searched=3 non_repo=1 unresolved=0", after.Scope)
	}

	// A fresh re-clone with the same normalized remote URL still matches the
	// deleted moved checkout via cached remote URLs even though common_dir differs.
	recloned := filepath.Join(t.TempDir(), "fresh-clone")
	if err := os.MkdirAll(recloned, 0o700); err != nil {
		t.Fatal(err)
	}
	runScopeGit(t, recloned, "init", "--quiet")
	runScopeGit(t, recloned, "remote", "add", "origin", "git@github.com:org/Toolkit.git")

	reclonedRes, err := catalog.SearchAcross(t.Context(), ListFilter{Repository: recloned}, SearchOptions{Query: "session", Limit: 20, ExcerptChars: 80})
	if err != nil {
		t.Fatal(err)
	}
	// Deleted external and moved checkouts match via cached remote URLs; live
	// main still resolves on disk with its own common_dir so it is not conflated.
	if reclonedRes.Scope.SessionsSearched != 2 || reclonedRes.Scope.UnresolvedRepository != 0 {
		t.Fatalf("recloned scope = %+v, want searched=2 unresolved=0", reclonedRes.Scope)
	}

	// DefaultCatalog honors QUARRY_REPO_CACHE (including empty string to disable).
	customCache := filepath.Join(t.TempDir(), "custom-cache.json")
	t.Setenv(RepoCachePathEnv, customCache)
	if def := DefaultCatalog(); def.repoCachePath != customCache {
		t.Fatalf("DefaultCatalog().repoCachePath = %q, want %q", def.repoCachePath, customCache)
	}
	t.Setenv(RepoCachePathEnv, "")
	if def := DefaultCatalog(); def.repoCachePath != "" {
		t.Fatalf("DefaultCatalog().repoCachePath = %q, want empty when QUARRY_REPO_CACHE=\"\"", def.repoCachePath)
	}
}

// TestRepositoryScopeDeletedHeuristic checks path-name heuristic classification
// for cache-missed deleted directories: exact/remote-name matches, ambiguous
// prefix siblings, unrelated repos, and --repo name inference for deleted
// .worktrees paths.
//
//nolint:gocognit // Covers exact, remote, ambiguous, unrelated, and name-mode cases.
func TestRepositoryScopeDeletedHeuristic(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	main := filepath.Join(root, "aws-native")
	if err := os.Mkdir(main, 0o700); err != nil {
		t.Fatal(err)
	}
	runScopeGit(t, main, "init", "--quiet")
	runScopeGit(t, main, "remote", "add", "origin", "git@github.com:pulumi/pulumi-aws-native.git")

	deletedParent := filepath.Join(t.TempDir(), "missing-root")
	corpus := t.TempDir()
	writeScopedFixture(t, corpus, "match-direct", filepath.Join(deletedParent, "aws-native"))
	writeScopedFixture(t, corpus, "match-remote-wt", filepath.Join(deletedParent, "pulumi-aws-native", ".worktrees", "fix-bug"))
	writeScopedFixture(t, corpus, "ambig-prefix", filepath.Join(deletedParent, "aws-native-fork"))
	writeScopedFixture(t, corpus, "ambig-dot", filepath.Join(deletedParent, "pulumi-aws-native.bak"))
	writeScopedFixture(t, corpus, "unrelated", filepath.Join(deletedParent, "pulumi-fastly", ".worktrees", "feat"))

	catalog := NewCatalog(NewPiAdapter(corpus))
	result, err := catalog.SearchAcross(t.Context(), ListFilter{Repository: main}, SearchOptions{Query: "session", Limit: 20, ExcerptChars: 80})
	if err != nil {
		t.Fatal(err)
	}
	if result.Scope.SessionsSearched != 2 || result.Scope.UnresolvedRepository != 2 {
		t.Fatalf("scope = %+v, want searched=2 unresolved=2", result.Scope)
	}

	seen := make(map[string]bool)
	for _, match := range result.Matches {
		seen[match.SessionID] = true
	}
	if !seen["match-direct"] || !seen["match-remote-wt"] || len(seen) != 2 {
		t.Fatalf("matched sessions = %v, want match-direct and match-remote-wt", seen)
	}

	// Name mode infers deleted repo name before .worktrees rather than branch name.
	byName, err := catalog.List(t.Context(), ListFilter{Repository: "pulumi-aws-native"})
	if err != nil {
		t.Fatal(err)
	}
	if len(byName) != 1 || byName[0].ID != "match-remote-wt" {
		t.Fatalf("byName = %+v, want only match-remote-wt", byName)
	}
}

// TestRepositoryScopeTimePreFilterSkipsUnresolved checks that --since and
// --until filter out-of-window sessions before repository resolution so old
// deleted directories do not trigger unresolved-repository warnings.
//
//nolint:gocognit // Verifies Pi JSONL tail peek and OpenCode DB time_updated pre-filtering.
func TestRepositoryScopeTimePreFilterSkipsUnresolved(t *testing.T) {
	t.Parallel()

	main, _, _ := scopeRepositories(t)
	corpus := t.TempDir()
	deletedRoot := t.TempDir()

	writeTimestampedPi := func(id, cwd, startedAt, lastMsgAt string) {
		t.Helper()
		content := `{"type":"session","version":3,"id":"` + id + `","timestamp":"` + startedAt + `","cwd":"` + filepath.ToSlash(cwd) + `"}` + "\n" +
			`{"type":"message","id":"m1","parentId":null,"timestamp":"` + lastMsgAt + `","message":{"role":"user","content":"needle"}}` + "\n"
		writeFormatFile(t, filepath.Join(corpus, id+".jsonl"), content)
	}

	// Ambiguous deleted name "toolkit-old" before --since should be skipped by pre-filter.
	writeTimestampedPi("old-ambig", filepath.Join(deletedRoot, "toolkit-old"), "2026-01-01T00:00:00Z", "2026-01-02T00:00:00Z")
	// Ambiguous deleted name "toolkit-future" after --until should be skipped by pre-filter.
	writeTimestampedPi("future-ambig", filepath.Join(deletedRoot, "toolkit-future"), "2026-11-01T00:00:00Z", "2026-11-02T00:00:00Z")
	// Session started before --since whose latest message is inside the window must still match.
	writeTimestampedPi("spanning", main, "2026-01-01T00:00:00Z", "2026-09-15T00:00:00Z")

	// OpenCode session with old time_updated in an ambiguous deleted dir must also be pre-filtered.
	ocPath := filepath.Join(t.TempDir(), "opencode.db")
	db, err := sql.Open("sqlite", ocPath)
	if err != nil {
		t.Fatal(err)
	}
	janCreated := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	janUpdated := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC).UnixMilli()
	for _, query := range []string{
		`CREATE TABLE session_v2 (id TEXT, directory TEXT, title TEXT, parent_id TEXT, time_created INTEGER, time_updated INTEGER, revert TEXT)`,
		`CREATE TABLE session_message (id TEXT, session_id TEXT, type TEXT, seq INTEGER, time_created INTEGER, data TEXT)`,
	} {
		if _, err := db.Exec(query); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(
		`INSERT INTO session_v2 VALUES (?, ?, ?, NULL, ?, ?, NULL)`,
		"oc_old", filepath.ToSlash(filepath.Join(deletedRoot, "toolkit-oc-old")), "Old OC", janCreated, janUpdated,
	); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if _, err := db.Exec(
		`INSERT INTO session_message VALUES ('u1', 'oc_old', 'user', 1, ?, '{"text":"needle"}')`,
		janCreated,
	); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	since := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	until := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	catalog := NewCatalog(NewPiAdapter(corpus), NewOpenCodeAdapter(ocPath))
	result, err := catalog.SearchAcross(t.Context(), ListFilter{
		Repository: main,
		Since:      &since,
		Until:      &until,
	}, SearchOptions{Query: "needle", Limit: 10, ExcerptChars: 80})
	if err != nil {
		t.Fatal(err)
	}
	if result.Scope.SessionsSearched != 1 || result.Scope.UnresolvedRepository != 0 {
		t.Fatalf("scope = %+v, want searched=1 unresolved=0", result.Scope)
	}
	if len(result.Matches) != 1 || result.Matches[0].SessionID != "spanning" {
		t.Fatalf("matches = %+v, want only spanning", result.Matches)
	}
}
