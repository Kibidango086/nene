package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nene-agent/nene/pkg/vfs"
)

func TestWriteFileEditReturnsDiffAndLoudErrors(t *testing.T) {
	fs, _ := vfs.New(vfs.NewMemoryBackend())
	if err := fs.WriteString("/workspace/a.txt", "line one\nline two\nline three\n"); err != nil {
		t.Fatal(err)
	}
	tool := NewWriteFileTool(fs, "/workspace")
	// edit with alias file_path and returns unified diff
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"file_path":"a.txt","old_string":"line two","new_string":"LINE TWO"}`))
	if err != nil || res.IsError {
		t.Fatalf("edit failed: %v %#v", err, res)
	}
	if !strings.Contains(res.Content, "-line two") || !strings.Contains(res.Content, "+LINE TWO") {
		t.Fatalf("edit reply missing diff: %q", res.Content)
	}
	got, _ := fs.ReadString("/workspace/a.txt")
	if !strings.Contains(got, "LINE TWO") {
		t.Fatalf("file not updated: %q", got)
	}
	// not found quotes closest lines
	res, _ = tool.Execute(context.Background(), json.RawMessage(`{"path":"a.txt","old_string":"line THREE","new_string":"x"}`))
	if !res.IsError || !strings.Contains(res.Content, "old_string not found") || !strings.Contains(res.Content, "Closest lines:") {
		t.Fatalf("not-found error = %#v", res)
	}
	// no-op edit is an error
	res, _ = tool.Execute(context.Background(), json.RawMessage(`{"path":"a.txt","old_string":"LINE TWO","new_string":"LINE TWO"}`))
	if !res.IsError || !strings.Contains(res.Content, "nothing was changed") {
		t.Fatalf("no-op edit = %#v", res)
	}
	// missing path lists expected args
	res, _ = tool.Execute(context.Background(), json.RawMessage(`{"content":"x"}`))
	if !res.IsError || !strings.Contains(res.Content, "expected path or file_path") {
		t.Fatalf("missing path = %#v", res)
	}
}
