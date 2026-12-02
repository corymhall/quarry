package session

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

type eventKind int

const (
	eventOther eventKind = iota
	eventUser
	eventAssistant
	eventToolResult
	eventModelChange
	eventSessionName
	eventUsage
)

type transcriptEvent struct {
	ID        string
	Timestamp time.Time
	Kind      eventKind
	Text      string
	Truncated bool
	Provider  string
	ModelID   string
	Name      string
	Usage     Usage
	ToolCalls []toolCallEvent
	Result    *toolResultEvent
}

type toolCallEvent struct {
	ID                 string
	Name               string
	Arguments          json.RawMessage
	ArgumentsTruncated bool
}

type toolResultEvent struct {
	CallID    string
	Output    string
	IsError   bool
	Truncated bool
}

type pairedToolResult struct {
	entryID   string
	output    string
	isError   bool
	truncated bool
	usage     Usage
}

func buildDetail(header SessionHeader, events []transcriptEvent) (*Detail, error) {
	startedAt, err := parseTimestamp(header.StartedAt)
	if err != nil {
		return nil, fmt.Errorf("parse session timestamp: %w", err)
	}
	summary := Summary{
		ID:             header.ID,
		Agent:          header.Agent,
		Name:           header.Name,
		Repository:     repositoryFromCWD(header.CWD),
		CWD:            header.CWD,
		StartedAt:      startedAt,
		LastActivityAt: startedAt,
		SessionVersion: header.SessionVersion,
		ActiveLeafID:   header.ActiveLeafID,
		ParentSession:  header.ParentSession,
		FilePath:       header.FilePath,
		SHA256:         header.SHA256,
		IncompleteTail: header.IncompleteTail,
	}
	if summary.ActiveLeafID == "" && len(events) > 0 {
		summary.ActiveLeafID = events[len(events)-1].ID
	}

	results := make(map[string]pairedToolResult)
	positions := make(map[string]int, len(events))
	for index, event := range events {
		positions[event.ID] = index + 1
		if event.Timestamp.After(summary.LastActivityAt) {
			summary.LastActivityAt = event.Timestamp
		}
		summary.Usage.Add(event.Usage)
		if event.Kind == eventToolResult && event.Result != nil {
			results[event.Result.CallID] = pairedToolResult{
				entryID:   event.ID,
				output:    event.Result.Output,
				isError:   event.Result.IsError,
				truncated: event.Result.Truncated,
				usage:     event.Usage,
			}
		}
	}

	builder := turnBuilder{
		summary:     &summary,
		results:     results,
		currentTurn: -1,
		toolNames:   make(map[string]bool),
	}
	for _, event := range events {
		builder.add(event)
	}
	builder.finish()

	detail := &Detail{Summary: summary, Turns: builder.turns}
	detail.Items = buildHistoryItems(detail, positions)
	return detail, nil
}

type turnBuilder struct {
	summary     *Summary
	results     map[string]pairedToolResult
	turns       []ConversationTurn
	currentTurn int
	toolNames   map[string]bool
}

func (builder *turnBuilder) add(event transcriptEvent) {
	switch event.Kind {
	case eventSessionName:
		if event.Name != "" {
			builder.summary.Name = event.Name
		}
	case eventModelChange:
		if event.Provider != "" {
			builder.summary.ModelProvider = event.Provider
		}
		if event.ModelID != "" {
			builder.summary.ModelID = event.ModelID
		}
	case eventUser:
		builder.addUser(event)
	case eventAssistant:
		builder.addAssistant(event)
	case eventUsage, eventOther:
		if builder.currentTurn >= 0 {
			builder.turns[builder.currentTurn].Usage.Add(event.Usage)
		}
	case eventToolResult:
	}
}

func (builder *turnBuilder) addUser(event transcriptEvent) {
	builder.turns = append(builder.turns, ConversationTurn{
		Number: len(builder.turns) + 1,
		User:   Message{EntryID: event.ID, Timestamp: event.Timestamp, Text: event.Text, Truncated: event.Truncated},
	})
	builder.currentTurn = len(builder.turns) - 1
}

func (builder *turnBuilder) addAssistant(event transcriptEvent) {
	builder.summary.AssistantMessageCount++
	if event.Provider != "" {
		builder.summary.ModelProvider = event.Provider
	}
	if event.ModelID != "" {
		builder.summary.ModelID = event.ModelID
	}
	if builder.currentTurn < 0 {
		return
	}
	turn := &builder.turns[builder.currentTurn]
	if strings.TrimSpace(event.Text) != "" {
		turn.Assistants = append(turn.Assistants, Message{
			EntryID: event.ID, Timestamp: event.Timestamp, Text: event.Text, Truncated: event.Truncated,
		})
	}
	turn.Usage.Add(event.Usage)
	for _, call := range event.ToolCalls {
		args := compactJSON(call.Arguments)
		result := builder.results[call.ID]
		turn.ToolCalls = append(turn.ToolCalls, Call{
			ID:                 call.ID,
			EntryID:            event.ID,
			ResultEntryID:      result.entryID,
			Timestamp:          event.Timestamp,
			Name:               call.Name,
			Arguments:          args,
			ArgumentsTruncated: call.ArgumentsTruncated,
			Output:             result.output,
			OutputBytes:        len([]byte(result.output)),
			OutputCharacters:   utf8.RuneCountInString(result.output),
			IsError:            result.isError,
			Truncated:          result.truncated,
		})
		turn.Usage.Add(result.usage)
		builder.toolNames[call.Name] = true
	}
}

func (builder *turnBuilder) finish() {
	builder.summary.UserTurnCount = len(builder.turns)
	for _, turn := range builder.turns {
		builder.summary.ToolCallCount += len(turn.ToolCalls)
	}
	builder.summary.ToolNames = make([]string, 0, len(builder.toolNames))
	for name := range builder.toolNames {
		builder.summary.ToolNames = append(builder.summary.ToolNames, name)
	}
	sort.Strings(builder.summary.ToolNames)
	switch {
	case builder.summary.Name != "":
		builder.summary.Title = builder.summary.Name
	case firstUserText(builder.turns) != "":
		builder.summary.Title = textSummary(firstUserText(builder.turns), 120)
	default:
		builder.summary.Title = builder.summary.Agent + " session " + shortID(builder.summary.ID)
	}
}

func firstUserText(turns []ConversationTurn) string {
	for _, turn := range turns {
		if strings.TrimSpace(turn.User.Text) != "" {
			return turn.User.Text
		}
	}
	return ""
}

func compactJSON(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage(`{}`)
	}
	var buffer bytes.Buffer
	if json.Compact(&buffer, raw) != nil {
		return raw
	}
	return buffer.Bytes()
}

func buildHistoryItems(detail *Detail, positions map[string]int) []Item {
	items := make([]Item, 0)
	add := func(item Item) {
		item.Position = positions[item.EntryID]
		identity, _ := json.Marshal([]string{detail.Summary.ID, item.Kind, item.EntryID, item.CallID})
		item.ID = fmt.Sprintf("item_%x", sha256.Sum256(identity))
		items = append(items, item)
	}
	for _, turn := range detail.Turns {
		if strings.TrimSpace(turn.User.Text) != "" {
			add(Item{
				Turn: turn.Number, Kind: "user", EntryID: turn.User.EntryID,
				Content: turn.User.Text, SourceTruncated: turn.User.Truncated,
			})
		}
		for _, message := range turn.Assistants {
			add(Item{
				Turn: turn.Number, Kind: "assistant", EntryID: message.EntryID,
				Content: message.Text, SourceTruncated: message.Truncated,
			})
		}
		for _, call := range turn.ToolCalls {
			add(Item{
				Turn: turn.Number, Kind: "tool_arguments", EntryID: call.EntryID,
				CallEntryID: call.EntryID, CallID: call.ID, Tool: call.Name,
				Content: string(call.Arguments), SourceTruncated: call.ArgumentsTruncated,
			})
			if call.ResultEntryID != "" {
				add(Item{
					Turn: turn.Number, Kind: "tool_result", EntryID: call.ResultEntryID,
					CallEntryID: call.EntryID, CallID: call.ID, Tool: call.Name,
					Content: call.Output, SourceTruncated: call.Truncated, IsError: call.IsError,
				})
			}
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].Position < items[j].Position })
	return items
}

func parseTimestamp(value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, errors.New("timestamp is empty")
	}
	return time.Parse(time.RFC3339Nano, value)
}

func repositoryFromCWD(cwd string) string {
	if cwd == "" {
		return "unknown"
	}
	return filepath.Base(filepath.Clean(cwd))
}

func textSummary(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	return string([]rune(text)[:limit]) + "…"
}

func shortID(id string) string {
	if len(id) <= 8 {
		return id
	}
	return id[:8]
}

// extractVisibleText decodes content stored either as a plain JSON string or as
// an array of typed blocks containing {"type":"text","text":"..."} entries.
func extractVisibleText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	parts := make([]string, 0, len(blocks))
	for _, block := range blocks {
		if block.Type == "text" && block.Text != "" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n")
}
