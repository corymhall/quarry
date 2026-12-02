package session

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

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
	Info          *struct {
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
	return Usage{Input: usage.Input - usage.Cached, CacheRead: usage.Cached, Output: usage.Output, TotalTokens: usage.Total}
}

func parseCodexSession(ctx context.Context, path string) (*Detail, error) {
	header, err := (sessionSource{path: path, agent: codexAgent}).header()
	if err != nil {
		return nil, err
	}
	file, err := os.Open(path) //nolint:gosec // User-selected local transcript.
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	hash := sha256.New()
	scanner := bufio.NewScanner(io.TeeReader(io.NewSectionReader(file, 0, info.Size()), hash))
	scanner.Buffer(make([]byte, piSessionStartSize), piSessionMaxLine)
	unterminated := false
	scanner.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		advance, token, splitErr := bufio.ScanLines(data, atEOF)
		if token != nil {
			unterminated = atEOF && bytes.IndexByte(data, '\n') < 0
		}
		return advance, token, splitErr
	})
	entries, incomplete, err := scanCodexRecords(ctx, scanner, &unterminated)
	if err != nil {
		return nil, err
	}
	header.IncompleteTail = incomplete

	detail, err := normalizeTranscript(header, entries, codexAgent, path, hex.EncodeToString(hash.Sum(nil)))
	if err != nil {
		return nil, err
	}
	if title := codexSessionTitle(path, header.ID); title != "" {
		detail.Summary.Name, detail.Summary.Title = title, title
	}
	return detail, nil
}

func codexEntry(record codexRecord, payload codexPayload, id string) piEntry {
	entry := piEntry{ID: id, Timestamp: record.Timestamp}
	switch record.Type {
	case "session_meta", "turn_context":
		entry.Type, entry.ModelID, entry.Provider = "model_change", payload.Model, payload.ModelProvider
	case "token_usage_record":
		entry.Type, entry.Usage = "usage", payload.Usage.normalized()
	case "event_msg":
		if payload.Type == "token_count" && payload.Info != nil {
			entry.Type, entry.Usage = "usage", payload.Info.LastTokenUsage.normalized()
		}
	case "response_item":
		return codexResponseEntry(record.Timestamp, payload, id)
	}
	return entry
}

func codexResponseEntry(timestamp string, payload codexPayload, id string) piEntry {
	switch payload.Type {
	case messageEntryType:
		if payload.Role != userRole && payload.Role != assistantRole {
			return piEntry{}
		}
		// Codex stores visible messages as response items. event_msg mirrors them.
		text := extractCodexContentJSON(payload.Content)
		return messageEntry(id, timestamp, piMessage{Role: payload.Role, Content: jsonString(text)})
	case "function_call", "custom_tool_call":
		arguments := json.RawMessage(payload.Arguments)
		if payload.Type == "custom_tool_call" {
			arguments = jsonString(payload.Input)
		}
		if !json.Valid(arguments) {
			arguments = jsonString(payload.Arguments)
		}
		blocks, _ := json.Marshal([]piContentBlock{{Type: "toolCall", ID: payload.CallID, Name: payload.Name, Arguments: arguments}})
		return messageEntry(id, timestamp, piMessage{Role: assistantRole, Content: blocks})
	case "function_call_output", "custom_tool_call_output":
		return messageEntry(id, timestamp, piMessage{Role: "toolResult", ToolCallID: payload.CallID, Content: jsonString(extractCodexContentJSON(payload.Output))})
	default:
		return piEntry{}
	}
}

func jsonString(value string) json.RawMessage { raw, _ := json.Marshal(value); return raw }

func extractCodexContentJSON(raw json.RawMessage) string {
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	return extractCodexContent(value)
}

func rollbackCodexTurns(entries []piEntry, count int) []piEntry {
	for index := len(entries) - 1; index >= 0 && count > 0; index-- {
		if entries[index].Type != messageEntryType {
			continue
		}
		var message piMessage
		if json.Unmarshal(entries[index].Message, &message) == nil && message.Role == userRole {
			count--
			entries = entries[:index]
		}
	}
	return entries
}

type codexBuilder struct {
	entries         []piEntry
	hasUsageRecords bool
	responseIDs     map[string]bool
}

func (builder *codexBuilder) add(record codexRecord, line int) error {
	var payload codexPayload
	if err := json.Unmarshal(record.Payload, &payload); err != nil {
		return fmt.Errorf("decode Codex payload at line %d: %w", line, err)
	}
	if record.Type == "token_usage_record" {
		if !builder.hasUsageRecords {
			builder.entries = slices.DeleteFunc(builder.entries, func(entry piEntry) bool { return entry.Type == "usage" })
			builder.hasUsageRecords = true
		}
		if payload.ResponseID != "" && builder.responseIDs[payload.ResponseID] {
			return nil
		}
		builder.responseIDs[payload.ResponseID] = true
	}
	if builder.hasUsageRecords && record.Type == "event_msg" && payload.Type == "token_count" {
		return nil
	}
	if record.Type == "event_msg" && payload.Type == "thread_rolled_back" {
		builder.entries = rollbackCodexTurns(builder.entries, payload.NumTurns)
		return nil
	}
	id := "line_" + strconv.Itoa(line)
	if payload.ID != "" && record.Type == "response_item" {
		id = payload.ID
	}
	entry := codexEntry(record, payload, id)
	if entry.Type != "" {
		builder.entries = append(builder.entries, entry)
	}
	return nil
}

func scanCodexRecords(ctx context.Context, scanner *bufio.Scanner, unterminated *bool) ([]piEntry, bool, error) {
	builder := codexBuilder{responseIDs: make(map[string]bool)}
	line := 0
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		line++
		var record codexRecord
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			if *unterminated && incompleteJSON(scanner.Bytes()) {
				return builder.entries, true, nil
			}
			return nil, false, fmt.Errorf("decode Codex line %d: %w", line, err)
		}
		if err := builder.add(record, line); err != nil {
			return nil, false, err
		}
	}
	return builder.entries, false, scanner.Err()
}

// The index is optional display metadata. Transcript identity comes from the
// rollout header, and unreadable index records do not hide transcript evidence.
func codexSessionTitle(path, id string) string {
	directory := filepath.Dir(path)
	for filepath.Base(directory) != "sessions" && filepath.Base(directory) != "archived_sessions" {
		parent := filepath.Dir(directory)
		if parent == directory {
			return ""
		}
		directory = parent
	}
	file, err := os.Open(filepath.Join(filepath.Dir(directory), "session_index.jsonl")) //nolint:gosec // Adjacent user-owned metadata.
	if err != nil {
		return ""
	}
	defer func() { _ = file.Close() }()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, piSessionStartSize), piSessionMaxLine)
	title := ""
	for scanner.Scan() {
		var record struct {
			ID         string `json:"id"`
			ThreadName string `json:"thread_name"`
		}
		if json.Unmarshal(scanner.Bytes(), &record) == nil && record.ID == id {
			title = record.ThreadName
		}
	}
	return title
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
