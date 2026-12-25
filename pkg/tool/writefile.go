package tool

import (
	"context"
	"encoding/json"
	"fmt"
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
				"description": "The path to the file to write or edit (absolute or relative to /workspace). file_path is accepted as an alias.",
			},
			"content": map[string]any{
				"type":        "string",
				"description": "The full content to write to the file (file_text is accepted as an alias).",
			},
			"old_string": map[string]any{
				"type":        "string",
				"description": "Optional: exact text to replace inside an existing file. When set, new_string is required and content is ignored.",
			},
			"new_string": map[string]any{
				"type":        "string",
				"description": "Optional: replacement text for old_string.",
			},
			"replace_all": map[string]any{
				"type":        "boolean",
				"description": "Replace every occurrence of old_string (default false: old_string must be unique).",
			},
		},
	}
	paramsJSON, _ := json.Marshal(params)
	return &WriteFileTool{parameters: paramsJSON, fs: fs, workDir: workDir}
}

func (t *WriteFileTool) Name() string { return "write_file" }
func (t *WriteFileTool) Description() string {
	return "Write full content to a file, or edit an existing file with old_string/new_string. Returns a unified diff of the change (or an explicit error when old_string is absent, ambiguous, or leaves the file unchanged). Accepts path/file_path, content/file_text, old_string, new_string, replace_all."
}
func (t *WriteFileTool) Parameters() json.RawMessage { return t.parameters }

type writeFileArgs struct {
	Path       string `json:"path"`
	FilePath   string `json:"file_path"`
	Content    string `json:"content"`
	FileText   string `json:"file_text"`
	OldString  string `json:"old_string"`
	NewString  string `json:"new_string"`
	ReplaceAll bool   `json:"replace_all"`
	HasOld     bool   `json:"-"`
}

func parseWriteFileArgs(raw json.RawMessage) (writeFileArgs, error) {
	var a writeFileArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return a, err
	}
	var keys map[string]json.RawMessage
	_ = json.Unmarshal(raw, &keys)
	_, a.HasOld = keys["old_string"]
	return a, nil
}

func (a writeFileArgs) filePath() string {
	if strings.TrimSpace(a.Path) != "" {
		return a.Path
	}
	return a.FilePath
}

func (a writeFileArgs) content() string {
	if strings.TrimSpace(a.Content) != "" || a.FileText == "" {
		return a.Content
	}
	return a.FileText
}

func (t *WriteFileTool) MakeApproval(args json.RawMessage) (*Approval, error) {
	a, err := parseWriteFileArgs(args)
	if err != nil {
		return nil, err
	}
	preview := a.content()
	if a.HasOld {
		preview = "edit: " + a.OldString + " → " + a.NewString
	}
	if len(preview) > 100 {
		preview = preview[:100] + "..."
	}
	return NewApproval("Agent wants to write to a file", "Write to "+a.filePath()+":\n"+preview), nil
}

// closestLines finds the lines most similar to target for an old_string-not-found error.
func closestLines(content, target string) string {
	targetLines := strings.Split(strings.TrimRight(target, "\n"), "\n")
	if len(targetLines) == 0 {
		return ""
	}
	want := strings.TrimSpace(targetLines[0])
	if want == "" {
		return ""
	}
	lines := strings.Split(content, "\n")
	var hits []string
	for i, line := range lines {
		if strings.Contains(strings.TrimSpace(line), want) || strings.Contains(want, strings.TrimSpace(line)) && len(strings.TrimSpace(line)) > 4 {
			hits = append(hits, fmt.Sprintf("%d: %s", i+1, line))
			if len(hits) >= 5 {
				break
			}
		}
	}
	if len(hits) == 0 {
		for i, line := range lines {
			if strings.Contains(strings.ToLower(line), strings.ToLower(want[:min(len(want), 6)])) {
				hits = append(hits, fmt.Sprintf("%d: %s", i+1, line))
				if len(hits) >= 5 {
					break
				}
			}
		}
	}
	if len(hits) == 0 {
		return ""
	}
	return "\nClosest lines:\n" + strings.Join(hits, "\n") + "\n"
}

func (t *WriteFileTool) Execute(ctx context.Context, args json.RawMessage) (Result, error) {
	a, err := parseWriteFileArgs(args)
	if err != nil {
		return ErrorResult("invalid arguments: " + err.Error() + " (expected path or file_path, plus content/file_text or old_string/new_string)"), nil
	}
	if t.fs == nil {
		return ErrorResult("filesystem is not configured"), nil
	}
	rawPath := a.filePath()
	if strings.TrimSpace(rawPath) == "" {
		return ErrorResult("write_file: missing path; expected path or file_path"), nil
	}
	p := rawPath
	if !strings.HasPrefix(p, "/") {
		p = path.Join(t.workDir, p)
	}
	if a.HasOld {
		existing, err := t.fs.ReadString(p)
		if err != nil {
			return ErrorResult("write_file: cannot edit " + p + ": " + err.Error()), nil
		}
		occurrences := strings.Count(existing, a.OldString)
		if occurrences == 0 {
			return ErrorResult("write_file: old_string not found in " + p + "." + closestLines(existing, a.OldString)), nil
		}
		if occurrences > 1 && !a.ReplaceAll {
			return ErrorResult(fmt.Sprintf("write_file: old_string appears %d times in %s; include more surrounding text to make it unique, or set replace_all=true", occurrences, p)), nil
		}
		updated := existing
		if a.ReplaceAll {
			updated = strings.ReplaceAll(existing, a.OldString, a.NewString)
		} else {
			updated = strings.Replace(existing, a.OldString, a.NewString, 1)
		}
		if updated == existing {
			return ErrorResult("write_file: the edit leaves " + p + " exactly as it was, so nothing was changed"), nil
		}
		if err := t.fs.WriteString(p, updated); err != nil {
			return ErrorResult("failed to write file " + p + ": " + err.Error()), nil
		}
		diff := unifiedDiff(p, existing, updated)
		return OkResult(fmt.Sprintf("Edited %s (%d replacement(s)):\n%s", p, occurrences, diff)), nil
	}
	content := a.content()
	if strings.TrimSpace(content) == "" && strings.TrimSpace(a.Content) == "" && strings.TrimSpace(a.FileText) == "" {
		return ErrorResult("write_file: missing content; expected content or file_text (or use old_string/new_string to edit)"), nil
	}
	previous, priorErr := t.fs.ReadString(p)
	if priorErr == nil && previous == content {
		return OkResult("File unchanged (content identical): " + p), nil
	}
	if err := t.fs.WriteString(p, content); err != nil {
		return ErrorResult("write_file: failed to write " + p + ": " + err.Error()), nil
	}
	if priorErr == nil {
		diff := unifiedDiff(p, previous, content)
		return OkResult(fmt.Sprintf("File written successfully: %s\n%s", p, diff)), nil
	}
	return OkResult(fmt.Sprintf("File written successfully: %s (%d bytes)\n%s", p, len(content), unifiedDiff(p, "", content))), nil
}
