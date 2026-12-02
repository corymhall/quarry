package session

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// TestLiveSessionTail distinguishes partial final writes from corruption.
func TestLiveSessionTail(t *testing.T) {
	for _, test := range []struct {
		name, tail            string
		incomplete, wantError bool
	}{
		{name: "unfinished object", tail: `{"type":"message","id":"pending`, incomplete: true},
		{name: "unfinished literal", tail: `{"type":"message","message":{"isError":tru`, incomplete: true},
		{name: "complete no newline", tail: `{"type":"session_info","id":"last","parentId":"info0001","name":"complete"}`},
		{name: "corrupt final", tail: `{"type": invalid`, wantError: true},
		{name: "partial with newline", tail: "{\n", wantError: true},
		{name: "corrupt middle", tail: "{\n{\"type\":\"session_info\"}", wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			path := writePiFixture(t, dir)
			appendSessionBytes(t, path, []byte(test.tail))
			detail, err := NewCatalog(NewPiAdapter(dir)).Get(t.Context(), path)
			if (err != nil) != test.wantError {
				t.Fatalf("error = %v, wantError %v", err, test.wantError)
			}
			if err != nil {
				return
			}
			checkLiveSnapshot(t, path, detail, test.incomplete)
		})
	}
}

func checkLiveSnapshot(t *testing.T, path string, detail *Detail, incomplete bool) {
	t.Helper()
	if detail.Summary.IncompleteTail != incomplete {
		t.Fatalf("incomplete = %v", detail.Summary.IncompleteTail)
	}
	data, err := os.ReadFile(path) //nolint:gosec // Path is a test-owned temporary fixture.
	if err != nil {
		t.Fatal(err)
	}
	if detail.Summary.SHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) {
		t.Fatal("digest does not cover observed snapshot")
	}
	if incomplete && detail.Summary.ActiveLeafID != "info0001" {
		t.Fatal("partial entry changed branch")
	}
}

// TestLiveSessionRecovery checks warnings and a later completed read.
func TestLiveSessionRecovery(t *testing.T) {
	dir := t.TempDir()
	path := writePiFixture(t, dir)
	appendSessionBytes(t, path, []byte(`{"type":"session_info","id":"last","parentId":"info0001","name":"new`))
	catalog := NewCatalog(NewPiAdapter(dir))
	summaries, err := catalog.List(t.Context(), ListFilter{})
	if err != nil || len(summaries) != 1 || !summaries[0].IncompleteTail {
		t.Fatalf("list = %#v, %v", summaries, err)
	}
	result, err := catalog.Search(t.Context(), path, SearchOptions{Query: "session", Limit: 1, ExcerptChars: 80})
	if err != nil || !result.IncompleteTail {
		t.Fatalf("search = %#v, %v", result, err)
	}
	item, err := catalog.ReadItem(t.Context(), path, ReadOptions{EntryID: "user0001", LimitChars: 10})
	if err != nil || !item.IncompleteTail {
		t.Fatalf("read = %#v, %v", item, err)
	}
	appendSessionBytes(t, path, []byte("\"}\n"))
	detail, err := catalog.Get(t.Context(), path)
	if err != nil || detail.Summary.IncompleteTail || detail.Summary.ActiveLeafID != "last" {
		t.Fatalf("detail = %#v, %v", detail, err)
	}
}

// TestCancelledHeaderOnlySession checks cancellation before any body records.
func TestCancelledHeaderOnlySession(t *testing.T) {
	path := filepath.Join(t.TempDir(), "header.jsonl")
	if err := os.WriteFile(path, []byte(`{"type":"session","version":3,"id":"header","timestamp":"2026-09-05T10:00:00Z"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := NewCatalog(NewPiAdapter(""), NewCodexAdapter(""), NewOpenCodeAdapter("")).Get(ctx, path)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v", err)
	}
}

func appendSessionBytes(t *testing.T, path string, data []byte) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600) //nolint:gosec // Append to a test-owned temporary fixture.
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}
