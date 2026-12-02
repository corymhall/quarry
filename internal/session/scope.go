package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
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
		scope.commonDir = common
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
	return scope.repositoryMatches(ctx, header.CWD)
}

func (scope *sessionScope) repositoryMatches(ctx context.Context, cwd string) (bool, error) {
	identity, ok := scope.identities[cwd]
	if !ok {
		identity.commonDir, identity.err = gitCommonDir(ctx, cwd)
		scope.identities[cwd] = identity
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	// Path selection needs Git evidence, never an inferred worktree path.
	if scope.commonDir != "" {
		if identity.err != nil && scope.reportUnresolved {
			return false, identity.err
		}
		return identity.commonDir == scope.commonDir, nil
	}
	name := repositoryFromCWD(cwd)
	if identity.commonDir != "" {
		name = gitRepositoryName(identity.commonDir)
	}
	return strings.EqualFold(name, scope.filter.Repository), nil
}

func gitRepositoryName(common string) string {
	name := filepath.Base(common)
	if name == ".git" {
		name = filepath.Base(filepath.Dir(common))
	}
	return strings.TrimSuffix(name, ".git")
}

func normalizedDirectory(path string) string {
	if path == "" {
		return ""
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	return absolute
}

func gitCommonDir(ctx context.Context, directory string) (string, error) {
	if directory == "" {
		return "", errors.New("session working directory is empty")
	}
	command := exec.CommandContext(ctx, "git", "-C", directory, "rev-parse", "--path-format=absolute", "--git-common-dir") //nolint:gosec // Fixed read-only Git command; directory is a separate argument.
	// Caller Git location overrides must not change the saved session's identity.
	for _, value := range os.Environ() {
		key, _, _ := strings.Cut(value, "=")
		switch key {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_CEILING_DIRECTORIES", "GIT_DISCOVERY_ACROSS_FILESYSTEM", "LC_ALL":
			continue
		}
		command.Env = append(command.Env, value)
	}
	// Git uses exit code 128 for both non-repositories and access failures.
	// Fix the locale to recognize only the normal exclusion; keep all other
	// failures as unresolved identity rather than guessing membership.
	command.Env = append(command.Env, "LC_ALL=C")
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
