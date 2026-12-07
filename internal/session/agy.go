package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// AgyDirEnv overrides the default Antigravity CLI (agy) data directory.
	// Multiple roots may be separated by [os.PathListSeparator].
	AgyDirEnv = "QUARRY_AGY_DIR"

	agyAgent             = "agy"
	agyFullTranscript    = "transcript_full.jsonl"
	agyCompactTranscript = "transcript.jsonl"
	agySummariesDB       = "conversation_summaries.db"
	agyStatusError       = "ERROR"

	agyStepUserInput           = "USER_INPUT"
	agyStepSystemMessage       = "SYSTEM_MESSAGE"
	agyStepPlannerResponse     = "PLANNER_RESPONSE"
	agyStepGeneric             = "GENERIC"
	agyStepCheckpoint          = "CHECKPOINT"
	agyStepConversationHistory = "CONVERSATION_HISTORY"
	agyStepErrorMessage        = "ERROR_MESSAGE"
)

// AgyAdapter discovers and parses Antigravity CLI (agy) sessions.
type AgyAdapter struct {
	Dir string
}

// NewAgyAdapter returns an adapter for agy sessions stored under dir.
func NewAgyAdapter(dir string) *AgyAdapter {
	return &AgyAdapter{Dir: dir}
}

// Name returns the canonical agent identifier for agy.
func (adapter *AgyAdapter) Name() string { return agyAgent }

// OpenScan discovers agy transcripts under brain/<id>/.system_generated/logs/
// across [os.PathListSeparator]-delimited directories in adapter.Dir.
func (adapter *AgyAdapter) OpenScan(ctx context.Context) (SessionScan, error) {
	roots := agyDirs(adapter.Dir)
	if len(roots) == 0 {
		return staticScan{}, nil
	}
	seen := make(map[string]struct{})
	var entries []SessionEntry
	for _, root := range roots {
		rootEntries, err := scanAgyRoot(ctx, root, seen)
		if err != nil {
			return nil, err
		}
		entries = append(entries, rootEntries...)
	}
	return staticScan{entries: entries}, nil
}

func scanAgyRoot(ctx context.Context, root string, seen map[string]struct{}) ([]SessionEntry, error) {
	brainDir := filepath.Join(root, "brain")
	dirEntries, err := os.ReadDir(brainDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("scan agy sessions: %w", err)
	}
	metadata, err := loadAgyMetadata(ctx, filepath.Join(root, agySummariesDB))
	if err != nil {
		return nil, err
	}
	entries := make([]SessionEntry, 0, len(dirEntries))
	for _, dirEntry := range dirEntries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !dirEntry.IsDir() {
			continue
		}
		id := dirEntry.Name()
		if _, exists := seen[id]; exists {
			continue
		}
		path := agyTranscriptPath(filepath.Join(brainDir, id))
		if path == "" {
			continue
		}
		seen[id] = struct{}{}
		entries = append(entries, agySessionEntry{id: id, path: path, meta: metadata[id]})
	}
	return entries, nil
}

func agyDirs(raw string) []string {
	if raw == "" {
		return nil
	}
	seen := make(map[string]struct{})
	var dirs []string
	for _, part := range filepath.SplitList(raw) {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		cleaned := filepath.Clean(trimmed)
		if _, exists := seen[cleaned]; exists {
			continue
		}
		seen[cleaned] = struct{}{}
		dirs = append(dirs, cleaned)
	}
	return dirs
}

// ReadReference parses a direct agy transcript JSONL file path.
func (adapter *AgyAdapter) ReadReference(ctx context.Context, reference string) (*Detail, bool, error) {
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
	if !isAgyStepType(peek.Type) {
		return nil, false, nil
	}
	id, appDir := agyLocationFromPath(reference)
	var meta agyMetadata
	if appDir != "" {
		loaded, loadErr := loadAgyMetadata(ctx, filepath.Join(appDir, agySummariesDB))
		if loadErr != nil {
			return nil, true, loadErr
		}
		meta = loaded[id]
	}
	detail, err := parseAgySession(ctx, reference, id, meta)
	return detail, true, err
}

type agyMetadata struct {
	title         string
	cwd           string
	parentSession string
}

type agySessionEntry struct {
	id   string
	path string
	meta agyMetadata
}

func (entry agySessionEntry) Reference() string { return entry.path }

func (entry agySessionEntry) Header() (SessionHeader, error) {
	line, err := readFirstJSONLLine(entry.path)
	if err != nil {
		return SessionHeader{}, err
	}
	step, err := decodeAgyStep(line)
	if err != nil {
		return SessionHeader{}, fmt.Errorf("decode agy header: %w", err)
	}
	return agyHeaderFromStep(entry.id, entry.meta, step)
}

func (entry agySessionEntry) Read(ctx context.Context) (*Detail, error) {
	return parseAgySession(ctx, entry.path, entry.id, entry.meta)
}

type agyStep struct {
	StepIndex       *int          `json:"step_index"`
	Source          string        `json:"source"`
	Type            string        `json:"type"`
	Status          string        `json:"status"`
	CreatedAt       string        `json:"created_at"`
	Content         string        `json:"content"`
	Error           string        `json:"error"`
	Model           string        `json:"model"`
	InputTokens     int64         `json:"input_tokens"`
	CacheReadTokens int64         `json:"cache_read_tokens"`
	OutputTokens    int64         `json:"output_tokens"`
	ToolCalls       []agyToolCall `json:"tool_calls"`
	TruncatedFields []string      `json:"truncated_fields"`
}

type agyToolCall struct {
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}

func isAgyStepType(kind string) bool {
	switch kind {
	case agyStepUserInput,
		agyStepSystemMessage,
		agyStepPlannerResponse,
		agyStepGeneric,
		agyStepCheckpoint,
		agyStepConversationHistory,
		agyStepErrorMessage:
		return true
	default:
		return false
	}
}

func decodeAgyStep(line []byte) (agyStep, error) {
	var step agyStep
	if err := json.Unmarshal(line, &step); err != nil {
		return agyStep{}, err
	}
	return step, nil
}

func agyHeaderFromStep(id string, meta agyMetadata, step agyStep) (SessionHeader, error) {
	if !isAgyStepType(step.Type) {
		return SessionHeader{}, errors.New("first entry is not an agy transcript step")
	}
	return SessionHeader{
		ID:            id,
		Agent:         agyAgent,
		CWD:           meta.cwd,
		Name:          meta.title,
		StartedAt:     step.CreatedAt,
		ParentSession: meta.parentSession,
	}, nil
}

// agyTranscriptPath prefers transcript_full.jsonl and falls back to compact
// transcript.jsonl. Non-ErrNotExist errors (such as unreadable directories)
// return the candidate path so entry.Header surfaces them in search coverage.
func agyTranscriptPath(convDir string) string {
	logsDir := filepath.Join(convDir, ".system_generated", "logs")
	inaccessible := ""
	for _, name := range []string{agyFullTranscript, agyCompactTranscript} {
		candidate := filepath.Join(logsDir, name)
		info, err := os.Stat(candidate) //nolint:gosec // User-owned local transcript path.
		if err == nil && !info.IsDir() {
			return candidate
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) && inaccessible == "" {
			inaccessible = candidate
		}
	}
	return inaccessible
}

func agyLocationFromPath(path string) (id, appDir string) {
	clean := normalizedDirectory(path)
	logsDir := filepath.Dir(clean)
	sysDir := filepath.Dir(logsDir)
	convDir := filepath.Dir(sysDir)
	brainDir := filepath.Dir(convDir)
	if filepath.Base(logsDir) == "logs" &&
		filepath.Base(sysDir) == ".system_generated" &&
		filepath.Base(brainDir) == "brain" &&
		filepath.Base(convDir) != "" &&
		filepath.Base(convDir) != "." {
		return filepath.Base(convDir), filepath.Dir(brainDir)
	}
	return strings.TrimSuffix(filepath.Base(clean), jsonlExt), ""
}

func parseAgySession(ctx context.Context, path, id string, meta agyMetadata) (*Detail, error) {
	var header SessionHeader
	hasHeader := false
	builder := agyBuilder{}

	digest, incomplete, err := scanLiveJSONL(ctx, path, func(lineNumber int, line []byte, unterminated bool) (bool, error) {
		return builder.handleLine(lineNumber, line, unterminated, id, meta, &header, &hasHeader)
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
	return buildDetail(header, builder.events)
}

type agyBuilder struct {
	events       []transcriptEvent
	hasUserInput bool
	hasAssistant bool
	pendingCalls []string
}

func (builder *agyBuilder) handleLine(
	lineNumber int,
	line []byte,
	unterminated bool,
	id string,
	meta agyMetadata,
	header *SessionHeader,
	hasHeader *bool,
) (bool, error) {
	step, err := decodeAgyStep(line)
	if err != nil {
		if lineNumber > 1 && unterminated && incompleteJSON(line) {
			return true, nil
		}
		return false, fmt.Errorf("decode agy line %d: %w", lineNumber, err)
	}
	if lineNumber == 1 {
		decoded, headerErr := agyHeaderFromStep(id, meta, step)
		if headerErr != nil {
			return false, headerErr
		}
		*header = decoded
		*hasHeader = true
	}
	builder.add(step, lineNumber)
	return false, nil
}

func (builder *agyBuilder) add(step agyStep, lineNumber int) {
	entryID := "line_" + strconv.Itoa(lineNumber)
	if step.StepIndex != nil {
		entryID = "step_" + strconv.Itoa(*step.StepIndex)
	}
	timestamp, _ := parseTimestamp(step.CreatedAt)

	contentTruncated := slices.Contains(step.TruncatedFields, "content")

	switch step.Type {
	case agyStepUserInput:
		builder.hasUserInput = true
		builder.pendingCalls = nil
		builder.events = append(builder.events, transcriptEvent{
			ID:        entryID,
			Timestamp: timestamp,
			Kind:      eventUser,
			Text:      extractAgyUserText(step.Content),
			Truncated: contentTruncated,
		})
	case agyStepSystemMessage:
		// Subagent sessions have no USER_INPUT and begin with SYSTEM_MESSAGE
		// assignments; once the assistant starts responding, later system
		// messages are notifications and must not start new user turns.
		if !builder.hasUserInput && !builder.hasAssistant {
			builder.pendingCalls = nil
			builder.events = append(builder.events, transcriptEvent{
				ID:        entryID,
				Timestamp: timestamp,
				Kind:      eventUser,
				Text:      extractAgySystemText(step.Content),
				Truncated: contentTruncated,
			})
			return
		}
		builder.events = append(builder.events, transcriptEvent{ID: entryID, Timestamp: timestamp, Kind: eventOther})
	case agyStepPlannerResponse:
		builder.hasAssistant = true
		builder.addPlanner(entryID, timestamp, step, contentTruncated)
	case agyStepGeneric:
		builder.addGeneric(entryID, timestamp, step, contentTruncated)
	case agyStepCheckpoint:
		builder.events = append(builder.events, transcriptEvent{
			ID:        entryID,
			Timestamp: timestamp,
			Kind:      eventUsage,
			Usage:     agyUsage(step.InputTokens, step.CacheReadTokens, step.OutputTokens),
		})
	default:
		builder.events = append(builder.events, transcriptEvent{ID: entryID, Timestamp: timestamp, Kind: eventOther})
	}
}

func (builder *agyBuilder) addPlanner(entryID string, timestamp time.Time, step agyStep, contentTruncated bool) {
	builder.pendingCalls = nil
	callsTruncated := slices.Contains(step.TruncatedFields, "tool_calls")
	calls := make([]toolCallEvent, 0, len(step.ToolCalls))
	for index, call := range step.ToolCalls {
		callID := fmt.Sprintf("%s:call_%d", entryID, index)
		args := call.Args
		if len(args) == 0 {
			args = json.RawMessage(`{}`)
		}
		calls = append(calls, toolCallEvent{
			ID:                 callID,
			Name:               call.Name,
			Arguments:          args,
			ArgumentsTruncated: callsTruncated,
		})
		builder.pendingCalls = append(builder.pendingCalls, callID)
	}
	builder.events = append(builder.events, transcriptEvent{
		ID:        entryID,
		Timestamp: timestamp,
		Kind:      eventAssistant,
		Text:      step.Content,
		Truncated: contentTruncated,
		ModelID:   step.Model,
		Usage:     agyUsage(step.InputTokens, step.CacheReadTokens, step.OutputTokens),
		ToolCalls: calls,
	})
}

func (builder *agyBuilder) addGeneric(entryID string, timestamp time.Time, step agyStep, contentTruncated bool) {
	if len(builder.pendingCalls) == 0 {
		builder.events = append(builder.events, transcriptEvent{ID: entryID, Timestamp: timestamp, Kind: eventOther})
		return
	}
	callID := builder.pendingCalls[0]
	builder.pendingCalls = builder.pendingCalls[1:]
	output := step.Content
	if output == "" && step.Error != "" {
		output = step.Error
	}
	builder.events = append(builder.events, transcriptEvent{
		ID:        entryID,
		Timestamp: timestamp,
		Kind:      eventToolResult,
		Result: &toolResultEvent{
			CallID:    callID,
			Output:    output,
			IsError:   step.Status == agyStatusError || step.Error != "",
			Truncated: contentTruncated,
		},
	})
}

// agy reports input_tokens as uncached input, so ContextTokens is additive
// with cache_read_tokens (unlike Codex, where input_tokens includes cached).
func agyUsage(inputTokens, cacheReadTokens, outputTokens int64) Usage {
	input := max(0, inputTokens)
	cacheRead := max(0, cacheReadTokens)
	output := max(0, outputTokens)
	return Usage{
		Input:       input,
		CacheRead:   cacheRead,
		Output:      output,
		TotalTokens: input + cacheRead + output,
	}
}

func extractAgyUserText(content string) string {
	const openTag = "<USER_REQUEST>"
	const closeTag = "</USER_REQUEST>"
	_, rest, ok := strings.Cut(content, openTag)
	if !ok {
		return content
	}
	end := strings.LastIndex(rest, closeTag)
	if end < 0 {
		return content
	}
	return strings.Trim(rest[:end], "\r\n")
}

// extractAgySystemText requires <SYSTEM_MESSAGE> at a line boundary because
// agy's wrapper preamble mentions `<SYSTEM_MESSAGE>` inline on line 1.
func extractAgySystemText(content string) string {
	const closeTag = "</SYSTEM_MESSAGE>"
	var rest string
	switch {
	case strings.HasPrefix(content, "<SYSTEM_MESSAGE>\n"):
		rest = content[len("<SYSTEM_MESSAGE>\n"):]
	case strings.HasPrefix(content, "<SYSTEM_MESSAGE>\r\n"):
		rest = content[len("<SYSTEM_MESSAGE>\r\n"):]
	default:
		const marker = "\n<SYSTEM_MESSAGE>\n"
		var ok bool
		_, rest, ok = strings.Cut(content, marker)
		if !ok {
			return content
		}
	}
	end := strings.LastIndex(rest, closeTag)
	if end < 0 {
		return content
	}
	return strings.Trim(rest[:end], "\r\n")
}

// loadAgyMetadata reads optional conversation titles, workspaces, and parent
// links from conversation_summaries.db. Missing or unreadable metadata never
// hides transcript evidence, while context cancellation still propagates.
func loadAgyMetadata(ctx context.Context, dbPath string) (map[string]agyMetadata, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	metadata := make(map[string]agyMetadata)
	if _, err := os.Stat(dbPath); err != nil {
		return metadata, nil
	}
	db, err := openReadOnlySQLite(ctx, dbPath)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return metadata, nil
	}
	defer func() { _ = db.Close() }()

	rows, err := db.QueryContext(
		ctx,
		"SELECT conversation_id, coalesce(title, ''), coalesce(workspace_uris, ''), coalesce(parent_conversation_id, '') FROM conversation_summaries",
	)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return metadata, nil
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var id, title, urisRaw, parent string
		if err := rows.Scan(&id, &title, &urisRaw, &parent); err != nil {
			break
		}
		metadata[id] = agyMetadata{
			title:         title,
			cwd:           firstAgyWorkspacePath(urisRaw),
			parentSession: parent,
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	inheritAgyParentCWDs(metadata)
	return metadata, nil
}

func inheritAgyParentCWDs(metadata map[string]agyMetadata) {
	for id, meta := range metadata {
		if meta.cwd != "" || meta.parentSession == "" {
			continue
		}
		seen := map[string]bool{id: true}
		current := meta.parentSession
		for current != "" && !seen[current] {
			seen[current] = true
			parent, ok := metadata[current]
			if !ok {
				break
			}
			if parent.cwd != "" {
				meta.cwd = parent.cwd
				metadata[id] = meta
				break
			}
			current = parent.parentSession
		}
	}
}

func firstAgyWorkspacePath(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	var uris []string
	if err := json.Unmarshal([]byte(raw), &uris); err != nil {
		return ""
	}
	for _, item := range uris {
		if path := workspaceURIToPath(item); path != "" {
			return path
		}
	}
	return ""
}

func workspaceURIToPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "file://") {
		parsed, err := url.Parse(trimmed)
		if err != nil || parsed.Path == "" {
			return ""
		}
		return filepath.Clean(parsed.Path)
	}
	if !strings.Contains(trimmed, "://") && filepath.IsAbs(trimmed) {
		return filepath.Clean(trimmed)
	}
	return ""
}
