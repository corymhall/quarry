package session

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// PiSessionsDirEnv overrides Pi's standard session directory.
	PiSessionsDirEnv = "QUARRY_PI_SESSIONS_DIR"

	piAgent            = "pi"
	codexAgent         = "codex"
	assistantRole      = "assistant"
	userRole           = "user"
	messageEntryType   = "message"
	piSessionMaxLine   = 64 * 1024 * 1024
	piSessionStartSize = 1024 * 1024
)

// Usage records model token use from messages on a session branch.
type Usage struct {
	Input         int64 `json:"input"`
	Output        int64 `json:"output"`
	CacheRead     int64 `json:"cache_read"`
	CacheWrite    int64 `json:"cache_write"`
	TotalTokens   int64 `json:"total_tokens"`
	ContextTokens int64 `json:"context_tokens"`
}

// UnmarshalJSON accepts Pi's camel-case usage fields and Quarry's JSON fields.
func (usage *Usage) UnmarshalJSON(data []byte) error {
	var value struct {
		Input             int64 `json:"input"`
		Output            int64 `json:"output"`
		CacheRead         int64 `json:"cacheRead"`
		CacheWrite        int64 `json:"cacheWrite"`
		TotalTokens       int64 `json:"totalTokens"`
		CacheReadQuarry   int64 `json:"cache_read"`
		CacheWriteQuarry  int64 `json:"cache_write"`
		TotalTokensQuarry int64 `json:"total_tokens"`
		ContextTokens     int64 `json:"context_tokens"`
	}
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	usage.Input = value.Input
	usage.Output = value.Output
	usage.CacheRead = value.CacheRead + value.CacheReadQuarry
	usage.CacheWrite = value.CacheWrite + value.CacheWriteQuarry
	usage.TotalTokens = value.TotalTokens + value.TotalTokensQuarry
	if usage.TotalTokens == 0 {
		usage.TotalTokens = usage.Input + usage.Output + usage.CacheRead + usage.CacheWrite
	}
	usage.ContextTokens = value.ContextTokens
	return nil
}

// Add includes another usage record in this value.
func (usage *Usage) Add(other Usage) {
	usage.Input += other.Input
	usage.Output += other.Output
	usage.CacheRead += other.CacheRead
	usage.CacheWrite += other.CacheWrite
	usage.TotalTokens += other.TotalTokens
	usage.ContextTokens += other.Input + other.CacheRead
}

// Summary contains searchable metadata for one agent session.
type Summary struct {
	ID                    string    `json:"id"`
	Agent                 string    `json:"agent"`
	Name                  string    `json:"name,omitempty"`
	Title                 string    `json:"title"`
	Repository            string    `json:"repository"`
	CWD                   string    `json:"cwd"`
	StartedAt             time.Time `json:"started_at"`
	LastActivityAt        time.Time `json:"last_activity_at"`
	UserTurnCount         int       `json:"user_turn_count"`
	AssistantMessageCount int       `json:"assistant_message_count"`
	ToolCallCount         int       `json:"tool_call_count"`
	ToolNames             []string  `json:"tool_names,omitempty"`
	ModelProvider         string    `json:"model_provider,omitempty"`
	ModelID               string    `json:"model_id,omitempty"`
	SessionVersion        int       `json:"session_version"`
	ActiveLeafID          string    `json:"active_leaf_id,omitempty"`
	ParentSession         string    `json:"parent_session,omitempty"`
	FilePath              string    `json:"file_path"`
	SHA256                string    `json:"sha256"`
	Usage                 Usage     `json:"usage"`
	IncompleteTail        bool      `json:"incomplete_tail,omitempty"`
}

// Message contains normalized visible text from one session entry.
type Message struct {
	EntryID   string    `json:"entry_id"`
	Timestamp time.Time `json:"timestamp"`
	Text      string    `json:"text"`
	Truncated bool      `json:"truncated,omitempty"`
}

// Call contains one tool call and its paired result.
type Call struct {
	ID               string          `json:"id"`
	EntryID          string          `json:"entry_id"`
	ResultEntryID    string          `json:"result_entry_id,omitempty"`
	Timestamp        time.Time       `json:"timestamp"`
	Name             string          `json:"name"`
	Arguments        json.RawMessage `json:"arguments"`
	Output           string          `json:"output,omitempty"`
	OutputBytes      int             `json:"output_bytes"`
	OutputCharacters int             `json:"output_characters"`
	IsError          bool            `json:"is_error"`
	Truncated        bool            `json:"truncated"`
}

// ModelStep records one model request on the active branch. Assistant steps can
// include visible text and tool-call IDs. Other kinds include compaction.
type ModelStep struct {
	Sequence    int       `json:"sequence"`
	EntryID     string    `json:"entry_id"`
	Timestamp   time.Time `json:"timestamp"`
	Kind        string    `json:"kind"`
	Text        string    `json:"text,omitempty"`
	ToolCallIDs []string  `json:"tool_call_ids,omitempty"`
	Usage       Usage     `json:"usage"`
}

// BranchEntry identifies one ordered entry on the active session branch.
type BranchEntry struct {
	Sequence  int       `json:"sequence"`
	ID        string    `json:"id"`
	ParentID  string    `json:"parent_id,omitempty"`
	Type      string    `json:"type"`
	Timestamp time.Time `json:"timestamp"`
}

// ConversationTurn starts with a user message and ends before the next user
// message.
type ConversationTurn struct {
	Number     int         `json:"number"`
	User       Message     `json:"user"`
	Assistants []Message   `json:"assistants,omitempty"`
	ModelSteps []ModelStep `json:"model_steps,omitempty"`
	ToolCalls  []Call      `json:"tool_calls,omitempty"`
	Usage      Usage       `json:"usage"`
}

// Detail contains a session transcript grouped into user turns.
type Detail struct {
	Summary Summary            `json:"summary"`
	Entries []BranchEntry      `json:"entries"`
	Turns   []ConversationTurn `json:"turns"`
	Items   []Item             `json:"items"`
}

// ListFilter limits sessions returned by Catalog.List.
type ListFilter struct {
	Agent      string     `json:"agent,omitempty"`
	Repository string     `json:"repository,omitempty"`
	CWD        string     `json:"cwd,omitempty"`
	CWDTree    string     `json:"cwd_tree,omitempty"`
	Since      *time.Time `json:"since,omitempty"`
	Until      *time.Time `json:"until,omitempty"`
	Model      string     `json:"model,omitempty"`
	Tool       string     `json:"tool,omitempty"`
	Named      bool       `json:"named,omitempty"`
	Limit      int        `json:"limit,omitempty"`
}

// Catalog discovers local agent sessions. Empty paths disable a source.
type Catalog struct {
	PiSessionsDir string
	CodexDir      string
	OpenCodeDB    string
}

// NewCatalog returns a catalog for the standard local agent paths.
func NewCatalog() *Catalog {
	home, _ := os.UserHomeDir()
	data := envPath("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	return &Catalog{
		PiSessionsDir: envPath(PiSessionsDirEnv, filepath.Join(home, ".pi", "agent", "sessions")),
		CodexDir:      envPath("QUARRY_CODEX_DIR", envPath("CODEX_HOME", filepath.Join(home, ".codex"))),
		OpenCodeDB:    envPath("QUARRY_OPENCODE_DB", filepath.Join(data, "opencode", "opencode.db")),
	}
}

func envPath(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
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

// Get resolves a session path, ID, or unambiguous ID prefix.
func (catalog *Catalog) Get(ctx context.Context, reference string) (*Detail, error) {
	if reference == "" {
		return nil, errors.New("session reference is empty")
	}
	if filepath.Ext(reference) == ".jsonl" {
		return parseSessionFile(ctx, reference)
	}

	if path, id, ok := strings.Cut(reference, "#"); ok && filepath.Ext(path) == ".db" {
		return readOpenCodeSession(ctx, path, id)
	}
	sources, err := catalog.sessionSources(ctx, "")
	if err != nil {
		return nil, err
	}
	matches := make([]sessionSource, 0, 1)
	for _, source := range sources {
		header, err := source.header()
		if err != nil {
			return nil, fmt.Errorf("read session header %s: %w", source.path, err)
		}
		if header.ID == reference || strings.HasPrefix(header.ID, reference) {
			matches = append(matches, source)
		}
	}
	if len(matches) == 0 {
		return nil, fmt.Errorf("session %q not found", reference)
	}
	if len(matches) > 1 {
		return nil, fmt.Errorf("session reference %q is ambiguous; use a path or more of the ID", reference)
	}
	return matches[0].read(ctx)
}

func (catalog *Catalog) piSessionPaths(ctx context.Context) ([]string, error) {
	if catalog.PiSessionsDir == "" {
		return nil, nil
	}
	paths := make([]string, 0)
	err := filepath.WalkDir(catalog.PiSessionsDir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !entry.IsDir() && filepath.Ext(path) == ".jsonl" {
			paths = append(paths, path)
		}
		return nil
	})
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("scan Pi sessions: %w", err)
	}
	return paths, nil
}

func parsePiSessionReference(ctx context.Context, path string) (*Detail, error) {
	detail, err := parsePiSession(ctx, path)
	if err != nil {
		return nil, fmt.Errorf("parse session: %w", err)
	}
	return detail, nil
}

type piHeader struct {
	Type           string `json:"type"`
	Version        int    `json:"version"`
	ID             string `json:"id"`
	Timestamp      string `json:"timestamp"`
	CWD            string `json:"cwd"`
	ParentSession  string `json:"parentSession"`
	IncompleteTail bool   `json:"-"`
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
	Details    struct {
		Truncated bool `json:"truncated"`
	} `json:"details"`
}

type piContentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type piToolResult struct {
	EntryID   string
	Output    string
	IsError   bool
	Truncated bool
	Usage     Usage
}

func readPiHeader(path string) (piHeader, error) {
	file, err := os.Open(path) //nolint:gosec // Catalog paths are user-owned session files.
	if err != nil {
		return piHeader{}, err
	}
	defer func() { _ = file.Close() }()

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, piSessionStartSize), piSessionMaxLine)
	return scanPiHeader(scanner)
}

func parsePiSession(ctx context.Context, path string) (*Detail, error) {
	header, entries, digest, err := readPiSession(ctx, path)
	if err != nil {
		return nil, err
	}
	branch, leafID, err := activePiBranch(header.Version, entries)
	if err != nil {
		return nil, err
	}
	detail, err := normalizeBranch(header, branch)
	if err != nil {
		return nil, err
	}
	detail.Summary.ActiveLeafID = leafID
	detail.Summary.FilePath = path
	detail.Summary.SHA256 = digest
	return detail, nil
}

func readPiSession(ctx context.Context, path string) (piHeader, []piEntry, string, error) {
	if err := ctx.Err(); err != nil {
		return piHeader{}, nil, "", err
	}
	file, err := os.Open(path) //nolint:gosec // Catalog paths are user-owned session files.
	if err != nil {
		return piHeader{}, nil, "", err
	}
	defer func() { _ = file.Close() }()

	info, err := file.Stat()
	if err != nil {
		return piHeader{}, nil, "", err
	}
	// Bound this read to the observed size, even while the session is growing.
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
	header, entries, err := scanPiEntries(ctx, scanner, &unterminated)
	if err != nil {
		return piHeader{}, nil, "", err
	}
	return header, entries, hex.EncodeToString(hash.Sum(nil)), nil
}

func scanPiEntries(ctx context.Context, scanner *bufio.Scanner, unterminated *bool) (piHeader, []piEntry, error) {
	header, err := scanPiHeader(scanner)
	if err != nil {
		return piHeader{}, nil, err
	}
	var entries []piEntry
	lineNumber := 1
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return piHeader{}, nil, err
		}
		lineNumber++
		var entry piEntry
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			if *unterminated && incompleteJSON(scanner.Bytes()) {
				header.IncompleteTail = true
				break
			}
			return piHeader{}, nil, fmt.Errorf("decode line %d: %w", lineNumber, err)
		}
		entries = append(entries, entry)
	}
	if err := scanner.Err(); err != nil {
		return piHeader{}, nil, err
	}
	return header, entries, nil
}

func scanPiHeader(scanner *bufio.Scanner) (piHeader, error) {
	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			return piHeader{}, err
		}
		return piHeader{}, errors.New("session file is empty")
	}
	var header piHeader
	if err := json.Unmarshal(scanner.Bytes(), &header); err != nil {
		return piHeader{}, fmt.Errorf("decode header: %w", err)
	}
	if header.Type != "session" || header.ID == "" {
		return piHeader{}, errors.New("first entry is not a Pi session header")
	}
	return header, nil
}

// Decode distinguishes an interrupted JSON value from an invalid token.
func incompleteJSON(data []byte) bool {
	var value json.RawMessage
	return errors.Is(json.NewDecoder(bytes.NewReader(data)).Decode(&value), io.ErrUnexpectedEOF)
}

func activePiBranch(version int, entries []piEntry) ([]piEntry, string, error) {
	if len(entries) == 0 {
		return nil, "", nil
	}
	if version < 2 || entries[len(entries)-1].ID == "" {
		return entries, entries[len(entries)-1].ID, nil
	}

	byID := make(map[string]piEntry, len(entries))
	for _, entry := range entries {
		if entry.ID != "" {
			byID[entry.ID] = entry
		}
	}
	leafID := entries[len(entries)-1].ID
	currentID := leafID
	seen := make(map[string]bool)
	branch := make([]piEntry, 0, len(entries))
	for currentID != "" {
		if seen[currentID] {
			return nil, "", fmt.Errorf("cycle at entry %s", currentID)
		}
		seen[currentID] = true
		entry, ok := byID[currentID]
		if !ok {
			return nil, "", fmt.Errorf("entry %s has no record", currentID)
		}
		branch = append(branch, entry)
		currentID = entry.ParentID
	}
	for left, right := 0, len(branch)-1; left < right; left, right = left+1, right-1 {
		branch[left], branch[right] = branch[right], branch[left]
	}
	return branch, leafID, nil
}

func normalizeBranch(header piHeader, branch []piEntry) (*Detail, error) {
	summary, err := newPiSummary(header)
	if err != nil {
		return nil, err
	}
	messages, results, err := collectPiBranch(branch, &summary)
	if err != nil {
		return nil, err
	}
	builder := piTurnBuilder{
		summary: &summary, messages: messages, results: results,
		currentTurn: -1, toolNames: make(map[string]bool),
	}
	for index, entry := range branch {
		builder.addEntry(index+1, entry)
	}
	builder.finish()
	detail := &Detail{Summary: summary, Entries: builder.entries, Turns: builder.turns}
	detail.Items = buildHistoryItems(detail)
	return detail, nil
}

func newPiSummary(header piHeader) (Summary, error) {
	startedAt, err := parsePiTime(header.Timestamp)
	if err != nil {
		return Summary{}, fmt.Errorf("parse session timestamp: %w", err)
	}
	return Summary{
		ID: header.ID, Agent: piAgent, Repository: repositoryFromCWD(header.CWD), CWD: header.CWD,
		StartedAt: startedAt, LastActivityAt: startedAt, SessionVersion: header.Version,
		ParentSession: header.ParentSession, IncompleteTail: header.IncompleteTail,
	}, nil
}

func collectPiBranch(branch []piEntry, summary *Summary) (map[string]piMessage, map[string]piToolResult, error) {
	messages := make(map[string]piMessage)
	results := make(map[string]piToolResult)
	for _, entry := range branch {
		if timestamp, err := parsePiTime(entry.Timestamp); err == nil && timestamp.After(summary.LastActivityAt) {
			summary.LastActivityAt = timestamp
		}
		if entry.Type != messageEntryType {
			summary.Usage.Add(entry.Usage)
			continue
		}
		var message piMessage
		if err := json.Unmarshal(entry.Message, &message); err != nil {
			return nil, nil, fmt.Errorf("decode message entry %s: %w", entry.ID, err)
		}
		messages[entry.ID] = message
		summary.Usage.Add(message.Usage)
		if message.Role == "toolResult" {
			results[message.ToolCallID] = piToolResult{
				EntryID: entry.ID,
				Output:  piVisibleText(message.Content), IsError: message.IsError,
				Truncated: message.Details.Truncated, Usage: message.Usage,
			}
		}
	}
	return messages, results, nil
}

type piTurnBuilder struct {
	summary     *Summary
	messages    map[string]piMessage
	results     map[string]piToolResult
	entries     []BranchEntry
	turns       []ConversationTurn
	currentTurn int
	toolNames   map[string]bool
}

func (builder *piTurnBuilder) addEntry(sequence int, entry piEntry) {
	timestamp, _ := parsePiTime(entry.Timestamp)
	builder.entries = append(builder.entries, BranchEntry{
		Sequence: sequence, ID: entry.ID, ParentID: entry.ParentID, Type: entry.Type, Timestamp: timestamp,
	})
	switch entry.Type {
	case "session_info":
		if entry.Name != "" {
			builder.summary.Name = entry.Name
		}
	case "model_change":
		if entry.Provider != "" {
			builder.summary.ModelProvider = entry.Provider
		}
		if entry.ModelID != "" {
			builder.summary.ModelID = entry.ModelID
		}
	case messageEntryType:
		builder.addMessage(sequence, entry, builder.messages[entry.ID])
	default:
		builder.addOtherModelStep(sequence, entry, timestamp)
	}
}

func (builder *piTurnBuilder) addMessage(sequence int, entry piEntry, message piMessage) {
	switch message.Role {
	case userRole:
		builder.addUser(entry, message)
	case assistantRole:
		builder.addAssistant(sequence, entry, message)
	}
}

func (builder *piTurnBuilder) addUser(entry piEntry, message piMessage) {
	text := piVisibleText(message.Content)
	if strings.TrimSpace(text) == "" {
		return
	}
	timestamp, _ := parsePiTime(entry.Timestamp)
	builder.turns = append(builder.turns, ConversationTurn{
		Number: len(builder.turns) + 1,
		User:   Message{EntryID: entry.ID, Timestamp: timestamp, Text: text},
	})
	builder.currentTurn = len(builder.turns) - 1
}

func (builder *piTurnBuilder) addAssistant(sequence int, entry piEntry, message piMessage) {
	builder.summary.AssistantMessageCount++
	if message.Provider != "" {
		builder.summary.ModelProvider = message.Provider
	}
	if message.Model != "" {
		builder.summary.ModelID = message.Model
	}
	if builder.currentTurn < 0 {
		return
	}

	timestamp, _ := parsePiTime(entry.Timestamp)
	text := piVisibleText(message.Content)
	turn := &builder.turns[builder.currentTurn]
	if strings.TrimSpace(text) != "" {
		turn.Assistants = append(turn.Assistants, Message{EntryID: entry.ID, Timestamp: timestamp, Text: text})
	}
	turn.Usage.Add(message.Usage)
	step := ModelStep{
		Sequence: sequence, EntryID: entry.ID, Timestamp: timestamp, Kind: assistantRole,
		Text: text, Usage: message.Usage,
	}
	for _, call := range piToolCalls(message.Content) {
		result := builder.results[call.ID]
		normalized := Call{
			ID: call.ID, EntryID: entry.ID, ResultEntryID: result.EntryID, Timestamp: timestamp, Name: call.Name,
			Arguments: call.Arguments, Output: result.Output,
			OutputBytes: len([]byte(result.Output)), OutputCharacters: utf8.RuneCountInString(result.Output),
			IsError: result.IsError, Truncated: result.Truncated,
		}
		turn.ToolCalls = append(turn.ToolCalls, normalized)
		step.ToolCallIDs = append(step.ToolCallIDs, call.ID)
		turn.Usage.Add(result.Usage)
		builder.toolNames[call.Name] = true
	}
	turn.ModelSteps = append(turn.ModelSteps, step)
}

func (builder *piTurnBuilder) addOtherModelStep(sequence int, entry piEntry, timestamp time.Time) {
	if builder.currentTurn < 0 || usageIsEmpty(entry.Usage) {
		return
	}
	turn := &builder.turns[builder.currentTurn]
	turn.ModelSteps = append(turn.ModelSteps, ModelStep{
		Sequence: sequence, EntryID: entry.ID, Timestamp: timestamp, Kind: entry.Type, Usage: entry.Usage,
	})
	turn.Usage.Add(entry.Usage)
}

func usageIsEmpty(usage Usage) bool {
	return usage.Input == 0 && usage.Output == 0 && usage.CacheRead == 0 &&
		usage.CacheWrite == 0 && usage.TotalTokens == 0 && usage.ContextTokens == 0
}

func (builder *piTurnBuilder) finish() {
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
	case len(builder.turns) > 0:
		builder.summary.Title = textSummary(builder.turns[0].User.Text, 120)
	default:
		builder.summary.Title = "Pi session " + shortID(builder.summary.ID)
	}
}

func piVisibleText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var blocks []piContentBlock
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

func piToolCalls(raw json.RawMessage) []piContentBlock {
	var blocks []piContentBlock
	if json.Unmarshal(raw, &blocks) != nil {
		return nil
	}
	calls := make([]piContentBlock, 0)
	for _, block := range blocks {
		if block.Type == "toolCall" {
			if len(block.Arguments) == 0 {
				block.Arguments = json.RawMessage(`{}`)
			}
			calls = append(calls, block)
		}
	}
	return calls
}

func parsePiTime(value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, errors.New("timestamp is empty")
	}
	return time.Parse(time.RFC3339Nano, value)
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

func repositoryFromCWD(cwd string) string {
	if cwd == "" {
		return "unknown"
	}
	return filepath.Base(filepath.Clean(cwd))
}

func textSummary(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "…"
}

func shortID(id string) string {
	if len(id) <= 8 {
		return id
	}
	return id[:8]
}
