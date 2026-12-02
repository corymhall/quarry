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
	"time"

	_ "modernc.org/sqlite" // SQLite driver for read-only OpenCode v2 snapshots.
)

func openOpenCode(ctx context.Context, path string) (*sql.DB, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	uri := url.URL{Scheme: "file", Path: absolute, RawQuery: "mode=ro"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func (catalog *Catalog) openCodeSources(ctx context.Context) ([]sessionSource, error) {
	if catalog.OpenCodeDB == "" {
		return nil, nil
	}
	if _, err := os.Stat(catalog.OpenCodeDB); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	db, err := openOpenCode(ctx, catalog.OpenCodeDB)
	if err != nil {
		return nil, fmt.Errorf("open OpenCode database: %w", err)
	}
	defer func() { _ = db.Close() }()
	// Older OpenCode databases may exist before v2 has created its tables.
	var exists int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name='session_v2'").Scan(&exists); err != nil {
		return nil, err
	}
	if exists == 0 {
		return nil, nil
	}
	rows, err := db.QueryContext(ctx, "SELECT id, directory, time_created FROM session_v2 ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	sources := []sessionSource{}
	for rows.Next() {
		var header piHeader
		var created int64
		if err := rows.Scan(&header.ID, &header.CWD, &created); err != nil {
			return nil, err
		}
		header.Timestamp = time.UnixMilli(created).UTC().Format(time.RFC3339Nano)
		sources = append(sources, sessionSource{path: catalog.OpenCodeDB, agent: "opencode", meta: header})
	}
	return sources, rows.Err()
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
	db, err := openOpenCode(ctx, path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var cwd, title string
	var parent sql.NullString
	var created, updated int64
	var revert sql.NullString
	err = tx.QueryRowContext(ctx, "SELECT directory, coalesce(title,''), parent_id, time_created, time_updated, revert FROM session_v2 WHERE id=?", id).Scan(&cwd, &title, &parent, &created, &updated, &revert)
	if err != nil {
		return nil, fmt.Errorf("read OpenCode session %q: %w", id, err)
	}
	header := piHeader{ID: id, CWD: cwd, Timestamp: time.UnixMilli(created).UTC().Format(time.RFC3339Nano), ParentSession: parent.String}
	entries, digest, err := readOpenCodeMessages(ctx, tx, id, revert.String)
	if err != nil {
		return nil, err
	}
	// Hash the logical session snapshot, never the live SQLite/WAL files.
	snapshot, _ := json.Marshal([]any{id, cwd, title, parent.String, created, updated, revert.String, digest})
	detail, err := normalizeTranscript(header, entries, "opencode", path+"#"+id, fmt.Sprintf("%x", sha256.Sum256(snapshot)))
	if err != nil {
		return nil, err
	}
	detail.Summary.SessionVersion = 2
	detail.Summary.Name = title
	if title != "" {
		detail.Summary.Title = title
	}
	detail.Summary.LastActivityAt = time.UnixMilli(updated).UTC()
	return detail, tx.Commit()
}

func readOpenCodeMessages(ctx context.Context, tx *sql.Tx, id, revert string) ([]piEntry, string, error) {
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
	entries := []piEntry{}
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
		timestamp := time.UnixMilli(created).UTC().Format(time.RFC3339Nano)
		entries = append(entries, openCodeEntries(messageID, kind, timestamp, message)...)
	}
	return entries, fmt.Sprintf("%x", hash.Sum(nil)), rows.Err()
}

func openCodeEntries(id, kind, timestamp string, message openCodeMessage) []piEntry {
	switch kind {
	case userRole, "synthetic":
		return []piEntry{messageEntry(id, timestamp, piMessage{Role: userRole, Content: jsonString(message.Text)})}
	case assistantRole:
		return openCodeAssistantEntries(id, timestamp, message)
	default:
		return []piEntry{{Type: kind, ID: id, Timestamp: timestamp}}
	}
}

func openCodeAssistantEntries(id, timestamp string, message openCodeMessage) []piEntry {
	blocks := []piContentBlock{}
	results := []piEntry{}
	for index, part := range message.Content {
		switch part.Type {
		case "text":
			blocks = append(blocks, piContentBlock{Type: "text", Text: part.Text})
		case "tool":
			arguments := part.State.Input
			if len(arguments) == 0 {
				arguments = json.RawMessage(`{}`)
			}
			blocks = append(blocks, piContentBlock{Type: "toolCall", ID: part.ID, Name: part.Name, Arguments: arguments})
			if result, ok := openCodeToolResult(fmt.Sprintf("%s:result:%d", id, index), timestamp, part); ok {
				results = append(results, result)
			}
		}
	}
	content, _ := json.Marshal(blocks)
	usage := Usage{Input: message.Tokens.Input, Output: message.Tokens.Output, CacheRead: message.Tokens.Cache.Read, CacheWrite: message.Tokens.Cache.Write}
	usage.TotalTokens = usage.Input + usage.Output + usage.CacheRead + usage.CacheWrite
	entry := messageEntry(id, timestamp, piMessage{Role: assistantRole, Content: content, Model: message.Model.ID, Provider: message.Model.ProviderID, Usage: usage})
	return append([]piEntry{entry}, results...)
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

func openCodeToolResult(id, timestamp string, part openCodePart) (piEntry, bool) {
	if part.State.Status != "completed" && part.State.Status != "error" {
		return piEntry{}, false
	}
	output := piVisibleText(part.State.Content)
	if part.State.Status == "error" {
		errorText := openCodeErrorText(part.State.Error)
		if output == "" {
			output = errorText
		} else if errorText != "" {
			output = errorText + "\n" + output
		}
	}
	result := piMessage{Role: "toolResult", ToolCallID: part.ID, Content: jsonString(output), IsError: part.State.Status == "error"}
	result.Details.Truncated = part.State.Metadata.Truncated
	return messageEntry(id, timestamp, result), true
}
