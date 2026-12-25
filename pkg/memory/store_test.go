package memory

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nene-agent/nene/pkg/vfs"
)

func newTestMemory(t *testing.T) *Store {
	t.Helper()
	fs, err := vfs.New(vfs.NewMemoryBackend())
	if err != nil {
		t.Fatal(err)
	}
	m, err := NewStore(fs)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	return m
}

func TestStoreGetUpdateAndRecall(t *testing.T) {
	ctx := context.Background()
	m := newTestMemory(t)
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	m.now = func() time.Time { return now }

	e1, err := m.Store(ctx, &StoreRequest{
		Content:  "User likes coffee and prefers Go over Python",
		Category: CategoryCore,
		UserID:   "u1",
		Tags:     []string{"prefs"},
	})
	if err != nil {
		t.Fatalf("Store: %v", err)
	}
	if e1.Key == "" || e1.ID == "" {
		t.Fatalf("expected generated id/key: %#v", e1)
	}
	e1b, err := m.Store(ctx, &StoreRequest{
		Key:        e1.Key,
		Content:    "User likes tea and prefers Rust",
		Category:   CategoryCore,
		UserID:     "u1",
		Importance: 5,
	})
	if err != nil {
		t.Fatalf("Store update: %v", err)
	}
	if e1b.ID != e1.ID || e1b.Importance != 5 {
		t.Errorf("update did not preserve id/apply fields: %#v", e1b)
	}
	if got, err := m.Count(ctx); err != nil || got != 1 {
		t.Errorf("Count = %d, %v; want 1", got, err)
	}

	entries, err := m.Recall(ctx, &RecallRequest{Query: "Rust tea", Limit: 5, UserID: "u1"})
	if err != nil {
		t.Fatalf("Recall: %v", err)
	}
	if len(entries) != 1 || entries[0].ID != e1.ID || entries[0].Score <= 0 {
		t.Fatalf("unexpected recall: %#v", entries)
	}
	if entries[0].AccessCount != 1 || entries[0].LastAccessedAt.IsZero() {
		t.Errorf("access stats not updated: %#v", entries[0])
	}
	entries, _ = m.Recall(ctx, &RecallRequest{Query: "Rust", Limit: 5, UserID: "u2"})
	if len(entries) != 0 {
		t.Errorf("u2 saw u1 memories: %#v", entries)
	}
	if got, _ := m.Get(ctx, e1.ID); got == nil {
		t.Error("Get by id failed")
	}
	if got, _ := m.Get(ctx, e1.Key); got == nil {
		t.Error("Get by key failed")
	}
}

func TestPersistenceAcrossReload(t *testing.T) {
	ctx := context.Background()
	fs, _ := vfs.New(vfs.NewMemoryBackend())
	m, _ := NewStore(fs)
	if _, err := m.Store(ctx, &StoreRequest{Content: "persisted memory", UserID: "u1"}); err != nil {
		t.Fatal(err)
	}
	m2, err := NewStore(fs)
	if err != nil {
		t.Fatal(err)
	}
	entries, _ := m2.Recall(ctx, &RecallRequest{Query: "persisted", UserID: "u1"})
	if len(entries) != 1 || entries[0].Content != "persisted memory" {
		t.Fatalf("reloaded memories = %#v", entries)
	}
}

func TestCJKRecall(t *testing.T) {
	ctx := context.Background()
	m := newTestMemory(t)
	if _, err := m.Store(ctx, &StoreRequest{Content: "用户喜欢喝咖啡，住在东京", UserID: "u1"}); err != nil {
		t.Fatal(err)
	}
	entries, err := m.Recall(ctx, &RecallRequest{Query: "咖啡", UserID: "u1"})
	if err != nil || len(entries) != 1 {
		t.Fatalf("CJK recall = %#v, %v", entries, err)
	}
}

func TestScopeAndFileMemory(t *testing.T) {
	ctx := context.Background()
	m := newTestMemory(t)
	m.now = func() time.Time { return time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC) }

	if _, err := m.Store(ctx, &StoreRequest{Content: "temporary chat fact about kayaking", Category: CategoryConversation, SessionID: "telegram:1", UserID: "u1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Store(ctx, &StoreRequest{Content: "other session fact about kayaking", Category: CategoryConversation, SessionID: "telegram:2", UserID: "u1"}); err != nil {
		t.Fatal(err)
	}
	entries, err := m.Recall(ctx, &RecallRequest{Query: "kayaking", SessionID: "telegram:1", UserID: "u1", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.SessionID == "telegram:2" {
			t.Errorf("recall leaked another session: %#v", e)
		}
	}

	if err := m.files.AppendLongTerm("User keeps a garden with tomatoes"); err != nil {
		t.Fatal(err)
	}
	if err := m.files.AppendDaily("2026-03-04", "Talked about tomatoes"); err != nil {
		t.Fatal(err)
	}
	if err := m.files.AppendPerson("Alice", "Prefers green tea", map[string]string{"telegram_id": "u1", "username": "alice"}); err != nil {
		t.Fatal(err)
	}
	text, used, err := m.BuildContext(ctx, ContextRequest{Query: "tomatoes", UserID: "u1", Username: "alice", Limit: 5, Now: m.now()})
	if err != nil || text == "" || len(used) == 0 {
		t.Fatalf("BuildContext = %q, %#v, %v", text, used, err)
	}
	for _, want := range []string{"MEMORY.md", "garden", "Today's note", "Person: alice", "green tea"} {
		if !strings.Contains(text, want) {
			t.Errorf("context missing %q:\n%s", want, text)
		}
	}
	entries, _ = m.Recall(ctx, &RecallRequest{Query: "tomatoes", UserID: "u1", Limit: 5})
	foundFile := false
	for _, e := range entries {
		if e.Category == CategoryFile {
			foundFile = true
		}
	}
	if !foundFile {
		t.Errorf("expected file memory hit in recall: %#v", entries)
	}
}

func TestForgetArchiveRestore(t *testing.T) {
	ctx := context.Background()
	m := newTestMemory(t)
	e, err := m.Store(ctx, &StoreRequest{Content: "forget me", UserID: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	ok, err := m.Forget(ctx, e.Key)
	if err != nil || !ok {
		t.Fatalf("Forget: %v, %v", ok, err)
	}
	if got, _ := m.Get(ctx, e.ID); got != nil {
		t.Fatal("memory still present after Forget")
	}
	arch, err := m.ListArchive(ctx, 10)
	if err != nil || len(arch) != 1 || arch[0].ArchivedReason != "forget" {
		t.Fatalf("archive: %#v, %v", arch, err)
	}
	restored, err := m.Restore(ctx, arch[0].ArchiveID)
	if err != nil || restored.Content != "forget me" {
		t.Fatalf("Restore: %#v, %v", restored, err)
	}
	if arch, _ := m.ListArchive(ctx, 10); len(arch) != 0 {
		t.Errorf("archive not cleared after restore")
	}
}

func TestSleepConsolidation(t *testing.T) {
	ctx := context.Background()
	m := newTestMemory(t)
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	m.now = func() time.Time { return now }

	if _, err := m.Store(ctx, &StoreRequest{Content: "expired temporary fact", Durability: DurabilityTemporary, TTLDays: 1, UserID: "u1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Store(ctx, &StoreRequest{Content: "User lives in Tokyo", UserID: "u1", Importance: 2}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Store(ctx, &StoreRequest{Content: "  user lives in   tokyo ", UserID: "u1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Store(ctx, &StoreRequest{Content: "User prefers dark mode in editors", UserID: "u1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Store(ctx, &StoreRequest{Content: "User prefers dark mode in editor", UserID: "u1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Store(ctx, &StoreRequest{Content: "old chat context", Category: CategoryConversation, SessionID: "gone-session", UserID: "u1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Store(ctx, &StoreRequest{Content: "User lives in Tokyo", UserID: "u2"}); err != nil {
		t.Fatal(err)
	}

	now = now.AddDate(0, 0, 2)
	report, err := m.Sleep(ctx, SleepOptions{
		Now:                  now,
		TemporaryTTLDays:     30,
		ArchiveRetentionDays: 30,
		SimilarityThreshold:  0.8,
		ActiveSessions:       map[string]bool{"telegram:1": true},
		Trigger:              "test",
	})
	if err != nil {
		t.Fatalf("Sleep: %v", err)
	}
	if report.Examined != 7 || report.ArchivedExpired != 1 || report.ArchivedExact != 1 || report.ArchivedOrphan != 1 || report.ArchivedSimilarity < 1 {
		t.Errorf("report = %#v", report)
	}
	if n, _ := m.Count(ctx); n != 3 {
		t.Errorf("remaining = %d, want 3", n)
	}
	runs, _ := m.SleepRuns(ctx, 5)
	if len(runs) != 1 || runs[0].Status != "completed" {
		t.Fatalf("sleep runs: %#v", runs)
	}
	stats, _ := m.Stats(ctx)
	if stats.Archived < 4 || stats.LastSleep == nil {
		t.Fatalf("stats: %#v", stats)
	}
}
