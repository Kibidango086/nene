package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/nene-agent/nene/pkg/memory"
)

type MemoryRecallTool struct {
	parameters json.RawMessage
	mem        memory.Memory
	tc         ToolContext
	sessionID  string
}

func NewMemoryRecallTool(m memory.Memory) *MemoryRecallTool {
	params := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"query": map[string]any{
				"type":        "string",
				"description": "Search query. Leave empty to list recent memories",
			},
			"limit": map[string]any{
				"type":        "integer",
				"description": "Maximum number of memories to return (default 5)",
			},
			"category": map[string]any{
				"type":        "string",
				"enum":        []string{"core", "daily", "conversation"},
				"description": "Optional category filter",
			},
		},
	}
	paramsJSON, _ := json.Marshal(params)
	return &MemoryRecallTool{parameters: paramsJSON, mem: m}
}

func (t *MemoryRecallTool) SetToolContext(tc ToolContext) { t.tc = tc }
func (t *MemoryRecallTool) SetSessionID(id string)        { t.sessionID = id }
func (t *MemoryRecallTool) Name() string                  { return "memory_recall" }
func (t *MemoryRecallTool) Description() string {
	return "Search and retrieve relevant memories from long-term storage (SQLite memories and file memory: MEMORY.md, daily notes, people profiles). Use this to recall previously stored information."
}
func (t *MemoryRecallTool) Parameters() json.RawMessage { return t.parameters }

type memoryRecallArgs struct {
	Query    string `json:"query"`
	Limit    int    `json:"limit"`
	Category string `json:"category"`
}

func (t *MemoryRecallTool) MakeApproval(args json.RawMessage) (*Approval, error) {
	return nil, nil
}

func (t *MemoryRecallTool) Execute(ctx context.Context, args json.RawMessage) (Result, error) {
	var a memoryRecallArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return ErrorResult("invalid arguments: " + err.Error()), nil
	}
	if t.mem == nil {
		return ErrorResult("memory is not configured"), nil
	}
	sessionID := t.tc.SessionID
	if sessionID == "" {
		sessionID = t.sessionID
	}
	limit := a.Limit
	if limit <= 0 {
		limit = 5
	}
	req := &memory.RecallRequest{
		Query:     a.Query,
		Limit:     limit,
		SessionID: sessionID,
		UserID:    t.tc.UserID,
	}
	if a.Category != "" {
		req.Category = memory.ParseCategory(a.Category)
	}
	entries, err := t.mem.Recall(ctx, req)
	if err != nil {
		return ErrorResult("failed to recall memories: " + err.Error()), nil
	}
	if len(entries) == 0 {
		return OkResult("No relevant memories found."), nil
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "Found %d relevant memories:\n\n", len(entries))
	for i, e := range entries {
		label := string(e.Category)
		if e.Category == memory.CategoryFile {
			fmt.Fprintf(&sb, "%d. [file] %s\n", i+1, e.Content)
			if e.Key != "" {
				fmt.Fprintf(&sb, "   path: %s\n", e.Key)
			}
			continue
		}
		fmt.Fprintf(&sb, "%d. [%s] (id: %s, key: %s) %s\n", i+1, label, e.ID, e.Key, e.Content)
	}
	return OkResult(sb.String()), nil
}
