package agent

import (
	"context"
	"testing"
	"time"

	"github.com/nene-agent/nene/pkg/bus"
	"github.com/nene-agent/nene/pkg/model"
)

type fakeProvider struct{}

func (fakeProvider) Send(ctx context.Context, req *model.Request) (*model.Response, error) {
	return &model.Response{Choices: []model.Choice{{
		Message:      model.Message{Role: "assistant", Content: "sync"},
		FinishReason: string(model.FinishReasonStop),
	}}}, nil
}

func (fakeProvider) SendStream(ctx context.Context, req *model.Request) (<-chan *model.ResponseEvent, error) {
	last := ""
	for _, m := range req.Messages {
		if m.Role == "user" {
			last = m.Content
		}
	}
	ch := make(chan *model.ResponseEvent, 2)
	go func() {
		defer close(ch)
		ch <- &model.ResponseEvent{Delta: "echo: " + last}
		ch <- &model.ResponseEvent{FinishReason: model.FinishReasonStop}
	}()
	return ch, nil
}

func nextOutbound(t *testing.T, b *bus.MessageBus) bus.OutboundMessage {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	msg, ok := b.SubscribeOutbound(ctx)
	if !ok {
		t.Fatal("timed out waiting for outbound message")
	}
	return msg
}

func TestDispatcherNonStreamAndCommands(t *testing.T) {
	b := bus.NewMessageBus()
	d := NewDispatcher(b, func(sessionKey string) *Session {
		return NewSession(fakeProvider{},
			WithModelName("test-model"),
			WithSystemPrompt("system"),
			WithMessageBus(b),
		)
	}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- d.Run(ctx) }()

	b.PublishInbound(bus.InboundMessage{
		Channel:    "test",
		ChatID:     "1",
		SessionKey: "test:1",
		Content:    "hi",
		StreamMode: false,
	})
	msg := nextOutbound(t, b)
	if msg.Channel != "test" || msg.ChatID != "1" || msg.Content != "echo: hi" {
		t.Fatalf("unexpected outbound: %#v", msg)
	}

	b.PublishInbound(bus.InboundMessage{
		Channel:    "test",
		ChatID:     "1",
		SessionKey: "test:1",
		Content:    "/new",
	})
	msg = nextOutbound(t, b)
	if msg.Content != "Conversation cleared." {
		t.Fatalf("unexpected command reply: %#v", msg)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("dispatcher did not stop")
	}
}

func TestDispatcherStreamMode(t *testing.T) {
	b := bus.NewMessageBus()
	d := NewDispatcher(b, func(sessionKey string) *Session {
		return NewSession(fakeProvider{}, WithModelName("test-model"), WithMessageBus(b))
	}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- d.Run(ctx) }()

	b.PublishInbound(bus.InboundMessage{
		Channel:    "test",
		ChatID:     "2",
		SessionKey: "test:2",
		Content:    "yo",
		StreamMode: true,
	})

	var delta string
	var finished bool
	streamCtx, streamCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer streamCancel()
	for !finished {
		ev, ok := b.SubscribeStream(streamCtx)
		if !ok {
			t.Fatal("timed out waiting for stream events")
		}
		if ev.Type == bus.StreamEventTextDelta {
			delta += ev.Content
		}
		if ev.Type == bus.StreamEventFinish {
			finished = true
		}
	}
	if delta != "echo: yo" {
		t.Errorf("delta = %q, want echo: yo", delta)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("dispatcher did not stop")
	}
}
