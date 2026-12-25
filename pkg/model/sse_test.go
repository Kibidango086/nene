package model

import (
	"strings"
	"testing"
)

func TestParseSSE(t *testing.T) {
	input := "\uFEFF: keep-alive\r\n" +
		"event: message\r\n" +
		"id: 42\r\n" +
		"data: line one\r\n" +
		"data: line two\r\n" +
		"\r\n" +
		"data: second\n" +
		"\n" +
		"data: trailing-without-blank-line"

	var events []SSEEvent
	if err := ParseSSE(strings.NewReader(input), func(ev SSEEvent) bool {
		events = append(events, ev)
		return true
	}); err != nil {
		t.Fatalf("ParseSSE error: %v", err)
	}

	if len(events) != 2 {
		t.Fatalf("got %d events, want 2: %#v", len(events), events)
	}
	if events[0].Event != "message" || events[0].ID != "42" || events[0].Data != "line one\nline two" {
		t.Errorf("unexpected first event: %#v", events[0])
	}
	if events[1].Data != "second" || events[1].ID != "42" {
		t.Errorf("unexpected second event: %#v", events[1])
	}
}

func TestParseSSEStop(t *testing.T) {
	input := "data: a\n\ndata: b\n\ndata: c\n\n"
	count := 0
	if err := ParseSSE(strings.NewReader(input), func(SSEEvent) bool {
		count++
		return false
	}); err != nil {
		t.Fatalf("ParseSSE error: %v", err)
	}
	if count != 1 {
		t.Fatalf("got %d events, want 1", count)
	}
}
