package openai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/nene-agent/nene/pkg/model"
	"github.com/nene-agent/nene/pkg/netbridge"
)

// Config configures an OpenAI-compatible chat completions provider.
type Config struct {
	APIKey    string
	BaseURL   string
	Model     string
	Timeout   time.Duration
	MaxTokens int

	// Endpoint overrides the default "<BaseURL>/chat/completions" URL.
	Endpoint func(baseURL string) string
	// Auth optionally sets authentication headers (default: Bearer API key).
	Auth func(req *http.Request)
}

type Provider struct {
	config Config
	client *http.Client
}

func NewProvider(config Config) *Provider {
	if config.BaseURL == "" {
		config.BaseURL = "https://api.openai.com/v1"
	}
	config.BaseURL = strings.TrimSuffix(config.BaseURL, "/")
	if config.Timeout <= 0 {
		config.Timeout = 120 * time.Second
	}
	return &Provider{
		config: config,
		client: netbridge.NewClient(config.Timeout),
	}
}

func (p *Provider) endpoint() string {
	if p.config.Endpoint != nil {
		return p.config.Endpoint(p.config.BaseURL)
	}
	return p.config.BaseURL + "/chat/completions"
}

func (p *Provider) setAuth(req *http.Request) {
	if p.config.Auth != nil {
		p.config.Auth(req)
		return
	}
	if p.config.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+p.config.APIKey)
	}
}

type wireMessage struct {
	Role       string           `json:"role"`
	Content    any              `json:"content"`
	Name       string           `json:"name,omitempty"`
	ToolCalls  []model.ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
}

type wireRequest struct {
	Model     string        `json:"model"`
	Messages  []wireMessage `json:"messages"`
	Tools     []model.Tool  `json:"tools,omitempty"`
	MaxTokens int           `json:"max_tokens,omitempty"`
	Stream    bool          `json:"stream"`
}

func validImageDataURL(raw string) bool {
	if !strings.HasPrefix(raw, "data:image/") {
		return false
	}
	comma := strings.Index(raw, ",")
	if comma < 0 {
		return false
	}
	meta := raw[5:comma]
	if !strings.Contains(strings.ToLower(meta), ";base64") {
		return false
	}
	mime := strings.ToLower(strings.Split(meta, ";")[0])
	switch mime {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
	default:
		return false
	}
	payload := raw[comma+1:]
	if payload == "" {
		return false
	}
	if _, err := base64.StdEncoding.DecodeString(payload); err != nil {
		return false
	}
	return true
}

func buildWireMessages(msgs []model.Message) []wireMessage {
	out := make([]wireMessage, 0, len(msgs))
	for _, m := range msgs {
		wm := wireMessage{
			Role:       m.Role,
			Content:    m.Content,
			Name:       m.Name,
			ToolCalls:  m.ToolCalls,
			ToolCallID: m.ToolCallID,
		}
		if len(m.Images) > 0 && m.Role == "user" {
			parts := make([]map[string]any, 0, len(m.Images)+1)
			if m.Content != "" {
				parts = append(parts, map[string]any{"type": "text", "text": m.Content})
			}
			validCount := 0
			for _, img := range m.Images {
				if !validImageDataURL(img) {
					continue
				}
				validCount++
				parts = append(parts, map[string]any{
					"type":      "image_url",
					"image_url": map[string]any{"url": img},
				})
			}
			if validCount > 0 {
				wm.Content = parts
			}
		}
		out = append(out, wm)
	}
	return out
}

func requestHasImages(req *model.Request) bool {
	for _, m := range req.Messages {
		if len(m.Images) == 0 {
			continue
		}
		for _, img := range m.Images {
			if validImageDataURL(img) {
				return true
			}
		}
	}
	return false
}

// providerSupportsVision returns false for known text-only providers/models
// (DeepSeek chat/reasoner models do not accept image parts at all).
func (p *Provider) providerSupportsVision(req *model.Request) bool {
	modelName := strings.ToLower(strings.TrimSpace(req.Model + " " + p.config.Model))
	base := strings.ToLower(p.config.BaseURL)
	if strings.Contains(base, "deepseek") || strings.Contains(modelName, "deepseek") {
		return false
	}
	return true
}

func isImageRejection(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	imageRelated := strings.Contains(msg, "unsupported image") ||
		strings.Contains(msg, "invalid image") ||
		strings.Contains(msg, "image format") ||
		strings.Contains(msg, "image_url") ||
		strings.Contains(msg, "images are not supported") ||
		strings.Contains(msg, "vision")
	if !imageRelated {
		return false
	}
	return strings.Contains(msg, "status code 400") ||
		strings.Contains(msg, "status code 415") ||
		strings.Contains(msg, "status code 422") ||
		strings.Contains(msg, "http 400")
}

func stripRequestImages(req *model.Request) *model.Request {
	cp := *req
	cp.Messages = make([]model.Message, len(req.Messages))
	for i, m := range req.Messages {
		m.Images = nil
		if m.Role == "user" && len(req.Messages[i].Images) > 0 && strings.TrimSpace(m.Content) == "" {
			m.Content = "[Image omitted: the current model does not support image input. The image file was saved under /workspace/uploads.]"
		} else if m.Role == "user" && len(req.Messages[i].Images) > 0 {
			m.Content = m.Content + "\n\n[Image omitted: the current model does not support image input. The image file was saved under /workspace/uploads.]"
		}
		cp.Messages[i] = m
	}
	return &cp
}

func looksLikeImageError(body string) bool {
	lower := strings.ToLower(body)
	return strings.Contains(lower, "unsupported image") ||
		strings.Contains(lower, "invalid image") ||
		strings.Contains(lower, "image format") ||
		strings.Contains(lower, "image_url") ||
		strings.Contains(lower, "vision")
}

func (p *Provider) requestBody(req *model.Request, stream bool) ([]byte, error) {
	wire := wireRequest{
		Model:    req.Model,
		Messages: buildWireMessages(req.Messages),
		Tools:    req.Tools,
		Stream:   stream,
	}
	maxTokens := req.MaxTokens
	if maxTokens == 0 && p.config.MaxTokens > 0 {
		maxTokens = p.config.MaxTokens
	}
	wire.MaxTokens = maxTokens
	body, err := json.Marshal(&wire)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}
	return body, nil
}

func (p *Provider) do(ctx context.Context, req *model.Request, stream bool) (*http.Response, error) {
	sendReq := req
	if requestHasImages(req) && !p.providerSupportsVision(req) {
		// Proactively avoid image parts for known text-only models (DeepSeek).
		sendReq = stripRequestImages(req)
	}
	resp, err := p.doSingle(ctx, sendReq, stream)
	if err != nil && requestHasImages(sendReq) && isImageRejection(err) {
		// The provider/model does not accept image input. Retry once without
		// images so the conversation continues and the user gets a clear reply
		// instead of a hard 400.
		return p.doSingle(ctx, stripRequestImages(sendReq), stream)
	}
	return resp, err
}

func (p *Provider) doSingle(ctx context.Context, req *model.Request, stream bool) (*http.Response, error) {
	body, err := p.requestBody(req, stream)
	if err != nil {
		return nil, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint(), bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	p.setAuth(httpReq)
	if stream {
		httpReq.Header.Set("Accept", "text/event-stream")
	}

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("send request: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer resp.Body.Close()
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return nil, fmt.Errorf("unexpected status code %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	return resp, nil
}

func (p *Provider) Send(ctx context.Context, req *model.Request) (*model.Response, error) {
	resp, err := p.do(ctx, req, false)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var response model.Response
	if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	return &response, nil
}

func (p *Provider) SendStream(ctx context.Context, req *model.Request) (<-chan *model.ResponseEvent, error) {
	resp, err := p.do(ctx, req, true)
	if err != nil {
		return nil, err
	}

	ch := make(chan *model.ResponseEvent, 100)
	go p.readStream(ctx, resp.Body, ch)
	return ch, nil
}

type streamChunk struct {
	Choices []struct {
		Index int `json:"index"`
		Delta struct {
			Role      string `json:"role"`
			Content   string `json:"content"`
			ToolCalls []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error"`
}

type toolAccumulator struct {
	id   string
	typ  string
	name string
	args strings.Builder
}

// readStream consumes an SSE stream and emits text deltas, then complete tool
// calls in index order, then a finish reason.
func (p *Provider) readStream(ctx context.Context, body io.ReadCloser, ch chan<- *model.ResponseEvent) {
	defer body.Close()
	defer close(ch)

	emit := func(ev *model.ResponseEvent) bool {
		select {
		case ch <- ev:
			return true
		case <-ctx.Done():
			return false
		}
	}

	tools := make(map[int]*toolAccumulator)
	var order []int
	addDelta := func(index int, id, typ, name, args string) {
		acc := tools[index]
		if acc == nil {
			acc = &toolAccumulator{id: id, typ: typ, name: name}
			tools[index] = acc
			order = append(order, index)
		} else {
			if acc.id == "" {
				acc.id = id
			}
			if acc.typ == "" {
				acc.typ = typ
			}
			if name != "" && acc.name != name {
				acc.name += name
			}
		}
		acc.args.WriteString(args)
	}

	var finishReason model.FinishReason
	finished := false

	flushTools := func() bool {
		sort.Ints(order)
		for _, index := range order {
			acc := tools[index]
			id := acc.id
			if id == "" {
				id = fmt.Sprintf("call_%d", index)
			}
			typ := acc.typ
			if typ == "" {
				typ = "function"
			}
			tc := model.ToolCall{
				ID:   id,
				Type: typ,
				Function: model.FunctionCall{
					Name:      acc.name,
					Arguments: acc.args.String(),
				},
			}
			if !emit(&model.ResponseEvent{ToolCall: &tc}) {
				return false
			}
		}
		return true
	}

	finish := func(reason string) bool {
		if finished {
			return true
		}
		finished = true
		mapped := mapFinishReason(reason)
		if mapped == model.FinishReasonToolCalls || len(order) > 0 {
			if !flushTools() {
				return false
			}
			if mapped == model.FinishReasonStop && len(order) > 0 {
				mapped = model.FinishReasonToolCalls
			}
		}
		if mapped == "" {
			mapped = model.FinishReasonStop
		}
		finishReason = mapped
		return emit(&model.ResponseEvent{FinishReason: mapped})
	}

	err := model.ParseSSE(body, func(ev model.SSEEvent) bool {
		data := strings.TrimSpace(ev.Data)
		if data == "" {
			return true
		}
		if data == "[DONE]" {
			return finish(string(finishReason))
		}

		var chunk streamChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			// Ignore keep-alive or provider-specific non-JSON payloads.
			return true
		}
		if chunk.Error != nil {
			emit(&model.ResponseEvent{Err: errors.New(chunk.Error.Message)})
			return false
		}

		for _, choice := range chunk.Choices {
			if choice.Delta.Content != "" {
				if !emit(&model.ResponseEvent{Delta: choice.Delta.Content}) {
					return false
				}
			}
			for _, tc := range choice.Delta.ToolCalls {
				addDelta(tc.Index, tc.ID, tc.Type, tc.Function.Name, tc.Function.Arguments)
			}
			if choice.FinishReason != nil && *choice.FinishReason != "" {
				finishReason = mapFinishReason(*choice.FinishReason)
				if !finish(*choice.FinishReason) {
					return false
				}
			}
		}
		return true
	})
	if err != nil {
		emit(&model.ResponseEvent{Err: err})
		return
	}
	if !finished {
		finish(string(finishReason))
	}
}

func mapFinishReason(reason string) model.FinishReason {
	switch reason {
	case "tool_calls", "function_call":
		return model.FinishReasonToolCalls
	case "length":
		return model.FinishReasonLength
	case "content_filter":
		return model.FinishReasonContentFilter
	case "stop", "":
		return model.FinishReasonStop
	default:
		return model.FinishReason(reason)
	}
}
