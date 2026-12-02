package session

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
)

const (
	jsonlExt            = ".jsonl"
	jsonlHeaderInitSize = 16 * 1024
	jsonlScanInitSize   = 64 * 1024
	jsonlMaxLineSize    = 64 * 1024 * 1024
)

// readFirstJSONLLine returns a copy of the first line of a JSONL file.
func readFirstJSONLLine(path string) ([]byte, error) {
	file, err := os.Open(path) //nolint:gosec // User-owned local transcript path.
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, jsonlHeaderInitSize), jsonlMaxLineSize)
	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			return nil, err
		}
		return nil, errors.New("session file is empty")
	}
	return bytes.Clone(scanner.Bytes()), nil
}

// scanLiveJSONL scans a snapshot bounded to the file size observed at open,
// hashes all observed bytes, and passes each line to handle. If handle returns
// a decode error on an unterminated final line whose payload is an incomplete
// JSON value, scanLiveJSONL stops cleanly and sets incomplete=true.
func scanLiveJSONL(
	ctx context.Context,
	path string,
	handle func(lineNumber int, line []byte, unterminated bool) (bool, error),
) (digest string, incomplete bool, err error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	file, err := os.Open(path) //nolint:gosec // User-owned local transcript path.
	if err != nil {
		return "", false, err
	}
	defer func() { _ = file.Close() }()

	info, err := file.Stat()
	if err != nil {
		return "", false, err
	}
	hash := sha256.New()
	scanner := bufio.NewScanner(io.TeeReader(io.NewSectionReader(file, 0, info.Size()), hash))
	scanner.Buffer(make([]byte, jsonlScanInitSize), jsonlMaxLineSize)
	unterminated := false
	scanner.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		advance, token, splitErr := bufio.ScanLines(data, atEOF)
		if token != nil {
			unterminated = atEOF && bytes.IndexByte(data, '\n') < 0
		}
		return advance, token, splitErr
	})

	lineNumber := 0
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return "", false, err
		}
		lineNumber++
		stopIncomplete, handleErr := handle(lineNumber, scanner.Bytes(), unterminated)
		if handleErr != nil {
			return "", false, handleErr
		}
		if stopIncomplete {
			incomplete = true
			break
		}
	}
	if err := scanner.Err(); err != nil {
		return "", false, err
	}
	return hex.EncodeToString(hash.Sum(nil)), incomplete, nil
}

// incompleteJSON distinguishes an interrupted JSON value from an invalid token.
func incompleteJSON(data []byte) bool {
	var value json.RawMessage
	return errors.Is(json.NewDecoder(bytes.NewReader(data)).Decode(&value), io.ErrUnexpectedEOF)
}

// reconstructActiveBranch walks parent links from the latest entry back to the
// root, returning entries in root-to-leaf order.
func reconstructActiveBranch[T any](entries []T, idOf func(T) string, parentOf func(T) string) ([]T, string, error) {
	if len(entries) == 0 {
		return nil, "", nil
	}
	leafID := idOf(entries[len(entries)-1])
	if leafID == "" {
		return entries, "", nil
	}
	byID := make(map[string]T, len(entries))
	for _, entry := range entries {
		if id := idOf(entry); id != "" {
			byID[id] = entry
		}
	}
	currentID := leafID
	seen := make(map[string]bool)
	branch := make([]T, 0, len(entries))
	for currentID != "" {
		if seen[currentID] {
			return nil, "", fmt.Errorf("cycle at entry %s", currentID)
		}
		seen[currentID] = true
		entry, ok := byID[currentID]
		if !ok {
			return nil, "", fmt.Errorf("entry %s has no record", currentID)
		}
		branch = append(branch, entry)
		currentID = parentOf(entry)
	}
	for left, right := 0, len(branch)-1; left < right; left, right = left+1, right-1 {
		branch[left], branch[right] = branch[right], branch[left]
	}
	return branch, leafID, nil
}
