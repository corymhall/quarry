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
	"slices"
	"strings"
	"time"
)

// sessionScope caches Git identity lookups and normalized directory filters for
// one catalog scan.
type sessionScope struct {
	filter           ListFilter
	normCWD          string
	normCWDTree      string
	commonDir        string
	remoteURLs       map[string]bool
	targetNames      map[string]bool
	reportUnresolved bool
	identities       map[string]gitIdentity
	commonRemotes    map[string][]string
	cache            *repoCache
}

type gitIdentity struct {
	commonDir  string
	remoteURLs []string
	fromCache  bool
	missing    bool
	err        error
}

type heuristicMatchKind int

const (
	heuristicUnrelated heuristicMatchKind = iota
	heuristicAmbiguous
	heuristicMatch
)

func newSessionScope(ctx context.Context, filter ListFilter, repoCachePath string) (*sessionScope, error) {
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
	scope.cache = loadRepoCache(repoCachePath)
	scope.commonRemotes = make(map[string][]string)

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
		scope.targetNames = repositoryTargetNames(common, remotes)
	}
	return scope, nil
}

func repositoryTargetNames(common string, remotes map[string]bool) map[string]bool {
	names := make(map[string]bool)
	if name := strings.ToLower(gitRepositoryName(common)); name != "" {
		names[name] = true
	}
	for norm := range remotes {
		if base := strings.ToLower(path.Base(norm)); base != "" && base != "." && base != "/" {
			names[base] = true
		}
	}
	return names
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
	if !scope.matchesTimePreFilter(header) {
		return false, nil
	}
	if scope.filter.Repository == "" {
		return true, nil
	}
	return scope.repositoryMatches(ctx, header)
}

func (scope *sessionScope) matchesTimePreFilter(header SessionHeader) bool {
	if scope.filter.Since == nil && scope.filter.Until == nil {
		return true
	}
	startedAt, startedErr := parseTimestamp(header.StartedAt)
	if !scope.matchesUntilPreFilter(header, startedAt, startedErr == nil) {
		return false
	}
	return scope.matchesSincePreFilter(header, startedAt, startedErr == nil)
}

func (scope *sessionScope) matchesUntilPreFilter(header SessionHeader, startedAt time.Time, hasStarted bool) bool {
	if scope.filter.Until == nil {
		return true
	}
	if !header.LastActivityAt.IsZero() {
		return !header.LastActivityAt.After(*scope.filter.Until)
	}
	if hasStarted && startedAt.After(*scope.filter.Until) {
		return false
	}
	return true
}

func (scope *sessionScope) matchesSincePreFilter(header SessionHeader, startedAt time.Time, hasStarted bool) bool {
	if scope.filter.Since == nil {
		return true
	}
	if !header.LastActivityAt.IsZero() {
		return !header.LastActivityAt.Before(*scope.filter.Since)
	}
	if header.FilePath == "" {
		return true
	}
	tailTS, ok := readLastJSONLTimestamp(header.FilePath)
	if !ok {
		return true
	}
	latest := tailTS
	if hasStarted && startedAt.After(latest) {
		latest = startedAt
	}
	return !latest.Before(*scope.filter.Since)
}

func (scope *sessionScope) repositoryMatches(ctx context.Context, header SessionHeader) (bool, error) {
	if header.NoWorkspace && header.CWD == "" {
		if scope.commonDir != "" && scope.reportUnresolved {
			return false, errNotGitRepository
		}
		return false, nil
	}
	cwd := header.CWD
	identity := scope.lookupGitIdentity(ctx, cwd)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if scope.commonDir != "" {
		return scope.matchByPath(identity, cwd, header.RepoURL)
	}
	name := repositoryFromCWD(cwd)
	switch {
	case identity.commonDir != "":
		name = gitRepositoryName(identity.commonDir)
	case !errors.Is(identity.err, errNotGitRepository) && header.RepoURL != "":
		if norm := normalizeGitRemoteURL(header.RepoURL); norm != "" {
			name = path.Base(norm)
		}
	case identity.missing:
		if inferred := inferredDeletedRepoName(cwd); inferred != "" {
			name = inferred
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
		identity := scope.resolveDeletedDirectory(ctx, directory)
		scope.identities[directory] = identity
		return identity
	}
	common, err := gitCommonDir(ctx, directory)
	var identity gitIdentity
	switch {
	case err == nil && common != "":
		remotes := scope.lookupCommonRemotes(ctx, common)
		if ctx.Err() != nil {
			return gitIdentity{err: ctx.Err()}
		}
		identity = gitIdentity{commonDir: common, remoteURLs: remotes}
		scope.cache.record(directory, repoCacheEntry{CommonDir: common, RemoteURLs: remotes})
	case errors.Is(err, errNotGitRepository):
		identity = gitIdentity{err: errNotGitRepository}
		scope.cache.record(directory, repoCacheEntry{NotRepo: true})
	default:
		identity = gitIdentity{err: err}
	}
	scope.identities[directory] = identity
	return identity
}

func (scope *sessionScope) resolveDeletedDirectory(ctx context.Context, directory string) gitIdentity {
	if entry, ok := scope.cache.lookup(directory); ok {
		if entry.NotRepo {
			return gitIdentity{err: errNotGitRepository, fromCache: true}
		}
		if entry.CommonDir != "" {
			return gitIdentity{
				commonDir:  entry.CommonDir,
				remoteURLs: entry.RemoteURLs,
				fromCache:  true,
			}
		}
	}
	return scope.resolveMissingDirectory(ctx, directory)
}

func (scope *sessionScope) lookupCommonRemotes(ctx context.Context, commonDir string) []string {
	if remotes, ok := scope.commonRemotes[commonDir]; ok {
		return remotes
	}
	remoteMap, err := gitRemoteURLs(ctx, commonDir)
	if ctx.Err() != nil {
		return nil
	}
	if err != nil || len(remoteMap) == 0 {
		scope.commonRemotes[commonDir] = nil
		return nil
	}
	remotes := make([]string, 0, len(remoteMap))
	for norm := range remoteMap {
		remotes = append(remotes, norm)
	}
	slices.Sort(remotes)
	scope.commonRemotes[commonDir] = remotes
	return remotes
}

func (scope *sessionScope) resolveMissingDirectory(ctx context.Context, directory string) gitIdentity {
	if ancestor := nearestExistingDir(directory); ancestor != "" {
		ancestorIdentity := scope.lookupGitIdentity(ctx, ancestor)
		if ctx.Err() != nil {
			return gitIdentity{err: ctx.Err()}
		}
		if ancestorIdentity.err == nil && ancestorIdentity.commonDir != "" {
			return ancestorIdentity
		}
	}
	// If the nearest existing ancestor is not a Git repository, keep membership
	// unresolved rather than falsely marking a deleted directory non-repository.
	return gitIdentity{err: fmt.Errorf("working directory %q does not exist", directory), missing: true}
}

func (scope *sessionScope) matchByPath(identity gitIdentity, cwd, repoURL string) (bool, error) {
	if identity.commonDir != "" {
		// Distinct live clones on disk match by commonDir alone; deleted
		// checkouts recovered from cache also match re-cloned repos by remote URL.
		return identity.commonDir == scope.commonDir || (identity.fromCache && scope.matchesAnyRemote(identity.remoteURLs)), nil
	}
	if errors.Is(identity.err, errNotGitRepository) {
		return scope.reportNotRepository()
	}
	// When the saved working directory is gone, fall back to a recorded remote
	// URL (such as Codex's git.repository_url) if the target repo has remotes.
	if repoURL != "" && len(scope.remoteURLs) > 0 {
		if norm := normalizeGitRemoteURL(repoURL); norm != "" {
			return scope.remoteURLs[norm], nil
		}
	}
	if identity.missing {
		switch scope.matchDeletedByHeuristic(cwd) {
		case heuristicMatch:
			return true, nil
		case heuristicUnrelated:
			return false, nil
		case heuristicAmbiguous:
		}
	}
	if identity.err != nil && scope.reportUnresolved {
		return false, identity.err
	}
	return false, nil
}

func (scope *sessionScope) reportNotRepository() (bool, error) {
	if scope.reportUnresolved {
		return false, errNotGitRepository
	}
	return false, nil
}

func (scope *sessionScope) matchesAnyRemote(remoteURLs []string) bool {
	if len(scope.remoteURLs) == 0 {
		return false
	}
	for _, norm := range remoteURLs {
		if scope.remoteURLs[norm] {
			return true
		}
	}
	return false
}

func (scope *sessionScope) matchDeletedByHeuristic(cwd string) heuristicMatchKind {
	candidates := deletedPathCandidates(cwd)
	if len(candidates) == 0 {
		return heuristicAmbiguous
	}
	if slices.ContainsFunc(candidates, func(candidate string) bool {
		return scope.targetNames[candidate]
	}) {
		return heuristicMatch
	}
	if slices.ContainsFunc(candidates, scope.hasAmbiguousTargetPrefix) {
		return heuristicAmbiguous
	}
	return heuristicUnrelated
}

func (scope *sessionScope) hasAmbiguousTargetPrefix(candidate string) bool {
	for target := range scope.targetNames {
		if strings.HasPrefix(candidate, target+"-") ||
			strings.HasPrefix(candidate, target+".") ||
			strings.HasPrefix(candidate, target+"_") {
			return true
		}
	}
	return false
}

func deletedPathCandidates(cwd string) []string {
	if worktreeRepo := worktreeRepoSegment(cwd); worktreeRepo != "" {
		return []string{strings.ToLower(worktreeRepo)}
	}
	clean := filepath.Clean(cwd)
	if ancestor := nearestExistingDir(clean); ancestor != "" {
		if segments := relativePathSegments(ancestor, clean); len(segments) > 0 {
			return segments
		}
	}
	if base := cleanBaseName(clean); base != "" {
		return []string{strings.ToLower(base)}
	}
	return nil
}

func relativePathSegments(ancestor, target string) []string {
	rel, err := filepath.Rel(ancestor, target)
	if err != nil {
		return nil
	}
	var segments []string
	for segment := range strings.SplitSeq(filepath.ToSlash(rel), "/") {
		if segment != "" && segment != "." && segment != ".." {
			segments = append(segments, strings.ToLower(segment))
		}
	}
	return segments
}

func inferredDeletedRepoName(cwd string) string {
	if worktreeRepo := worktreeRepoSegment(cwd); worktreeRepo != "" {
		return worktreeRepo
	}
	return cleanBaseName(filepath.Clean(cwd))
}

func worktreeRepoSegment(cwd string) string {
	segments := strings.Split(filepath.ToSlash(filepath.Clean(cwd)), "/")
	for index := 1; index < len(segments); index++ {
		if segments[index] == ".worktrees" && segments[index-1] != "" && segments[index-1] != ".git" {
			return segments[index-1]
		}
	}
	return ""
}

func cleanBaseName(clean string) string {
	base := filepath.Base(clean)
	if base == "." || base == "/" || base == string(filepath.Separator) {
		return ""
	}
	return base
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
	scope, err := newSessionScope(ctx, filter, catalog.repoCachePath)
	if err != nil {
		return nil, err
	}
	defer scope.cache.save()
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
	if header.IsSubagent {
		return nil, nil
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
