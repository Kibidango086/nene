// Package echo is the built-in offline demo provider of Nene.
package echo

import (
	"context"
	"strings"

	"github.com/nene-agent/nene/pkg/model"
)

type Provider struct{}

func NewProvider() *Provider { return &Provider{} }

func (p *Provider) reply(req *model.Request) string {
	last := ""
	for _, m := range req.Messages {
		if m.Role == "user" {
			last = m.Content
		}
	}
	if strings.TrimSpace(last) == "" {
		last = "hello"
	}
	return "Echo (offline demo provider — configure an API provider in Settings for real answers):\n" + last
}

func (p *Provider) Send(ctx context.Context, req *model.Request) (*model.Response, error) {
	return &model.Response{Choices: []model.Choice{{
		Message:      model.Message{Role: "assistant", Content: p.reply(req)},
		FinishReason: string(model.FinishReasonStop),
	}}}, nil
}

func (p *Provider) SendStream(ctx context.Context, req *model.Request) (<-chan *model.ResponseEvent, error) {
	text := p.reply(req)
	ch := make(chan *model.ResponseEvent, 8)
	go func() {
		defer close(ch)
		// Emit in small chunks so the OS chat UI shows streaming.
		runes := []rune(text)
		for i := 0; i < len(runes); i += 24 {
			end := i + 24
			if end > len(runes) {
				end = len(runes)
			}
			select {
			case ch <- &model.ResponseEvent{Delta: string(runes[i:end])}:
			case <-ctx.Done():
				return
			}
		}
		ch <- &model.ResponseEvent{FinishReason: model.FinishReasonStop}
	}()
	return ch, nil
}
