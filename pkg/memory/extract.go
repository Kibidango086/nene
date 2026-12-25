package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/nene-agent/nene/pkg/model"
)

// ExtractedOp is one memory operation produced by after-turn extraction.
type ExtractedOp struct {
	Operation  string `json:"operation"`
	Content    string `json:"content"`
	Durability string `json:"durability"`
}

// Extractor asks a model to extract durable memories from a conversation
// transcript (adapted from Alma's after-turn memory extraction).
type Extractor struct {
	Provider model.Provider
	Model    string
}

const memoryExtractionPrompt = `You are a memory management assistant. Your task is to extract ONLY truly important, reusable information that will be valuable across multiple future conversations.

Current date and time: %s

## Core Principle: Quality Over Quantity
Before adding any memory ask: will this be useful in future conversations? Is it a stable fact, not a fleeting detail?

DO NOT extract:
- Trivial details from the current task
- One-time requests or transient context
- Implementation details of what the AI is doing
- Temporary states that will be irrelevant in minutes

## Memory Operations

### ADD - New memories to store (BE VERY SELECTIVE)
Permanent memories (high value, stable over time):
- User identity: name, profession, location, native language
- Core preferences: communication style, technical preferences
- Important relationships and long-term goals
- Recurring workflows or tools they use

Temporary memories (use sparingly, only for ongoing multi-session projects):
- Major projects spanning multiple conversations
- Important deadlines or time-sensitive commitments

### DELETE - Memories to remove
Detect explicit requests to forget or corrections that invalidate previous information.
Use specific keywords to match stored memories.

## Language
Write each memory's content in the language the user writes in. Keep names, code, file paths and product names as they are. JSON keys and durability values stay in English.

## Response Format
Respond with a JSON array of memory operation objects, or ["NO_MEMORY"] if nothing worth remembering.
Each object:
- "operation": "add" or "delete"
- "content": memory text (add) or description of memory to delete (delete)
- "durability": "permanent" or "temporary" (required for add)

Example:
[{"operation":"add","content":"User is a backend developer who prefers Go over Python","durability":"permanent"}]

Default to NO_MEMORY. A typical conversation yields 0-2 memories at most.`

// Extract runs one extraction call over transcript and returns memory ops.
func (e *Extractor) Extract(ctx context.Context, transcript string) ([]ExtractedOp, error) {
	if e == nil || e.Provider == nil {
		return nil, fmt.Errorf("memory extractor has no provider")
	}
	transcript = strings.TrimSpace(transcript)
	if transcript == "" {
		return nil, nil
	}
	prompt := fmt.Sprintf(memoryExtractionPrompt, time.Now().Format(time.RFC3339)) +
		"\n\n## Conversation\n" + transcript

	resp, err := e.Provider.Send(ctx, &model.Request{
		Model: e.Model,
		Messages: []model.Message{
			{Role: "user", Content: prompt},
		},
		MaxTokens: 1024,
	})
	if err != nil {
		return nil, err
	}
	if resp == nil || len(resp.Choices) == 0 {
		return nil, nil
	}
	return ParseExtraction(resp.Choices[0].Message.Content), nil
}

// ParseExtraction parses the model's JSON array response.
func ParseExtraction(text string) []ExtractedOp {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	// Strip markdown code fences if present.
	if strings.HasPrefix(text, "```") {
		if i := strings.Index(text, "\n"); i >= 0 {
			text = text[i+1:]
		}
		text = strings.TrimSuffix(strings.TrimSpace(text), "```")
	}
	start := strings.Index(text, "[")
	end := strings.LastIndex(text, "]")
	if start < 0 || end < start {
		return nil
	}
	raw := text[start : end+1]
	var items []json.RawMessage
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return nil
	}
	var ops []ExtractedOp
	for _, item := range items {
		var s string
		if err := json.Unmarshal(item, &s); err == nil {
			if strings.EqualFold(strings.TrimSpace(s), "NO_MEMORY") {
				continue
			}
			continue
		}
		var op ExtractedOp
		if err := json.Unmarshal(item, &op); err != nil {
			continue
		}
		op.Operation = strings.ToLower(strings.TrimSpace(op.Operation))
		op.Content = strings.TrimSpace(op.Content)
		if op.Content == "" || (op.Operation != "add" && op.Operation != "delete") {
			continue
		}
		if op.Operation == "add" {
			if ParseDurability(op.Durability) == DurabilityTemporary {
				op.Durability = string(DurabilityTemporary)
			} else {
				op.Durability = string(DurabilityPermanent)
			}
		}
		ops = append(ops, op)
	}
	return ops
}

type ApplyOptions struct {
	TTLDays         int
	DeleteThreshold float64
}

// ApplyExtracted applies extraction operations to a memory store with
// deduplication on add and best-match archiving on delete.
func ApplyExtracted(ctx context.Context, mem Memory, scope Scope, ops []ExtractedOp, opts ApplyOptions) (created []*Entry, deleted []*Entry, err error) {
	if mem == nil {
		return nil, nil, nil
	}
	if opts.TTLDays <= 0 {
		opts.TTLDays = 30
	}
	if opts.DeleteThreshold <= 0 {
		opts.DeleteThreshold = 0.25
	}

	for _, op := range ops {
		switch op.Operation {
		case "add":
			existing, rerr := mem.Recall(ctx, &RecallRequest{
				Query:  op.Content,
				Limit:  3,
				UserID: scope.UserID,
			})
			if rerr == nil && len(existing) > 0 {
				top := existing[0]
				if top.Category != CategoryFile &&
					(normalizeContent(top.Content) == normalizeContent(op.Content) || top.Score >= 0.92) {
					continue
				}
			}
			entry, serr := mem.Store(ctx, &StoreRequest{
				Content:    op.Content,
				Category:   CategoryCore,
				Durability: ParseDurability(op.Durability),
				UserID:     scope.UserID,
				Source:     "auto",
				TTLDays:    opts.TTLDays,
			})
			if serr != nil {
				return created, deleted, serr
			}
			created = append(created, entry)

		case "delete":
			if e, gerr := mem.Get(ctx, op.Content); gerr == nil && e != nil {
				if ok, ferr := mem.Forget(ctx, e.ID); ferr == nil && ok {
					deleted = append(deleted, e)
					continue
				}
			}
			matches, rerr := mem.Recall(ctx, &RecallRequest{
				Query:  op.Content,
				Limit:  3,
				UserID: scope.UserID,
			})
			if rerr != nil || len(matches) == 0 {
				continue
			}
			top := matches[0]
			if top.Category == CategoryFile || top.Score < opts.DeleteThreshold {
				continue
			}
			if ok, ferr := mem.Forget(ctx, top.ID); ferr == nil && ok {
				deleted = append(deleted, top)
			}
		}
	}
	return created, deleted, nil
}

// BuildTranscript renders the most recent messages (excluding system
// prompts) into a compact transcript within maxChars.
func BuildTranscript(messages []model.Message, maxChars int) string {
	if maxChars <= 0 {
		maxChars = 12000
	}
	var lines []string
	total := 0
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		if m.Role == "system" {
			continue
		}
		content := strings.TrimSpace(m.Content)
		if content == "" && len(m.ToolCalls) == 0 {
			continue
		}
		if len(content) > 4000 {
			content = content[:4000] + "…"
		}
		line := fmt.Sprintf("%s: %s", m.Role, content)
		for _, tc := range m.ToolCalls {
			line += fmt.Sprintf(" [tool_call %s(%s)]", tc.Function.Name, tc.Function.Arguments)
		}
		line += "\n"
		if total+len(line) > maxChars {
			break
		}
		lines = append(lines, line)
		total += len(line)
	}
	// Reverse to chronological order.
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	return strings.Join(lines, "")
}
