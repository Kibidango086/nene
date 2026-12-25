package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/nene-agent/nene/pkg/shell"
	"github.com/nene-agent/nene/pkg/vfs"
)

// ShellTool runs commands in the micro OS virtual shell (VFS userland).
type ShellTool struct {
	parameters json.RawMessage
	fs         *vfs.FS
	mu         sync.Mutex
	states     map[string]*shell.Shell
	tc         ToolContext
}

func NewShellTool(fs *vfs.FS) *ShellTool {
	params := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"cmdline": map[string]any{
				"type":        "string",
				"description": "The command line to run in the micro OS shell",
			},
		},
		"required": []string{"cmdline"},
	}
	paramsJSON, _ := json.Marshal(params)
	return &ShellTool{
		parameters: paramsJSON,
		fs:         fs,
		states:     map[string]*shell.Shell{},
	}
}

func (t *ShellTool) SetToolContext(tc ToolContext) { t.tc = tc }
func (t *ShellTool) Name() string                  { return "shell" }
func (t *ShellTool) Description() string {
	return "Run a command in the micro OS virtual shell (Linux-like userland over the VFS). " +
		"Supports common commands: ls, cd, pwd, cat, head, tail, wc, grep, find, mkdir, touch, rm, cp, mv, " +
		"stat, du, tree, echo, printf, sort, uniq, cut, tr, sed, seq, env, export, uname, whoami, date, " +
		"uptime, df, ps, sleep, test, curl, wget, help, json, jq, awk, diff, tar, quota, python, python3; " +
		"plus pipes |, redirection > >> <, chaining ; && ||, $VAR, $(command) substitution, $((arithmetic)) expansion and globs. " +
		"Run `help --json` for a machine-readable capability manifest with flags and limits (max_file_bytes=67108864 on the user disk, max_system_file_bytes=8388608, max_user_disk_bytes=536870912, append via >>). " +
		"Python runs on the official Pyodide CPython WebAssembly runtime in the browser. Prefer the micro-system shell commands and python first. Only use the `linux` command (LKL Linux kernel library, lazy-loaded WebAssembly with hibernate snapshots) when the task genuinely requires Linux kernel behavior or wasm-native ELF programs that the micro shell/python cannot handle; do not call it for ordinary file/text work. " +
		"The working directory starts at /workspace and persists per session."
}
func (t *ShellTool) Parameters() json.RawMessage { return t.parameters }

type shellArgs struct {
	Cmdline string `json:"cmdline"`
}

func (t *ShellTool) MakeApproval(args json.RawMessage) (*Approval, error) {
	var a shellArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return nil, err
	}
	return NewApproval("Agent wants to run a shell command in the micro OS", a.Cmdline), nil
}

func (t *ShellTool) state() *shell.Shell {
	key := t.tc.SessionID
	if key == "" {
		key = "default"
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	sh := t.states[key]
	if sh == nil {
		sh = shell.New(t.fs)
		t.states[key] = sh
	}
	return sh
}

func (t *ShellTool) Execute(ctx context.Context, args json.RawMessage) (Result, error) {
	var a shellArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return ErrorResult("invalid arguments: " + err.Error()), nil
	}
	if strings.TrimSpace(a.Cmdline) == "" {
		return ErrorResult("cmdline is required"), nil
	}
	if t.fs == nil {
		return ErrorResult("filesystem is not configured"), nil
	}
	out, code := t.state().Run(ctx, a.Cmdline)
	out = strings.TrimRight(out, "\n")
	if code != 0 {
		if out == "" {
			out = fmt.Sprintf("command exited with status %d", code)
		} else {
			out += fmt.Sprintf("\n[exit status %d]", code)
		}
		return ErrorResult(out), nil
	}
	return OkResult(out), nil
}
