package tool

import (
	"context"
	"strings"
	"testing"

	"github.com/nene-agent/nene/pkg/memory"
	"github.com/nene-agent/nene/pkg/vfs"
)

func TestMemoryTools(t *testing.T) {
	ctx := context.Background()
	fs, err := vfs.New(vfs.NewMemoryBackend())
	if err != nil {
		t.Fatal(err)
	}
	mem, err := memory.NewStore(fs)
	if err != nil {
		t.Fatal(err)
	}
	defer mem.Close()

	mgr := NewManager()
	mgr.Register(NewMemoryStoreTool(mem))
	mgr.Register(NewMemoryRecallTool(mem))
	mgr.Register(NewMemoryForgetTool(mem))
	mgr.Register(NewMemoryNoteTool(mem.Files()))

	tc := ToolContext{Channel: "telegram", ChatID: "1", SessionID: "sess-1", UserID: "u1", Username: "alice"}

	res, err := mgr.ExecuteWithToolContext(ctx, "memory_store", []byte(`{"content":"User likes green tea","importance":3}`), tc)
	if err != nil || res.IsError {
		t.Fatalf("memory_store: %#v, %v", res, err)
	}

	res, err = mgr.ExecuteWithToolContext(ctx, "memory_recall", []byte(`{"query":"green tea"}`), tc)
	if err != nil || res.IsError || !strings.Contains(res.Content, "green tea") {
		t.Fatalf("memory_recall: %#v, %v", res, err)
	}

	// Another user does not see u1's memory.
	other := ToolContext{Channel: "telegram", ChatID: "2", SessionID: "sess-2", UserID: "u2"}
	res, _ = mgr.ExecuteWithToolContext(ctx, "memory_recall", []byte(`{"query":"green tea"}`), other)
	if !strings.Contains(res.Content, "No relevant memories") {
		t.Errorf("u2 recall leaked memory: %q", res.Content)
	}

	// memory_note writes file memory, searchable through memory_recall.
	res, err = mgr.ExecuteWithToolContext(ctx, "memory_note", []byte(`{"target":"daily","content":"talked about tea ceremony"}`), tc)
	if err != nil || res.IsError {
		t.Fatalf("memory_note: %#v, %v", res, err)
	}
	res, _ = mgr.ExecuteWithToolContext(ctx, "memory_recall", []byte(`{"query":"tea ceremony"}`), tc)
	if !strings.Contains(res.Content, "[file]") || !strings.Contains(res.Content, "tea ceremony") {
		t.Errorf("file memory not recalled: %q", res.Content)
	}

	// memory_note person creates a profile matched by telegram id.
	res, err = mgr.ExecuteWithToolContext(ctx, "memory_note", []byte(`{"target":"person","name":"Alice","content":"Prefers oolong"}`), tc)
	if err != nil || res.IsError {
		t.Fatalf("memory_note person: %#v, %v", res, err)
	}
	if _, content, ok := mem.Files().FindPerson("u1", ""); !ok || !strings.Contains(content, "oolong") {
		t.Errorf("person profile = %q, %v", content, ok)
	}

	// memory_forget by query archives the best match.
	res, err = mgr.ExecuteWithToolContext(ctx, "memory_forget", []byte(`{"query":"green tea"}`), tc)
	if err != nil || res.IsError || !strings.Contains(res.Content, "Archived") {
		t.Fatalf("memory_forget: %#v, %v", res, err)
	}
	arch, _ := mem.ListArchive(ctx, 5)
	if len(arch) != 1 {
		t.Errorf("archive = %#v", arch)
	}
}
