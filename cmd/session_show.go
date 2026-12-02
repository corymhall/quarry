package cmd

import (
	"errors"
	"fmt"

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

// SessionShowOptions controls session detail selection and output.
type SessionShowOptions struct {
	Turn           int
	Assistant      string
	Tool           string
	ToolCalls      string
	ToolOutput     string
	MaxOutputChars int
	MaxOutputBytes int
	Format         string
}

// Validate checks command-level session show constraints.
func (options SessionShowOptions) Validate() error {
	if options.Turn < 0 {
		return errors.New("--turn must not be negative")
	}
	if options.MaxOutputBytes < 512 {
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

// NewSessionShowCmd builds the command that displays one session or user turn.
func NewSessionShowCmd(run SessionShowRunner) *cobra.Command {
	options := SessionShowOptions{}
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
			if err := options.Validate(); err != nil {
				return err
			}
			if run == nil {
				return errors.New("session inspection is not implemented")
			}
			if err := run(command.Context(), args[0], options, command.OutOrStdout()); err != nil {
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
	flags.IntVar(&options.MaxOutputBytes, "max-output-bytes", 16000, "maximum total response bytes, including metadata (minimum 512)")
	flags.StringVar(&options.Format, "format", outputFormatText, "output format: text or json")

	_ = command.RegisterFlagCompletionFunc("assistant", completeAssistantMessages)
	_ = command.RegisterFlagCompletionFunc("format", completeSessionShowFormat)
	_ = command.RegisterFlagCompletionFunc("tools", completeToolCalls)
	_ = command.RegisterFlagCompletionFunc("tool-output", completeToolOutput)
	return command
}

func completeAssistantMessages(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
	return []string{assistantFinal, assistantAll}, cobra.ShellCompDirectiveNoFileComp
}

func completeSessionShowFormat(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
	return []string{outputFormatText, outputFormatJSON}, cobra.ShellCompDirectiveNoFileComp
}

func completeToolCalls(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
	return []string{toolCallsSummary, toolCallsFull}, cobra.ShellCompDirectiveNoFileComp
}

func completeToolOutput(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
	return []string{toolOutputNone, toolOutputPreview, toolOutputFull}, cobra.ShellCompDirectiveNoFileComp
}
