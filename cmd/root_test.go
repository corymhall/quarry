package cmd

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
)

// TestSessionListParsesOptions checks all list flag bindings.
func TestSessionListParsesOptions(t *testing.T) {
	var actual SessionListOptions
	root := NewRootCmd(Dependencies{
		ListSessions: func(_ context.Context, options SessionListOptions, _ io.Writer) error {
			actual = options
			return nil
		},
	})
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	root.SetArgs([]string{
		"list",
		"--agent", "codex",
		"--repo", "toolkit",
		"--cwd", "/work/toolkit",
		"--since", "30d",
		"--until", "2026-08-15T00:00:00Z",
		"--model", "gpt-5.6-luna",
		"--tool", "github_search",
		"--named",
		"--limit", "12",
		"--format", outputFormatJSON,
	})

	if err := root.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("ExecuteContext() error = %v", err)
	}

	expected := SessionListOptions{
		Agent:      "codex",
		Repository: "toolkit",
		CWD:        "/work/toolkit",
		Since:      "30d",
		Until:      "2026-08-15T00:00:00Z",
		Model:      "gpt-5.6-luna",
		Tool:       "github_search",
		Named:      true,
		Limit:      12,
		Format:     outputFormatJSON,
	}
	if actual != expected {
		t.Fatalf("options = %#v, want %#v", actual, expected)
	}
}

// TestSessionListDefaults checks the bounded text output defaults.
func TestSessionListDefaults(t *testing.T) {
	var actual SessionListOptions
	root := NewRootCmd(Dependencies{
		ListSessions: func(_ context.Context, options SessionListOptions, _ io.Writer) error {
			actual = options
			return nil
		},
	})
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"list"})

	if err := root.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("ExecuteContext() error = %v", err)
	}
	if actual.Limit != defaultSessionListLimit || actual.Format != outputFormatText {
		t.Fatalf("defaults = %#v, want limit 50 and text format", actual)
	}
}

// TestSessionListRejectsInvalidOptions checks command-level validation.
func TestSessionListRejectsInvalidOptions(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "unknown agent", args: []string{"list", "--agent", "unknown"}, want: "unknown agent"},
		{name: "zero limit", args: []string{"list", "--limit", "0"}, want: "--limit must be greater than zero"},
		{name: "unknown format", args: []string{"list", "--format", "yaml"}, want: "--format must be one of text, json, or jsonl"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			called := false
			root := NewRootCmd(Dependencies{
				ListSessions: func(_ context.Context, _ SessionListOptions, _ io.Writer) error {
					called = true
					return nil
				},
			})
			root.SetOut(io.Discard)
			root.SetErr(io.Discard)
			root.SetArgs(test.args)

			err := root.ExecuteContext(t.Context())
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("ExecuteContext() error = %v, want error containing %q", err, test.want)
			}
			if called {
				t.Fatal("list runner was called with invalid options")
			}
		})
	}
}

// TestSessionHelp checks that users can discover agent session commands.
func TestSessionHelp(t *testing.T) {
	var output bytes.Buffer
	root := NewRootCmd(Dependencies{})
	root.SetOut(&output)
	root.SetErr(&output)
	root.SetArgs([]string{"--help"})

	if err := root.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("ExecuteContext() error = %v", err)
	}

	help := output.String()
	for _, expected := range []string{
		"Query normalized records from local agent sessions",
		"Supports Pi, Codex, and OpenCode v2",
		"list",
	} {
		if !strings.Contains(help, expected) {
			t.Errorf("help does not contain %q:\n%s", expected, help)
		}
	}
}

// TestSessionShowParsesOptions checks show reference and flag bindings.
func TestSessionShowParsesOptions(t *testing.T) {
	var actualReference string
	var actualOptions SessionShowOptions
	root := NewRootCmd(Dependencies{
		ShowSession: func(_ context.Context, reference string, options SessionShowOptions, _ io.Writer) error {
			actualReference = reference
			actualOptions = options
			return nil
		},
	})
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	root.SetArgs([]string{
		"show", "01a00055", "--turn", "2", "--assistant", "all",
		"--tools", "full", "--tool-output", "full", "--max-output-chars", "4000", "--format", outputFormatJSON,
	})

	if err := root.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("ExecuteContext() error = %v", err)
	}
	if actualReference != "01a00055" {
		t.Fatalf("reference = %q", actualReference)
	}
	expected := SessionShowOptions{
		Turn: 2, Assistant: assistantAll, ToolCalls: toolCallsFull,
		ToolOutput: toolOutputFull, MaxOutputChars: 4000, MaxOutputBytes: 16000, Format: outputFormatJSON,
	}
	if actualOptions != expected {
		t.Fatalf("options = %#v, want %#v", actualOptions, expected)
	}
}

// TestSessionShowHelp checks that users can discover bounded turn inspection.
func TestSessionShowHelp(t *testing.T) {
	var output bytes.Buffer
	root := NewRootCmd(Dependencies{})
	root.SetOut(&output)
	root.SetErr(&output)
	root.SetArgs([]string{"show", "--help"})

	if err := root.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("ExecuteContext() error = %v", err)
	}
	help := output.String()
	for _, expected := range []string{
		"Show metadata and a user-turn index",
		"--turn",
		"--assistant",
		"--tools",
		"--tool-output",
		"--max-output-chars",
		"--format",
		"quarry show 01a00055 --turn 2",
	} {
		if !strings.Contains(help, expected) {
			t.Errorf("help does not contain %q:\n%s", expected, help)
		}
	}
}

// TestSessionListHelp checks that users can discover all list options.
func TestSessionListHelp(t *testing.T) {
	var output bytes.Buffer
	root := NewRootCmd(Dependencies{})
	root.SetOut(&output)
	root.SetErr(&output)
	root.SetArgs([]string{"list", "--help"})

	if err := root.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("ExecuteContext() error = %v", err)
	}

	help := output.String()
	for _, expected := range []string{
		"List metadata for available agent sessions",
		"--repo",
		"--cwd",
		"--since",
		"--until",
		"--model",
		"--tool",
		"--named",
		"--limit",
		"--format",
		"quarry list --repo toolkit --since 30d",
	} {
		if !strings.Contains(help, expected) {
			t.Errorf("help does not contain %q:\n%s", expected, help)
		}
	}
}
