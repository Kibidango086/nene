package tool

import (
	"context"
	"encoding/json"
	"path"
	"strings"

	"github.com/nene-agent/nene/pkg/vfs"
)

type WriteFileTool struct {
	parameters json.RawMessage
	fs         *vfs.FS
	workDir    string
}

func NewWriteFileTool(fs *vfs.FS, workDir string) *WriteFileTool {
	params := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "The path to the file to write (absolute or relative to /workspace)",
			},
			"content": map[string]any{
				"type":        "string",
				"description": "The content to write to the file",
			},
		},
		"required": []string{"path", "content"},
	}
	paramsJSON, _ := json.Marshal(params)
	return &WriteFileTool{parameters: paramsJSON, fs: fs, workDir: workDir}
}

func (t *WriteFileTool) Name() string { return "write_file" }
func (t *WriteFileTool) Description() string {
	return "Write content to a file in the OS virtual filesystem"
}
func (t *WriteFileTool) Parameters() json.RawMessage { return t.parameters }

type writeFileArgs struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

func (t *WriteFileTool) MakeApproval(args json.RawMessage) (*Approval, error) {
	var a writeFileArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return nil, err
	}
	preview := a.Content
	if len(preview) > 100 {
		preview = preview[:100] + "..."
	}
	return NewApproval("Agent wants to write to a file", "Write to "+a.Path+":\n"+preview), nil
}

func (t *WriteFileTool) Execute(ctx context.Context, args json.RawMessage) (Result, error) {
	var a writeFileArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return ErrorResult("invalid arguments: " + err.Error()), nil
	}
	if t.fs == nil {
		return ErrorResult("filesystem is not configured"), nil
	}
	p := a.Path
	if !strings.HasPrefix(p, "/") {
		p = path.Join(t.workDir, p)
	}
	if err := t.fs.WriteString(p, a.Content); err != nil {
		return ErrorResult("failed to write file: " + err.Error()), nil
	}
	return OkResult("File written successfully: " + p), nil
}
