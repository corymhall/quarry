package session

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// CodexDirEnv overrides Codex's home directory.
	CodexDirEnv = "QUARRY_CODEX_DIR"

	codexAgent = "codex"
)

// CodexAdapter discovers and parses Codex JSONL rollouts.
type CodexAdapter struct {
	Dir string
}

// NewCodexAdapter returns an adapter for Codex rollouts stored under dir.
func NewCodexAdapter(dir string) *CodexAdapter {
	return &CodexAdapter{Dir: dir}
}

// Name returns the canonical agent identifier for Codex.
func (adapter *CodexAdapter) Name() string { return codexAgent }

// OpenScan discovers Codex rollouts under sessions/ and archived_sessions/.
func (adapter *CodexAdapter) OpenScan(ctx context.Context) (SessionScan, error) {
	if adapter.Dir == "" {
		return staticScan{}, nil
	}
	titles := &codexTitleCache{byDir: make(map[string]map[string]string)}
	entries := make([]SessionEntry, 0)
	for _, directory := range []string{"sessions", "archived_sessions"} {
		err := filepath.WalkDir(filepath.Join(adapter.Dir, directory), func(path string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if !entry.IsDir() && filepath.Ext(path) == jsonlExt {
				entries = append(entries, codexSessionEntry{path: path, titles: titles})
			}
			return nil
		})
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("scan Codex sessions: %w", err)
		}
	}
	return staticScan{entries: entries}, nil
}

// ReadReference parses a direct Codex rollout file path.
func (adapter *CodexAdapter) ReadReference(ctx context.Context, reference string) (*Detail, bool, error) {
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
	if peek.Type != "session_meta" {
		return nil, false, nil
	}
	detail, err := parseCodexSession(ctx, reference, nil)
	return detail, true, err
}

type codexSessionEntry struct {
	path   string
	titles *codexTitleCache
}

func (entry codexSessionEntry) Reference() string { return entry.path }

func (entry codexSessionEntry) Header() (SessionHeader, error) {
	line, err := readFirstJSONLLine(entry.path)
	if err != nil {
		return SessionHeader{}, err
	}
	header, err := decodeCodexHeader(line)
	if err != nil {
		return SessionHeader{}, err
	}
	header.FilePath = entry.path
	return header, nil
}

func (entry codexSessionEntry) Read(ctx context.Context) (*Detail, error) {
	return parseCodexSession(ctx, entry.path, entry.titles)
}

type codexRecord struct {
	Type      string          `json:"type"`
	Timestamp string          `json:"timestamp"`
	Payload   json.RawMessage `json:"payload"`
}

type codexPayload struct {
	Type          string          `json:"type"`
	ID            string          `json:"id"`
	CWD           string          `json:"cwd"`
	Role          string          `json:"role"`
	Content       json.RawMessage `json:"content"`
	CallID        string          `json:"call_id"`
	Name          string          `json:"name"`
	Arguments     string          `json:"arguments"`
	Input         string          `json:"input"`
	Output        json.RawMessage `json:"output"`
	Model         string          `json:"model"`
	ModelProvider string          `json:"model_provider"`
	Usage         codexUsage      `json:"usage"`
	ResponseID    string          `json:"response_id"`
	NumTurns      int             `json:"num_turns"`
	Source        json.RawMessage `json:"source"`
	Git           *struct {
		RepositoryURL string `json:"repository_url"`
	} `json:"git"`
	Info *struct {
		LastTokenUsage codexUsage `json:"last_token_usage"`
	} `json:"info"`
}

type codexUsage struct {
	Input  int64 `json:"input_tokens"`
	Cached int64 `json:"cached_input_tokens"`
	Output int64 `json:"output_tokens"`
	Total  int64 `json:"total_tokens"`
}

func (usage codexUsage) normalized() Usage {
	input := max(0, usage.Input)
	cached := min(max(0, usage.Cached), input)
	return Usage{
		Input:       input - cached,
		CacheRead:   cached,
		Output:      max(0, usage.Output),
		TotalTokens: max(0, usage.Total),
	}
}

func decodeCodexHeader(line []byte) (SessionHeader, error) {
	var record codexRecord
	if err := json.Unmarshal(line, &record); err != nil {
		return SessionHeader{}, err
	}
	var meta codexPayload
	if err := json.Unmarshal(record.Payload, &meta); err != nil {
		return SessionHeader{}, err
	}
	return codexHeaderFromPayload(record, meta)
}

func codexHeaderFromPayload(record codexRecord, meta codexPayload) (SessionHeader, error) {
	if record.Type != "session_meta" || meta.ID == "" {
		return SessionHeader{}, errors.New("first entry is not a Codex session header")
	}
	repoURL := ""
	if meta.Git != nil {
		repoURL = meta.Git.RepositoryURL
	}
	return SessionHeader{
		ID:         meta.ID,
		Agent:      codexAgent,
		CWD:        meta.CWD,
		RepoURL:    repoURL,
		StartedAt:  record.Timestamp,
		IsSubagent: isCodexSubagentSource(meta.Source),
	}, nil
}

func isCodexSubagentSource(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return false
	}
	var label string
	if err := json.Unmarshal([]byte(trimmed), &label); err == nil {
		return strings.EqualFold(label, "subagent")
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &obj); err == nil {
		_, ok := obj["subagent"]
		return ok
	}
	return false
}

func parseCodexSession(ctx context.Context, path string, titles *codexTitleCache) (*Detail, error) {
	var header SessionHeader
	hasHeader := false
	builder := codexBuilder{responseIDs: make(map[string]bool)}

	digest, incomplete, err := scanLiveJSONL(ctx, path, func(lineNumber int, line []byte, unterminated bool) (bool, error) {
		return builder.handleLine(lineNumber, line, unterminated, &header, &hasHeader)
	})
	if err != nil {
		return nil, err
	}
	if !hasHeader {
		return nil, errors.New("session file is empty")
	}
	header.FilePath = path
	header.SHA256 = digest
	header.IncompleteTail = incomplete
	if title := lookupCodexTitle(path, header.ID, titles); title != "" {
		header.Name = title
	}
	return buildDetail(header, builder.events)
}

func (builder *codexBuilder) handleLine(
	lineNumber int,
	line []byte,
	unterminated bool,
	header *SessionHeader,
	hasHeader *bool,
) (bool, error) {
	var record codexRecord
	if err := json.Unmarshal(line, &record); err != nil {
		if lineNumber > 1 && unterminated && incompleteJSON(line) {
			return true, nil
		}
		return false, fmt.Errorf("decode Codex line %d: %w", lineNumber, err)
	}
	var payload codexPayload
	if err := json.Unmarshal(record.Payload, &payload); err != nil {
		return false, fmt.Errorf("decode Codex payload at line %d: %w", lineNumber, err)
	}
	if lineNumber == 1 {
		decoded, err := codexHeaderFromPayload(record, payload)
		if err != nil {
			return false, err
		}
		*header = decoded
		*hasHeader = true
	}
	builder.add(record, payload, lineNumber)
	return false, nil
}

type codexBuilder struct {
	events          []transcriptEvent
	hasUsageRecords bool
	responseIDs     map[string]bool
}

func (builder *codexBuilder) add(record codexRecord, payload codexPayload, line int) {
	if record.Type == "token_usage_record" {
		if !builder.hasUsageRecords {
			builder.events = slices.DeleteFunc(builder.events, func(event transcriptEvent) bool { return event.Kind == eventUsage })
			builder.hasUsageRecords = true
		}
		if payload.ResponseID != "" && builder.responseIDs[payload.ResponseID] {
			return
		}
		builder.responseIDs[payload.ResponseID] = true
	}
	if builder.hasUsageRecords && record.Type == "event_msg" && payload.Type == "token_count" {
		return
	}
	if record.Type == "event_msg" && payload.Type == "thread_rolled_back" {
		builder.events = rollbackCodexTurns(builder.events, payload.NumTurns)
		return
	}
	id := "line_" + strconv.Itoa(line)
	if payload.ID != "" && record.Type == "response_item" {
		id = payload.ID
	}
	if event, ok := codexEvent(record, payload, id); ok {
		builder.events = append(builder.events, event)
	}
}

func codexEvent(record codexRecord, payload codexPayload, id string) (transcriptEvent, bool) {
	timestamp, _ := parseTimestamp(record.Timestamp)
	switch record.Type {
	case "session_meta", "turn_context":
		return transcriptEvent{
			ID: id, Timestamp: timestamp, Kind: eventModelChange,
			Provider: payload.ModelProvider, ModelID: payload.Model,
		}, true
	case "token_usage_record":
		return transcriptEvent{ID: id, Timestamp: timestamp, Kind: eventUsage, Usage: payload.Usage.normalized()}, true
	case "event_msg":
		if payload.Type == "token_count" && payload.Info != nil {
			return transcriptEvent{ID: id, Timestamp: timestamp, Kind: eventUsage, Usage: payload.Info.LastTokenUsage.normalized()}, true
		}
		return transcriptEvent{}, false
	case "response_item":
		return codexResponseEvent(timestamp, payload, id)
	default:
		return transcriptEvent{}, false
	}
}

func codexResponseEvent(timestamp time.Time, payload codexPayload, id string) (transcriptEvent, bool) {
	switch payload.Type {
	case messageEntryType:
		switch payload.Role {
		case userRole:
			return transcriptEvent{ID: id, Timestamp: timestamp, Kind: eventUser, Text: extractCodexContentJSON(payload.Content)}, true
		case assistantRole:
			return transcriptEvent{ID: id, Timestamp: timestamp, Kind: eventAssistant, Text: extractCodexContentJSON(payload.Content)}, true
		default:
			return transcriptEvent{}, false
		}
	case "function_call", "custom_tool_call":
		arguments := json.RawMessage(payload.Arguments)
		if payload.Type == "custom_tool_call" {
			arguments = jsonString(payload.Input)
		}
		if !json.Valid(arguments) {
			arguments = jsonString(payload.Arguments)
		}
		return transcriptEvent{
			ID: id, Timestamp: timestamp, Kind: eventAssistant,
			ToolCalls: []toolCallEvent{{ID: payload.CallID, Name: payload.Name, Arguments: arguments}},
		}, true
	case "function_call_output", "custom_tool_call_output":
		return transcriptEvent{
			ID: id, Timestamp: timestamp, Kind: eventToolResult,
			Result: &toolResultEvent{CallID: payload.CallID, Output: extractCodexContentJSON(payload.Output)},
		}, true
	default:
		return transcriptEvent{}, false
	}
}

func rollbackCodexTurns(events []transcriptEvent, count int) []transcriptEvent {
	for index := len(events) - 1; index >= 0 && count > 0; index-- {
		if events[index].Kind == eventUser {
			count--
			events = events[:index]
		}
	}
	return events
}

func jsonString(value string) json.RawMessage {
	raw, _ := json.Marshal(value)
	return raw
}

func extractCodexContentJSON(raw json.RawMessage) string {
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	return extractCodexContent(value)
}

//nolint:gocognit // Codex content can be text or a heterogeneous block list.
func extractCodexContent(content any) string {
	if s, ok := content.(string); ok {
		return s
	}
	if arr, ok := content.([]any); ok {
		var sb strings.Builder
		for _, item := range arr {
			if m, ok := item.(map[string]any); ok {
				if text, ok := m["text"].(string); ok {
					sb.WriteString(text)
					sb.WriteString("\n")
				}
			}
		}
		return sb.String()
	}
	return ""
}

type codexTitleCache struct {
	byDir map[string]map[string]string
}

func (cache *codexTitleCache) lookup(rootDir, id string) string {
	titles, ok := cache.byDir[rootDir]
	if !ok {
		titles = loadCodexIndex(rootDir)
		cache.byDir[rootDir] = titles
	}
	return titles[id]
}

// The index is optional display metadata. Transcript identity comes from the
// rollout header, and unreadable index records do not hide transcript evidence.
func lookupCodexTitle(path, id string, cache *codexTitleCache) string {
	rootDir, ok := codexHomeForRollout(path)
	if !ok {
		return ""
	}
	if cache != nil {
		return cache.lookup(rootDir, id)
	}
	return loadCodexIndex(rootDir)[id]
}

func codexHomeForRollout(path string) (string, bool) {
	directory := filepath.Dir(path)
	for filepath.Base(directory) != "sessions" && filepath.Base(directory) != "archived_sessions" {
		parent := filepath.Dir(directory)
		if parent == directory {
			return "", false
		}
		directory = parent
	}
	return filepath.Dir(directory), true
}

func loadCodexIndex(rootDir string) map[string]string {
	titles := make(map[string]string)
	file, err := os.Open(filepath.Join(rootDir, "session_index.jsonl")) //nolint:gosec // Adjacent user-owned metadata.
	if err != nil {
		return titles
	}
	defer func() { _ = file.Close() }()

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, jsonlHeaderInitSize), jsonlMaxLineSize)
	for scanner.Scan() {
		var record struct {
			ID         string `json:"id"`
			ThreadName string `json:"thread_name"`
		}
		if json.Unmarshal(scanner.Bytes(), &record) == nil && record.ID != "" {
			titles[record.ID] = record.ThreadName
		}
	}
	return titles
}
