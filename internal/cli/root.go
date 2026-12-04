package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/corymhall/quarry/internal/session"
	"github.com/spf13/cobra"
)

const (
	defaultListLimit  = 50
	minOutputBytes    = 512
	defaultMaxBytes   = 16000
	outputFormatText  = "text"
	outputFormatJSON  = "json"
	outputFormatJSONL = "jsonl"
)

// NewRootCmd builds the Quarry command tree backed by catalog.
func NewRootCmd(catalog *session.Catalog) *cobra.Command {
	agents := formatAgentList(catalog)
	root := &cobra.Command{
		Use:   "quarry",
		Short: "Query local coding-agent sessions",
		Long: "Query normalized records from local agent sessions. " +
			"Supports " + agents + ".",
		SilenceErrors: true,
		SilenceUsage:  true,
	}

	root.AddCommand(
		newListCmd(catalog),
		newShowCmd(catalog),
		newSearchCmd(catalog),
		newReadCmd(catalog),
		newItemsCmd(catalog),
	)
	return root
}

func formatAgentList(catalog *session.Catalog) string {
	if catalog == nil {
		return "local agents"
	}
	names := catalog.AgentNames()
	if len(names) == 0 {
		return "local agents"
	}
	return strings.Join(names, ", ")
}

func validateAgent(catalog *session.Catalog, agent string) error {
	if agent == "" {
		return nil
	}
	if catalog != nil && catalog.HasAgent(agent) {
		return nil
	}
	return fmt.Errorf("unknown agent %q; use %s", agent, formatAgentList(catalog))
}

func validateTurnFlags(command *cobra.Command) error {
	return validatePositiveChangedFlags(command, "turn", "from-turn", "to-turn")
}

func validatePositionFlags(command *cobra.Command) error {
	return validatePositiveChangedFlags(command, "from-position", "to-position")
}

func validatePositiveChangedFlags(command *cobra.Command, names ...string) error {
	for _, name := range names {
		value, err := command.Flags().GetInt(name)
		if err != nil {
			return err
		}
		if command.Flags().Changed(name) && value < 1 {
			return fmt.Errorf("--%s must be greater than zero", name)
		}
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

func truncatedLabel(truncated bool) string {
	if truncated {
		return " (truncated)"
	}
	return ""
}
