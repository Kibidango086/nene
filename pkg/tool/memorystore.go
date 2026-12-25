package tool

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/nene-agent/nene/pkg/memory"
)

type MemoryStoreTool struct {
	parameters json.RawMessage
	mem        memory.Memory
	tc         ToolContext
	sessionID  string
}

func NewMemoryStoreTool(m memory.Memory) *MemoryStoreTool {
	params := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"content": map[string]any{
				"type":        "string",
				"description": "The information to store in long-term memory",
			},
			"key": map[string]any{
				"type":        "string",
				"description": "Optional unique key. Reusing a key updates the existing memory",
			},
			"category": map[string]any{
				"type":        "string",
				"enum":        []string{"core", "daily", "conversation"},
				"description": "core (permanent user facts), daily (temporary notes) or conversation (this chat only)",
			},
			"durability": map[string]any{
				"type":        "string",
				"enum":        []string{"permanent", "temporary"},
				"description": "permanent (default) or temporary (expires after ttl_days)",
			},
			"ttl_days": map[string]any{
				"type":        "integer",
				"description": "Days before a temporary memory expires (default 30)",
			},
			"importance": map[string]any{
				"type":        "integer",
				"description": "Importance 0-10; higher importance memories win duplicate merges",
			},
			"tags": map[string]any{
				"type":  "array",
				"items": map[string]any{"type": "string"},
			},
		},
		"required": []string{"content"},
	}
	paramsJSON, _ := json.Marshal(params)
	return &MemoryStoreTool{parameters: paramsJSON, mem: m}
}

func (t *MemoryStoreTool) SetToolContext(tc ToolContext) { t.tc = tc }
func (t *MemoryStoreTool) SetSessionID(id string)        { t.sessionID = id }
func (t *MemoryStoreTool) Name() string                  { return "memory_store" }
func (t *MemoryStoreTool) Description() string {
	return "Store information in long-term memory. Use this to remember important facts, user preferences, personal details, or anything worth remembering for future conversations. Reusing a key updates the existing memory."
}
func (t *MemoryStoreTool) Parameters() json.RawMessage { return t.parameters }

type memoryStoreArgs struct {
	Content    string   `json:"content"`
	Key        string   `json:"key"`
	Category   string   `json:"category"`
	Durability string   `json:"durability"`
	TTLDays    int      `json:"ttl_days"`
	Importance int      `json:"importance"`
	Tags       []string `json:"tags"`
}

func (t *MemoryStoreTool) MakeApproval(args json.RawMessage) (*Approval, error) {
	return nil, nil
}

func (t *MemoryStoreTool) Execute(ctx context.Context, args json.RawMessage) (Result, error) {
	var a memoryStoreArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return ErrorResult("invalid arguments: " + err.Error()), nil
	}
	if a.Content == "" {
		return ErrorResult("content is required"), nil
	}
	if t.mem == nil {
		return ErrorResult("memory is not configured"), nil
	}

	sessionID := t.tc.SessionID
	if sessionID == "" {
		sessionID = t.sessionID
	}
	userID := t.tc.UserID

	req := &memory.StoreRequest{
		Key:        a.Key,
		Content:    a.Content,
		Category:   memory.ParseCategory(a.Category),
		Durability: memory.ParseDurability(a.Durability),
		UserID:     userID,
		Source:     "tool",
		Tags:       a.Tags,
		Importance: a.Importance,
		TTLDays:    a.TTLDays,
	}
	if a.Key == "" {
		req.Key = ""
	}
	if req.Category == memory.CategoryConversation && sessionID != "" {
		req.SessionID = sessionID
	}

	entry, err := t.mem.Store(ctx, req)
	if err != nil {
		return ErrorResult("failed to store memory: " + err.Error()), nil
	}
	return OkResult(fmt.Sprintf("Stored memory: key=%s id=%s category=%s", entry.Key, entry.ID, entry.Category)), nil
}
