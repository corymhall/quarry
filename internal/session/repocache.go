package session

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
)

// RepoCachePathEnv overrides the default repository-identity cache file path
// ($XDG_CACHE_HOME/quarry/repo-cache.json). Setting it to an empty string
// disables persistent caching.
const RepoCachePathEnv = "QUARRY_REPO_CACHE"

const repoCacheVersion = 1

type repoCacheData struct {
	Version int                       `json:"version"`
	Entries map[string]repoCacheEntry `json:"entries"`
}

type repoCacheEntry struct {
	CommonDir  string   `json:"common_dir,omitempty"`
	RemoteURLs []string `json:"remote_urls,omitempty"`
	NotRepo    bool     `json:"not_repo,omitempty"`
}

type repoCache struct {
	path    string
	entries map[string]repoCacheEntry
	updates map[string]repoCacheEntry
}

func loadRepoCache(path string) *repoCache {
	if path == "" {
		return nil
	}
	return &repoCache{
		path:    path,
		entries: readRepoCacheData(path),
		updates: make(map[string]repoCacheEntry),
	}
}

func readRepoCacheData(path string) map[string]repoCacheEntry {
	data, err := os.ReadFile(path) //nolint:gosec // User-configured Quarry cache file path.
	if err != nil {
		return make(map[string]repoCacheEntry)
	}
	var decoded repoCacheData
	if err := json.Unmarshal(data, &decoded); err != nil || decoded.Version != repoCacheVersion || decoded.Entries == nil {
		return make(map[string]repoCacheEntry)
	}
	return decoded.Entries
}

func (cache *repoCache) lookup(dir string) (repoCacheEntry, bool) {
	if cache == nil || dir == "" {
		return repoCacheEntry{}, false
	}
	entry, ok := cache.entries[normalizedDirectory(dir)]
	return entry, ok
}

func (cache *repoCache) record(dir string, entry repoCacheEntry) {
	if cache == nil || dir == "" {
		return
	}
	norm := normalizedDirectory(dir)
	if existing, ok := cache.entries[norm]; ok && repoCacheEntryEqual(existing, entry) {
		return
	}
	cache.entries[norm] = entry
	cache.updates[norm] = entry
}

func (cache *repoCache) save() {
	if cache == nil || cache.path == "" || len(cache.updates) == 0 {
		return
	}
	dir := filepath.Dir(cache.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	merged := readRepoCacheData(cache.path)
	maps.Copy(merged, cache.updates)
	encoded, err := json.MarshalIndent(repoCacheData{
		Version: repoCacheVersion,
		Entries: merged,
	}, "", "  ")
	if err != nil {
		return
	}
	encoded = append(encoded, '\n')
	tmpFile, err := os.CreateTemp(dir, ".repo-cache-*.tmp")
	if err != nil {
		return
	}
	tmpPath := tmpFile.Name()
	if _, err := tmpFile.Write(encoded); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return
	}
	if err := os.Rename(tmpPath, cache.path); err != nil {
		_ = os.Remove(tmpPath)
	}
}

func repoCacheEntryEqual(left, right repoCacheEntry) bool {
	return left.CommonDir == right.CommonDir &&
		left.NotRepo == right.NotRepo &&
		slices.Equal(left.RemoteURLs, right.RemoteURLs)
}
