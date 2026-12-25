package anthropic

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nene-agent/nene/pkg/model"
)

func TestRequestConversionAndNonStreamToolUse(t *testing.T) {
	var captured map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/messages" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if r.Header.Get("anthropic-version") == "" {
			t.Errorf("missing anthropic-version header")
		}
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{
			"id":"msg_1","model":"claude-test",
			"content":[
				{"type":"text","text":"checking"},
				{"type":"tool_use","id":"toolu_1","name":"shell","input":{"cmdline":"ls"}}
			],
			"stop_reason":"tool_use",
			"usage":{"input_tokens":10,"output_tokens":5}
		}`)
	}))
	defer srv.Close()

	p := NewProvider(Config{APIKey: "k", BaseURL: srv.URL, Timeout: 5 * time.Second, MaxTokens: 2048})
	resp, err := p.Send(context.Background(), &model.Request{
		Model: "claude-test",
		Messages: []model.Message{
			{Role: "system", Content: "sys prompt"},
			{Role: "user", Content: "list files"},
			{Role: "assistant", Content: "sure", ToolCalls: []model.ToolCall{{
				ID: "toolu_0", Type: "function",
				Function: model.FunctionCall{Name: "shell", Arguments: `{"cmdline":"pwd"}`},
			}}},
			{Role: "tool", ToolCallID: "toolu_0", Content: "Error: boom"},
		},
		Tools: []model.Tool{model.NewFunctionTool("shell", "run", json.RawMessage(`{"type":"object"}`))},
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}

	if captured["system"] != "sys prompt" {
		t.Errorf("system = %v", captured["system"])
	}
	if captured["max_tokens"] != float64(2048) {
		t.Errorf("max_tokens = %v", captured["max_tokens"])
	}
	msgs, _ := captured["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("messages = %#v", captured["messages"])
	}
	assistant, _ := msgs[1].(map[string]any)
	blocks, _ := assistant["content"].([]any)
	if len(blocks) != 2 {
		t.Fatalf("assistant blocks = %#v", blocks)
	}
	toolUse, _ := blocks[1].(map[string]any)
	if toolUse["type"] != "tool_use" || toolUse["id"] != "toolu_0" || toolUse["name"] != "shell" {
		t.Errorf("unexpected tool_use block: %#v", toolUse)
	}
	if input, ok := toolUse["input"].(map[string]any); !ok || input["cmdline"] != "pwd" {
		t.Errorf("tool_use input = %#v", toolUse["input"])
	}
	user2, _ := msgs[2].(map[string]any)
	blocks2, _ := user2["content"].([]any)
	toolResult, _ := blocks2[0].(map[string]any)
	if toolResult["type"] != "tool_result" || toolResult["tool_use_id"] != "toolu_0" || toolResult["is_error"] != true {
		t.Errorf("unexpected tool_result block: %#v", toolResult)
	}

	if len(resp.Choices) != 1 {
		t.Fatalf("choices = %#v", resp.Choices)
	}
	choice := resp.Choices[0]
	if choice.FinishReason != string(model.FinishReasonToolCalls) {
		t.Errorf("finish_reason = %q", choice.FinishReason)
	}
	if choice.Message.Content != "checking" || len(choice.Message.ToolCalls) != 1 {
		t.Fatalf("message = %#v", choice.Message)
	}
	tc := choice.Message.ToolCalls[0]
	if tc.ID != "toolu_1" || tc.Function.Name != "shell" || tc.Function.Arguments != `{"cmdline":"ls"}` {
		t.Errorf("tool call = %#v", tc)
	}
	if resp.Usage.TotalTokens != 15 {
		t.Errorf("usage = %#v", resp.Usage)
	}
}

func TestSendStreamToolUse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		events := []string{
			`{"type":"message_start","message":{"usage":{"input_tokens":3,"output_tokens":0}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_9","name":"shell","input":{}}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"cmd"}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"line\":\"ls\"}"}}`,
			`{"type":"content_block_stop","index":1}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":7}}`,
			`{"type":"message_stop"}`,
		}
		for _, e := range events {
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", "message", e)
		}
	}))
	defer srv.Close()

	p := NewProvider(Config{BaseURL: srv.URL, Timeout: 5 * time.Second})
	stream, err := p.SendStream(context.Background(), &model.Request{
		Model:    "claude-test",
		Messages: []model.Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("SendStream: %v", err)
	}

	var text strings.Builder
	var toolCalls []model.ToolCall
	var finish model.FinishReason
	for ev := range stream {
		if ev.Err != nil {
			t.Fatalf("stream error: %v", ev.Err)
		}
		text.WriteString(ev.Delta)
		if ev.ToolCall != nil {
			toolCalls = append(toolCalls, *ev.ToolCall)
		}
		if ev.FinishReason != "" {
			finish = ev.FinishReason
		}
	}

	if text.String() != "Hello" {
		t.Errorf("text = %q", text.String())
	}
	if len(toolCalls) != 1 {
		t.Fatalf("tool calls = %#v", toolCalls)
	}
	if toolCalls[0].ID != "toolu_9" || toolCalls[0].Function.Name != "shell" || toolCalls[0].Function.Arguments != `{"cmdline":"ls"}` {
		t.Errorf("tool call = %#v", toolCalls[0])
	}
	if finish != model.FinishReasonToolCalls {
		t.Errorf("finish = %q", finish)
	}
}
