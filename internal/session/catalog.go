package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Catalog discovers, searches, and reads local coding-agent sessions across
// registered agent adapters.
type Catalog struct {
	adapters      []AgentAdapter
	repoCachePath string
}

// NewCatalog returns a catalog backed by the given agent adapters.
func NewCatalog(adapters ...AgentAdapter) *Catalog {
	return &Catalog{adapters: adapters}
}

// SetRepoCachePath sets the path used to persist observed directory mappings
// across scans. Passing an empty string disables persistent caching.
func (catalog *Catalog) SetRepoCachePath(path string) {
	catalog.repoCachePath = path
}

// DefaultCatalog returns a catalog configured for the standard local agent
// stores (Pi, Codex, OpenCode v2, and agy), honoring QUARRY_* environment
// overrides.
func DefaultCatalog() *Catalog {
	home, _ := os.UserHomeDir()
	data := envPath("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	var cachePath string
	if value, ok := os.LookupEnv(RepoCachePathEnv); ok {
		cachePath = value
	} else if cacheHome := os.Getenv("XDG_CACHE_HOME"); cacheHome != "" {
		cachePath = filepath.Join(cacheHome, "quarry", "repo-cache.json")
	} else if home != "" {
		cachePath = filepath.Join(home, ".cache", "quarry", "repo-cache.json")
	}
	catalog := NewCatalog(
		NewPiAdapter(envPath(PiSessionsDirEnv, filepath.Join(home, ".pi", "agent", "sessions"))),
		NewCodexAdapter(envPath(CodexDirEnv, envPath("CODEX_HOME", filepath.Join(home, ".codex")))),
		NewOpenCodeAdapter(envPath(OpenCodeDBEnv, filepath.Join(data, "opencode", "opencode.db"))),
		NewAgyAdapter(envPath(AgyDirEnv, filepath.Join(home, ".gemini", "antigravity-cli"))),
	)
	catalog.SetRepoCachePath(cachePath)
	return catalog
}

func envPath(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

// AgentNames returns the canonical names of all registered adapters.
func (catalog *Catalog) AgentNames() []string {
	names := make([]string, 0, len(catalog.adapters))
	for _, adapter := range catalog.adapters {
		names = append(names, adapter.Name())
	}
	return names
}

// HasAgent reports whether the catalog has a registered adapter with name.
func (catalog *Catalog) HasAgent(name string) bool {
	for _, adapter := range catalog.adapters {
		if adapter.Name() == name {
			return true
		}
	}
	return false
}

func (catalog *Catalog) selectedAdapters(agent string) ([]AgentAdapter, error) {
	if agent == "" {
		return catalog.adapters, nil
	}
	for _, adapter := range catalog.adapters {
		if adapter.Name() == agent {
			return []AgentAdapter{adapter}, nil
		}
	}
	return nil, fmt.Errorf("unknown agent %q; use %s", agent, strings.Join(catalog.AgentNames(), ", "))
}

// List returns matching summaries ordered by newest activity first.
func (catalog *Catalog) List(ctx context.Context, filter ListFilter) ([]Summary, error) {
	summaries := make([]Summary, 0)
	_, err := catalog.scan(ctx, filter, false, func(detail *Detail) error {
		summaries = append(summaries, detail.Summary)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(summaries, func(i, j int) bool {
		if summaries[i].LastActivityAt.Equal(summaries[j].LastActivityAt) {
			return summaries[i].ID < summaries[j].ID
		}
		return summaries[i].LastActivityAt.After(summaries[j].LastActivityAt)
	})
	if filter.Limit > 0 && len(summaries) > filter.Limit {
		summaries = summaries[:filter.Limit]
	}
	return summaries, nil
}

// Get resolves a direct session reference (file path or store URI), full ID, or
// unambiguous ID prefix across registered adapters. Unreadable unrelated files
// are skipped during ID lookup rather than blocking access to valid sessions.
func (catalog *Catalog) Get(ctx context.Context, reference string) (*Detail, error) {
	if reference == "" {
		return nil, errors.New("session reference is empty")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for _, adapter := range catalog.adapters {
		detail, matched, err := adapter.ReadReference(ctx, reference)
		if matched {
			return detail, err
		}
	}
	if filepath.Ext(reference) == jsonlExt {
		return nil, fmt.Errorf("unsupported session file %q", reference)
	}
	return catalog.getByID(ctx, reference)
}

func (catalog *Catalog) getByID(ctx context.Context, reference string) (*Detail, error) {
	var scans []SessionScan
	defer func() {
		for _, scan := range scans {
			_ = scan.Close()
		}
	}()

	var matches []SessionEntry
	var firstHeaderErr error
	unreadableCount := 0
	for _, adapter := range catalog.adapters {
		scan, err := adapter.OpenScan(ctx)
		if err != nil {
			return nil, err
		}
		scans = append(scans, scan)
		found, unreadable, firstErr, err := matchEntriesByID(ctx, scan.Entries(), reference)
		if err != nil {
			return nil, err
		}
		matches = append(matches, found...)
		unreadableCount += unreadable
		if firstHeaderErr == nil {
			firstHeaderErr = firstErr
		}
	}
	if len(matches) == 0 {
		if unreadableCount > 0 {
			return nil, fmt.Errorf("session %q not found (%d unreadable session file(s); first error: %w)", reference, unreadableCount, firstHeaderErr)
		}
		return nil, fmt.Errorf("session %q not found", reference)
	}
	if len(matches) > 1 {
		return nil, fmt.Errorf("session reference %q is ambiguous; use a path or more of the ID", reference)
	}
	return matches[0].Read(ctx)
}

func matchEntriesByID(ctx context.Context, entries []SessionEntry, reference string) (matches []SessionEntry, unreadable int, firstErr, fatalErr error) {
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, 0, nil, err
		}
		header, err := entry.Header()
		if err != nil {
			unreadable++
			if firstErr == nil {
				firstErr = fmt.Errorf("read session header %s: %w", entry.Reference(), err)
			}
			continue
		}
		if header.IsSubagent {
			continue
		}
		if header.ID == reference || strings.HasPrefix(header.ID, reference) {
			matches = append(matches, entry)
		}
	}
	return matches, unreadable, firstErr, nil
}

func summaryMatches(summary Summary, filter ListFilter) bool {
	if filter.Since != nil && summary.LastActivityAt.Before(*filter.Since) {
		return false
	}
	if filter.Until != nil && summary.LastActivityAt.After(*filter.Until) {
		return false
	}
	if filter.Model != "" && !strings.EqualFold(summary.ModelID, filter.Model) {
		return false
	}
	if filter.Named && summary.Name == "" {
		return false
	}
	if filter.Tool != "" {
		for _, name := range summary.ToolNames {
			if strings.EqualFold(name, filter.Tool) {
				return true
			}
		}
		return false
	}
	return true
}
