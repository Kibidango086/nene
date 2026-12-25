package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nene-agent/nene/pkg/vfs"
)

func TestShellTool(t *testing.T) {
	fs, err := vfs.New(vfs.NewMemoryBackend())
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewManager()
	mgr.Register(NewShellTool(fs))
	args, _ := json.Marshal(map[string]string{"cmdline": "mkdir -p /workspace/d && echo hi > /workspace/d/f.txt && cat /workspace/d/f.txt"})
	res, err := mgr.ExecuteWithToolContext(context.Background(), "shell", args, ToolContext{SessionID: "s1"})
	if err != nil || res.IsError {
		t.Fatalf("shell tool: %#v, %v", res, err)
	}
	if strings.TrimSpace(res.Content) != "hi" {
		t.Errorf("output = %q", res.Content)
	}
	// cwd persists per session
	_, _ = mgr.ExecuteWithToolContext(context.Background(), "shell", []byte(`{"cmdline":"cd /workspace/d"}`), ToolContext{SessionID: "s1"})
	res, _ = mgr.ExecuteWithToolContext(context.Background(), "shell", []byte(`{"cmdline":"pwd"}`), ToolContext{SessionID: "s1"})
	if strings.TrimSpace(res.Content) != "/workspace/d" {
		t.Errorf("pwd after cd = %q", res.Content)
	}
	// failure returns error result with exit status
	res, _ = mgr.ExecuteWithToolContext(context.Background(), "shell", []byte(`{"cmdline":"cat /missing"}`), ToolContext{SessionID: "s1"})
	if !res.IsError || !strings.Contains(res.Content, "exit status") {
		t.Errorf("expected error result, got %#v", res)
	}
}
