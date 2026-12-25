package tool

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/nene-agent/nene/pkg/memory"
)

type MemoryForgetTool struct {
	parameters json.RawMessage
	mem        memory.Memory
	tc         ToolContext
}

func NewMemoryForgetTool(m memory.Memory) *MemoryForgetTool {
	params := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id": map[string]any{
				"type":        "string",
				"description": "The id of the memory entry to archive",
			},
			"key": map[string]any{
				"type":        "string",
				"description": "The key of the memory entry to archive",
			},
			"query": map[string]any{
				"type":        "string",
				"description": "Description of the memory to archive; the best matching entry is archived",
			},
		},
	}
	paramsJSON, _ := json.Marshal(params)
	return &MemoryForgetTool{parameters: paramsJSON, mem: m}
}

func (t *MemoryForgetTool) SetToolContext(tc ToolContext) { t.tc = tc }
func (t *MemoryForgetTool) Name() string                  { return "memory_forget" }
func (t *MemoryForgetTool) Description() string {
	return "Archive (forget) a memory entry from long-term storage. Use id, key, or a query describing the memory. Archived memories can be restored from the memory archive."
}
func (t *MemoryForgetTool) Parameters() json.RawMessage { return t.parameters }

type memoryForgetArgs struct {
	ID    string `json:"id"`
	Key   string `json:"key"`
	Query string `json:"query"`
}

func (t *MemoryForgetTool) MakeApproval(args json.RawMessage) (*Approval, error) {
	return nil, nil
}

func (t *MemoryForgetTool) Execute(ctx context.Context, args json.RawMessage) (Result, error) {
	var a memoryForgetArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return ErrorResult("invalid arguments: " + err.Error()), nil
	}
	if t.mem == nil {
		return ErrorResult("memory is not configured"), nil
	}

	target := a.ID
	if target == "" {
		target = a.Key
	}
	if target != "" {
		entry, err := t.mem.Get(ctx, target)
		if err != nil {
			return ErrorResult("failed to look up memory: " + err.Error()), nil
		}
		if entry == nil {
			return OkResult("Memory was not found."), nil
		}
		if entry.UserID != "" && t.tc.UserID != "" && entry.UserID != t.tc.UserID {
			return OkResult("Memory was not found."), nil
		}
		ok, err := t.mem.Forget(ctx, entry.ID)
		if err != nil {
			return ErrorResult("failed to forget memory: " + err.Error()), nil
		}
		if !ok {
			return OkResult("Memory was not found."), nil
		}
		return OkResult(fmt.Sprintf("Memory '%s' has been archived.", entry.Key)), nil
	}

	if a.Query == "" {
		return ErrorResult("one of id, key or query is required"), nil
	}
	entries, err := t.mem.Recall(ctx, &memory.RecallRequest{
		Query:  a.Query,
		Limit:  3,
		UserID: t.tc.UserID,
	})
	if err != nil {
		return ErrorResult("failed to search memories: " + err.Error()), nil
	}
	if len(entries) == 0 || entries[0].Category == memory.CategoryFile || entries[0].Score < 0.25 {
		return OkResult("No matching memory was found to archive."), nil
	}
	top := entries[0]
	ok, err := t.mem.Forget(ctx, top.ID)
	if err != nil {
		return ErrorResult("failed to forget memory: " + err.Error()), nil
	}
	if !ok {
		return OkResult("Memory was not found."), nil
	}
	return OkResult(fmt.Sprintf("Archived memory (id: %s, key: %s): %s", top.ID, top.Key, top.Content)), nil
}
