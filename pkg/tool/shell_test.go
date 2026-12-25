package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nene-agent/nene/pkg/vfs"
)

func TestShellToolAliasesTimeoutAndErrors(t *testing.T) {
	fs, _ := vfs.New(vfs.NewMemoryBackend())
	sh := NewShellTool(fs)
	// alias `cmd`
	res, err := sh.Execute(context.Background(), json.RawMessage(`{"cmd":"echo hi"}`))
	if err != nil || res.IsError || strings.TrimSpace(res.Content) != "hi" {
		t.Fatalf("cmd alias = %#v %v", res, err)
	}
	// missing command lists expected args
	res, _ = sh.Execute(context.Background(), json.RawMessage(`{}`))
	if !res.IsError || !strings.Contains(res.Content, "expected one of: cmdline, cmd, command") {
		t.Fatalf("missing arg error = %#v", res)
	}
	// timeout names the limit
	start := time.Now()
	res, _ = sh.Execute(context.Background(), json.RawMessage(`{"cmdline":"sleep 5","timeout_ms":100}`))
	if !res.IsError || !strings.Contains(res.Content, "timed out after 100ms") {
		t.Fatalf("timeout error = %#v", res)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("timeout took too long: %v", time.Since(start))
	}
	// timeoutSeconds alias
	res, _ = sh.Execute(context.Background(), json.RawMessage(`{"command":"sleep 5","timeoutSeconds":0.1}`))
	if !res.IsError || !strings.Contains(res.Content, "timed out after 100ms") {
		t.Fatalf("timeoutSeconds error = %#v", res)
	}
}
