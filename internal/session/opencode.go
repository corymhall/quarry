package session

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite" // SQLite driver for read-only OpenCode v2 snapshots.
)

const (
	// OpenCodeDBEnv overrides the default OpenCode v2 SQLite database path.
	OpenCodeDBEnv = "QUARRY_OPENCODE_DB"

	openCodeAgent = "opencode"
)

// OpenCodeAdapter discovers and reads OpenCode v2 sessions from SQLite.
type OpenCodeAdapter struct {
	DBPath string
}

// NewOpenCodeAdapter returns an adapter for an OpenCode v2 SQLite database.
func NewOpenCodeAdapter(dbPath string) *OpenCodeAdapter {
	return &OpenCodeAdapter{DBPath: dbPath}
}

// Name returns the canonical agent identifier for OpenCode.
func (adapter *OpenCodeAdapter) Name() string { return openCodeAgent }

// OpenScan opens one read-only SQLite connection for the duration of the scan.
func (adapter *OpenCodeAdapter) OpenScan(ctx context.Context) (SessionScan, error) {
	if adapter.DBPath == "" {
		return staticScan{}, nil
	}
	if _, err := os.Stat(adapter.DBPath); errors.Is(err, os.ErrNotExist) {
		return staticScan{}, nil
	} else if err != nil {
		return nil, err
	}
	db, err := openReadOnlySQLite(ctx, adapter.DBPath)
	if err != nil {
		return nil, fmt.Errorf("open OpenCode database: %w", err)
	}
	entries, err := listOpenCodeEntries(ctx, db, adapter.DBPath)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	if len(entries) == 0 {
		_ = db.Close()
		return staticScan{}, nil
	}
	return &openCodeScan{db: db, entries: entries}, nil
}

// ReadReference parses a direct `<path>.db#<session-id>` reference.
func (adapter *OpenCodeAdapter) ReadReference(ctx context.Context, reference string) (*Detail, bool, error) {
	path, id, ok := strings.Cut(reference, "#")
	if !ok || filepath.Ext(path) != ".db" {
		return nil, false, nil
	}
	detail, err := readOpenCodeSession(ctx, path, id)
	return detail, true, err
}

type openCodeScan struct {
	db      *sql.DB
	entries []SessionEntry
}

func (scan *openCodeScan) Entries() []SessionEntry { return scan.entries }
func (scan *openCodeScan) Close() error            { return scan.db.Close() }

type openCodeSessionEntry struct {
	db     *sql.DB
	dbPath string
	header SessionHeader
}

func (entry openCodeSessionEntry) Reference() string {
	return entry.dbPath + "#" + entry.header.ID
}

func (entry openCodeSessionEntry) Header() (SessionHeader, error) {
	return entry.header, nil
}

func (entry openCodeSessionEntry) Read(ctx context.Context) (*Detail, error) {
	return readOpenCodeSessionWithDB(ctx, entry.db, entry.dbPath, entry.header.ID)
}

func openReadOnlySQLite(ctx context.Context, path string) (*sql.DB, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	db, err := openAndProbeSQLite(ctx, absolute, "mode=ro")
	if err == nil {
		return db, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	// Read-only container mounts cannot create or mmap a WAL -shm file, so fall
	// back to immutable=1 when the regular mode=ro open fails.
	immutableDB, immutableErr := openAndProbeSQLite(ctx, absolute, "mode=ro&immutable=1")
	if immutableErr == nil {
		return immutableDB, nil
	}
	return nil, err
}

func openAndProbeSQLite(ctx context.Context, absolute, rawQuery string) (*sql.DB, error) {
	uri := url.URL{Scheme: "file", Path: absolute, RawQuery: rawQuery}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	var count int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master").Scan(&count); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func listOpenCodeEntries(ctx context.Context, db *sql.DB, dbPath string) ([]SessionEntry, error) {
	// Older OpenCode databases may exist before v2 has created its tables.
	var exists int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name='session_v2'").Scan(&exists); err != nil {
		return nil, err
	}
	if exists == 0 {
		return nil, nil
	}
	rows, err := db.QueryContext(ctx, "SELECT id, directory, time_created, coalesce(time_updated, 0), coalesce(parent_id, '') FROM session_v2 ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	entries := make([]SessionEntry, 0)
	for rows.Next() {
		var header SessionHeader
		var created, updated int64
		var parentID string
		if err := rows.Scan(&header.ID, &header.CWD, &created, &updated, &parentID); err != nil {
			return nil, err
		}
		if parentID != "" {
			continue
		}
		header.Agent = openCodeAgent
		header.StartedAt = time.UnixMilli(created).UTC().Format(time.RFC3339Nano)
		if updated > 0 {
			header.LastActivityAt = time.UnixMilli(updated).UTC()
		}
		entries = append(entries, openCodeSessionEntry{db: db, dbPath: dbPath, header: header})
	}
	return entries, rows.Err()
}

type openCodeMessage struct {
	Text  string `json:"text"`
	Model struct {
		ID         string `json:"id"`
		ProviderID string `json:"providerID"`
	} `json:"model"`
	Content []openCodePart `json:"content"`
	Tokens  struct {
		Input  int64 `json:"input"`
		Output int64 `json:"output"`
		Cache  struct {
			Read  int64 `json:"read"`
			Write int64 `json:"write"`
		} `json:"cache"`
	} `json:"tokens"`
}

type openCodePart struct {
	Type  string `json:"type"`
	ID    string `json:"id"`
	Name  string `json:"name"`
	Text  string `json:"text"`
	State struct {
		Status   string          `json:"status"`
		Input    json.RawMessage `json:"input"`
		Content  json.RawMessage `json:"content"`
		Error    json.RawMessage `json:"error"`
		Metadata struct {
			Truncated bool `json:"truncated"`
		} `json:"metadata"`
	} `json:"state"`
}

func readOpenCodeSession(ctx context.Context, path, id string) (*Detail, error) {
	db, err := openReadOnlySQLite(ctx, path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	return readOpenCodeSessionWithDB(ctx, db, path, id)
}

func readOpenCodeSessionWithDB(ctx context.Context, db *sql.DB, path, id string) (*Detail, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var cwd, title string
	var parent, revert sql.NullString
	var created, updated int64
	err = tx.QueryRowContext(
		ctx,
		"SELECT directory, coalesce(title,''), parent_id, time_created, time_updated, revert FROM session_v2 WHERE id=?",
		id,
	).Scan(&cwd, &title, &parent, &created, &updated, &revert)
	if err != nil {
		return nil, fmt.Errorf("read OpenCode session %q: %w", id, err)
	}

	events, digest, err := readOpenCodeMessages(ctx, tx, id, revert.String)
	if err != nil {
		return nil, err
	}
	// Hash the logical session snapshot, never the live SQLite/WAL files.
	snapshot, _ := json.Marshal([]any{id, cwd, title, parent.String, created, updated, revert.String, digest})
	header := SessionHeader{
		ID:             id,
		Agent:          openCodeAgent,
		CWD:            cwd,
		Name:           title,
		StartedAt:      time.UnixMilli(created).UTC().Format(time.RFC3339Nano),
		ParentSession:  parent.String,
		SessionVersion: 2,
		FilePath:       path + "#" + id,
		SHA256:         fmt.Sprintf("%x", sha256.Sum256(snapshot)),
	}
	detail, err := buildDetail(header, events)
	if err != nil {
		return nil, err
	}
	detail.Summary.LastActivityAt = time.UnixMilli(updated).UTC()
	return detail, tx.Commit()
}

func readOpenCodeMessages(ctx context.Context, tx *sql.Tx, id, revert string) ([]transcriptEvent, string, error) {
	rows, err := tx.QueryContext(ctx, "SELECT id, type, time_created, data FROM session_message WHERE session_id=? ORDER BY seq", id)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = rows.Close() }()

	var boundary struct {
		MessageID string `json:"messageID"`
	}
	if revert != "" {
		if err := json.Unmarshal([]byte(revert), &boundary); err != nil {
			return nil, "", fmt.Errorf("decode OpenCode revert: %w", err)
		}
	}

	events := make([]transcriptEvent, 0)
	hash := sha256.New()
	encoder := json.NewEncoder(hash)
	for rows.Next() {
		var messageID, kind, raw string
		var created int64
		if err := rows.Scan(&messageID, &kind, &created, &raw); err != nil {
			return nil, "", err
		}
		if messageID == boundary.MessageID {
			break
		}
		if err := encoder.Encode([]any{messageID, kind, created, raw}); err != nil {
			return nil, "", err
		}
		var message openCodeMessage
		if err := json.Unmarshal([]byte(raw), &message); err != nil {
			return nil, "", fmt.Errorf("decode OpenCode message %s: %w", messageID, err)
		}
		events = append(events, openCodeEvents(messageID, kind, time.UnixMilli(created).UTC(), message)...)
	}
	return events, fmt.Sprintf("%x", hash.Sum(nil)), rows.Err()
}

func openCodeEvents(id, kind string, timestamp time.Time, message openCodeMessage) []transcriptEvent {
	switch kind {
	case userRole, "synthetic":
		return []transcriptEvent{{ID: id, Timestamp: timestamp, Kind: eventUser, Text: message.Text}}
	case assistantRole:
		return openCodeAssistantEvents(id, timestamp, message)
	default:
		return []transcriptEvent{{ID: id, Timestamp: timestamp, Kind: eventOther}}
	}
}

func openCodeAssistantEvents(id string, timestamp time.Time, message openCodeMessage) []transcriptEvent {
	textParts := make([]string, 0)
	calls := make([]toolCallEvent, 0)
	results := make([]transcriptEvent, 0)
	for index, part := range message.Content {
		switch part.Type {
		case "text":
			if part.Text != "" {
				textParts = append(textParts, part.Text)
			}
		case "tool":
			arguments := part.State.Input
			if len(arguments) == 0 {
				arguments = json.RawMessage(`{}`)
			}
			calls = append(calls, toolCallEvent{ID: part.ID, Name: part.Name, Arguments: arguments})
			if result, ok := openCodeToolResult(fmt.Sprintf("%s:result:%d", id, index), timestamp, part); ok {
				results = append(results, result)
			}
		}
	}
	usage := Usage{
		Input:      message.Tokens.Input,
		Output:     message.Tokens.Output,
		CacheRead:  message.Tokens.Cache.Read,
		CacheWrite: message.Tokens.Cache.Write,
	}
	usage.TotalTokens = usage.Input + usage.Output + usage.CacheRead + usage.CacheWrite
	assistant := transcriptEvent{
		ID:        id,
		Timestamp: timestamp,
		Kind:      eventAssistant,
		Text:      strings.Join(textParts, "\n"),
		Provider:  message.Model.ProviderID,
		ModelID:   message.Model.ID,
		Usage:     usage,
		ToolCalls: calls,
	}
	return append([]transcriptEvent{assistant}, results...)
}

func openCodeToolResult(id string, timestamp time.Time, part openCodePart) (transcriptEvent, bool) {
	if part.State.Status != "completed" && part.State.Status != "error" {
		return transcriptEvent{}, false
	}
	output := extractVisibleText(part.State.Content)
	if part.State.Status == "error" {
		errorText := openCodeErrorText(part.State.Error)
		if output == "" {
			output = errorText
		} else if errorText != "" {
			output = errorText + "\n" + output
		}
	}
	return transcriptEvent{
		ID:        id,
		Timestamp: timestamp,
		Kind:      eventToolResult,
		Result: &toolResultEvent{
			CallID:    part.ID,
			Output:    output,
			IsError:   part.State.Status == "error",
			Truncated: part.State.Metadata.Truncated,
		},
	}, true
}

func openCodeErrorText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var value struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &value) == nil && value.Message != "" {
		return value.Message
	}
	return string(raw)
}
