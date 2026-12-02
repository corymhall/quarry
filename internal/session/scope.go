package session

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
)

// sessionScope caches Git identity lookups and normalized directory filters for
// one catalog scan.
type sessionScope struct {
	filter           ListFilter
	normCWD          string
	normCWDTree      string
	commonDir        string
	remoteURLs       map[string]bool
	reportUnresolved bool
	identities       map[string]gitIdentity
}

type gitIdentity struct {
	commonDir string
	err       error
}

func newSessionScope(ctx context.Context, filter ListFilter) (*sessionScope, error) {
	scope := &sessionScope{
		filter:      filter,
		normCWD:     normalizedDirectory(filter.CWD),
		normCWDTree: normalizedDirectory(filter.CWDTree),
		identities:  make(map[string]gitIdentity),
	}
	if filter.Repository == "" {
		return scope, nil
	}
	if _, err := exec.LookPath("git"); err != nil {
		return nil, fmt.Errorf("repository filtering requires Git: %w", err)
	}
	repo := filter.Repository
	info, err := os.Stat(repo)
	isPath := strings.ContainsAny(repo, `/\`) || strings.HasPrefix(repo, ".") || (err == nil && info.IsDir())
	if isPath {
		common, err := gitCommonDir(ctx, repo)
		if err != nil {
			return nil, fmt.Errorf("resolve repository %q: %w", repo, err)
		}
		remotes, err := gitRemoteURLs(ctx, repo)
		if err != nil {
			return nil, err
		}
		scope.commonDir = common
		scope.remoteURLs = remotes
	}
	return scope, nil
}

func (scope *sessionScope) matches(ctx context.Context, header SessionHeader) (bool, error) {
	if scope.normCWD != "" && normalizedDirectory(header.CWD) != scope.normCWD {
		return false, nil
	}
	if scope.normCWDTree != "" {
		relative, err := filepath.Rel(scope.normCWDTree, normalizedDirectory(header.CWD))
		if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return false, nil
		}
	}
	if scope.filter.Repository == "" {
		return true, nil
	}
	return scope.repositoryMatches(ctx, header)
}

func (scope *sessionScope) repositoryMatches(ctx context.Context, header SessionHeader) (bool, error) {
	cwd := header.CWD
	identity := scope.lookupGitIdentity(ctx, cwd)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if scope.commonDir != "" {
		return scope.matchByPath(identity, header.RepoURL)
	}
	name := repositoryFromCWD(cwd)
	if identity.commonDir != "" {
		name = gitRepositoryName(identity.commonDir)
	} else if !errors.Is(identity.err, errNotGitRepository) && header.RepoURL != "" {
		if norm := normalizeGitRemoteURL(header.RepoURL); norm != "" {
			name = path.Base(norm)
		}
	}
	return strings.EqualFold(name, scope.filter.Repository), nil
}

// lookupGitIdentity caches Git common-dir resolution for both existing paths
// and shared ancestors of deleted nested worktrees.
func (scope *sessionScope) lookupGitIdentity(ctx context.Context, directory string) gitIdentity {
	if identity, ok := scope.identities[directory]; ok {
		return identity
	}
	if directory == "" {
		identity := gitIdentity{err: errors.New("session working directory is empty")}
		scope.identities[directory] = identity
		return identity
	}
	if _, err := os.Stat(directory); errors.Is(err, os.ErrNotExist) {
		identity := scope.resolveMissingDirectory(ctx, directory)
		scope.identities[directory] = identity
		return identity
	}
	common, err := gitCommonDir(ctx, directory)
	identity := gitIdentity{commonDir: common, err: err}
	scope.identities[directory] = identity
	return identity
}

func (scope *sessionScope) resolveMissingDirectory(ctx context.Context, directory string) gitIdentity {
	if ancestor := nearestExistingDir(directory); ancestor != "" {
		ancestorIdentity, ok := scope.identities[ancestor]
		if !ok {
			ancestorIdentity.commonDir, ancestorIdentity.err = gitCommonDir(ctx, ancestor)
			scope.identities[ancestor] = ancestorIdentity
		}
		if ctx.Err() != nil {
			return gitIdentity{err: ctx.Err()}
		}
		if ancestorIdentity.err == nil && ancestorIdentity.commonDir != "" {
			return ancestorIdentity
		}
	}
	// If the nearest existing ancestor is not a Git repository, keep membership
	// unresolved rather than falsely marking a deleted directory non-repository.
	return gitIdentity{err: fmt.Errorf("working directory %q does not exist", directory)}
}

func (scope *sessionScope) matchByPath(identity gitIdentity, repoURL string) (bool, error) {
	if identity.commonDir != "" {
		return identity.commonDir == scope.commonDir, nil
	}
	// When the saved working directory is gone, fall back to a recorded remote
	// URL (such as Codex's git.repository_url) if the target repo has remotes.
	if !errors.Is(identity.err, errNotGitRepository) && repoURL != "" && len(scope.remoteURLs) > 0 {
		if norm := normalizeGitRemoteURL(repoURL); norm != "" {
			return scope.remoteURLs[norm], nil
		}
	}
	if identity.err != nil && scope.reportUnresolved {
		return false, identity.err
	}
	return false, nil
}

func nearestExistingDir(directory string) string {
	current := filepath.Clean(directory)
	for {
		parent := filepath.Dir(current)
		if parent == current {
			return ""
		}
		current = parent
		info, err := os.Stat(current)
		if err == nil && info.IsDir() {
			return current
		}
	}
}

func gitRepositoryName(common string) string {
	name := filepath.Base(common)
	if name == ".git" {
		name = filepath.Base(filepath.Dir(common))
	}
	return strings.TrimSuffix(name, ".git")
}

func normalizedDirectory(dir string) string {
	if dir == "" {
		return ""
	}
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return filepath.Clean(dir)
	}
	return absolute
}

func sanitizedGitEnv() []string {
	env := make([]string, 0, len(os.Environ())+1)
	// Caller Git location overrides must not change the saved session's identity.
	for _, value := range os.Environ() {
		key, _, _ := strings.Cut(value, "=")
		switch key {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_CEILING_DIRECTORIES", "GIT_DISCOVERY_ACROSS_FILESYSTEM", "LC_ALL":
			continue
		}
		env = append(env, value)
	}
	// Fix the locale so Git's non-repository message is stable across locales.
	return append(env, "LC_ALL=C")
}

func gitCommonDir(ctx context.Context, directory string) (string, error) {
	if directory == "" {
		return "", errors.New("session working directory is empty")
	}
	command := exec.CommandContext(ctx, "git", "-C", directory, "rev-parse", "--path-format=absolute", "--git-common-dir") //nolint:gosec // Fixed read-only Git command; directory is a separate argument.
	command.Env = sanitizedGitEnv()
	output, err := command.Output()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		if exitError, ok := errors.AsType[*exec.ExitError](err); ok {
			if strings.Contains(string(exitError.Stderr), "fatal: not a git repository") {
				return "", errNotGitRepository
			}
			return "", fmt.Errorf("cannot resolve Git identity for %q: %w: %s", directory, err, strings.TrimSpace(string(exitError.Stderr)))
		}
		return "", fmt.Errorf("cannot resolve Git identity for %q: %w", directory, err)
	}
	common := strings.TrimSpace(string(output))
	canonical, err := filepath.EvalSymlinks(common)
	if err != nil {
		return "", fmt.Errorf("resolve Git common directory: %w", err)
	}
	return normalizedDirectory(canonical), nil
}

func gitRemoteURLs(ctx context.Context, directory string) (map[string]bool, error) {
	command := exec.CommandContext(ctx, "git", "-C", directory, "config", "--get-regexp", `^remote\..*\.url$`) //nolint:gosec // Fixed read-only Git command; directory is a separate argument.
	command.Env = sanitizedGitEnv()
	output, err := command.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, nil
	}
	urls := make(map[string]bool)
	for line := range strings.SplitSeq(string(output), "\n") {
		_, raw, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok {
			continue
		}
		if norm := normalizeGitRemoteURL(raw); norm != "" {
			urls[norm] = true
		}
	}
	return urls, nil
}

// normalizeGitRemoteURL canonicalizes HTTPS, SSH, and SCP-style Git remote URLs
// (for example git@github.com:org/repo.git and https://github.com/org/repo.git)
// into a lowercase host/path form for equality checks.
func normalizeGitRemoteURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var host, repoPath string
	if strings.Contains(trimmed, "://") {
		parsed, err := url.Parse(trimmed)
		if err != nil || parsed.Hostname() == "" {
			return ""
		}
		host = parsed.Hostname()
		repoPath = parsed.Path
	} else if left, right, ok := strings.Cut(trimmed, ":"); ok && len(left) > 1 && !strings.Contains(left, "/") {
		if _, afterAt, hasAt := strings.Cut(left, "@"); hasAt {
			host = afterAt
		} else {
			host = left
		}
		repoPath = right
	} else {
		return ""
	}
	repoPath = strings.Trim(repoPath, "/")
	repoPath = strings.TrimSuffix(repoPath, ".git")
	repoPath = strings.TrimRight(repoPath, "/")
	if host == "" || repoPath == "" {
		return ""
	}
	return strings.ToLower(host + "/" + repoPath)
}

// SkippedFile identifies an exclusion or a session inspection failure.
// Kind is not_repository, unresolved_repository, or unreadable_file.
type SkippedFile struct {
	Path   string `json:"path"`
	CWD    string `json:"cwd,omitempty"`
	Kind   string `json:"kind"`
	Reason string `json:"reason"`
}

var errNotGitRepository = errors.New("not a Git repository") //nolint:gochecknoglobals // Sentinel for a normal repository-filter exclusion.

type repositoryScopeError struct {
	cwd string
	err error
}

func (err *repositoryScopeError) Error() string { return err.err.Error() }
func (err *repositoryScopeError) Unwrap() error { return err.err }

func skippedSessionFile(path string, err error) SkippedFile {
	skipped := SkippedFile{Path: path, Kind: "unreadable_file", Reason: err.Error()}
	if scopeError, ok := errors.AsType[*repositoryScopeError](err); ok {
		skipped.CWD = scopeError.cwd
		skipped.Kind = "unresolved_repository"
		if errors.Is(scopeError.err, errNotGitRepository) {
			skipped.Kind = "not_repository"
		}
	}
	return skipped
}

// scan visits selected sessions one at a time across selected adapters. Search
// reports unreadable files; list retains strict error behavior.
func (catalog *Catalog) scan(ctx context.Context, filter ListFilter, skipErrors bool, visit func(*Detail) error) ([]SkippedFile, error) {
	scope, err := newSessionScope(ctx, filter)
	if err != nil {
		return nil, err
	}
	scope.reportUnresolved = skipErrors
	adapters, err := catalog.selectedAdapters(filter.Agent)
	if err != nil {
		return nil, err
	}
	skipped := make([]SkippedFile, 0)
	for _, adapter := range adapters {
		adapterSkipped, err := scanAdapter(ctx, adapter, scope, skipErrors, visit)
		if err != nil {
			return nil, err
		}
		skipped = append(skipped, adapterSkipped...)
	}
	return skipped, nil
}

func scanAdapter(
	ctx context.Context,
	adapter AgentAdapter,
	scope *sessionScope,
	skipErrors bool,
	visit func(*Detail) error,
) ([]SkippedFile, error) {
	scan, err := adapter.OpenScan(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = scan.Close() }()

	skipped := make([]SkippedFile, 0)
	for _, entry := range scan.Entries() {
		detail, err := scopedEntry(ctx, entry, scope)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			if !skipErrors {
				return nil, fmt.Errorf("inspect session %s: %w", entry.Reference(), err)
			}
			skipped = append(skipped, skippedSessionFile(entry.Reference(), err))
			continue
		}
		if detail == nil {
			continue
		}
		if err := visit(detail); err != nil {
			return nil, err
		}
	}
	return skipped, nil
}

func scopedEntry(ctx context.Context, entry SessionEntry, scope *sessionScope) (*Detail, error) {
	header, err := entry.Header()
	if err != nil {
		return nil, err
	}
	matches, err := scope.matches(ctx, header)
	if err != nil {
		return nil, &repositoryScopeError{cwd: header.CWD, err: err}
	}
	if !matches {
		return nil, nil
	}
	detail, err := entry.Read(ctx)
	if err != nil {
		return nil, err
	}
	if !summaryMatches(detail.Summary, scope.filter) {
		return nil, nil
	}
	return detail, nil
}
