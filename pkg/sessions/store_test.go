package sessions

import (
	"context"
	"testing"

	"github.com/nene-agent/nene/pkg/model"
	"github.com/nene-agent/nene/pkg/vfs"
)

func TestStoreMessagesSearchAndCompact(t *testing.T) {
	ctx := context.Background()
	fs, err := vfs.New(vfs.NewMemoryBackend())
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(fs)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	sess, err := store.CreateSession(ctx, "telegram:1", "telegram", "1", "u1", "alice", "default", "gpt-4o")
	if err != nil {
		t.Fatal(err)
	}
	if latest, _ := store.LatestSession(ctx, "telegram:1"); latest == nil || latest.ID != sess.ID {
		t.Fatalf("LatestSession = %#v", latest)
	}

	m1, _ := store.AddMessage(ctx, &Message{SessionID: sess.ID, Role: "user", Content: "hello about gophers", InContext: true})
	m2, _ := store.AddMessage(ctx, &Message{SessionID: sess.ID, Role: "assistant", Content: "gophers are great", ToolCalls: []model.ToolCall{{ID: "t1", Type: "function", Function: model.FunctionCall{Name: "shell", Arguments: "{}"}}}, InContext: true})
	if _, err := store.AddMessage(ctx, &Message{SessionID: sess.ID, Role: "tool", Content: "tool output", ToolCallID: "t1", ToolName: "shell", InContext: true}); err != nil {
		t.Fatal(err)
	}
	m4, err := store.AddMessage(ctx, &Message{SessionID: sess.ID, Role: "user", Content: "tell me about rust", InContext: true})
	if err != nil {
		t.Fatal(err)
	}

	// Search covers user/assistant but not tool messages.
	hits, err := store.SearchMessages(ctx, sess.ID, "gophers", 5)
	if err != nil || len(hits) != 2 {
		t.Fatalf("search gophers = %#v, %v", hits, err)
	}
	hits, _ = store.SearchMessages(ctx, sess.ID, "tool output", 5)
	if len(hits) != 0 {
		t.Errorf("tool messages should not be searchable: %#v", hits)
	}

	// Compact keeping the last 2 active messages; the leading tool message
	// is dropped (its tool call was compacted away) so only m4 is kept.
	sum, err := store.Compact(ctx, sess.ID, "summary text", 2)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Seq != 0 || sum.Role != "summary" {
		t.Errorf("summary = %#v", sum)
	}
	active, err := store.ContextMessages(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 2 || active[0].Role != "summary" || active[1].ID != m4.ID {
		t.Fatalf("active after compact = %#v", active)
	}
	_ = m2
	// Full history remains.
	all, _ := store.AllMessages(ctx, sess.ID)
	if len(all) != 5 {
		t.Errorf("all messages = %d, want 5", len(all))
	}
	// Tail before current context finds compacted messages.
	tail, err := store.TailMessages(ctx, sess.ID, 3)
	if err != nil || len(tail) != 3 || tail[0].ID != m1.ID {
		t.Errorf("tail = %#v, %v", tail, err)
	}
	// Search still finds compacted messages.
	hits, _ = store.SearchMessages(ctx, sess.ID, "gophers", 5)
	if len(hits) != 2 {
		t.Errorf("search after compact = %#v", hits)
	}

	// Archive and active ids.
	if err := store.ArchiveSession(ctx, sess.ID); err != nil {
		t.Fatal(err)
	}
	activeIDs, err := store.ActiveSessionIDs(ctx)
	if err != nil || activeIDs[sess.ID] {
		t.Errorf("active session ids = %#v, %v", activeIDs, err)
	}
	allSessions, _ := store.ListAllSessions(ctx, 10)
	if len(allSessions) != 1 || !allSessions[0].Archived {
		t.Errorf("all sessions = %#v", allSessions)
	}
}
