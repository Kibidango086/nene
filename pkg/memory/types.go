package memory

import (
	"time"
)

type Category string

const (
	CategoryCore         Category = "core"
	CategoryDaily        Category = "daily"
	CategoryConversation Category = "conversation"
	CategoryFile         Category = "file"
)

type Durability string

const (
	DurabilityPermanent Durability = "permanent"
	DurabilityTemporary Durability = "temporary"
)

type Entry struct {
	ID             string         `json:"id"`
	Key            string         `json:"key"`
	Content        string         `json:"content"`
	Category       Category       `json:"category"`
	Durability     Durability     `json:"durability"`
	SessionID      string         `json:"session_id,omitempty"`
	UserID         string         `json:"user_id,omitempty"`
	Source         string         `json:"source,omitempty"`
	Tags           []string       `json:"tags,omitempty"`
	Importance     int            `json:"importance,omitempty"`
	Metadata       map[string]any `json:"metadata,omitempty"`
	CreatedAt      time.Time      `json:"created_at"`
	UpdatedAt      time.Time      `json:"updated_at"`
	LastAccessedAt time.Time      `json:"last_accessed_at,omitempty"`
	AccessCount    int            `json:"access_count,omitempty"`
	ExpiresAt      *time.Time     `json:"expires_at,omitempty"`
	Score          float64        `json:"score,omitempty"`
}

type StoreRequest struct {
	ID         string
	Key        string
	Content    string
	Category   Category
	Durability Durability
	SessionID  string
	UserID     string
	Source     string
	Tags       []string
	Importance int
	Metadata   map[string]any
	TTLDays    int
	ExpiresAt  *time.Time
}

type RecallRequest struct {
	Query     string
	Limit     int
	SessionID string
	UserID    string
	Category  Category
	MinScore  float64
}

type ListRequest struct {
	Category  Category
	SessionID string
	UserID    string
	Limit     int
}

type Scope struct {
	SessionID string
	UserID    string
	Username  string
}

type ContextRequest struct {
	Query     string
	SessionID string
	UserID    string
	Username  string
	Limit     int
	Now       time.Time
}

type ArchiveEntry struct {
	Entry
	ArchiveID      string    `json:"archive_id"`
	OriginalID     string    `json:"original_id"`
	ArchivedAt     time.Time `json:"archived_at"`
	ArchivedReason string    `json:"archived_reason"`
	ArchivedBy     string    `json:"archived_by"`
	MergedInto     string    `json:"merged_into,omitempty"`
}

type SleepOptions struct {
	Now                  time.Time
	TemporaryTTLDays     int
	ArchiveRetentionDays int
	SimilarityThreshold  float64
	ActiveSessions       map[string]bool
	Trigger              string
}

type SleepReport struct {
	RunID              string    `json:"run_id"`
	StartedAt          time.Time `json:"started_at"`
	EndedAt            time.Time `json:"ended_at"`
	Status             string    `json:"status"`
	Trigger            string    `json:"trigger"`
	Examined           int       `json:"examined"`
	ArchivedExact      int       `json:"archived_exact"`
	ArchivedExpired    int       `json:"archived_expired"`
	ArchivedOrphan     int       `json:"archived_orphan"`
	ArchivedSimilarity int       `json:"archived_similarity"`
	ArchivedLLM        int       `json:"archived_llm"`
	ArchivedPurged     int       `json:"archived_purged"`
	Error              string    `json:"error,omitempty"`
}

type Stats struct {
	Total      int            `json:"total"`
	ByCategory map[string]int `json:"by_category"`
	Temporary  int            `json:"temporary"`
	Expired    int            `json:"expired"`
	Archived   int            `json:"archived"`
	SleepRuns  int            `json:"sleep_runs"`
	LastSleep  *SleepReport   `json:"last_sleep,omitempty"`
}

type FileHit struct {
	Path  string
	Line  int
	Text  string
	Score float64
}

func ParseCategory(s string) Category {
	switch s {
	case "core":
		return CategoryCore
	case "daily":
		return CategoryDaily
	case "conversation":
		return CategoryConversation
	default:
		if s != "" {
			return Category(s)
		}
		return CategoryCore
	}
}

func ParseDurability(s string) Durability {
	switch s {
	case "temporary":
		return DurabilityTemporary
	default:
		return DurabilityPermanent
	}
}
