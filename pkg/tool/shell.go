package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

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
		"Python runs on the official Pyodide CPython WebAssembly runtime in the browser. Prefer the micro-system shell commands and python first. Only use the `linux` command (LKL: a real Alpine Linux 3.25 VM with Linux 7.3.9, BusyBox, apk, network access and x86 binary support, lazy-loaded in v86 with hibernate snapshots) when the task genuinely requires Alpine/Linux tools, VM network access, or Linux binaries that the micro shell/python cannot handle; do not call it for ordinary file/text work. " +
		"Accepts cmdline, cmd, or command for the command line; timeout_ms, timeoutSeconds or timeout_seconds for the per-command timeout (default 120000ms, max 600000ms); a timeout names the limit in the error. The working directory starts at /workspace and persists per session."
}
func (t *ShellTool) Parameters() json.RawMessage { return t.parameters }

type shellArgs struct {
	Cmdline         string  `json:"cmdline"`
	Cmd             string  `json:"cmd"`
	Command         string  `json:"command"`
	TimeoutMs       int     `json:"timeout_ms"`
	TimeoutSeconds  float64 `json:"timeoutSeconds"`
	TimeoutSeconds2 float64 `json:"timeout_seconds"`
}

func (a shellArgs) cmdline() string {
	if strings.TrimSpace(a.Cmdline) != "" {
		return a.Cmdline
	}
	if strings.TrimSpace(a.Cmd) != "" {
		return a.Cmd
	}
	return a.Command
}

func (a shellArgs) timeoutMs() int {
	ms := a.TimeoutMs
	if ms <= 0 && a.TimeoutSeconds > 0 {
		ms = int(a.TimeoutSeconds * 1000)
	}
	if ms <= 0 && a.TimeoutSeconds2 > 0 {
		ms = int(a.TimeoutSeconds2 * 1000)
	}
	if ms <= 0 {
		ms = 120000
	}
	if ms > 600000 {
		ms = 600000
	}
	if ms < 100 {
		ms = 100
	}
	return ms
}

func (t *ShellTool) MakeApproval(args json.RawMessage) (*Approval, error) {
	var a shellArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return nil, err
	}
	return NewApproval("Agent wants to run a shell command in the micro OS", a.cmdline()), nil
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
		return ErrorResult("invalid arguments: " + err.Error() + " (expected JSON object with cmdline, cmd, or command)"), nil
	}
	cmdline := a.cmdline()
	if strings.TrimSpace(cmdline) == "" {
		return ErrorResult("shell: missing command argument; expected one of: cmdline, cmd, command"), nil
	}
	if t.fs == nil {
		return ErrorResult("filesystem is not configured"), nil
	}
	timeoutMs := a.timeoutMs()
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()
	out, code := t.state().Run(runCtx, cmdline)
	out = strings.TrimRight(out, "\n")
	if runCtx.Err() == context.DeadlineExceeded {
		msg := fmt.Sprintf("command timed out after %dms (timeout limit: timeout_ms / timeoutSeconds / timeout_seconds, max 600000)", timeoutMs)
		if out != "" {
			msg = out + "\n" + msg
		}
		return ErrorResult(msg), nil
	}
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
