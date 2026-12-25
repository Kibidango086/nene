package kernel

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nene-agent/nene/pkg/bus"
	"github.com/nene-agent/nene/pkg/memory"
	"github.com/nene-agent/nene/pkg/sessions"
	"github.com/nene-agent/nene/pkg/vfs"
)

type eventRecorder struct {
	mu     sync.Mutex
	events []recordedEvent
	notify chan struct{}
}

type recordedEvent struct {
	name    string
	payload map[string]any
}

func (r *eventRecorder) emit(name string, payload any) {
	data, _ := json.Marshal(payload)
	var m map[string]any
	_ = json.Unmarshal(data, &m)
	r.mu.Lock()
	r.events = append(r.events, recordedEvent{name: name, payload: m})
	close(r.notify)
	r.notify = make(chan struct{})
	r.mu.Unlock()
}

func (r *eventRecorder) waitFor(t *testing.T, timeout time.Duration, pred func(recordedEvent) bool) recordedEvent {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		r.mu.Lock()
		for _, ev := range r.events {
			if pred(ev) {
				r.mu.Unlock()
				return ev
			}
		}
		notify := r.notify
		r.mu.Unlock()
		remaining := time.Until(deadline)
		if remaining <= 0 {
			t.Fatalf("timed out waiting for event")
		}
		select {
		case <-notify:
		case <-time.After(remaining):
			t.Fatalf("timed out waiting for event")
		}
	}
}

func TestKernelBootChatFilesMemory(t *testing.T) {
	fs, err := vfs.New(vfs.NewMemoryBackend())
	if err != nil {
		t.Fatal(err)
	}
	rec := &eventRecorder{notify: make(chan struct{})}
	k, err := Boot(context.Background(), fs, rec.emit)
	if err != nil {
		t.Fatalf("Boot: %v", err)
	}
	rec.waitFor(t, 2*time.Second, func(ev recordedEvent) bool { return ev.name == "ready" })

	// Default config is the offline echo provider.
	cfgJSON, err := k.ConfigJSON()
	if err != nil || !strings.Contains(cfgJSON, `"type": "echo"`) {
		t.Fatalf("default config = %s, %v", cfgJSON, err)
	}

	// Send a chat message; streaming events reach the host and the reply persists.
	if err := k.SendMessage("hello nene"); err != nil {
		t.Fatal(err)
	}
	rec.waitFor(t, 3*time.Second, func(ev recordedEvent) bool {
		return ev.name == "stream" && ev.payload["type"] == "text-delta" && strings.Contains(ev.payload["content"].(string), "Echo")
	})
	rec.waitFor(t, 3*time.Second, func(ev recordedEvent) bool {
		return ev.name == "stream" && ev.payload["type"] == "finish"
	})

	stateJSON, err := k.ChatStateJSON()
	if err != nil {
		t.Fatal(err)
	}
	var state struct {
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(stateJSON), &state); err != nil {
		t.Fatal(err)
	}
	if state.Session.ID == "" || len(state.Messages) < 2 {
		t.Fatalf("chat state = %s", stateJSON)
	}
	if !strings.Contains(state.Messages[1].Content, "Echo") {
		t.Errorf("assistant message = %q", state.Messages[1].Content)
	}

	// VFS APIs.
	if err := k.FileWrite("/workspace/hello.txt", "hi os"); err != nil {
		t.Fatal(err)
	}
	if got, err := k.FileRead("/workspace/hello.txt"); err != nil || got != "hi os" {
		t.Fatalf("file read = %q, %v", got, err)
	}
	listJSON, err := k.FilesListJSON("/workspace")
	if err != nil || !strings.Contains(listJSON, "hello.txt") {
		t.Fatalf("files list = %s, %v", listJSON, err)
	}

	// Memory APIs.
	if _, err := k.Memory().Store(context.Background(), &memory.StoreRequest{Content: "User likes wasm", UserID: "os-user"}); err != nil {
		t.Fatal(err)
	}
	statsJSON, err := k.MemoryStatsJSON()
	if err != nil || !strings.Contains(statsJSON, `"total":1`) {
		t.Fatalf("memory stats = %s, %v", statsJSON, err)
	}
	searchJSON, err := k.MemorySearchJSON("wasm", 5)
	if err != nil || !strings.Contains(searchJSON, "User likes wasm") {
		t.Fatalf("memory search = %s, %v", searchJSON, err)
	}
	sleepJSON, err := k.MemorySleepJSON()
	if err != nil || !strings.Contains(sleepJSON, `"status":"completed"`) {
		t.Fatalf("memory sleep = %s, %v", sleepJSON, err)
	}

	// Save config restarts the runtime with the new settings.
	cfg, _ := configFromJSON(t, k)
	cfg = strings.Replace(cfg, `"theme": "light"`, `"theme": "dark"`, 1)
	if err := k.SaveConfigJSON(cfg); err != nil {
		t.Fatalf("SaveConfigJSON: %v", err)
	}
	infoJSON, _ := k.OSInfoJSON()
	if !strings.Contains(infoJSON, `"theme":"dark"`) {
		t.Errorf("info after config save = %s", infoJSON)
	}
	// The runtime still answers after restart.
	if err := k.SendMessage("after restart"); err != nil {
		t.Fatal(err)
	}
	rec.waitFor(t, 3*time.Second, func(ev recordedEvent) bool {
		return ev.name == "stream" && ev.payload["type"] == "finish"
	})
}

func configFromJSON(t *testing.T, k *Kernel) (string, error) {
	t.Helper()
	return k.ConfigJSON()
}

func TestKernelFactoryReset(t *testing.T) {
	fs, _ := vfs.New(vfs.NewMemoryBackend())
	k, err := Boot(context.Background(), fs, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := k.FileWrite("/workspace/a.txt", "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Memory().Store(context.Background(), &memory.StoreRequest{Content: "keep?", UserID: "os-user"}); err != nil {
		t.Fatal(err)
	}
	if err := k.FactoryReset(); err != nil {
		t.Fatalf("FactoryReset: %v", err)
	}
	if k.FS().Exists("/workspace/a.txt") {
		t.Error("workspace file survived factory reset")
	}
	n, _ := k.Memory().Count(context.Background())
	if n != 0 {
		t.Errorf("memories after reset = %d", n)
	}
}

func TestTelegramSessionFollowsDefaultModel(t *testing.T) {
	fs, _ := vfs.New(vfs.NewMemoryBackend())
	rec := &eventRecorder{notify: make(chan struct{})}
	k, err := Boot(context.Background(), fs, rec.emit)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate an old Telegram session that was created with the echo provider.
	row, err := k.sessions.CreateSession(context.Background(), "telegram:1", "telegram", "1", "u1", "alice", "echo", "nene-echo")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.sessions.AddMessage(context.Background(), &sessions.Message{SessionID: row.ID, Role: "user", Content: "old", InContext: true}); err != nil {
		t.Fatal(err)
	}
	// Even an explicitly locked session follows a global default change.
	if err := k.sessions.SetSessionModel(context.Background(), row.ID, "echo", "nene-echo"); err != nil {
		t.Fatal(err)
	}
	// Change the default provider to a second offline provider.
	cfgJSON, _ := k.ConfigJSON()
	var cfg map[string]any
	_ = json.Unmarshal([]byte(cfgJSON), &cfg)
	providers := cfg["providers"].([]any)
	providers = append(providers, map[string]any{
		"id": "echo2", "type": "echo", "api_key": "", "base_url": "", "model": "m2", "models": []string{"m2"}, "timeout": 120, "max_tokens": 0,
	})
	cfg["providers"] = providers
	cfg["default_provider"] = "echo2"
	cfg["default_model"] = "m2"
	raw, _ := json.Marshal(cfg)
	if err := k.SaveConfigJSON(string(raw)); err != nil {
		t.Fatalf("SaveConfigJSON: %v", err)
	}
	// Send a Telegram message through the bus.
	k.bus.PublishInbound(bus.InboundMessage{Channel: "telegram", ChatID: "1", SessionKey: "telegram:1", SenderID: "u1", Content: "hello", StreamMode: false})
	rec.waitFor(t, 3*time.Second, func(ev recordedEvent) bool {
		return ev.name == "outbound" && ev.payload["channel"] == "telegram"
	})
	rows, _ := k.sessions.ListSessions(context.Background(), "telegram:1", 5)
	if len(rows) == 0 || rows[0].Provider != "echo2" || rows[0].Model != "m2" {
		t.Fatalf("telegram session model did not follow default: %#v", rows)
	}
}

func TestKernelResetTelegramContext(t *testing.T) {
	fs, _ := vfs.New(vfs.NewMemoryBackend())
	k, err := Boot(context.Background(), fs, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	row, err := k.sessions.CreateSession(ctx, "telegram:42", "telegram", "42", "u1", "alice", "echo", "nene-echo")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.sessions.AddMessage(ctx, &sessions.Message{SessionID: row.ID, Role: "user", Content: "hi", InContext: true}); err != nil {
		t.Fatal(err)
	}
	osRow, err := k.sessions.CreateSession(ctx, OSChatKey, "os", "local", "os-user", "owner", "echo", "nene-echo")
	if err != nil {
		t.Fatal(err)
	}
	if err := k.ResetTelegramContext(); err != nil {
		t.Fatalf("ResetTelegramContext: %v", err)
	}
	tgRows, _ := k.sessions.ListSessions(ctx, "telegram:42", 10)
	if len(tgRows) == 0 || !tgRows[0].Archived {
		t.Fatalf("telegram session should be archived: %#v", tgRows)
	}
	osRows, _ := k.sessions.ListSessions(ctx, OSChatKey, 10)
	if len(osRows) == 0 || osRows[0].ID != osRow.ID || osRows[0].Archived {
		t.Fatalf("os session should not be affected: %#v", osRows)
	}
}
