package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/nene-agent/nene/pkg/vfs"
)

const statePath = "/var/memory/state.json"

type stateData struct {
	Entries   []*Entry        `json:"entries"`
	Archive   []*ArchiveEntry `json:"archive"`
	SleepRuns []*SleepReport  `json:"sleep_runs"`
}

// Store is the VFS-backed memory store of Nene. All structured memories,
// the archive and sleep runs are persisted as JSON in
// /var/memory/state.json.
type Store struct {
	fs    *vfs.FS
	files *Files
	mu    sync.Mutex
	state stateData
	now   func() time.Time
}

func NewStore(fs *vfs.FS) (*Store, error) {
	m := &Store{
		fs:    fs,
		files: NewFiles(fs),
		now:   time.Now,
	}
	if raw, err := fs.ReadFile(statePath); err == nil {
		if err := json.Unmarshal(raw, &m.state); err != nil {
			return nil, fmt.Errorf("parse memory state: %w", err)
		}
	} else if !errors.Is(err, vfs.ErrNotExist) {
		return nil, err
	}
	return m, nil
}

func (m *Store) Files() *Files { return m.files }

func (m *Store) nowTime() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

func (m *Store) persistLocked() error {
	data, err := json.Marshal(&m.state)
	if err != nil {
		return err
	}
	return m.fs.WriteFile(statePath, data)
}

func (m *Store) Store(ctx context.Context, req *StoreRequest) (*Entry, error) {
	if req == nil || strings.TrimSpace(req.Content) == "" {
		return nil, fmt.Errorf("content is required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.nowTime().UTC()
	var existing *Entry
	if req.Key != "" {
		for _, e := range m.state.Entries {
			if e.Key == req.Key {
				existing = e
				break
			}
		}
	}
	if existing == nil && req.ID != "" {
		for _, e := range m.state.Entries {
			if e.ID == req.ID {
				existing = e
				break
			}
		}
	}
	if req.Key == "" {
		req.Key = "mem-" + uuid.NewString()[:8]
	}

	if existing != nil {
		if existing.UserID != "" && req.UserID != "" && existing.UserID != req.UserID {
			return nil, fmt.Errorf("memory key %q belongs to another user", req.Key)
		}
		existing.Content = req.Content
		if req.Category != "" {
			existing.Category = req.Category
		}
		if req.Durability != "" {
			existing.Durability = req.Durability
		}
		if req.SessionID != "" {
			existing.SessionID = req.SessionID
		}
		if req.UserID != "" {
			existing.UserID = req.UserID
		}
		if req.Source != "" {
			existing.Source = req.Source
		}
		if req.Tags != nil {
			existing.Tags = req.Tags
		}
		if req.Importance != 0 {
			existing.Importance = req.Importance
		}
		if req.Metadata != nil {
			existing.Metadata = req.Metadata
		}
		if req.Durability != "" || req.ExpiresAt != nil || req.TTLDays > 0 {
			existing.ExpiresAt = computeExpiry(now, existing.Durability, req.TTLDays, req.ExpiresAt)
		}
		existing.UpdatedAt = now
		if err := m.persistLocked(); err != nil {
			return nil, err
		}
		cp := *existing
		return &cp, nil
	}

	e := &Entry{
		ID:         req.ID,
		Key:        req.Key,
		Content:    req.Content,
		Category:   req.Category,
		Durability: req.Durability,
		SessionID:  req.SessionID,
		UserID:     req.UserID,
		Source:     req.Source,
		Tags:       req.Tags,
		Importance: req.Importance,
		Metadata:   req.Metadata,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if e.ID == "" {
		e.ID = uuid.NewString()
	}
	if e.Category == "" {
		e.Category = CategoryCore
	}
	if e.Durability == "" {
		e.Durability = DurabilityPermanent
	}
	if e.Source == "" {
		e.Source = "manual"
	}
	e.ExpiresAt = computeExpiry(now, e.Durability, req.TTLDays, req.ExpiresAt)
	m.state.Entries = append(m.state.Entries, e)
	if err := m.persistLocked(); err != nil {
		return nil, err
	}
	cp := *e
	return &cp, nil
}

func computeExpiry(now time.Time, durability Durability, ttlDays int, explicit *time.Time) *time.Time {
	if explicit != nil {
		t := explicit.UTC()
		return &t
	}
	if durability != DurabilityTemporary {
		return nil
	}
	if ttlDays <= 0 {
		ttlDays = 30
	}
	t := now.AddDate(0, 0, ttlDays)
	return &t
}

func (m *Store) findLocked(idOrKey string) *Entry {
	for _, e := range m.state.Entries {
		if e.ID == idOrKey || e.Key == idOrKey {
			return e
		}
	}
	return nil
}

func (m *Store) Get(ctx context.Context, idOrKey string) (*Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.findLocked(idOrKey)
	if e == nil {
		return nil, nil
	}
	cp := *e
	return &cp, nil
}

func (m *Store) List(ctx context.Context, req *ListRequest) ([]*Entry, error) {
	if req == nil {
		req = &ListRequest{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	limit := req.Limit
	if limit <= 0 {
		limit = 100
	}
	var out []*Entry
	for _, e := range m.state.Entries {
		if req.Category != "" && e.Category != req.Category {
			continue
		}
		if req.SessionID != "" && e.SessionID != "" && e.SessionID != req.SessionID {
			continue
		}
		if req.UserID != "" && e.UserID != "" && e.UserID != req.UserID {
			continue
		}
		cp := *e
		out = append(out, &cp)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *Store) Recall(ctx context.Context, req *RecallRequest) ([]*Entry, error) {
	if req == nil {
		req = &RecallRequest{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	limit := req.Limit
	if limit <= 0 {
		limit = 5
	}
	now := m.nowTime().UTC()

	var candidates []*Entry
	for _, e := range m.state.Entries {
		if e.Durability == DurabilityTemporary && e.ExpiresAt != nil && !e.ExpiresAt.After(now) {
			continue
		}
		if req.UserID != "" && e.UserID != "" && e.UserID != req.UserID {
			continue
		}
		if req.SessionID != "" && e.SessionID != "" && e.SessionID != req.SessionID {
			continue
		}
		if req.Category != "" && e.Category != req.Category {
			continue
		}
		candidates = append(candidates, e)
	}

	query := strings.TrimSpace(req.Query)
	var results []*Entry
	if query == "" {
		sorted := make([]*Entry, len(candidates))
		copy(sorted, candidates)
		sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].UpdatedAt.After(sorted[j].UpdatedAt) })
		for _, e := range sorted {
			if len(results) >= limit {
				break
			}
			cp := *e
			results = append(results, &cp)
		}
	} else {
		rows := make([]wordRow, 0, len(candidates))
		byID := make(map[string]*Entry, len(candidates))
		for _, e := range candidates {
			byID[e.ID] = e
			text := e.Content + " " + e.Key + " " + strings.Join(e.Tags, " ")
			rows = append(rows, wordRow{id: e.ID, text: text})
		}
		minScore := req.MinScore
		if minScore <= 0 {
			minScore = wordsThreshold
		}
		for _, s := range rankByWords(query, rows) {
			if s.score < minScore {
				continue
			}
			e := byID[s.id]
			if e == nil {
				continue
			}
			cp := *e
			cp.Score = s.score
			results = append(results, &cp)
			if len(results) >= limit {
				break
			}
		}
	}

	// Access statistics.
	for _, e := range results {
		if orig := m.findLocked(e.ID); orig != nil {
			orig.AccessCount++
			orig.LastAccessedAt = now
			e.AccessCount = orig.AccessCount
			e.LastAccessedAt = now
		}
	}

	if query != "" {
		for _, hit := range m.files.Search(query, limit) {
			if len(results) >= limit {
				break
			}
			results = append(results, &Entry{
				ID:        fmt.Sprintf("file:%s:%d", hit.Path, hit.Line),
				Key:       hit.Path,
				Content:   hit.Text,
				Category:  CategoryFile,
				Source:    "file",
				Score:     hit.Score,
				UpdatedAt: now,
			})
		}
		sort.SliceStable(results, func(i, j int) bool { return results[i].Score > results[j].Score })
		if len(results) > limit {
			results = results[:limit]
		}
	}
	return results, nil
}

func (m *Store) Forget(ctx context.Context, idOrKey string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.findLocked(idOrKey)
	if e == nil {
		return false, nil
	}
	m.archiveLocked(e, "forget", "user", "", m.nowTime().UTC())
	if err := m.persistLocked(); err != nil {
		return false, err
	}
	return true, nil
}

func (m *Store) archiveLocked(e *Entry, reason, by, mergedInto string, now time.Time) {
	cp := *e
	m.state.Archive = append(m.state.Archive, &ArchiveEntry{
		Entry:          cp,
		ArchiveID:      uuid.NewString(),
		OriginalID:     e.ID,
		ArchivedAt:     now,
		ArchivedReason: reason,
		ArchivedBy:     by,
		MergedInto:     mergedInto,
	})
	for i, cur := range m.state.Entries {
		if cur.ID == e.ID {
			m.state.Entries = append(m.state.Entries[:i], m.state.Entries[i+1:]...)
			break
		}
	}
}

func (m *Store) Count(ctx context.Context) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.state.Entries), nil
}

func (m *Store) Close() error { return nil }

func (m *Store) ListArchive(ctx context.Context, limit int) ([]*ArchiveEntry, error) {
	if limit <= 0 {
		limit = 100
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*ArchiveEntry, len(m.state.Archive))
	copy(out, m.state.Archive)
	sort.SliceStable(out, func(i, j int) bool { return out[i].ArchivedAt.After(out[j].ArchivedAt) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *Store) Restore(ctx context.Context, archiveID string) (*Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	idx := -1
	for i, a := range m.state.Archive {
		if a.ArchiveID == archiveID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, fmt.Errorf("archive entry not found: %s", archiveID)
	}
	a := m.state.Archive[idx]
	m.state.Archive = append(m.state.Archive[:idx], m.state.Archive[idx+1:]...)

	e := a.Entry
	if e.ID == "" {
		e.ID = a.OriginalID
	}
	if m.findLocked(e.ID) != nil {
		e.ID = uuid.NewString()
	}
	if existing := m.findByKeyLocked(e.Key); existing != nil {
		e.Key = e.Key + "-restored-" + uuid.NewString()[:6]
	}
	e.UpdatedAt = m.nowTime().UTC()
	m.state.Entries = append(m.state.Entries, &e)
	if err := m.persistLocked(); err != nil {
		return nil, err
	}
	cp := e
	return &cp, nil
}

func (m *Store) findByKeyLocked(key string) *Entry {
	for _, e := range m.state.Entries {
		if e.Key == key {
			return e
		}
	}
	return nil
}

func (m *Store) Sleep(ctx context.Context, opts SleepOptions) (*SleepReport, error) {
	if opts.Now.IsZero() {
		opts.Now = m.nowTime()
	}
	now := opts.Now.UTC()
	if opts.TemporaryTTLDays <= 0 {
		opts.TemporaryTTLDays = 30
	}
	if opts.ArchiveRetentionDays <= 0 {
		opts.ArchiveRetentionDays = 30
	}
	if opts.SimilarityThreshold <= 0 || opts.SimilarityThreshold > 1 {
		opts.SimilarityThreshold = 0.9
	}
	if opts.Trigger == "" {
		opts.Trigger = "manual"
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	report := &SleepReport{
		RunID:     uuid.NewString(),
		StartedAt: now,
		Status:    "running",
		Trigger:   opts.Trigger,
	}
	all := make([]*Entry, len(m.state.Entries))
	copy(all, m.state.Entries)
	report.Examined = len(all)

	ttlCutoff := now.AddDate(0, 0, -opts.TemporaryTTLDays)
	alive := make([]*Entry, 0, len(all))
	for _, e := range all {
		if e.Durability == DurabilityTemporary {
			expired := e.ExpiresAt != nil && !e.ExpiresAt.After(now)
			if e.ExpiresAt == nil && e.CreatedAt.Before(ttlCutoff) {
				expired = true
			}
			if expired {
				m.archiveLocked(e, "expired", "sleep", "", now)
				report.ArchivedExpired++
				continue
			}
		}
		alive = append(alive, e)
	}

	byContent := map[string]*Entry{}
	var afterExact []*Entry
	for _, e := range alive {
		key := e.UserID + "\x00" + normalizeContent(e.Content)
		keeper, ok := byContent[key]
		if !ok {
			byContent[key] = e
			afterExact = append(afterExact, e)
			continue
		}
		if betterEntry(e, keeper) {
			m.archiveLocked(keeper, "exact_duplicate", "sleep", e.ID, now)
			report.ArchivedExact++
			byContent[key] = e
			replaceEntry(afterExact, keeper.ID, e)
		} else {
			m.archiveLocked(e, "exact_duplicate", "sleep", keeper.ID, now)
			report.ArchivedExact++
		}
	}
	alive = afterExact

	if opts.ActiveSessions != nil {
		var afterOrphan []*Entry
		for _, e := range alive {
			if e.Category == CategoryConversation && e.SessionID != "" && !opts.ActiveSessions[e.SessionID] {
				m.archiveLocked(e, "orphan", "sleep", "", now)
				report.ArchivedOrphan++
				continue
			}
			afterOrphan = append(afterOrphan, e)
		}
		alive = afterOrphan
	}

	byUser := map[string][]*Entry{}
	for _, e := range alive {
		byUser[e.UserID] = append(byUser[e.UserID], e)
	}
	for _, entries := range byUser {
		sort.SliceStable(entries, func(i, j int) bool {
			if entries[i].Importance != entries[j].Importance {
				return entries[i].Importance > entries[j].Importance
			}
			return entries[i].UpdatedAt.After(entries[j].UpdatedAt)
		})
		var kept []*Entry
		for _, e := range entries {
			merged := false
			for _, k := range kept {
				if wordSimilarity(e.Content, k.Content) >= opts.SimilarityThreshold {
					m.archiveLocked(e, "similarity", "sleep", k.ID, now)
					report.ArchivedSimilarity++
					merged = true
					break
				}
			}
			if !merged {
				kept = append(kept, e)
			}
		}
	}

	cutoff := now.AddDate(0, 0, -opts.ArchiveRetentionDays)
	var keptArchive []*ArchiveEntry
	for _, a := range m.state.Archive {
		if a.ArchivedAt.Before(cutoff) {
			report.ArchivedPurged++
			continue
		}
		keptArchive = append(keptArchive, a)
	}
	m.state.Archive = keptArchive

	report.EndedAt = m.nowTime().UTC()
	report.Status = "completed"
	m.state.SleepRuns = append(m.state.SleepRuns, report)
	if err := m.persistLocked(); err != nil {
		return nil, err
	}
	cp := *report
	return &cp, nil
}

func betterEntry(a, b *Entry) bool {
	if a.Importance != b.Importance {
		return a.Importance > b.Importance
	}
	if !a.UpdatedAt.Equal(b.UpdatedAt) {
		return a.UpdatedAt.After(b.UpdatedAt)
	}
	return len(a.Content) > len(b.Content)
}

func replaceEntry(list []*Entry, oldID string, e *Entry) {
	for i := range list {
		if list[i].ID == oldID {
			list[i] = e
			return
		}
	}
}

func (m *Store) SleepRuns(ctx context.Context, limit int) ([]*SleepReport, error) {
	if limit <= 0 {
		limit = 20
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*SleepReport, len(m.state.SleepRuns))
	copy(out, m.state.SleepRuns)
	sort.SliceStable(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *Store) Stats(ctx context.Context) (*Stats, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.nowTime().UTC()
	s := &Stats{ByCategory: map[string]int{}}
	s.Total = len(m.state.Entries)
	for _, e := range m.state.Entries {
		s.ByCategory[string(e.Category)]++
		if e.Durability == DurabilityTemporary {
			s.Temporary++
			if e.ExpiresAt != nil && !e.ExpiresAt.After(now) {
				s.Expired++
			}
		}
	}
	s.Archived = len(m.state.Archive)
	s.SleepRuns = len(m.state.SleepRuns)
	if len(m.state.SleepRuns) > 0 {
		latest := m.state.SleepRuns[0]
		for _, r := range m.state.SleepRuns[1:] {
			if r.StartedAt.After(latest.StartedAt) {
				latest = r
			}
		}
		cp := *latest
		s.LastSleep = &cp
	}
	return s, nil
}

// FormatEntries renders memories for prompts and tool results.
func FormatEntries(entries []*Entry) string {
	var sb strings.Builder
	for i, e := range entries {
		label := string(e.Category)
		if label == "" {
			label = string(CategoryCore)
		}
		if e.Durability == DurabilityTemporary {
			label += ", temporary"
		}
		fmt.Fprintf(&sb, "%d. [%s] %s", i+1, label, e.Content)
		if e.Score > 0 {
			fmt.Fprintf(&sb, " (score %.2f)", e.Score)
		}
		sb.WriteString("\n")
	}
	return strings.TrimRight(sb.String(), "\n")
}

// BuildContext implements ContextProvider: relevant SQLite/file memories
// plus MEMORY.md, today's daily note and the sender's person profile.
func (m *Store) BuildContext(ctx context.Context, req ContextRequest) (string, []*Entry, error) {
	limit := req.Limit
	if limit <= 0 {
		limit = 5
	}
	entries, err := m.Recall(ctx, &RecallRequest{
		Query:     req.Query,
		Limit:     limit,
		SessionID: req.SessionID,
		UserID:    req.UserID,
	})
	if err != nil {
		return "", nil, err
	}
	var sections []string
	if len(entries) > 0 {
		sections = append(sections, "## Relevant Memories\n"+
			"The following memories are relevant to the user's message. Use them to give more personal and contextual answers. "+
			"They are only what was found for this message, not everything you remember: when you need more, or something should be remembered, use the memory tools.\n\n"+
			FormatEntries(entries))
	}
	if m.files != nil {
		if block := m.files.ContextBlock(req.Now, req.UserID, req.Username); block != "" {
			sections = append(sections, block)
		}
	}
	return strings.Join(sections, "\n\n"), entries, nil
}
