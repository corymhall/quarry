package session

import (
	"context"
	"time"
)

// AgentAdapter connects one coding-agent session store to Catalog.
type AgentAdapter interface {
	// Name returns the canonical lowercase agent identifier (for example "pi").
	Name() string
	// OpenScan discovers available sessions for one scan operation. Callers must
	// close the returned SessionScan when finished.
	OpenScan(ctx context.Context) (SessionScan, error)
	// ReadReference parses a direct file path or store URI if this adapter owns
	// that reference format. The boolean indicates whether the reference matched.
	ReadReference(ctx context.Context, reference string) (*Detail, bool, error)
}

// SessionScan holds discovered entries and any scan-scoped resources (such as a
// shared read-only database connection or lazily loaded title index). Entries
// returned by Entries are valid only until Close is called, and callers must
// invoke Header and Read serially rather than concurrently.
type SessionScan interface {
	Entries() []SessionEntry
	Close() error
}

// SessionEntry represents one discovered session within a SessionScan. Its
// methods are bound to the owning scan's lifetime and must be called serially.
type SessionEntry interface {
	Reference() string
	Header() (SessionHeader, error)
	Read(ctx context.Context) (*Detail, error)
}

// SessionHeader contains lightweight metadata needed for scope filtering and ID
// resolution before parsing a full transcript.
type SessionHeader struct {
	ID             string
	Agent          string
	CWD            string
	RepoURL        string
	Name           string
	StartedAt      string
	LastActivityAt time.Time
	ParentSession  string
	SessionVersion int
	ActiveLeafID   string
	FilePath       string
	SHA256         string
	IncompleteTail bool
	IsSubagent     bool
	NoWorkspace    bool
}

type staticScan struct {
	entries []SessionEntry
}

func (scan staticScan) Entries() []SessionEntry { return scan.entries }
func (scan staticScan) Close() error            { return nil }
