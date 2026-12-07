package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// PiSessionsDirEnv overrides Pi's standard session directory.
	PiSessionsDirEnv = "QUARRY_PI_SESSIONS_DIR"

	piAgent          = "pi"
	assistantRole    = "assistant"
	userRole         = "user"
	messageEntryType = "message"
)

// PiAdapter discovers and parses Pi JSONL session files.
type PiAdapter struct {
	Dir string
}

// NewPiAdapter returns an adapter for Pi sessions stored under dir.
func NewPiAdapter(dir string) *PiAdapter {
	return &PiAdapter{Dir: dir}
}

// Name returns the canonical agent identifier for Pi.
func (adapter *PiAdapter) Name() string { return piAgent }

// OpenScan discovers Pi JSONL session files under adapter.Dir.
func (adapter *PiAdapter) OpenScan(ctx context.Context) (SessionScan, error) {
	if adapter.Dir == "" {
		return staticScan{}, nil
	}
	entries := make([]SessionEntry, 0)
	err := filepath.WalkDir(adapter.Dir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !entry.IsDir() && filepath.Ext(path) == jsonlExt {
			entries = append(entries, piSessionEntry{path: path})
		}
		return nil
	})
	if errors.Is(err, os.ErrNotExist) {
		return staticScan{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("scan Pi sessions: %w", err)
	}
	return staticScan{entries: entries}, nil
}

// ReadReference parses a direct Pi JSONL file path when its header matches Pi.
func (adapter *PiAdapter) ReadReference(ctx context.Context, reference string) (*Detail, bool, error) {
	if filepath.Ext(reference) != jsonlExt {
		return nil, false, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, true, err
	}
	firstLine, err := readFirstJSONLLine(reference)
	if err != nil {
		return nil, true, err
	}
	var peek struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(firstLine, &peek); err != nil {
		return nil, true, fmt.Errorf("decode header: %w", err)
	}
	if peek.Type != "session" {
		return nil, false, nil
	}
	detail, err := parsePiSession(ctx, reference)
	if err != nil {
		return nil, true, fmt.Errorf("parse session: %w", err)
	}
	return detail, true, nil
}

type piSessionEntry struct {
	path string
}

func (entry piSessionEntry) Reference() string { return entry.path }

func (entry piSessionEntry) Header() (SessionHeader, error) {
	line, err := readFirstJSONLLine(entry.path)
	if err != nil {
		return SessionHeader{}, err
	}
	header, err := decodePiHeader(line)
	if err != nil {
		return SessionHeader{}, err
	}
	header.FilePath = entry.path
	return header, nil
}

func (entry piSessionEntry) Read(ctx context.Context) (*Detail, error) {
	detail, err := parsePiSession(ctx, entry.path)
	if err != nil {
		return nil, fmt.Errorf("parse session: %w", err)
	}
	return detail, nil
}

type piHeaderRecord struct {
	Type          string `json:"type"`
	Version       int    `json:"version"`
	ID            string `json:"id"`
	Timestamp     string `json:"timestamp"`
	CWD           string `json:"cwd"`
	ParentSession string `json:"parentSession"`
}

type piEntry struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	ParentID  string          `json:"parentId"`
	Timestamp string          `json:"timestamp"`
	Message   json.RawMessage `json:"message"`
	Name      string          `json:"name"`
	Provider  string          `json:"provider"`
	ModelID   string          `json:"modelId"`
	Usage     Usage           `json:"usage"`
}

type piMessage struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	ToolCallID string          `json:"toolCallId"`
	ToolName   string          `json:"toolName"`
	IsError    bool            `json:"isError"`
	Provider   string          `json:"provider"`
	Model      string          `json:"model"`
	Usage      Usage           `json:"usage"`
	Details    json.RawMessage `json:"details"`
}

type piContentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

func decodePiHeader(line []byte) (SessionHeader, error) {
	var raw piHeaderRecord
	if err := json.Unmarshal(line, &raw); err != nil {
		return SessionHeader{}, fmt.Errorf("decode header: %w", err)
	}
	if raw.Type != "session" || raw.ID == "" {
		return SessionHeader{}, errors.New("first entry is not a Pi session header")
	}
	return SessionHeader{
		ID:             raw.ID,
		Agent:          piAgent,
		CWD:            raw.CWD,
		StartedAt:      raw.Timestamp,
		ParentSession:  raw.ParentSession,
		SessionVersion: raw.Version,
	}, nil
}

func parsePiSession(ctx context.Context, path string) (*Detail, error) {
	var header SessionHeader
	var entries []piEntry
	hasHeader := false

	digest, incomplete, err := scanLiveJSONL(ctx, path, func(lineNumber int, line []byte, unterminated bool) (bool, error) {
		if lineNumber == 1 {
			decoded, headerErr := decodePiHeader(line)
			if headerErr != nil {
				return false, headerErr
			}
			header = decoded
			hasHeader = true
			return false, nil
		}
		var entry piEntry
		if unmarshalErr := json.Unmarshal(line, &entry); unmarshalErr != nil {
			if unterminated && incompleteJSON(line) {
				return true, nil
			}
			return false, fmt.Errorf("decode line %d: %w", lineNumber, unmarshalErr)
		}
		entries = append(entries, entry)
		return false, nil
	})
	if err != nil {
		return nil, err
	}
	if !hasHeader {
		return nil, errors.New("session file is empty")
	}

	branch, leafID, err := activePiBranch(header.SessionVersion, entries)
	if err != nil {
		return nil, err
	}
	events, err := piBranchEvents(branch)
	if err != nil {
		return nil, err
	}
	header.ActiveLeafID = leafID
	header.FilePath = path
	header.SHA256 = digest
	header.IncompleteTail = incomplete
	return buildDetail(header, events)
}

func activePiBranch(version int, entries []piEntry) ([]piEntry, string, error) {
	if len(entries) == 0 {
		return nil, "", nil
	}
	if version < 2 || entries[len(entries)-1].ID == "" {
		return entries, entries[len(entries)-1].ID, nil
	}
	return reconstructActiveBranch(entries,
		func(entry piEntry) string { return entry.ID },
		func(entry piEntry) string { return entry.ParentID },
	)
}

func piBranchEvents(branch []piEntry) ([]transcriptEvent, error) {
	events := make([]transcriptEvent, 0, len(branch))
	for _, entry := range branch {
		event, err := piEntryToEvent(entry)
		if err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, nil
}

func piEntryToEvent(entry piEntry) (transcriptEvent, error) {
	timestamp, _ := parseTimestamp(entry.Timestamp)
	event := transcriptEvent{ID: entry.ID, Timestamp: timestamp, Usage: entry.Usage}
	switch entry.Type {
	case "session_info":
		event.Kind = eventSessionName
		event.Name = entry.Name
	case "model_change":
		event.Kind = eventModelChange
		event.Provider = entry.Provider
		event.ModelID = entry.ModelID
	case messageEntryType:
		return piMessageToEvent(entry, timestamp)
	default:
		event.Kind = eventOther
	}
	return event, nil
}

func piMessageToEvent(entry piEntry, timestamp time.Time) (transcriptEvent, error) {
	var message piMessage
	if err := json.Unmarshal(entry.Message, &message); err != nil {
		return transcriptEvent{}, fmt.Errorf("decode message entry %s: %w", entry.ID, err)
	}
	event := transcriptEvent{
		ID:        entry.ID,
		Timestamp: timestamp,
		Provider:  message.Provider,
		ModelID:   message.Model,
		Usage:     message.Usage,
	}
	switch message.Role {
	case userRole:
		event.Kind = eventUser
		event.Text = extractVisibleText(message.Content)
	case assistantRole:
		event.Kind = eventAssistant
		event.Text, event.ToolCalls = parsePiAssistantContent(message.Content)
	case "toolResult":
		event.Kind = eventToolResult
		event.Result = &toolResultEvent{
			CallID:    message.ToolCallID,
			Output:    extractVisibleText(message.Content),
			IsError:   message.IsError,
			Truncated: piDetailsTruncated(message.Details),
		}
	default:
		event.Kind = eventOther
	}
	return event, nil
}

func piDetailsTruncated(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var details struct {
		Truncated bool `json:"truncated"`
	}
	return json.Unmarshal(raw, &details) == nil && details.Truncated
}

func parsePiAssistantContent(raw json.RawMessage) (string, []toolCallEvent) {
	if len(raw) == 0 {
		return "", nil
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text, nil
	}
	var blocks []piContentBlock
	if json.Unmarshal(raw, &blocks) != nil {
		return "", nil
	}
	parts := make([]string, 0, len(blocks))
	calls := make([]toolCallEvent, 0)
	for _, block := range blocks {
		switch block.Type {
		case "text":
			if block.Text != "" {
				parts = append(parts, block.Text)
			}
		case "toolCall":
			args := block.Arguments
			if len(args) == 0 {
				args = json.RawMessage(`{}`)
			}
			calls = append(calls, toolCallEvent{ID: block.ID, Name: block.Name, Arguments: args})
		}
	}
	return strings.Join(parts, "\n"), calls
}
