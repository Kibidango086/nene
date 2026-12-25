package tool

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/nene-agent/nene/pkg/memory"
)

// MemoryNoteTool writes human-editable file memory: daily notes, MEMORY.md
// and people profiles.
type MemoryNoteTool struct {
	parameters json.RawMessage
	files      memory.FileMemory
	tc         ToolContext
}

func NewMemoryNoteTool(files memory.FileMemory) *MemoryNoteTool {
	params := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"target": map[string]any{
				"type":        "string",
				"enum":        []string{"daily", "longterm", "person"},
				"description": "daily (today's note, default), longterm (MEMORY.md) or person (people/<name>.md)",
			},
			"content": map[string]any{
				"type":        "string",
				"description": "The note content to write",
			},
			"name": map[string]any{
				"type":        "string",
				"description": "Person name (required for target=person)",
			},
		},
		"required": []string{"content"},
	}
	paramsJSON, _ := json.Marshal(params)
	return &MemoryNoteTool{parameters: paramsJSON, files: files}
}

func (t *MemoryNoteTool) SetToolContext(tc ToolContext) { t.tc = tc }
func (t *MemoryNoteTool) Name() string                  { return "memory_note" }
func (t *MemoryNoteTool) Description() string {
	return "Write to file memory: append to today's daily note (memory/YYYY-MM-DD.md), append to MEMORY.md (curated long-term memory), or add a fact to a person's profile (people/<name>.md)."
}
func (t *MemoryNoteTool) Parameters() json.RawMessage { return t.parameters }

type memoryNoteArgs struct {
	Target  string `json:"target"`
	Content string `json:"content"`
	Name    string `json:"name"`
}

func (t *MemoryNoteTool) MakeApproval(args json.RawMessage) (*Approval, error) {
	return nil, nil
}

func (t *MemoryNoteTool) Execute(ctx context.Context, args json.RawMessage) (Result, error) {
	var a memoryNoteArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return ErrorResult("invalid arguments: " + err.Error()), nil
	}
	if t.files == nil {
		return ErrorResult("file memory is not configured"), nil
	}
	if a.Content == "" {
		return ErrorResult("content is required"), nil
	}
	target := a.Target
	if target == "" {
		target = "daily"
	}
	switch target {
	case "daily":
		if err := t.files.AppendDaily("", a.Content); err != nil {
			return ErrorResult("failed to append daily note: " + err.Error()), nil
		}
		return OkResult("Note appended to today's daily note."), nil
	case "longterm":
		if err := t.files.AppendLongTerm(a.Content); err != nil {
			return ErrorResult("failed to update MEMORY.md: " + err.Error()), nil
		}
		return OkResult("Note appended to MEMORY.md."), nil
	case "person":
		name := a.Name
		if name == "" {
			name = t.tc.Username
		}
		if name == "" {
			return ErrorResult("name is required for target=person"), nil
		}
		fields := map[string]string{}
		if t.tc.UserID != "" {
			fields["telegram_id"] = t.tc.UserID
		}
		if t.tc.Username != "" {
			fields["username"] = t.tc.Username
		}
		if err := t.files.AppendPerson(name, a.Content, fields); err != nil {
			return ErrorResult("failed to update person profile: " + err.Error()), nil
		}
		return OkResult(fmt.Sprintf("Person profile updated: %s", name)), nil
	default:
		return ErrorResult("target must be daily, longterm or person"), nil
	}
}
