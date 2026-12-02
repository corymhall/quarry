package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/corymhall/quarry/pkg/session"
)

// TestLiveWarningsThroughCLI checks warnings on every evidence interface.
func TestLiveWarningsThroughCLI(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "live.jsonl")
	writeReadFixture(t, path, "test message")
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600) //nolint:gosec // Test-owned temporary fixture.
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := file.WriteString(`{"type":"message","id":"pending`)
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		t.Fatalf("append: %v, close: %v", writeErr, closeErr)
	}
	catalog := &session.Catalog{PiSessionsDir: dir}
	for _, format := range []string{"json", "text"} {
		for _, args := range [][]string{
			{"list"},
			{"items", path},
			{"show", path},
			{"show", path, "--turn", "1"},
			{"search", path, "--query", "test"},
			{"read", path, "--entry", "u"},
		} {
			root := NewRootCmd(Dependencies{ListSessions: NewSessionListRunner(catalog), ShowSession: NewSessionShowRunner(catalog), SearchSession: NewSessionSearchRunner(catalog), ReadSession: NewSessionReadRunner(catalog), ListItems: NewSessionItemsRunner(catalog)})
			root.SetArgs(append(append([]string(nil), args...), "--format", format))
			var output bytes.Buffer
			root.SetOut(&output)
			if err := root.ExecuteContext(t.Context()); err != nil {
				t.Fatal(err)
			}
			checkLiveCLIOutput(t, output.Bytes(), format)
		}
	}
}

func checkLiveCLIOutput(t *testing.T, data []byte, format string) {
	t.Helper()
	if format == "json" {
		if !json.Valid(data) || !bytes.Contains(data, []byte(`"incomplete_tail": true`)) {
			t.Fatalf("output = %s", data)
		}
	} else if !strings.Contains(string(data), "incomplete final session record ignored") {
		t.Fatalf("output = %s", data)
	}
}
