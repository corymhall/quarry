package session

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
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
	scope, err := newSessionScope(t.Context(), ListFilter{Repository: alias})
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
		scope, err := newSessionScope(t.Context(), tc.filter)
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
