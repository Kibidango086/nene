package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nene-agent/nene/pkg/sessions"
	"github.com/nene-agent/nene/pkg/vfs"
)

func TestHistoryTools(t *testing.T) {
	ctx := context.Background()
	fs, err := vfs.New(vfs.NewMemoryBackend())
	if err != nil {
		t.Fatal(err)
	}
	store, err := sessions.NewStore(fs)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	sess, err := store.CreateSession(ctx, "telegram:1", "telegram", "1", "u1", "alice", "default", "m")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []struct{ role, content string }{
		{"user", "we discussed the deployment pipeline"},
		{"assistant", "let us use blue green deploys"},
		{"tool", "command output"},
		{"user", "now let us talk about database migrations"},
		{"assistant", "migrations need backups first"},
	} {
		if _, err := store.AddMessage(ctx, &sessions.Message{SessionID: sess.ID, Role: m.role, Content: m.content, ToolName: "shell", InContext: true}); err != nil {
			t.Fatal(err)
		}
	}

	mgr := NewManager()
	search := NewHistorySearchTool(store)
	mgr.Register(search)
	args, _ := json.Marshal(map[string]any{"query": "deployment pipeline", "limit": 5})
	res, err := mgr.ExecuteWithToolContext(ctx, "history_search", args, ToolContext{SessionID: sess.ID})
	if err != nil || res.IsError {
		t.Fatalf("search: %#v, %v", res, err)
	}
	if !strings.Contains(res.Content, "deployment pipeline") || !strings.Contains(res.Content, "id=") {
		t.Errorf("search result = %q", res.Content)
	}

	read := NewHistoryReadTool(store)
	mgr.Register(read)
	// tail before any compaction returns the last messages overall.
	args, _ = json.Marshal(map[string]any{"mode": "tail", "count": 2})
	res, err = mgr.ExecuteWithToolContext(ctx, "history_read", args, ToolContext{SessionID: sess.ID})
	if err != nil || res.IsError {
		t.Fatalf("tail: %#v, %v", res, err)
	}
	if !strings.Contains(res.Content, "migrations need backups") || !strings.Contains(res.Content, "<history") {
		t.Errorf("tail result = %q", res.Content)
	}

	// range mode.
	args, _ = json.Marshal(map[string]any{"mode": "range", "from": 1, "to": 2})
	res, _ = mgr.ExecuteWithToolContext(ctx, "history_read", args, ToolContext{SessionID: sess.ID})
	if !strings.Contains(res.Content, "deployment pipeline") || !strings.Contains(res.Content, "blue green") {
		t.Errorf("range result = %q", res.Content)
	}

	// items mode by id.
	msgs, _ := store.SearchMessages(ctx, sess.ID, "blue green", 1)
	if len(msgs) != 1 {
		t.Fatalf("search blue green = %#v", msgs)
	}
	args, _ = json.Marshal(map[string]any{"mode": "items", "entries": []string{msgs[0].ID}, "around": 1})
	res, _ = mgr.ExecuteWithToolContext(ctx, "history_read", args, ToolContext{SessionID: sess.ID})
	if !strings.Contains(res.Content, "blue green") || !strings.Contains(res.Content, "deployment pipeline") {
		t.Errorf("items result = %q", res.Content)
	}

	// Missing session context is a clean error.
	res, _ = mgr.ExecuteWithToolContext(ctx, "history_search", []byte(`{"query":"x"}`), ToolContext{})
	if !res.IsError {
		t.Errorf("expected error without session context: %#v", res)
	}
}
