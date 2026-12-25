package agent

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nene-agent/nene/pkg/bus"
	"github.com/nene-agent/nene/pkg/model"
	"github.com/nene-agent/nene/pkg/sessions"
	"github.com/nene-agent/nene/pkg/tool"
	"github.com/nene-agent/nene/pkg/vfs"
)

type compactFakeProvider struct{}

func (compactFakeProvider) Send(ctx context.Context, req *model.Request) (*model.Response, error) {
	return &model.Response{Choices: []model.Choice{{
		Message:      model.Message{Role: "assistant", Content: "SUMMARY of conversation"},
		FinishReason: string(model.FinishReasonStop),
	}}}, nil
}

func (compactFakeProvider) SendStream(ctx context.Context, req *model.Request) (<-chan *model.ResponseEvent, error) {
	last := ""
	for _, m := range req.Messages {
		if m.Role == "user" {
			last = m.Content
		}
	}
	ch := make(chan *model.ResponseEvent, 2)
	go func() {
		defer close(ch)
		ch <- &model.ResponseEvent{Delta: "reply to " + last}
		ch <- &model.ResponseEvent{FinishReason: model.FinishReasonStop}
	}()
	return ch, nil
}

func TestSessionPersistenceAndCompaction(t *testing.T) {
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

	row, err := store.CreateSession(ctx, "telegram:1", "telegram", "1", "u1", "alice", "default", "test-model")
	if err != nil {
		t.Fatal(err)
	}

	b := bus.NewMessageBus()
	s := NewSession(compactFakeProvider{},
		WithProviderID("default"),
		WithModelName("test-model"),
		WithSystemPrompt("system prompt"),
		WithMessageBus(b),
		WithSessionStore(store, row.ID),
		WithCompaction(0, 0),
	)

	done := make(chan error, 1)
	go func() {
		done <- s.ProcessMessage(ctx, bus.InboundMessage{
			Channel: "telegram", ChatID: "1", SessionKey: "telegram:1",
			SenderID: "u1", Content: "hello world", StreamMode: false,
			Metadata: map[string]string{"user_id": "u1", "username": "alice"},
		})
	}()
	// Non-stream reply goes to outbound.
	msg, ok := b.SubscribeOutbound(ctx)
	if !ok {
		t.Fatal("no outbound reply")
	}
	if err := <-done; err != nil {
		t.Fatalf("ProcessMessage: %v", err)
	}
	if !strings.Contains(msg.Content, "reply to hello world") {
		t.Errorf("outbound = %q", msg.Content)
	}

	active, err := store.ContextMessages(ctx, row.ID)
	if err != nil || len(active) != 2 {
		t.Fatalf("persisted messages = %#v, %v", active, err)
	}
	if active[0].Role != "user" || active[1].Role != "assistant" {
		t.Errorf("roles = %s, %s", active[0].Role, active[1].Role)
	}

	// Compact replaces context with the summary and keeps full history.
	summary, err := s.Compact(ctx, "focus on facts")
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if summary != "SUMMARY of conversation" {
		t.Errorf("summary = %q", summary)
	}
	msgs := s.Messages()
	if len(msgs) != 2 || msgs[0].Role != "system" || msgs[1].Role != "user" || !strings.Contains(msgs[1].Content, "SUMMARY") {
		t.Fatalf("messages after compact = %#v", msgs)
	}
	active, _ = store.ContextMessages(ctx, row.ID)
	if len(active) != 1 || active[0].Role != "summary" || active[0].Content != "SUMMARY of conversation" {
		t.Fatalf("store active after compact = %#v", active)
	}
	all, _ := store.AllMessages(ctx, row.ID)
	if len(all) != 3 {
		t.Errorf("all messages = %d, want 3", len(all))
	}

	// A resumed session sees the summary in its history.
	resumed := NewSession(compactFakeProvider{},
		WithSystemPrompt("system prompt"),
		WithSessionStore(store, row.ID),
		WithHistory(toModelMessages(active)),
	)
	rmsgs := resumed.Messages()
	if len(rmsgs) != 1 || rmsgs[0].Role != "user" || !strings.Contains(rmsgs[0].Content, "SUMMARY") {
		t.Errorf("resumed history = %#v", rmsgs)
	}

	// Handoff applies text without calling the model.
	if err := s.Handoff(ctx, "handoff text"); err != nil {
		t.Fatalf("Handoff: %v", err)
	}
	msgs = s.Messages()
	if len(msgs) < 2 || !strings.Contains(msgs[1].Content, "handoff text") {
		t.Errorf("messages after handoff = %#v", msgs)
	}
	active, _ = store.ContextMessages(ctx, row.ID)
	if len(active) != 1 || active[0].Content != "handoff text" {
		t.Errorf("store active after handoff = %#v", active)
	}
}

func TestDispatcherSessionsAndRename(t *testing.T) {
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

	b := bus.NewMessageBus()
	opts := DispatcherOptions{
		Store:           store,
		DefaultProvider: "default",
		DefaultModel:    "test-model",
		Builder: func(spec SessionSpec) *Session {
			return NewSession(compactFakeProvider{},
				WithProviderID(spec.ProviderID),
				WithModelName(spec.Model),
				WithSystemPrompt("sys"),
				WithMessageBus(b),
				WithSessionStore(store, spec.SessionID),
				WithHistory(spec.History),
			)
		},
	}
	d := NewDispatcherWithOptions(b, opts, nil)
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- d.Run(runCtx) }()

	nextOut := func() bus.OutboundMessage {
		t.Helper()
		c, cf := context.WithTimeout(ctx, 2*time.Second)
		defer cf()
		m, ok := b.SubscribeOutbound(c)
		if !ok {
			t.Fatal("timed out waiting for outbound")
		}
		return m
	}

	b.PublishInbound(bus.InboundMessage{Channel: "telegram", ChatID: "9", SessionKey: "telegram:9", SenderID: "u1", Content: "hello", StreamMode: false})
	if m := nextOut(); !strings.Contains(m.Content, "reply to hello") {
		t.Fatalf("reply = %q", m.Content)
	}

	// Rename updates the persisted session.
	b.PublishInbound(bus.InboundMessage{Channel: "telegram", ChatID: "9", SessionKey: "telegram:9", SenderID: "u1", Content: "/rename My Chat"})
	if m := nextOut(); !strings.Contains(m.Content, "Renamed") {
		t.Fatalf("rename reply = %q", m.Content)
	}
	rows, _ := store.ListSessions(ctx, "telegram:9", 5)
	if len(rows) != 1 || rows[0].Title != "My Chat" {
		t.Fatalf("sessions = %#v", rows)
	}

	// /new creates a new session while keeping the old one active in history.
	b.PublishInbound(bus.InboundMessage{Channel: "telegram", ChatID: "9", SessionKey: "telegram:9", SenderID: "u1", Content: "/new"})
	if m := nextOut(); !strings.Contains(m.Content, "New conversation") {
		t.Fatalf("new reply = %q", m.Content)
	}
	rows, _ = store.ListSessions(ctx, "telegram:9", 5)
	if len(rows) != 2 {
		t.Fatalf("sessions after /new = %#v", rows)
	}
	archivedCount := 0
	for _, r := range rows {
		if r.Archived {
			archivedCount++
		}
	}
	if archivedCount != 0 {
		t.Fatalf("/new should not archive previous sessions: %#v", rows)
	}

	// /sessions lists both conversations.
	b.PublishInbound(bus.InboundMessage{Channel: "telegram", ChatID: "9", SessionKey: "telegram:9", SenderID: "u1", Content: "/sessions"})
	if m := nextOut(); !strings.Contains(m.Content, "Recent conversations") || !strings.Contains(m.Content, "My Chat") {
		t.Fatalf("sessions reply = %q", m.Content)
	}

	// /model shows current model.
	b.PublishInbound(bus.InboundMessage{Channel: "telegram", ChatID: "9", SessionKey: "telegram:9", SenderID: "u1", Content: "/model"})
	if m := nextOut(); !strings.Contains(m.Content, "default/test-model") {
		t.Fatalf("model reply = %q", m.Content)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("dispatcher did not stop")
	}
}

type failingTestTool struct{}

func (failingTestTool) Name() string        { return "failing" }
func (failingTestTool) Description() string { return "always fails" }
func (failingTestTool) Parameters() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{}}`)
}
func (failingTestTool) MakeApproval(json.RawMessage) (*tool.Approval, error) { return nil, nil }
func (failingTestTool) Execute(context.Context, json.RawMessage) (tool.Result, error) {
	return tool.ErrorResult("boom failed"), nil
}

type toolFailureProvider struct {
	mu         sync.Mutex
	calls      int
	sawToolErr bool
}

func (p *toolFailureProvider) Send(context.Context, *model.Request) (*model.Response, error) {
	return &model.Response{Choices: []model.Choice{{Message: model.Message{Role: "assistant", Content: "ok"}, FinishReason: "stop"}}}, nil
}

func (p *toolFailureProvider) SendStream(_ context.Context, req *model.Request) (<-chan *model.ResponseEvent, error) {
	p.mu.Lock()
	p.calls++
	call := p.calls
	for _, m := range req.Messages {
		if m.Role == "tool" && strings.Contains(m.Content, "boom failed") {
			p.sawToolErr = true
		}
	}
	p.mu.Unlock()
	ch := make(chan *model.ResponseEvent, 4)
	go func() {
		defer close(ch)
		if call == 1 {
			tc := model.ToolCall{ID: "call_1", Type: "function", Function: model.FunctionCall{Name: "failing", Arguments: "{}"}}
			ch <- &model.ResponseEvent{ToolCall: &tc}
			// Deliberately use stop instead of tool_calls: the loop must still
			// execute the tool and feed the failure back to the model.
			ch <- &model.ResponseEvent{FinishReason: model.FinishReasonStop}
			return
		}
		ch <- &model.ResponseEvent{Delta: "RECOVERED"}
		ch <- &model.ResponseEvent{FinishReason: model.FinishReasonStop}
	}()
	return ch, nil
}

func TestSessionContinuesAfterToolFailureAndPassesErrorToLLM(t *testing.T) {
	ctx := context.Background()
	b := bus.NewMessageBus()
	mgr := tool.NewManager()
	mgr.Register(failingTestTool{})
	prov := &toolFailureProvider{}
	s := NewSession(prov,
		WithProviderID("test"),
		WithModelName("test-model"),
		WithSystemPrompt("system"),
		WithToolManager(mgr),
		WithMessageBus(b),
		WithMaxIterations(4),
	)
	done := make(chan error, 1)
	go func() {
		done <- s.ProcessMessage(ctx, bus.InboundMessage{
			Channel: "telegram", ChatID: "1", SessionKey: "telegram:1",
			SenderID: "u1", Content: "do the thing", StreamMode: false,
		})
	}()
	out, ok := b.SubscribeOutbound(ctx)
	if !ok {
		t.Fatal("no outbound reply")
	}
	if err := <-done; err != nil {
		t.Fatalf("ProcessMessage: %v", err)
	}
	if !strings.Contains(out.Content, "RECOVERED") {
		t.Fatalf("outbound = %q", out.Content)
	}
	prov.mu.Lock()
	defer prov.mu.Unlock()
	if prov.calls < 2 || !prov.sawToolErr {
		t.Fatalf("calls=%d sawToolErr=%v", prov.calls, prov.sawToolErr)
	}
}

type imageCaptureProvider struct {
	mu      sync.Mutex
	lastReq *model.Request
}

func (p *imageCaptureProvider) Send(context.Context, *model.Request) (*model.Response, error) {
	return &model.Response{}, nil
}
func (p *imageCaptureProvider) SendStream(_ context.Context, req *model.Request) (<-chan *model.ResponseEvent, error) {
	p.mu.Lock()
	p.lastReq = req
	p.mu.Unlock()
	ch := make(chan *model.ResponseEvent, 2)
	go func() {
		defer close(ch)
		ch <- &model.ResponseEvent{Delta: "seen"}
		ch <- &model.ResponseEvent{FinishReason: model.FinishReasonStop}
	}()
	return ch, nil
}

func TestSessionResolvesMediaPathsForVision(t *testing.T) {
	ctx := context.Background()
	b := bus.NewMessageBus()
	prov := &imageCaptureProvider{}
	s := NewSession(prov,
		WithProviderID("test"),
		WithModelName("vision-model"),
		WithSystemPrompt("system"),
		WithMessageBus(b),
		WithMediaLoader(func(path string) (string, error) {
			if path == "/workspace/uploads/pic.jpg" {
				return "data:image/jpeg;base64,QUJD", nil
			}
			return "", &notFoundTestError{}
		}),
	)
	done := make(chan error, 1)
	go func() {
		done <- s.ProcessMessage(ctx, bus.InboundMessage{
			Channel: "telegram", ChatID: "1", SessionKey: "telegram:1",
			SenderID: "u1", Content: "", Media: []string{"/workspace/uploads/pic.jpg"}, StreamMode: false,
		})
	}()
	if _, ok := b.SubscribeOutbound(ctx); !ok {
		t.Fatal("no outbound reply")
	}
	if err := <-done; err != nil {
		t.Fatalf("ProcessMessage: %v", err)
	}
	prov.mu.Lock()
	defer prov.mu.Unlock()
	if prov.lastReq == nil || len(prov.lastReq.Messages) == 0 {
		t.Fatal("no request captured")
	}
	found := false
	for _, m := range prov.lastReq.Messages {
		if m.Role == "user" && len(m.Images) == 1 && strings.HasPrefix(m.Images[0], "data:image/jpeg;base64,") {
			found = true
		}
	}
	if !found {
		t.Fatalf("resolved images missing: %#v", prov.lastReq.Messages)
	}
}

type notFoundTestError struct{}

func (*notFoundTestError) Error() string { return "not found" }

type visionDescProvider struct {
	mu       sync.Mutex
	requests []*model.Request
	desc     string
}

func (p *visionDescProvider) Send(_ context.Context, req *model.Request) (*model.Response, error) {
	p.mu.Lock()
	p.requests = append(p.requests, req)
	p.mu.Unlock()
	return &model.Response{Choices: []model.Choice{{
		Message:      model.Message{Role: "assistant", Content: p.desc},
		FinishReason: string(model.FinishReasonStop),
	}}}, nil
}
func (p *visionDescProvider) SendStream(ctx context.Context, req *model.Request) (<-chan *model.ResponseEvent, error) {
	resp, err := p.Send(ctx, req)
	if err != nil {
		return nil, err
	}
	ch := make(chan *model.ResponseEvent, 2)
	go func() {
		defer close(ch)
		ch <- &model.ResponseEvent{Delta: resp.Choices[0].Message.Content}
		ch <- &model.ResponseEvent{FinishReason: model.FinishReasonStop}
	}()
	return ch, nil
}

func TestSessionUsesVisionFallbackForTextOnlyMainModel(t *testing.T) {
	ctx := context.Background()
	b := bus.NewMessageBus()
	mainProv := &imageCaptureProvider{}
	visionProv := &visionDescProvider{desc: "A screenshot of a cat meme saying hello."}
	s := NewSession(mainProv,
		WithProviderID("deepseek"),
		WithModelName("deepseek-chat"),
		WithSystemPrompt("system"),
		WithMessageBus(b),
		WithMediaLoader(func(path string) (string, error) {
			return "data:image/jpeg;base64,/9j/4AAQSkZJRgABAQAAAQABAAD/2wBDAA==", nil
		}),
		WithVisionFallback(visionProv, "openai", "gpt-4o"),
	)
	done := make(chan error, 1)
	go func() {
		done <- s.ProcessMessage(ctx, bus.InboundMessage{
			Channel: "telegram", ChatID: "1", SessionKey: "telegram:1",
			SenderID: "u1", Content: "", Media: []string{"/workspace/uploads/pic.jpg"}, StreamMode: false,
		})
	}()
	if _, ok := b.SubscribeOutbound(ctx); !ok {
		t.Fatal("no outbound reply")
	}
	if err := <-done; err != nil {
		t.Fatalf("ProcessMessage: %v", err)
	}
	visionProv.mu.Lock()
	if len(visionProv.requests) != 1 || len(visionProv.requests[0].Messages) == 0 || len(visionProv.requests[0].Messages[0].Images) != 1 {
		t.Fatalf("vision provider did not receive image: %#v", visionProv.requests)
	}
	visionProv.mu.Unlock()
	mainProv.mu.Lock()
	defer mainProv.mu.Unlock()
	found := false
	for _, m := range mainProv.lastReq.Messages {
		if m.Role == "user" && strings.Contains(m.Content, "cat meme") && len(m.Images) == 0 {
			found = true
		}
	}
	if !found {
		t.Fatalf("main model did not get vision description: %#v", mainProv.lastReq.Messages)
	}
}
