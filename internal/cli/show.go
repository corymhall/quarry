package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/corymhall/quarry/internal/session"
	"github.com/spf13/cobra"
)

const (
	defaultToolOutputPreview = 2000
	assistantFinal           = "final"
	assistantAll             = "all"
	toolCallsSummary         = "summary"
	toolCallsFull            = "full"
	toolOutputNone           = "none"
	toolOutputPreview        = "preview"
	toolOutputFull           = "full"
)

type showOptions struct {
	Turn           int
	Assistant      string
	Tool           string
	ToolCalls      string
	ToolOutput     string
	MaxOutputChars int
	MaxOutputBytes int
	Format         string
}

func (options showOptions) validate() error {
	if options.Turn < 0 {
		return errors.New("--turn must not be negative")
	}
	if options.MaxOutputBytes < minOutputBytes {
		return errors.New("--max-output-bytes must be at least 512")
	}
	if options.MaxOutputChars < 1 {
		return errors.New("--max-output-chars must be greater than zero")
	}
	switch options.Format {
	case outputFormatText, outputFormatJSON:
	default:
		return fmt.Errorf("--format must be one of text or json, got %q", options.Format)
	}
	switch options.Assistant {
	case assistantFinal, assistantAll:
	default:
		return fmt.Errorf("--assistant must be one of final or all, got %q", options.Assistant)
	}
	switch options.ToolCalls {
	case toolCallsSummary, toolCallsFull:
	default:
		return fmt.Errorf("--tools must be one of summary or full, got %q", options.ToolCalls)
	}
	switch options.ToolOutput {
	case toolOutputNone, toolOutputPreview, toolOutputFull:
	default:
		return fmt.Errorf("--tool-output must be one of none, preview, or full, got %q", options.ToolOutput)
	}
	if options.ToolCalls != toolCallsFull && options.ToolOutput != toolOutputNone {
		return errors.New("--tool-output requires --tools full")
	}
	return nil
}

func newShowCmd(catalog *session.Catalog) *cobra.Command {
	options := showOptions{}
	command := &cobra.Command{
		Use:   "show <session>",
		Short: "Show one agent session",
		Long: "Show metadata and a user-turn index for one agent session. " +
			"Select --turn to show its user question, final assistant answer, aggregate tool use, and token use. " +
			"Intermediate assistant messages and individual tool calls require explicit options.",
		Example: "  quarry show 01a00055\n" +
			"  quarry show 01a00055 --turn 2\n" +
			"  quarry show 01a00055 --turn 2 --assistant all --tools full --tool-output preview",
		Args: cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			if err := options.validate(); err != nil {
				return err
			}
			if err := runShow(command.Context(), catalog, args[0], options, command.OutOrStdout()); err != nil {
				return fmt.Errorf("show session: %w", err)
			}
			return nil
		},
	}

	flags := command.Flags()
	flags.IntVar(&options.Turn, "turn", 0, "show one user turn by its one-based number")
	flags.StringVar(&options.Assistant, "assistant", assistantFinal, "assistant messages: final or all")
	flags.StringVar(&options.Tool, "tool", "", "include only calls to this tool")
	flags.StringVar(&options.ToolCalls, "tools", toolCallsSummary, "tool-call detail: summary or full")
	flags.StringVar(&options.ToolOutput, "tool-output", toolOutputNone, "tool-result output for --tools full: none, preview, or full")
	flags.IntVar(&options.MaxOutputChars, "max-output-chars", defaultToolOutputPreview, "maximum characters in each previewed tool result")
	flags.IntVar(&options.MaxOutputBytes, "max-output-bytes", defaultMaxBytes, "maximum total response bytes, including metadata (minimum 512)")
	flags.StringVar(&options.Format, "format", outputFormatText, "output format: text or json")

	_ = command.RegisterFlagCompletionFunc("assistant", staticCompletion(assistantFinal, assistantAll))
	_ = command.RegisterFlagCompletionFunc("format", staticCompletion(outputFormatText, outputFormatJSON))
	_ = command.RegisterFlagCompletionFunc("tools", staticCompletion(toolCallsSummary, toolCallsFull))
	_ = command.RegisterFlagCompletionFunc("tool-output", staticCompletion(toolOutputNone, toolOutputPreview, toolOutputFull))
	return command
}

func staticCompletion(values ...string) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return func(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
		return values, cobra.ShellCompDirectiveNoFileComp
	}
}

func runShow(ctx context.Context, catalog *session.Catalog, reference string, options showOptions, output io.Writer) error {
	detail, err := catalog.Get(ctx, reference)
	if err != nil {
		return err
	}
	if options.Turn == 0 {
		return writeBoundedIndex(output, options, detail)
	}
	selected, err := selectTurn(detail, options)
	if err != nil {
		return err
	}
	return writeBoundedTurn(output, options, selected)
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

func selectTurn(detail *session.Detail, options showOptions) (sessionTurnOutput, error) {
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

func selectToolCallDetails(calls []session.Call, options showOptions) []session.Call {
	if options.ToolCalls == toolCallsSummary {
		return nil
	}
	selected := append([]session.Call(nil), calls...)
	for index := range selected {
		applyToolOutputPolicy(&selected[index], options)
	}
	return selected
}

func applyToolOutputPolicy(call *session.Call, options showOptions) {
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

func writeBoundedIndex(output io.Writer, options showOptions, detail *session.Detail) error {
	allTurns := detail.Turns
	return writeBoundedPrefix(output, options.MaxOutputBytes, len(allTurns), func(out io.Writer, keep int) error {
		selected := *detail
		selected.Turns = allTurns[:keep]
		return writeIndex(out, options.Format, &selected, len(allTurns)-keep)
	})
}

func writeBoundedTurn(output io.Writer, options showOptions, selected sessionTurnOutput) error {
	if options.MaxOutputBytes < minOutputBytes {
		return errors.New("--max-output-bytes must be at least 512")
	}
	selected.Turn.Assistants = append([]session.Message(nil), selected.Turn.Assistants...)
	selected.Turn.ToolCalls = append([]session.Call(nil), selected.Turn.ToolCalls...)
	if data, fits, err := renderFits(options.MaxOutputBytes, func(out io.Writer) error {
		return writeTurn(out, options.Format, selected)
	}); err != nil {
		return err
	} else if fits {
		_, err = output.Write(data)
		return err
	}
	if len(selected.Turn.ToolCalls) > 0 {
		allCalls := selected.Turn.ToolCalls
		noCalls := selected
		noCalls.Turn.ToolCalls = nil
		noCalls.OmittedToolCalls += len(allCalls)
		noCalls.Truncated = true
		if _, fits, err := renderFits(options.MaxOutputBytes, func(out io.Writer) error {
			return writeTurn(out, options.Format, noCalls)
		}); err != nil {
			return err
		} else if fits {
			return writeBoundedPrefix(output, options.MaxOutputBytes, len(allCalls), func(out io.Writer, keep int) error {
				candidate := selected
				candidate.Turn.ToolCalls = allCalls[:keep]
				candidate.OmittedToolCalls += len(allCalls) - keep
				candidate.Truncated = candidate.Truncated || keep < len(allCalls)
				return writeTurn(out, options.Format, candidate)
			})
		}
		selected = noCalls
	}
	return writeBoundedResponse(output, options.MaxOutputBytes, func(out io.Writer) error {
		return writeTurn(out, options.Format, selected)
	}, func() bool { return shrinkTurn(&selected) })
}

func shrinkTurn(selected *sessionTurnOutput) bool {
	selected.Truncated = true
	turn := &selected.Turn
	if len(turn.Assistants) > 1 {
		selected.OmittedAssistantMessages++
		turn.Assistants = turn.Assistants[1:]
		return true
	}
	if len(turn.Assistants) == 1 && len(turn.Assistants[0].Text) > len(turn.User.Text) {
		message := &turn.Assistants[0]
		message.Text = halfText(message.Text)
		message.Truncated = true
		return true
	}
	if turn.User.Text != "" {
		turn.User.Text = halfText(turn.User.Text)
		turn.User.Truncated = true
		return true
	}
	if len(turn.Assistants) > 0 {
		selected.OmittedAssistantMessages++
		turn.Assistants = nil
		return true
	}
	if len(selected.ToolSummary) > 0 {
		selected.ToolSummary = selected.ToolSummary[:len(selected.ToolSummary)-1]
		selected.ToolSummaryTruncated = true
		return true
	}
	return false
}

func writeIndex(output io.Writer, format string, detail *session.Detail, omitted int) error {
	index := sessionIndexOutput{
		Summary:      detail.Summary,
		Turns:        make([]turnIndex, 0, len(detail.Turns)),
		Truncated:    omitted > 0,
		OmittedTurns: omitted,
	}
	for _, turn := range detail.Turns {
		index.Turns = append(index.Turns, turnIndex{
			Number:            turn.Number,
			UserEntryID:       turn.User.EntryID,
			Question:          oneLine(turn.User.Text, 240),
			AssistantMessages: len(turn.Assistants),
			ToolCalls:         len(turn.ToolCalls),
			ContextTokens:     turn.Usage.ContextTokens,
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

func writeTurn(output io.Writer, format string, selected sessionTurnOutput) error {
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
	for _, message := range turn.Assistants {
		if _, err := fmt.Fprintf(output, "\nASSISTANT [%s]%s\n%s\n", message.EntryID, truncatedLabel(message.Truncated), message.Text); err != nil {
			return err
		}
	}
	for _, call := range turn.ToolCalls {
		if err := writeToolCall(output, call); err != nil {
			return err
		}
	}
	if err := writeIncompleteTailWarning(output, summary.IncompleteTail); err != nil {
		return err
	}
	return writeBudgetWarning(output, selected.Truncated)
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
