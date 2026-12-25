package memory

import (
	"context"
)

type Memory interface {
	Store(ctx context.Context, req *StoreRequest) (*Entry, error)
	Recall(ctx context.Context, req *RecallRequest) ([]*Entry, error)
	Get(ctx context.Context, key string) (*Entry, error)
	List(ctx context.Context, req *ListRequest) ([]*Entry, error)
	Forget(ctx context.Context, key string) (bool, error)
	Count(ctx context.Context) (int, error)
	Close() error
}

// ContextProvider builds the per-turn memory context: relevant SQLite
// memories plus file memory (MEMORY.md, daily notes, people profiles).
type ContextProvider interface {
	BuildContext(ctx context.Context, req ContextRequest) (string, []*Entry, error)
}

// Archiver exposes the memory archive and sleep bookkeeping.
type Archiver interface {
	ListArchive(ctx context.Context, limit int) ([]*ArchiveEntry, error)
	Restore(ctx context.Context, archiveID string) (*Entry, error)
	Sleep(ctx context.Context, opts SleepOptions) (*SleepReport, error)
	SleepRuns(ctx context.Context, limit int) ([]*SleepReport, error)
	Stats(ctx context.Context) (*Stats, error)
}

// Files exposes the human-editable file memory store.
type FileMemory interface {
	ReadLongTerm() (string, error)
	WriteLongTerm(content string) error
	AppendLongTerm(text string) error
	AppendDaily(date, text string) error
	ReadDaily(date string) (string, bool, error)
	AppendPerson(name, text string, fields map[string]string) error
	ReadPerson(name string) (string, bool, error)
	FindPerson(telegramID, username string) (name, content string, ok bool)
	ListNotes() []string
	ListPeople() []string
	Search(query string, limit int) []FileHit
}
