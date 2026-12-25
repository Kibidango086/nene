package tool

import (
	"strings"
	"testing"

	"github.com/nene-agent/nene/pkg/vfs"
)

func TestSanitizeResultRedactsAndCollapsesProgress(t *testing.T) {
	fs, _ := vfs.New(vfs.NewMemoryBackend())
	in := "\x1b[31mdownload 10%\rdownload 50%\rdownload 100%\x1b[0m\nAuthorization: Bearer sk-secret-token-1234567890\napi_key=sk-abcdefghijklmnopqrst\n"
	res := SanitizeResult(fs, "shell", OkResult(in))
	if strings.Contains(res.Content, "sk-secret-token-1234567890") || strings.Contains(res.Content, "sk-abcdefghijklmnopqrst") {
		t.Fatalf("secret not redacted: %q", res.Content)
	}
	if !strings.Contains(res.Content, "[redacted") {
		t.Fatalf("expected redaction marker: %q", res.Content)
	}
	if !strings.Contains(res.Content, "progress redraws collapsed") || strings.Contains(res.Content, "\r") {
		t.Fatalf("progress redraws not collapsed: %q", res.Content)
	}
	if strings.Contains(res.Content, "\x1b") {
		t.Fatalf("ANSI not stripped: %q", res.Content)
	}
}

func TestSanitizeResultClipsMiddleAndArchivesFull(t *testing.T) {
	fs, _ := vfs.New(vfs.NewMemoryBackend())
	var b strings.Builder
	b.WriteString("BEGIN-MARKER\n")
	for i := 0; i < 6000; i++ {
		b.WriteString("filler line number with some text\n")
	}
	b.WriteString("END-MARKER\n")
	res := SanitizeResult(fs, "shell", OkResult(b.String()))
	if !strings.Contains(res.Content, "BEGIN-MARKER") || !strings.Contains(res.Content, "END-MARKER") {
		t.Fatalf("head/tail missing: %q", res.Content[:200])
	}
	if !strings.Contains(res.Content, "chars omitted from the middle") {
		t.Fatalf("missing omission marker")
	}
	if !strings.Contains(res.Content, "full output saved to /workspace/.nene/tool-output/shell-") {
		t.Fatalf("missing archive path: %q", res.Content[len(res.Content)-300:])
	}
	// Archive holds the full output (middle included).
	entries, _ := fs.ReadDir("/workspace/.nene/tool-output")
	if len(entries) != 1 {
		t.Fatalf("archive entries = %d", len(entries))
	}
	full, _ := fs.ReadString(entries[0].Path)
	if !strings.Contains(full, "filler line number") || strings.Count(full, "filler line") != 6000 {
		t.Fatalf("archive is not full output")
	}
}
