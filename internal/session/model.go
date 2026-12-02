package session

import (
	"encoding/json"
	"time"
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
	ID                 string          `json:"id"`
	EntryID            string          `json:"entry_id"`
	ResultEntryID      string          `json:"result_entry_id,omitempty"`
	Timestamp          time.Time       `json:"timestamp"`
	Name               string          `json:"name"`
	Arguments          json.RawMessage `json:"arguments"`
	ArgumentsTruncated bool            `json:"arguments_truncated,omitempty"`
	Output             string          `json:"output,omitempty"`
	OutputBytes        int             `json:"output_bytes"`
	OutputCharacters   int             `json:"output_characters"`
	IsError            bool            `json:"is_error"`
	Truncated          bool            `json:"truncated"`
}

// ConversationTurn starts with a user message and ends before the next user
// message.
type ConversationTurn struct {
	Number     int       `json:"number"`
	User       Message   `json:"user"`
	Assistants []Message `json:"assistants,omitempty"`
	ToolCalls  []Call    `json:"tool_calls,omitempty"`
	Usage      Usage     `json:"usage"`
}

// Detail contains a normalized session transcript grouped into user turns and
// ordered readable items.
type Detail struct {
	Summary Summary            `json:"summary"`
	Turns   []ConversationTurn `json:"turns"`
	Items   []Item             `json:"items"`
}

// ListFilter limits sessions returned by Catalog.List and Catalog.SearchAcross.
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
