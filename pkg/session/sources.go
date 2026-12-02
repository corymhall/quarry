package session

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type sessionSource struct {
	path  string
	agent string
	meta  piHeader
}

func (source sessionSource) header() (piHeader, error) {
	switch source.agent {
	case "opencode":
		return source.meta, nil
	case codexAgent:
		record, err := readFirstRecord(source.path)
		if err != nil {
			return piHeader{}, err
		}
		var meta codexPayload
		if err := json.Unmarshal(record.Payload, &meta); err != nil {
			return piHeader{}, err
		}
		if record.Type != "session_meta" || meta.ID == "" {
			return piHeader{}, errors.New("first entry is not a Codex session header")
		}
		return piHeader{ID: meta.ID, CWD: meta.CWD, Timestamp: record.Timestamp}, nil
	default:
		return readPiHeader(source.path)
	}
}

func (source sessionSource) read(ctx context.Context) (*Detail, error) {
	switch source.agent {
	case codexAgent:
		return parseCodexSession(ctx, source.path)
	case "opencode":
		return readOpenCodeSession(ctx, source.path, source.meta.ID)
	default:
		return parsePiSessionReference(ctx, source.path)
	}
}

func readFirstRecord(path string) (codexRecord, error) {
	file, err := os.Open(path) //nolint:gosec // User-selected local transcript.
	if err != nil {
		return codexRecord{}, err
	}
	defer func() { _ = file.Close() }()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, piSessionStartSize), piSessionMaxLine)
	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			return codexRecord{}, err
		}
		return codexRecord{}, errors.New("session file is empty")
	}
	var record codexRecord
	err = json.Unmarshal(scanner.Bytes(), &record)
	return record, err
}

func parseSessionFile(ctx context.Context, path string) (*Detail, error) {
	record, err := readFirstRecord(path)
	if err != nil {
		return nil, err
	}
	switch record.Type {
	case "session":
		return parsePiSessionReference(ctx, path)
	case "session_meta":
		return parseCodexSession(ctx, path)
	default:
		return nil, fmt.Errorf("unsupported session header %q", record.Type)
	}
}

func (catalog *Catalog) sessionSources(ctx context.Context, agent string) ([]sessionSource, error) {
	var paths []string
	var err error
	if agent == "" || agent == piAgent {
		paths, err = catalog.piSessionPaths(ctx)
	}
	if err != nil {
		return nil, err
	}
	sources := make([]sessionSource, 0, len(paths))
	for _, path := range paths {
		sources = append(sources, sessionSource{path: path, agent: piAgent})
	}
	if agent == "" || agent == codexAgent {
		codex, err := catalog.codexSources(ctx)
		if err != nil {
			return nil, err
		}
		sources = append(sources, codex...)
	}

	if agent != "" && agent != "opencode" {
		return sources, nil
	}
	openCode, err := catalog.openCodeSources(ctx)
	if err != nil {
		return nil, err
	}
	return append(sources, openCode...), nil
}

// normalizeTranscript reuses the shared turn, tool-pairing, and item builder.
func normalizeTranscript(header piHeader, entries []piEntry, agent, path, digest string) (*Detail, error) {
	detail, err := normalizeBranch(header, entries)
	if err != nil {
		return nil, err
	}
	detail.Summary.Agent = agent
	detail.Summary.FilePath = path
	detail.Summary.SHA256 = digest
	if len(entries) > 0 {
		detail.Summary.ActiveLeafID = entries[len(entries)-1].ID
	}
	if len(detail.Turns) == 0 && detail.Summary.Name == "" {
		detail.Summary.Title = agent + " session " + shortID(header.ID)
	}
	return detail, nil
}

func messageEntry(id, timestamp string, message piMessage) piEntry {
	raw, _ := json.Marshal(message)
	return piEntry{Type: messageEntryType, ID: id, Timestamp: timestamp, Message: raw}
}

func (catalog *Catalog) codexSources(ctx context.Context) ([]sessionSource, error) {
	if catalog.CodexDir == "" {
		return nil, nil
	}
	sources := []sessionSource{}
	for _, directory := range []string{"sessions", "archived_sessions"} {
		err := filepath.WalkDir(filepath.Join(catalog.CodexDir, directory), func(path string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if !entry.IsDir() && filepath.Ext(path) == ".jsonl" {
				sources = append(sources, sessionSource{path: path, agent: codexAgent})
			}
			return nil
		})
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("scan Codex sessions: %w", err)
		}
	}
	return sources, nil
}
