package telegram

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestSplitMessage(t *testing.T) {
	if got := splitMessage("short", 100); len(got) != 1 || got[0] != "short" {
		t.Fatalf("short split = %#v", got)
	}
	long := strings.Repeat("line of text\n", 50)
	chunks := splitMessage(long, 100)
	if len(chunks) < 2 {
		t.Fatalf("expected multiple chunks, got %d", len(chunks))
	}
	for _, c := range chunks {
		if len([]rune(c)) > 100 {
			t.Errorf("chunk too long: %d", len([]rune(c)))
		}
	}
	if joined := strings.Join(chunks, ""); joined != long {
		t.Errorf("chunks do not reassemble: %d vs %d", len(joined), len(long))
	}
	// Very long line without newlines still splits.
	line := strings.Repeat("x", 250)
	chunks = splitMessage(line, 100)
	if len(chunks) != 3 {
		t.Errorf("long line chunks = %d, want 3", len(chunks))
	}
}

func TestParseTelegramContentMedia(t *testing.T) {
	pngHeader := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0}
	reader := func(p string) (string, error) {
		switch p {
		case "/workspace/pic.png.b64":
			return base64.StdEncoding.EncodeToString(pngHeader), nil
		case "/workspace/pic.svg":
			return `<svg xmlns="http://www.w3.org/2000/svg"></svg>`, nil
		case "/workspace/report.txt":
			return "report body", nil
		}
		return "", &notFoundError{}
	}
	text := "Intro\n\n| Name | Value |\n| --- | --- |\n| A | 1 |\n\n![pic](vfs:/workspace/pic.png.b64)\n\n[report.txt](vfs:/workspace/report.txt)\n\nAlso /workspace/report.txt\n\n```\n| code | table |\n| --- | --- |\n```"
	parsed := parseTelegramContent(text, reader)
	if len(parsed.Tables) != 1 || !strings.Contains(parsed.Tables[0], "| A | 1 |") {
		t.Fatalf("tables = %#v", parsed.Tables)
	}
	if len(parsed.Photos) != 1 || len(parsed.Photos[0].Data) == 0 || parsed.Photos[0].Name != "pic.png" {
		t.Fatalf("photos = %#v", parsed.Photos)
	}
	if len(parsed.Documents) != 1 || parsed.Documents[0].Name != "report.txt" {
		t.Fatalf("documents = %#v", parsed.Documents)
	}
	if strings.Contains(parsed.Text, "| A | 1 |") || strings.Contains(parsed.Text, "![pic]") {
		t.Errorf("table/image markdown leaked into text: %q", parsed.Text)
	}
	if !strings.Contains(parsed.Text, "| code | table |") {
		t.Errorf("code block table was stripped: %q", parsed.Text)
	}
}

func TestParseTelegramContentRemoteImage(t *testing.T) {
	parsed := parseTelegramContent("Look: ![cat](https://example.com/cat.jpg)", nil)
	if len(parsed.Photos) != 1 || parsed.Photos[0].URL != "https://example.com/cat.jpg" || parsed.Photos[0].Caption != "cat" {
		t.Fatalf("photos = %#v", parsed.Photos)
	}
	if strings.TrimSpace(parsed.Text) != "Look:" {
		t.Errorf("text = %q", parsed.Text)
	}
}

func TestMarkdownToTelegramHTMLEnhanced(t *testing.T) {
	got := markdownToTelegramHTML("# Title\n\n**bold** and `code`\n\n- item")
	for _, want := range []string{"<b>Title</b>", "<b>bold</b>", "<code>code</code>", "• item"} {
		if !strings.Contains(got, want) {
			t.Errorf("html missing %q: %s", want, got)
		}
	}
}

type notFoundError struct{}

func (*notFoundError) Error() string { return "not found" }

func TestBotCommandsIncludeReset(t *testing.T) {
	found := false
	for _, cmd := range botCommands {
		if cmd.Command == "reset" && cmd.Description != "" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("botCommands missing reset: %#v", botCommands)
	}
}

func TestTelegramDoesNotAutoSendBareOrSensitivePaths(t *testing.T) {
	reader := func(p string) (string, error) {
		switch p {
		case "/workspace/report.txt":
			return "report body", nil
		case "/etc/nene.json":
			return `{"secret":"x"}`, nil
		case "/var/sessions/state.json":
			return `{}`, nil
		}
		return "", &notFoundError{}
	}
	parsed := parseTelegramContent("See /workspace/report.txt and [secret](vfs:/etc/nene.json) and [state](vfs:/var/sessions/state.json)", reader)
	if len(parsed.Documents) != 0 || len(parsed.Photos) != 0 {
		t.Fatalf("bare/sensitive paths should not be auto-sent: %#v", parsed)
	}
	parsed = parseTelegramContent("[report](vfs:/workspace/report.txt)", reader)
	if len(parsed.Documents) != 1 || parsed.Documents[0].Name != "report.txt" {
		t.Fatalf("explicit vfs link should send: %#v", parsed)
	}
}
