package anthropic

import (
	"bytes"
	"context"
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

const (
	defaultBaseURL   = "https://api.anthropic.com/v1"
	anthropicVersion = "2023-06-01"
	defaultMaxTokens = 8192
)

type Config struct {
	APIKey    string
	BaseURL   string
	Model     string
	Timeout   time.Duration
	MaxTokens int
}

type Provider struct {
	config Config
	client *http.Client
}

func NewProvider(config Config) *Provider {
	if config.BaseURL == "" {
		config.BaseURL = defaultBaseURL
	}
	config.BaseURL = strings.TrimSuffix(config.BaseURL, "/")
	if config.Timeout <= 0 {
		config.Timeout = 120 * time.Second
	}
	if config.MaxTokens <= 0 {
		config.MaxTokens = defaultMaxTokens
	}
	return &Provider{
		config: config,
		client: netbridge.NewClient(config.Timeout),
	}
}

type anthropicMessage struct {
	Role    string           `json:"role"`
	Content []anthropicBlock `json:"content"`
}

type anthropicBlock map[string]any

type anthropicTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
}

type anthropicRequest struct {
	Model     string             `json:"model"`
	MaxTokens int                `json:"max_tokens"`
	Messages  []anthropicMessage `json:"messages"`
	System    string             `json:"system,omitempty"`
	Tools     []anthropicTool    `json:"tools,omitempty"`
	Stream    bool               `json:"stream,omitempty"`
}

func parseDataURL(raw string) (mediaType, data string, ok bool) {
	if !strings.HasPrefix(raw, "data:") {
		return "", "", false
	}
	comma := strings.Index(raw, ",")
	if comma < 0 {
		return "", "", false
	}
	meta := raw[5:comma]
	payload := raw[comma+1:]
	parts := strings.Split(meta, ";")
	mediaType = parts[0]
	isBase64 := false
	for _, p := range parts[1:] {
		if strings.EqualFold(p, "base64") {
			isBase64 = true
		}
	}
	if mediaType == "" || !isBase64 || payload == "" {
		return "", "", false
	}
	switch strings.ToLower(mediaType) {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
		return mediaType, payload, true
	}
	return "", "", false
}

func convertToAnthropicRequest(req *model.Request, defaultMaxTokens int, stream bool) *anthropicRequest {
	ar := &anthropicRequest{
		Model:     req.Model,
		MaxTokens: defaultMaxTokens,
		Stream:    stream,
	}
	if req.MaxTokens > 0 {
		ar.MaxTokens = req.MaxTokens
	}

	var systemParts []string
	appendMessage := func(role string, blocks []anthropicBlock) {
		if len(blocks) == 0 {
			return
		}
		if n := len(ar.Messages); n > 0 && ar.Messages[n-1].Role == role {
			ar.Messages[n-1].Content = append(ar.Messages[n-1].Content, blocks...)
			return
		}
		ar.Messages = append(ar.Messages, anthropicMessage{Role: role, Content: blocks})
	}

	for _, msg := range req.Messages {
		switch msg.Role {
		case "system":
			if msg.Content != "" {
				systemParts = append(systemParts, msg.Content)
			}
		case "user":
			var blocks []anthropicBlock
			for _, img := range msg.Images {
				mimeType, data, ok := parseDataURL(img)
				if !ok {
					continue
				}
				blocks = append(blocks, anthropicBlock{
					"type": "image",
					"source": map[string]any{
						"type":       "base64",
						"media_type": mimeType,
						"data":       data,
					},
				})
			}
			if msg.Content != "" || len(blocks) == 0 {
				blocks = append(blocks, anthropicBlock{"type": "text", "text": msg.Content})
			}
			appendMessage("user", blocks)
		case "assistant":
			var blocks []anthropicBlock
			if msg.Content != "" {
				blocks = append(blocks, anthropicBlock{"type": "text", "text": msg.Content})
			}
			for _, tc := range msg.ToolCalls {
				var input any = map[string]any{}
				if strings.TrimSpace(tc.Function.Arguments) != "" {
					var parsed any
					if err := json.Unmarshal([]byte(tc.Function.Arguments), &parsed); err == nil && parsed != nil {
						input = parsed
					}
				}
				blocks = append(blocks, anthropicBlock{
					"type":  "tool_use",
					"id":    tc.ID,
					"name":  tc.Function.Name,
					"input": input,
				})
			}
			if len(blocks) == 0 {
				blocks = append(blocks, anthropicBlock{"type": "text", "text": ""})
			}
			appendMessage("assistant", blocks)
		case "tool":
			block := anthropicBlock{
				"type":        "tool_result",
				"tool_use_id": msg.ToolCallID,
				"content":     msg.Content,
			}
			if strings.HasPrefix(msg.Content, "Error: ") {
				block["is_error"] = true
			}
			appendMessage("user", []anthropicBlock{block})
		}
	}
	ar.System = strings.Join(systemParts, "\n\n")

	for _, tool := range req.Tools {
		schema := tool.Function.Parameters
		if len(bytes.TrimSpace(schema)) == 0 || !json.Valid(schema) {
			schema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		ar.Tools = append(ar.Tools, anthropicTool{
			Name:        tool.Function.Name,
			Description: tool.Function.Description,
			InputSchema: schema,
		})
	}

	return ar
}

func (p *Provider) do(ctx context.Context, req *model.Request, stream bool) (*http.Response, error) {
	ar := convertToAnthropicRequest(req, p.config.MaxTokens, stream)
	body, err := json.Marshal(ar)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.config.BaseURL+"/messages", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("anthropic-version", anthropicVersion)
	if p.config.APIKey != "" {
		httpReq.Header.Set("x-api-key", p.config.APIKey)
	}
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

type anthropicResponse struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Role    string `json:"role"`
	Model   string `json:"model"`
	Content []struct {
		Type  string          `json:"type"`
		Text  string          `json:"text"`
		ID    string          `json:"id"`
		Name  string          `json:"name"`
		Input json.RawMessage `json:"input"`
	} `json:"content"`
	StopReason string `json:"stop_reason"`
	Usage      struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

func mapStopReason(stopReason string, hasToolCalls bool) model.FinishReason {
	switch stopReason {
	case "tool_use":
		return model.FinishReasonToolCalls
	case "max_tokens":
		return model.FinishReasonLength
	case "refusal":
		return model.FinishReasonContentFilter
	case "end_turn", "stop_sequence", "pause_turn", "":
		if hasToolCalls {
			return model.FinishReasonToolCalls
		}
		return model.FinishReasonStop
	default:
		if hasToolCalls {
			return model.FinishReasonToolCalls
		}
		return model.FinishReason(stopReason)
	}
}

func convertToModelResponse(aResp *anthropicResponse) *model.Response {
	resp := &model.Response{
		ID:      aResp.ID,
		Model:   aResp.Model,
		Choices: make([]model.Choice, 1),
		Usage: model.Usage{
			PromptTokens:     aResp.Usage.InputTokens,
			CompletionTokens: aResp.Usage.OutputTokens,
			TotalTokens:      aResp.Usage.InputTokens + aResp.Usage.OutputTokens,
		},
	}

	var content strings.Builder
	var toolCalls []model.ToolCall
	for _, block := range aResp.Content {
		switch block.Type {
		case "text":
			content.WriteString(block.Text)
		case "tool_use":
			args := strings.TrimSpace(string(block.Input))
			if args == "" || args == "null" {
				args = "{}"
			}
			toolCalls = append(toolCalls, model.ToolCall{
				ID:   block.ID,
				Type: "function",
				Function: model.FunctionCall{
					Name:      block.Name,
					Arguments: args,
				},
			})
		}
	}

	resp.Choices[0] = model.Choice{
		Message: model.Message{
			Role:      "assistant",
			Content:   content.String(),
			ToolCalls: toolCalls,
		},
		FinishReason: string(mapStopReason(aResp.StopReason, len(toolCalls) > 0)),
	}
	return resp
}

func (p *Provider) Send(ctx context.Context, req *model.Request) (*model.Response, error) {
	resp, err := p.do(ctx, req, false)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var aResp anthropicResponse
	if err := json.NewDecoder(resp.Body).Decode(&aResp); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	return convertToModelResponse(&aResp), nil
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

type anthropicStreamEvent struct {
	Type    string `json:"type"`
	Index   int    `json:"index"`
	Message *struct {
		Usage struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	} `json:"message"`
	ContentBlock *struct {
		Type  string          `json:"type"`
		ID    string          `json:"id"`
		Name  string          `json:"name"`
		Text  string          `json:"text"`
		Input json.RawMessage `json:"input"`
	} `json:"content_block"`
	Delta *struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		PartialJSON string `json:"partial_json"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
	Error *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

type streamToolBlock struct {
	id        string
	name      string
	startJSON string
	args      strings.Builder
}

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

	blocks := make(map[int]*streamToolBlock)
	stopReason := ""
	finished := false

	flushTools := func() bool {
		indices := make([]int, 0, len(blocks))
		for i := range blocks {
			indices = append(indices, i)
		}
		sort.Ints(indices)
		for _, i := range indices {
			b := blocks[i]
			args := b.args.String()
			if strings.TrimSpace(args) == "" {
				args = b.startJSON
			}
			if strings.TrimSpace(args) == "" || args == "null" {
				args = "{}"
			}
			id := b.id
			if id == "" {
				id = fmt.Sprintf("toolu_%d", i)
			}
			tc := model.ToolCall{
				ID:   id,
				Type: "function",
				Function: model.FunctionCall{
					Name:      b.name,
					Arguments: args,
				},
			}
			if !emit(&model.ResponseEvent{ToolCall: &tc}) {
				return false
			}
		}
		blocks = make(map[int]*streamToolBlock)
		return true
	}

	finish := func() bool {
		if finished {
			return true
		}
		finished = true
		hasTools := len(blocks) > 0
		if !flushTools() {
			return false
		}
		return emit(&model.ResponseEvent{FinishReason: mapStopReason(stopReason, hasTools)})
	}

	err := model.ParseSSE(body, func(ev model.SSEEvent) bool {
		data := strings.TrimSpace(ev.Data)
		if data == "" {
			return true
		}
		var event anthropicStreamEvent
		if err := json.Unmarshal([]byte(data), &event); err != nil {
			return true
		}
		switch event.Type {
		case "content_block_start":
			if event.ContentBlock == nil {
				return true
			}
			switch event.ContentBlock.Type {
			case "text":
				if event.ContentBlock.Text != "" {
					return emit(&model.ResponseEvent{Delta: event.ContentBlock.Text})
				}
			case "tool_use":
				b := &streamToolBlock{
					id:   event.ContentBlock.ID,
					name: event.ContentBlock.Name,
				}
				if raw := strings.TrimSpace(string(event.ContentBlock.Input)); raw != "" && raw != "{}" && raw != "null" {
					b.startJSON = raw
				}
				blocks[event.Index] = b
			}
		case "content_block_delta":
			if event.Delta == nil {
				return true
			}
			switch event.Delta.Type {
			case "text_delta":
				if event.Delta.Text != "" {
					return emit(&model.ResponseEvent{Delta: event.Delta.Text})
				}
			case "input_json_delta":
				b := blocks[event.Index]
				if b == nil {
					b = &streamToolBlock{}
					blocks[event.Index] = b
				}
				b.args.WriteString(event.Delta.PartialJSON)
			}
		case "message_delta":
			if event.Delta != nil && event.Delta.StopReason != "" {
				stopReason = event.Delta.StopReason
			}
		case "message_stop":
			return finish()
		case "error":
			msg := "anthropic stream error"
			if event.Error != nil && event.Error.Message != "" {
				msg = event.Error.Message
			}
			emit(&model.ResponseEvent{Err: errors.New(msg)})
			return false
		}
		return true
	})
	if err != nil {
		emit(&model.ResponseEvent{Err: err})
		return
	}
	if !finished {
		finish()
	}
}
