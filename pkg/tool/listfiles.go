package tool

import (
	"context"
	"encoding/json"
	"path"
	"strings"

	"github.com/nene-agent/nene/pkg/vfs"
)

type ListFilesTool struct {
	parameters json.RawMessage
	fs         *vfs.FS
	workDir    string
}

func NewListFilesTool(fs *vfs.FS, workDir string) *ListFilesTool {
	params := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "The directory path to list files from (absolute or relative to /workspace)",
			},
			"pattern": map[string]any{
				"type":        "string",
				"description": "Optional glob pattern to filter files",
			},
		},
		"required": []string{"path"},
	}
	paramsJSON, _ := json.Marshal(params)
	return &ListFilesTool{parameters: paramsJSON, fs: fs, workDir: workDir}
}

func (t *ListFilesTool) Name() string { return "list_files" }
func (t *ListFilesTool) Description() string {
	return "List files in a directory of the OS virtual filesystem"
}
func (t *ListFilesTool) Parameters() json.RawMessage { return t.parameters }

type listFilesArgs struct {
	Path    string `json:"path"`
	Pattern string `json:"pattern,omitempty"`
}

func (t *ListFilesTool) MakeApproval(args json.RawMessage) (*Approval, error) {
	var a listFilesArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return nil, err
	}
	return NewApproval("Agent wants to list files", "List files in: "+a.Path), nil
}

func (t *ListFilesTool) Execute(ctx context.Context, args json.RawMessage) (Result, error) {
	var a listFilesArgs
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
	entries, err := t.fs.ReadDir(p)
	if err != nil {
		return ErrorResult("failed to read directory: " + err.Error()), nil
	}
	var files []string
	for _, entry := range entries {
		name := entry.Name
		if a.Pattern != "" {
			matched, err := path.Match(a.Pattern, name)
			if err != nil || !matched {
				continue
			}
		}
		if entry.IsDir {
			name += "/"
		}
		files = append(files, name)
	}
	return OkResult(strings.Join(files, "\n")), nil
}
