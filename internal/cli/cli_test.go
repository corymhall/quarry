package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/corymhall/quarry/internal/session"
)

func executeCLI(t *testing.T, catalog *session.Catalog, args ...string) ([]byte, error) {
	t.Helper()
	root := NewRootCmd(catalog)
	var output bytes.Buffer
	root.SetOut(&output)
	root.SetErr(&output)
	root.SetArgs(args)
	err := root.ExecuteContext(t.Context())
	return output.Bytes(), err
}

func writeReadFixture(t *testing.T, path, content string) {
	t.Helper()
	message, err := json.Marshal(map[string]any{
		"type":     "message",
		"id":       "u",
		"parentId": nil,
		"message":  map[string]any{"role": "user", "content": content},
	})
	if err != nil {
		t.Fatal(err)
	}
	header := "{\"type\":\"session\",\"version\":3,\"id\":\"s\",\"timestamp\":\"2026-09-05T10:00:00Z\",\"cwd\":\"/work\"}\n"
	if err := os.WriteFile(path, append([]byte(header), append(message, '\n')...), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestHelpCommands checks discoverability of top-level commands and flags.
func TestHelpCommands(t *testing.T) {
	catalog := session.NewCatalog(session.NewPiAdapter(""), session.NewCodexAdapter(""), session.NewOpenCodeAdapter(""), session.NewAgyAdapter(""))
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{
			args: []string{"--help"},
			want: []string{"Query normalized records from local agent sessions", "pi, codex, opencode, agy", "list", "show", "search", "items", "read"},
		},
		{
			args: []string{"list", "--help"},
			want: []string{"List metadata for available agent sessions", "--repo", "--cwd", "--since", "--until", "--model", "--tool", "--named", "--limit", "--format", "quarry list --repo toolkit --since 30d"},
		},
		{
			args: []string{"show", "--help"},
			want: []string{"Show metadata and a user-turn index", "--turn", "--assistant", "--tools", "--tool-output", "--max-output-chars", "--format", "quarry show 01a00055 --turn 2"},
		},
	} {
		out, err := executeCLI(t, catalog, tc.args...)
		if err != nil {
			t.Fatalf("%v error = %v", tc.args, err)
		}
		help := string(out)
		for _, expected := range tc.want {
			if !strings.Contains(help, expected) {
				t.Errorf("%v help missing %q:\n%s", tc.args, expected, help)
			}
		}
	}
}

// TestListInvalidOptions checks command-level list validation.
func TestListInvalidOptions(t *testing.T) {
	catalog := session.NewCatalog(session.NewPiAdapter(t.TempDir()))
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{name: "unknown agent", args: []string{"list", "--agent", "unknown"}, want: "unknown agent"},
		{name: "zero limit", args: []string{"list", "--limit", "0"}, want: "--limit must be greater than zero"},
		{name: "unknown format", args: []string{"list", "--format", "yaml"}, want: "--format must be one of text, json, or jsonl"},
		{name: "inverted time bounds", args: []string{"list", "--since", "2026-09-01T00:00:00Z", "--until", "2026-08-01T00:00:00Z"}, want: "--since must not be after --until"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := executeCLI(t, catalog, tc.args...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want containing %q", err, tc.want)
			}
		})
	}
}

// TestUniqueSessionReferencesExtendsCollidingUUIDv7Prefixes checks text IDs.
func TestUniqueSessionReferencesExtendsCollidingUUIDv7Prefixes(t *testing.T) {
	summaries := []session.Summary{
		{ID: "019ffc65-f361-7aa7-aeff-7461517f6b6b"},
		{ID: "019ffc65-f35f-7ab4-bc11-7c6616c2ac84"},
		{ID: "019ffc65-f373-7569-8b89-1df71fa95374"},
		{ID: "01a00055-cbbe-78eb-bd80-64e4a6c3fdf0"},
	}
	actual := uniqueSessionReferences(summaries)
	expected := []string{"019ffc65-f36", "019ffc65-f35", "019ffc65-f37", "01a00055"}
	for index := range expected {
		if actual[index] != expected[index] {
			t.Fatalf("reference %d = %q, want %q", index, actual[index], expected[index])
		}
	}
}

// TestSearchValidationAndExecution checks single and cross-session search.
func TestSearchValidationAndExecution(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	data := `{"type":"session","version":3,"id":"test-session","timestamp":"2026-08-14T12:00:00Z","cwd":"/work/test"}
{"type":"message","id":"user1","parentId":null,"message":{"role":"user","content":"Connection refused"}}
`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	catalog := session.NewCatalog(session.NewPiAdapter(dir))

	for _, tc := range []struct {
		args []string
		want string
	}{
		{args: []string{"search"}, want: `required flag(s) "query" not set`},
		{args: []string{"search", path}, want: `required flag(s) "query" not set`},
		{args: []string{"search", path, "--query", ""}, want: "query must not be empty"},
		{args: []string{"search", path, "extra", "--query", "x"}, want: "accepts at most 1 arg"},
		{args: []string{"search", path, "--query", "x", "--limit", "0"}, want: "search limits must be greater than zero"},
		{args: []string{"search", path, "--query", "x", "--excerpt-chars", "0"}, want: "search limits must be greater than zero"},
		{args: []string{"search", path, "--query", "x", "--max-output-bytes", "511"}, want: "--max-output-bytes must be at least 512"},
		{args: []string{"search", path, "--query", "x", "--format", "yaml"}, want: "--format must be text or json"},
		{args: []string{"search", path, "--query", "x", "--field", "thinking"}, want: "unknown item field"},
		{args: []string{"search", path, "--query", "x", "--turn", "0"}, want: "--turn must be greater than zero"},
		{args: []string{"search", path, "--query", "x", "--from-turn", "3", "--to-turn", "2"}, want: "from-turn must not exceed to-turn"},
		{args: []string{"search", path, "--query", "x", "--turn", "1", "--to-turn", "2"}, want: "none of the others can be"},
		{args: []string{"search", path, "--query", "x", "--repo", "toolkit"}, want: "--repo cannot be combined with a session reference"},
		{args: []string{"search", path, "--query", "x", "--agent", "pi"}, want: "--agent cannot be combined with a session reference"},
		{args: []string{"search", path, "--query", "x", "--named"}, want: "--named cannot be combined with a session reference"},
		{args: []string{"search", path, "--query", "x", "--max-per-session", "2"}, want: "--max-per-session cannot be combined with a session reference"},
		{args: []string{"search", "--query", "x", "--max-per-session", "-1"}, want: "max-per-session must not be negative"},
		{args: []string{"search", "--query", "x", "--since", "bad"}, want: "parse --since"},
		{args: []string{"search", "--query", "x", "--since", "2026-09-01T00:00:00Z", "--until", "2026-08-01T00:00:00Z"}, want: "--since must not be after --until"},
	} {
		_, err := executeCLI(t, catalog, tc.args...)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("args %v: error = %v, want containing %q", tc.args, err, tc.want)
		}
	}

	out, err := executeCLI(t, catalog, "search", path, "--query", "connection", "--format", "json", "--turn", "1", "--field", "user", "--recent-first")
	if err != nil {
		t.Fatal(err)
	}
	var single session.SearchResult
	if err := json.Unmarshal(out, &single); err != nil {
		t.Fatal(err)
	}
	if single.SessionID != "test-session" || len(single.Matches) != 1 || single.Matches[0].EntryID != "user1" {
		t.Fatalf("single = %#v", single)
	}

	out, err = executeCLI(t, catalog, "search", "--query", "connection", "--cwd-tree", "/work", "--since", "2026-08-01T00:00:00Z", "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	var cross session.SearchResult
	if err := json.Unmarshal(out, &cross); err != nil {
		t.Fatal(err)
	}
	if cross.Scope == nil || cross.Scope.SessionsSearched != 1 || len(cross.Matches) != 1 || cross.Matches[0].SessionID != "test-session" {
		t.Fatalf("cross = %#v", cross)
	}
}

// TestSearchCLIMaxPerSession checks the default per-session cap, zero override,
// text truncation notice, and single-session exemption.
func TestSearchCLIMaxPerSession(t *testing.T) {
	dir := t.TempDir()
	noisyPath := filepath.Join(dir, "noisy.jsonl")
	noisy := `{"type":"session","version":3,"id":"noisy","timestamp":"2026-02-01T00:00:00Z","cwd":"/work/acme"}
{"type":"message","id":"m1","parentId":null,"message":{"role":"user","content":"alpha 1"}}
{"type":"message","id":"m2","parentId":"m1","message":{"role":"assistant","content":[{"type":"text","text":"alpha 2"}]}}
{"type":"message","id":"m3","parentId":"m2","message":{"role":"user","content":"alpha 3"}}
{"type":"message","id":"m4","parentId":"m3","message":{"role":"assistant","content":[{"type":"text","text":"alpha 4"}]}}
{"type":"message","id":"m5","parentId":"m4","message":{"role":"user","content":"alpha 5"}}
`
	older := `{"type":"session","version":3,"id":"older","timestamp":"2026-01-01T00:00:00Z","cwd":"/work/acme"}
{"type":"message","id":"o1","parentId":null,"message":{"role":"user","content":"alpha old"}}
`
	for p, body := range map[string]string{noisyPath: noisy, filepath.Join(dir, "older.jsonl"): older} {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	catalog := session.NewCatalog(session.NewPiAdapter(dir))

	// Default cross-session search caps noisy at 3 so older surfaces too.
	capped := mustSearchCLIJSON(t, catalog, "search", "--cwd", "/work/acme", "--query", "alpha", "--limit", "4", "--format", "json")
	if len(capped.Matches) != 4 || !capped.Truncated || capped.Matches[3].SessionID != "older" {
		t.Fatalf("capped = %#v", capped)
	}

	// --max-per-session 0 disables the per-session cap.
	uncapped := mustSearchCLIJSON(t, catalog, "search", "--cwd", "/work/acme", "--query", "alpha", "--limit", "4", "--max-per-session", "0", "--format", "json")
	if len(uncapped.Matches) != 4 || uncapped.Matches[3].SessionID != "noisy" {
		t.Fatalf("uncapped = %#v", uncapped)
	}

	// Single-session search is not capped by the default of 3.
	single := mustSearchCLIJSON(t, catalog, "search", noisyPath, "--query", "alpha", "--format", "json")
	if len(single.Matches) != 5 || single.Truncated {
		t.Fatalf("single = %#v", single)
	}

	// Cross-session text truncation mentions --max-per-session when capped.
	textOut, err := executeCLI(t, catalog, "search", "--cwd", "/work/acme", "--query", "alpha", "--limit", "4", "--format", "text")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(textOut), "--max-per-session") {
		t.Fatalf("expected --max-per-session in text truncation notice, got:\n%s", textOut)
	}
}

func mustSearchCLIJSON(t *testing.T, catalog *session.Catalog, args ...string) session.SearchResult {
	t.Helper()

	out, err := executeCLI(t, catalog, args...)
	if err != nil {
		t.Fatalf("%v error = %v", args, err)
	}
	var result session.SearchResult
	if err := json.Unmarshal(out, &result); err != nil {
		t.Fatalf("%v unmarshal error = %v", args, err)
	}
	return result
}

// TestItemsAndReadRoundTrip checks listing, reading, and validation.
func TestItemsAndReadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "items.jsonl")
	writeReadFixture(t, path, "hello 界")
	catalog := session.NewCatalog(session.NewPiAdapter(dir))

	out, err := executeCLI(t, catalog, "items", path, "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	var listed session.ItemsResult
	if err := json.Unmarshal(out, &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Items) != 1 {
		t.Fatalf("listed = %#v", listed)
	}

	out, err = executeCLI(t, catalog, "read", path, "--item", listed.Items[0].ID, "--offset-chars", "6", "--limit-chars", "1", "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	var read session.ItemRead
	if err := json.Unmarshal(out, &read); err != nil {
		t.Fatal(err)
	}
	if read.Content != "界" || read.ItemID != listed.Items[0].ID || read.NextOffsetChars != 7 {
		t.Fatalf("read = %#v", read)
	}

	readTextOut, err := executeCLI(t, catalog, "read", path, "--item", listed.Items[0].ID, "--format", "text")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readTextOut), "Position: 1\n") {
		t.Fatalf("read text missing Position header:\n%s", readTextOut)
	}

	for _, tc := range []struct {
		args []string
		want string
	}{
		{args: []string{"items"}, want: "accepts 1 arg"},
		{args: []string{"items", path, "--turn", "0"}, want: "--turn must be greater than zero"},
		{args: []string{"items", path, "--from-position", "0"}, want: "--from-position must be greater than zero"},
		{args: []string{"items", path, "--to-position", "0"}, want: "--to-position must be greater than zero"},
		{args: []string{"items", path, "--from-position", "5", "--to-position", "3"}, want: "from-position must not exceed to-position"},
		{args: []string{"items", path, "--turn", "1", "--from-turn", "1"}, want: "none of the others can be"},
		{args: []string{"items", path, "--from-turn", "3", "--to-turn", "2"}, want: "from-turn must not exceed to-turn"},
		{args: []string{"items", path, "--field", "unknown"}, want: "unknown item field"},
		{args: []string{"items", path, "--limit", "0"}, want: "item limits must be greater than zero"},
		{args: []string{"items", path, "--preview-chars", "0"}, want: "item limits must be greater than zero"},
		{args: []string{"items", path, "--max-output-bytes", "511"}, want: "--max-output-bytes must be at least 512"},
		{args: []string{"items", path, "--format", "yaml"}, want: "--format must be text or json"},
		{args: []string{"search", path, "--query", "x", "--from-position", "0"}, want: "--from-position must be greater than zero"},
		{args: []string{"search", path, "--query", "x", "--to-position", "0"}, want: "--to-position must be greater than zero"},
		{args: []string{"search", path, "--query", "x", "--from-position", "5", "--to-position", "3"}, want: "from-position must not exceed to-position"},
		{args: []string{"read"}, want: "accepts 1 arg"},
		{args: []string{"read", path}, want: "at least one of the flags"},
		{args: []string{"read", path, "--item", "x", "--entry", "y"}, want: "none of the others can be"},
		{args: []string{"read", path, "--item", "x", "--field", "text"}, want: "item reads do not accept a field"},
		{args: []string{"read", path, "--entry", "u", "--offset-chars", "-1"}, want: "offset-chars must be nonnegative"},
		{args: []string{"read", path, "--entry", "u", "--limit-chars", "0"}, want: "limit-chars must be positive"},
		{args: []string{"read", path, "--entry", "u", "--max-output-bytes", "511"}, want: "--max-output-bytes must be at least 512"},
		{args: []string{"read", path, "--call", "x"}, want: "call reads require field arguments or result"},
	} {
		_, err := executeCLI(t, catalog, tc.args...)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("args %v: error = %v, want containing %q", tc.args, err, tc.want)
		}
	}
}

// TestPositionBoundsCLI checks --from-position and --to-position on items and
// search, including text position display.
func TestPositionBoundsCLI(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "positions.jsonl")
	data := `{"type":"session","version":3,"id":"pos-cli","timestamp":"2026-08-14T12:00:00Z","cwd":"/work/test"}
{"type":"message","id":"u1","parentId":null,"message":{"role":"user","content":"needle first"}}
{"type":"message","id":"a1","parentId":"u1","message":{"role":"assistant","content":[{"type":"text","text":"needle shared"},{"type":"toolCall","id":"c1","name":"read","arguments":{"path":"needle"}}]}}
{"type":"message","id":"a2","parentId":"a1","message":{"role":"assistant","content":"needle last"}}
`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	catalog := session.NewCatalog(session.NewPiAdapter(dir))

	itemsOut, err := executeCLI(t, catalog, "items", path, "--from-position", "2", "--to-position", "2", "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	var listed session.ItemsResult
	if err := json.Unmarshal(itemsOut, &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Items) != 2 || listed.Items[0].Position != 2 || listed.Items[1].Position != 2 {
		t.Fatalf("listed = %#v", listed)
	}

	searched := mustSearchCLIJSON(t, catalog, "search", path, "--query", "needle", "--from-position", "2", "--to-position", "2", "--format", "json")
	if len(searched.Matches) != 2 || searched.Matches[0].Position != 2 || searched.Matches[1].Position != 2 {
		t.Fatalf("searched = %#v", searched)
	}

	searchText, err := executeCLI(t, catalog, "search", path, "--query", "needle", "--from-position", "2", "--to-position", "2", "--format", "text")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(searchText), "· position 2") {
		t.Fatalf("search text missing position 2:\n%s", searchText)
	}
}

// TestReadBudgetPaging checks paging when JSON escaping exceeds budget.
func TestReadBudgetPaging(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	content := strings.Repeat("界\n\"", 1000)
	writeReadFixture(t, path, content)
	catalog := session.NewCatalog(session.NewPiAdapter(dir))

	offset := 0
	var assembled strings.Builder
	for {
		out, err := executeCLI(t, catalog, "read", path, "--entry", "u", "--offset-chars", strconv.Itoa(offset), "--limit-chars", "3000", "--max-output-bytes", "700", "--format", "json")
		if err != nil {
			t.Fatal(err)
		}
		var item session.ItemRead
		if err := json.Unmarshal(out, &item); err != nil {
			t.Fatal(err)
		}
		if len(out) > 700 || item.OffsetChars != offset || item.NextOffsetChars <= offset {
			t.Fatalf("invalid page: %#v, bytes %d", item, len(out))
		}
		if offset == 0 && !item.ResponseTruncated {
			t.Fatal("first page did not report budget truncation")
		}
		assembled.WriteString(item.Content)
		if !item.HasMore {
			break
		}
		offset = item.NextOffsetChars
	}
	if assembled.String() != content {
		t.Fatal("paging lost or duplicated characters")
	}
}

// TestLiveWarningsThroughCLI checks incomplete-tail warnings on every command.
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
	catalog := session.NewCatalog(session.NewPiAdapter(dir))
	for _, format := range []string{"json", "text"} {
		for _, args := range [][]string{
			{"list"},
			{"items", path},
			{"show", path},
			{"show", path, "--turn", "1"},
			{"search", path, "--query", "test"},
			{"read", path, "--entry", "u"},
		} {
			out, err := executeCLI(t, catalog, append(args, "--format", format)...)
			if err != nil {
				t.Fatalf("%v (%s) error = %v", args, format, err)
			}
			checkLiveCLIOutput(t, out, format)
		}
	}
}

func checkLiveCLIOutput(t *testing.T, data []byte, format string) {
	t.Helper()
	if format == "json" {
		if !json.Valid(data) || !bytes.Contains(data, []byte(`"incomplete_tail": true`)) {
			t.Fatalf("output = %s", data)
		}
		return
	}
	if !strings.Contains(string(data), "incomplete final session record ignored") {
		t.Fatalf("output = %s", data)
	}
}
