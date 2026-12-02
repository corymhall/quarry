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
