package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode/utf8"

	"github.com/corymhall/quarry/pkg/session"
)

// NewSessionListRunner connects the list command to the session catalog.
func NewSessionListRunner(catalog *session.Catalog) SessionListRunner {
	return func(ctx context.Context, options SessionListOptions, output io.Writer) error {
		filter, err := options.scopeFilter()
		if err != nil {
			return err
		}
		summaries, err := catalog.List(ctx, filter)
		if err != nil {
			return err
		}
		return writeSessionList(output, options.Format, summaries)
	}
}

func (options SessionListOptions) scopeFilter() (session.ListFilter, error) {
	if err := validateSessionAgent(options.Agent); err != nil {
		return session.ListFilter{}, err
	}
	now := time.Now()
	since, err := parseSessionBoundary(options.Since, now)
	if err != nil {
		return session.ListFilter{}, fmt.Errorf("parse --since: %w", err)
	}
	until, err := parseSessionBoundary(options.Until, now)
	if err != nil {
		return session.ListFilter{}, fmt.Errorf("parse --until: %w", err)
	}
	if since != nil && until != nil && since.After(*until) {
		return session.ListFilter{}, errors.New("--since must not be after --until")
	}
	return session.ListFilter{
		Agent: options.Agent, Repository: options.Repository, CWD: options.CWD, CWDTree: options.CWDTree,
		Since: since, Until: until, Model: options.Model, Tool: options.Tool, Named: options.Named, Limit: options.Limit,
	}, nil
}

// NewSessionShowRunner connects the show command to the session catalog.
func NewSessionShowRunner(catalog *session.Catalog) SessionShowRunner {
	return func(ctx context.Context, reference string, options SessionShowOptions, output io.Writer) error {
		return runSessionShow(ctx, catalog, reference, options, output)
	}
}

func runSessionShow(
	ctx context.Context,
	catalog *session.Catalog,
	reference string,
	options SessionShowOptions,
	output io.Writer,
) error {
	if err := options.Validate(); err != nil {
		return err
	}
	detail, err := catalog.Get(ctx, reference)
	if err != nil {
		return err
	}
	if options.Turn == 0 {
		return writeBoundedSessionIndex(output, options, detail)
	}
	selected, err := selectSessionTurn(detail, options)
	if err != nil {
		return err
	}
	return writeBoundedSessionTurn(output, options, selected)
}

func selectSessionTurn(detail *session.Detail, options SessionShowOptions) (sessionTurnOutput, error) {
	if options.Turn > len(detail.Turns) {
		return sessionTurnOutput{}, fmt.Errorf(
			"turn %d does not exist; session has %d user turns", options.Turn, len(detail.Turns),
		)
	}
	turn := detail.Turns[options.Turn-1]
	turn.ToolCalls = filterToolCalls(turn.ToolCalls, options.Tool)
	toolSummary := summarizeToolCalls(turn.ToolCalls)
	turn.Assistants = selectAssistantMessages(turn.Assistants, options.Assistant)
	turn.ToolCalls = selectToolCallDetails(turn.ToolCalls, options)
	turn.ModelSteps = nil
	return sessionTurnOutput{Summary: detail.Summary, Turn: turn, ToolSummary: toolSummary}, nil
}

func filterToolCalls(calls []session.Call, name string) []session.Call {
	if name == "" {
		return calls
	}
	filtered := make([]session.Call, 0, len(calls))
	for _, call := range calls {
		if strings.EqualFold(call.Name, name) {
			filtered = append(filtered, call)
		}
	}
	return filtered
}

func selectAssistantMessages(messages []session.Message, selection string) []session.Message {
	if selection == assistantFinal && len(messages) > 1 {
		return messages[len(messages)-1:]
	}
	return messages
}

func selectToolCallDetails(calls []session.Call, options SessionShowOptions) []session.Call {
	if options.ToolCalls == toolCallsSummary {
		return nil
	}
	selected := append([]session.Call(nil), calls...)
	for index := range selected {
		applyToolOutputPolicy(&selected[index], options)
	}
	return selected
}

type sessionIndexOutput struct {
	Summary      session.Summary `json:"summary"`
	Turns        []turnIndex     `json:"turns"`
	Truncated    bool            `json:"truncated"`
	OmittedTurns int             `json:"omitted_turns,omitempty"`
}

type turnIndex struct {
	Number            int    `json:"number"`
	UserEntryID       string `json:"user_entry_id"`
	Question          string `json:"question"`
	AssistantMessages int    `json:"assistant_messages"`
	ToolCalls         int    `json:"tool_calls"`
	ContextTokens     int64  `json:"context_tokens"`
}

type sessionTurnOutput struct {
	Summary                  session.Summary          `json:"summary"`
	Turn                     session.ConversationTurn `json:"turn"`
	ToolSummary              []toolCount              `json:"tool_summary,omitempty"`
	Truncated                bool                     `json:"truncated"`
	OmittedToolCalls         int                      `json:"omitted_tool_calls,omitempty"`
	OmittedAssistantMessages int                      `json:"omitted_assistant_messages,omitempty"`
	ToolSummaryTruncated     bool                     `json:"tool_summary_truncated,omitempty"`
}

type toolCount struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

func writeSessionList(output io.Writer, format string, summaries []session.Summary) error {
	switch format {
	case outputFormatJSON:
		return writeJSON(output, summaries, true)
	case outputFormatJSONL:
		encoder := json.NewEncoder(output)
		encoder.SetEscapeHTML(false)
		for _, summary := range summaries {
			if err := encoder.Encode(summary); err != nil {
				return err
			}
		}
		return nil
	case outputFormatText:
		references := uniqueSessionReferences(summaries)
		writer := tabwriter.NewWriter(output, 0, 4, 2, ' ', 0)
		if _, err := fmt.Fprintln(writer, "ID\tAGENT\tLAST ACTIVITY\tREPOSITORY\tTURNS\tTOOLS\tMODEL\tTITLE"); err != nil {
			return err
		}
		for index, summary := range summaries {
			if _, err := fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%d\t%d\t%s\t%s\n",
				references[index], summary.Agent, summary.LastActivityAt.UTC().Format("2006-01-02 15:04"),
				summary.Repository, summary.UserTurnCount, summary.ToolCallCount, summary.ModelID,
				oneLine(summary.Title, 80)); err != nil {
				return err
			}
		}
		if err := writer.Flush(); err != nil {
			return err
		}
		return writeSessionListWarnings(output, summaries)
	default:
		return fmt.Errorf("unsupported output format %q", format)
	}
}

func writeSessionListWarnings(output io.Writer, summaries []session.Summary) error {
	for _, summary := range summaries {
		if !summary.IncompleteTail {
			continue
		}
		if _, err := fmt.Fprintf(output, "Session %s: ", summary.ID); err != nil {
			return err
		}
		if err := writeIncompleteTailWarning(output, true); err != nil {
			return err
		}
	}
	return nil
}

func writeSessionIndex(output io.Writer, format string, detail *session.Detail, omitted int) error {
	index := sessionIndexOutput{Summary: detail.Summary, Turns: make([]turnIndex, 0, len(detail.Turns)), Truncated: omitted > 0, OmittedTurns: omitted}
	for _, turn := range detail.Turns {
		index.Turns = append(index.Turns, turnIndex{
			Number: turn.Number, UserEntryID: turn.User.EntryID, Question: oneLine(turn.User.Text, 240),
			AssistantMessages: len(turn.Assistants), ToolCalls: len(turn.ToolCalls), ContextTokens: turn.Usage.ContextTokens,
		})
	}
	if format == outputFormatJSON {
		return writeJSON(output, index, true)
	}

	if _, err := fmt.Fprintf(output,
		"Session: %s\nTitle: %s\nRepository: %s\nWorking directory: %s\nStarted: %s\nLast activity: %s\nModel: %s/%s\nActive leaf: %s\nSource: %s\nSHA-256: %s\nUsage: %d context tokens, %d output tokens\n\n",
		detail.Summary.ID, detail.Summary.Title, detail.Summary.Repository, detail.Summary.CWD,
		detail.Summary.StartedAt.UTC().Format(time.RFC3339), detail.Summary.LastActivityAt.UTC().Format(time.RFC3339),
		detail.Summary.ModelProvider, detail.Summary.ModelID, detail.Summary.ActiveLeafID,
		detail.Summary.FilePath, detail.Summary.SHA256, detail.Summary.Usage.ContextTokens, detail.Summary.Usage.Output); err != nil {
		return err
	}
	writer := tabwriter.NewWriter(output, 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintln(writer, "TURN\tUSER ENTRY\tCONTEXT\tTOOLS\tQUESTION"); err != nil {
		return err
	}
	for _, turn := range index.Turns {
		if _, err := fmt.Fprintf(writer, "%d\t%s\t%d\t%d\t%s\n",
			turn.Number, turn.UserEntryID, turn.ContextTokens, turn.ToolCalls, turn.Question); err != nil {
			return err
		}
	}
	if err := writer.Flush(); err != nil {
		return err
	}
	if err := writeIncompleteTailWarning(output, detail.Summary.IncompleteTail); err != nil {
		return err
	}
	return writeBudgetWarning(output, omitted > 0)
}

func writeSessionTurn(output io.Writer, format string, selected sessionTurnOutput) error {
	if format == outputFormatJSON {
		return writeJSON(output, selected, true)
	}
	summary := selected.Summary
	turn := selected.Turn
	if _, err := fmt.Fprintf(output, "Session: %s\nTitle: %s\nTurn: %d\nUser entry: %s\nUsage: %d context tokens, %d output tokens\nTools: %s\n\nUSER%s\n%s\n",
		summary.ID, summary.Title, turn.Number, turn.User.EntryID, turn.Usage.ContextTokens, turn.Usage.Output,
		formatToolSummary(selected.ToolSummary), truncatedLabel(turn.User.Truncated), turn.User.Text); err != nil {
		return err
	}
	if err := writeAssistantMessages(output, turn.Assistants); err != nil {
		return err
	}
	if err := writeToolCalls(output, turn.ToolCalls); err != nil {
		return err
	}
	if err := writeIncompleteTailWarning(output, summary.IncompleteTail); err != nil {
		return err
	}
	return writeBudgetWarning(output, selected.Truncated)
}

func writeAssistantMessages(output io.Writer, messages []session.Message) error {
	for _, message := range messages {
		if _, err := fmt.Fprintf(output, "\nASSISTANT [%s]%s\n%s\n", message.EntryID, truncatedLabel(message.Truncated), message.Text); err != nil {
			return err
		}
	}
	return nil
}

func writeToolCalls(output io.Writer, calls []session.Call) error {
	for _, call := range calls {
		if err := writeToolCall(output, call); err != nil {
			return err
		}
	}
	return nil
}

func writeToolCall(output io.Writer, call session.Call) error {
	if _, err := fmt.Fprintf(output, "\nTOOL %s [%s]\nArguments: %s\n", call.Name, call.ID, call.Arguments); err != nil {
		return err
	}
	if call.Output != "" {
		if _, err := fmt.Fprintf(output, "Result%s:\n%s\n", truncatedLabel(call.Truncated), call.Output); err != nil {
			return err
		}
	}
	if call.IsError {
		_, err := fmt.Fprintln(output, "Status: error")
		return err
	}
	return nil
}

func writeJSON(output io.Writer, value any, indent bool) error {
	encoder := json.NewEncoder(output)
	encoder.SetEscapeHTML(false)
	if indent {
		encoder.SetIndent("", "  ")
	}
	return encoder.Encode(value)
}

func summarizeToolCalls(calls []session.Call) []toolCount {
	counts := make(map[string]int)
	for _, call := range calls {
		counts[call.Name]++
	}
	names := make([]string, 0, len(counts))
	for name := range counts {
		names = append(names, name)
	}
	sort.Strings(names)
	summary := make([]toolCount, 0, len(names))
	for _, name := range names {
		summary = append(summary, toolCount{Name: name, Count: counts[name]})
	}
	return summary
}

func formatToolSummary(summary []toolCount) string {
	if len(summary) == 0 {
		return "none"
	}
	parts := make([]string, 0, len(summary))
	for _, item := range summary {
		parts = append(parts, fmt.Sprintf("%s=%d", item.Name, item.Count))
	}
	return strings.Join(parts, ", ")
}

func applyToolOutputPolicy(call *session.Call, options SessionShowOptions) {
	switch options.ToolOutput {
	case toolOutputNone:
		call.Output = ""
	case toolOutputPreview:
		var truncated bool
		call.Output, truncated = truncateRunes(call.Output, options.MaxOutputChars)
		call.Truncated = call.Truncated || truncated
	case toolOutputFull:
	}
}

func parseSessionBoundary(value string, now time.Time) (*time.Time, error) {
	if value == "" {
		return nil, nil
	}
	if dayCount, ok := strings.CutSuffix(value, "d"); ok {
		days, err := strconv.Atoi(dayCount)
		if err != nil || days < 0 {
			return nil, fmt.Errorf("invalid day duration %q", value)
		}
		boundary := now.Add(-time.Duration(days) * 24 * time.Hour)
		return &boundary, nil
	}
	if duration, err := time.ParseDuration(value); err == nil {
		boundary := now.Add(-duration)
		return &boundary, nil
	}
	if parsed, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return &parsed, nil
	}
	if parsed, err := time.Parse("2006-01-02", value); err == nil {
		return &parsed, nil
	}
	return nil, fmt.Errorf("%q is not RFC 3339, YYYY-MM-DD, or a relative duration", value)
}

func oneLine(value string, limit int) string {
	return firstResult(strings.Join(strings.Fields(value), " "), limit)
}

func truncateRunes(value string, limit int) (string, bool) {
	if utf8.RuneCountInString(value) <= limit {
		return value, false
	}
	runes := []rune(value)
	return string(runes[:limit]) + "\n… output truncated by quarry …", true
}

func firstResult(value string, limit int) string {
	if utf8.RuneCountInString(value) <= limit {
		return value
	}
	runes := []rune(value)
	return string(runes[:limit]) + "…"
}

func uniqueSessionReferences(summaries []session.Summary) []string {
	references := make([]string, len(summaries))
	for index, summary := range summaries {
		length := min(8, len(summary.ID))
		for length < len(summary.ID) {
			prefix := summary.ID[:length]
			unique := true
			for otherIndex, other := range summaries {
				if otherIndex != index && strings.HasPrefix(other.ID, prefix) {
					unique = false
					break
				}
			}
			if unique {
				break
			}
			length++
		}
		references[index] = summary.ID[:length]
	}
	return references
}

func truncatedLabel(truncated bool) string {
	if truncated {
		return " (truncated)"
	}
	return ""
}
