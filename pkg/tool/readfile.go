package tool

import (
	"context"
	"encoding/json"
	"path"
	"strings"

	"github.com/nene-agent/nene/pkg/vfs"
)

type ReadFileTool struct {
	parameters json.RawMessage
	fs         *vfs.FS
	workDir    string
}

func NewReadFileTool(fs *vfs.FS, workDir string) *ReadFileTool {
	params := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "The path to the file to read (absolute or relative to /workspace)",
			},
		},
		"required": []string{"path"},
	}
	paramsJSON, _ := json.Marshal(params)
	return &ReadFileTool{parameters: paramsJSON, fs: fs, workDir: workDir}
}

func (t *ReadFileTool) Name() string { return "read_file" }
func (t *ReadFileTool) Description() string {
	return "Read the contents of a file in the OS virtual filesystem"
}
func (t *ReadFileTool) Parameters() json.RawMessage { return t.parameters }

type readFileArgs struct {
	Path string `json:"path"`
}

func (t *ReadFileTool) MakeApproval(args json.RawMessage) (*Approval, error) {
	var a readFileArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return nil, err
	}
	return NewApproval("Agent wants to read a file", "Read: "+a.Path), nil
}

func (t *ReadFileTool) Execute(ctx context.Context, args json.RawMessage) (Result, error) {
	var a readFileArgs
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
	content, err := t.fs.ReadString(p)
	if err != nil {
		return ErrorResult("failed to read file: " + err.Error()), nil
	}
	return OkResult(content), nil
}
