package openai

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

func TestSendStreamTextAndToolCalls(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if r.URL.Path != "/chat/completions" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if r.Header.Get("Accept") != "text/event-stream" {
			t.Errorf("missing accept header")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		chunks := []string{
			`{"choices":[{"delta":{"content":"Hel"}}]}`,
			`{"choices":[{"delta":{"content":"lo"}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"shell","arguments":"{\"cmd"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"line\":\"ls\"}"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_2","type":"function","function":{"name":"think","arguments":"{}"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		}
		for _, c := range chunks {
			fmt.Fprintf(w, "data: %s\n\n", c)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	p := NewProvider(Config{APIKey: "test-key", BaseURL: srv.URL, Timeout: 5 * time.Second})
	stream, err := p.SendStream(context.Background(), &model.Request{
		Model:    "gpt-test",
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

	if gotAuth != "Bearer test-key" {
		t.Errorf("auth header = %q", gotAuth)
	}
	if text.String() != "Hello" {
		t.Errorf("text = %q, want Hello", text.String())
	}
	if len(toolCalls) != 2 {
		t.Fatalf("got %d tool calls, want 2", len(toolCalls))
	}
	if toolCalls[0].ID != "call_1" || toolCalls[0].Function.Name != "shell" || toolCalls[0].Function.Arguments != `{"cmdline":"ls"}` {
		t.Errorf("unexpected first tool call: %#v", toolCalls[0])
	}
	if toolCalls[1].ID != "call_2" || toolCalls[1].Function.Name != "think" {
		t.Errorf("unexpected second tool call: %#v", toolCalls[1])
	}
	if finish != model.FinishReasonToolCalls {
		t.Errorf("finish reason = %q, want tool_calls", finish)
	}
}

func TestSendNonStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req model.Request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if req.Stream {
			t.Errorf("expected stream=false")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"hi there"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()

	p := NewProvider(Config{BaseURL: srv.URL, Timeout: 5 * time.Second})
	resp, err := p.Send(context.Background(), &model.Request{
		Model:    "gpt-test",
		Messages: []model.Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if len(resp.Choices) != 1 || resp.Choices[0].Message.Content != "hi there" {
		t.Errorf("unexpected response: %#v", resp)
	}
}

func TestRequestIncludesContentForToolCalls(t *testing.T) {
	var raw map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()

	p := NewProvider(Config{BaseURL: srv.URL, Timeout: 5 * time.Second})
	_, err := p.Send(context.Background(), &model.Request{
		Model: "deepseek-chat",
		Messages: []model.Message{
			{Role: "user", Content: "run a command"},
			{Role: "assistant", ToolCalls: []model.ToolCall{{
				ID: "call_1", Type: "function", Function: model.FunctionCall{Name: "shell", Arguments: `{"command":"ls"}`},
			}}},
			{Role: "tool", ToolCallID: "call_1", Name: "shell", Content: ""},
		},
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	msgs, ok := raw["messages"].([]any)
	if !ok || len(msgs) != 3 {
		t.Fatalf("messages = %#v", raw["messages"])
	}
	for i, m := range msgs {
		obj, ok := m.(map[string]any)
		if !ok {
			t.Fatalf("message %d is not an object", i)
		}
		if _, ok := obj["content"]; !ok {
			t.Errorf("message %d missing content field: %#v", i, obj)
		}
	}
}

func TestSendHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"message":"bad key"}}`, http.StatusUnauthorized)
	}))
	defer srv.Close()

	p := NewProvider(Config{BaseURL: srv.URL, Timeout: 5 * time.Second})
	_, err := p.Send(context.Background(), &model.Request{Model: "m"})
	if err == nil || !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "bad key") {
		t.Fatalf("expected 401 error with body, got %v", err)
	}
}

func TestRequestSerializesVisionImages(t *testing.T) {
	var raw map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()
	p := NewProvider(Config{BaseURL: srv.URL, Timeout: 5 * time.Second})
	_, err := p.Send(context.Background(), &model.Request{
		Model: "vision-model",
		Messages: []model.Message{{
			Role:    "user",
			Content: "what is this?",
			Images:  []string{"data:image/jpeg;base64,AAAA"},
		}},
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	msgs, _ := raw["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("messages = %#v", raw["messages"])
	}
	content, ok := msgs[0].(map[string]any)["content"].([]any)
	if !ok || len(content) != 2 {
		t.Fatalf("content = %#v", msgs[0])
	}
	second, _ := content[1].(map[string]any)
	if second["type"] != "image_url" {
		t.Fatalf("image part = %#v", second)
	}
}

func TestSendRetriesWithoutImagesOnUnsupportedImage(t *testing.T) {
	var requests []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var raw map[string]any
		_ = json.NewDecoder(r.Body).Decode(&raw)
		requests = append(requests, raw)
		if len(requests) == 1 {
			http.Error(w, `{"error":{"message":"messages[1].content[1]: You have uploaded an unsupported image. Please make sure your image is valid and in a supported image format."}}`, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"cannot see images"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()
	p := NewProvider(Config{BaseURL: srv.URL, Timeout: 5 * time.Second})
	resp, err := p.Send(context.Background(), &model.Request{
		Model: "vision-x",
		Messages: []model.Message{{
			Role:    "user",
			Content: "look",
			Images:  []string{"data:image/jpeg;base64,/9j/4AAQSkZJRgABAQAAAQABAAD/2wBDAA=="},
		}},
	})
	if err != nil {
		t.Fatalf("Send fallback: %v", err)
	}
	if len(resp.Choices) == 0 || resp.Choices[0].Message.Content != "cannot see images" {
		t.Fatalf("resp = %#v", resp)
	}
	if len(requests) != 2 {
		t.Fatalf("requests = %d, want 2", len(requests))
	}
	msgs, _ := requests[1]["messages"].([]any)
	content, ok := msgs[0].(map[string]any)["content"].(string)
	if !ok || !strings.Contains(content, "Image omitted") {
		t.Fatalf("retry content = %#v", msgs[0])
	}
}

func TestDeepSeekStripsImagesProactively(t *testing.T) {
	var first map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&first)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()
	p := NewProvider(Config{BaseURL: srv.URL, Timeout: 5 * time.Second})
	_, err := p.Send(context.Background(), &model.Request{
		Model: "deepseek-chat",
		Messages: []model.Message{{
			Role:    "user",
			Content: "look",
			Images:  []string{"data:image/jpeg;base64,/9j/4AAQSkZJRgABAQAAAQABAAD/2wBDAA=="},
		}},
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	msgs, _ := first["messages"].([]any)
	content, ok := msgs[0].(map[string]any)["content"].(string)
	if !ok || !strings.Contains(content, "Image omitted") {
		t.Fatalf("deepseek should receive text only, got %#v", msgs[0])
	}
}
