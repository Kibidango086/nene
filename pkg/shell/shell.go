// Package shell is a small POSIX-like userland for the Nene micro OS VFS.
// It provides common commands (ls, cat, grep, find, sed, curl, ...) with
// pipes, redirections, &&/||/; chaining and environment variables.
package shell

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nene-agent/nene/pkg/netbridge"
	"github.com/nene-agent/nene/pkg/vfs"
)

type Shell struct {
	mu      sync.Mutex
	fs      *vfs.FS
	cwd     string
	env     map[string]string
	started time.Time
}

func New(fs *vfs.FS) *Shell {
	_ = fs.MkdirAll("/workspace")
	now := time.Now()
	return &Shell{
		fs:      fs,
		cwd:     "/workspace",
		started: now,
		env: map[string]string{
			"HOME":     "/home",
			"PWD":      "/workspace",
			"USER":     "owner",
			"LOGNAME":  "owner",
			"PATH":     "/bin:/usr/bin",
			"HOSTNAME": "nene",
			"SHELL":    "/bin/sh",
			"TERM":     "xterm-256color",
		},
	}
}

type tokenKind int

const (
	tokWord tokenKind = iota
	tokPipe
	tokSemi
	tokAnd
	tokOr
	tokOut
	tokAppend
	tokIn
	tokDup
)

type token struct {
	kind tokenKind
	val  string
}

func (s *Shell) expandVars(raw string) string {
	var b strings.Builder
	for i := 0; i < len(raw); i++ {
		if raw[i] == 1 && i+1 < len(raw) {
			b.WriteByte(raw[i+1])
			i++
			continue
		}
		if raw[i] != '$' {
			b.WriteByte(raw[i])
			continue
		}
		if i+1 >= len(raw) {
			b.WriteByte('$')
			continue
		}
		next := raw[i+1]
		if next == '?' {
			b.WriteString(s.env["?"])
			i++
			continue
		}
		if next == '{' {
			end := strings.IndexByte(raw[i+2:], '}')
			if end >= 0 {
				name := raw[i+2 : i+2+end]
				b.WriteString(s.env[name])
				i += end + 2
				continue
			}
		}
		j := i + 1
		for j < len(raw) && (raw[j] == '_' || raw[j] >= 'a' && raw[j] <= 'z' || raw[j] >= 'A' && raw[j] <= 'Z' || raw[j] >= '0' && raw[j] <= '9') {
			j++
		}
		if j == i+1 {
			b.WriteByte('$')
			continue
		}
		b.WriteString(s.env[raw[i+1:j]])
		i = j - 1
	}
	return b.String()
}

func (s *Shell) lex(line string) []token {
	var out []token
	var word strings.Builder
	hasWord := false
	quote := byte(0)
	flush := func() {
		if hasWord {
			out = append(out, token{tokWord, word.String()})
			word.Reset()
			hasWord = false
		}
	}
	for i := 0; i < len(line); i++ {
		c := line[i]
		if quote == 0 && !hasWord && word.Len() == 0 && c >= '0' && c <= '9' {
			j := i
			for j < len(line) && line[j] >= '0' && line[j] <= '9' {
				j++
			}
			if j < len(line) && (line[j] == '>' || line[j] == '<') {
				fd := line[i:j]
				if line[j] == '>' && j+1 < len(line) && line[j+1] == '&' {
					k := j + 2
					for k < len(line) && line[k] >= '0' && line[k] <= '9' {
						k++
					}
					if k > j+2 {
						out = append(out, token{tokDup, fd + ">&" + line[j+2:k]})
						i = k - 1
						continue
					}
				}
				if line[j] == '>' {
					if j+1 < len(line) && line[j+1] == '>' {
						out = append(out, token{tokAppend, fd})
						i = j + 1
					} else {
						out = append(out, token{tokOut, fd})
						i = j
					}
				} else {
					out = append(out, token{tokIn, fd})
					i = j
				}
				continue
			}
		}
		if quote != 0 {
			if c == quote {
				quote = 0
				continue
			}
			if c == '\\' && quote == '"' && i+1 < len(line) {
				i++
				word.WriteByte(line[i])
				hasWord = true
				continue
			}
			if quote == '\'' && c == '$' {
				word.WriteString("\x01$")
			} else {
				word.WriteByte(c)
			}
			hasWord = true
			continue
		}
		switch c {
		case ' ', '\t':
			flush()
		case '\n', ';':
			flush()
			out = append(out, token{tokSemi, ";"})
		case '\'':
			quote = '\''
			hasWord = true
		case '"':
			quote = '"'
			hasWord = true
		case '\\':
			if i+1 < len(line) {
				i++
				if line[i] == '$' {
					word.WriteString("\x01$")
				} else {
					word.WriteByte(line[i])
				}
				hasWord = true
			}
		case '|':
			flush()
			if i+1 < len(line) && line[i+1] == '|' {
				out = append(out, token{tokOr, "||"})
				i++
			} else {
				out = append(out, token{tokPipe, "|"})
			}
		case '&':
			if i+1 < len(line) && line[i+1] == '&' {
				flush()
				out = append(out, token{tokAnd, "&&"})
				i++
			} else {
				word.WriteByte(c)
				hasWord = true
			}
		case '>':
			flush()
			if i+1 < len(line) && line[i+1] == '&' {
				k := i + 2
				for k < len(line) && line[k] >= '0' && line[k] <= '9' {
					k++
				}
				if k > i+2 {
					out = append(out, token{tokDup, "1>&" + line[i+2:k]})
					i = k - 1
					continue
				}
			}
			if i+1 < len(line) && line[i+1] == '>' {
				out = append(out, token{tokAppend, "1"})
				i++
			} else {
				out = append(out, token{tokOut, "1"})
			}
		case '<':
			flush()
			out = append(out, token{tokIn, "0"})
		case '$':
			word.WriteByte(c)
			hasWord = true
		default:
			word.WriteByte(c)
			hasWord = true
		}
	}
	flush()
	return out
}

type redirect struct {
	kind string // out, append, in, dup
	fd   int
	dup  int
	path string
}

type simpleCmd struct {
	args      []string
	redirects []redirect
}

type pipeline struct {
	cmds []simpleCmd
}

type listItem struct {
	connector string
	pipe      pipeline
}

func (s *Shell) parse(tokens []token) []listItem {
	var items []listItem
	connector := ";"
	i := 0
	for i < len(tokens) {
		var p pipeline
		var cmd simpleCmd
		for i < len(tokens) {
			t := tokens[i]
			if t.kind == tokSemi || t.kind == tokAnd || t.kind == tokOr {
				break
			}
			switch t.kind {
			case tokWord:
				cmd.args = append(cmd.args, t.val)
				i++
			case tokPipe:
				p.cmds = append(p.cmds, cmd)
				cmd = simpleCmd{}
				i++
			case tokDup:
				fd, dup := 1, 1
				if parts := strings.SplitN(t.val, ">&", 2); len(parts) == 2 {
					fd, _ = strconv.Atoi(parts[0])
					dup, _ = strconv.Atoi(parts[1])
				}
				cmd.redirects = append(cmd.redirects, redirect{kind: "dup", fd: fd, dup: dup})
				i++
			case tokOut, tokAppend, tokIn:
				kind := "out"
				fd := 1
				if t.kind == tokAppend {
					kind = "append"
				} else if t.kind == tokIn {
					kind = "in"
					fd = 0
				}
				if n, err := strconv.Atoi(t.val); err == nil {
					fd = n
				}
				i++
				if i < len(tokens) && tokens[i].kind == tokWord {
					cmd.redirects = append(cmd.redirects, redirect{kind: kind, fd: fd, path: tokens[i].val})
					i++
				}
			default:
				i++
			}
		}
		if len(cmd.args) > 0 || len(cmd.redirects) > 0 {
			p.cmds = append(p.cmds, cmd)
		}
		if len(p.cmds) > 0 {
			items = append(items, listItem{connector: connector, pipe: p})
		}
		if i < len(tokens) {
			connector = tokens[i].val
			i++
		}
	}
	return items
}

func (s *Shell) resolve(p string) string {
	if p == "" {
		return s.cwd
	}
	if strings.HasPrefix(p, "/") {
		return path.Clean(p)
	}
	return path.Clean(path.Join(s.cwd, p))
}

func (s *Shell) glob(arg string) []string {
	if !strings.ContainsAny(arg, "*?") {
		return []string{arg}
	}
	dir := "."
	pattern := arg
	if idx := strings.LastIndex(arg, "/"); idx >= 0 {
		dir = arg[:idx]
		if dir == "" {
			dir = "/"
		}
		pattern = arg[idx+1:]
	}
	entries, err := s.fs.ReadDir(s.resolve(dir))
	if err != nil {
		return []string{arg}
	}
	var out []string
	for _, e := range entries {
		if ok, _ := path.Match(pattern, e.Name); ok {
			if dir == "." {
				out = append(out, e.Name)
			} else if dir == "/" {
				out = append(out, "/"+e.Name)
			} else {
				out = append(out, dir+"/"+e.Name)
			}
		}
	}
	if len(out) == 0 {
		return []string{arg}
	}
	sort.Strings(out)
	return out
}

// Run executes a command line in the shell.
func (s *Shell) Run(ctx context.Context, line string) (string, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runLocked(ctx, line)
}

func (s *Shell) runLocked(ctx context.Context, line string) (string, int) {
	line = s.expandSubstitutions(ctx, line)
	items := s.parse(s.lex(line))
	var output strings.Builder
	last := 0
	for _, item := range items {
		if item.connector == "&&" && last != 0 {
			continue
		}
		if item.connector == "||" && last == 0 {
			continue
		}
		out, code := s.runPipeline(ctx, item.pipe)
		output.WriteString(out)
		last = code
		s.env["?"] = strconv.Itoa(code)
	}
	return output.String(), last
}

func (s *Shell) runPipeline(ctx context.Context, p pipeline) (string, int) {
	var stdin string
	var stderr strings.Builder
	code := 0
	for _, cmd := range p.cmds {
		args := make([]string, 0, len(cmd.args))
		for _, raw := range cmd.args {
			a := s.expandVars(raw)
			for _, g := range s.glob(a) {
				args = append(args, g)
			}
		}
		for _, r := range cmd.redirects {
			if r.kind == "in" && r.fd == 0 {
				data, err := s.fs.ReadString(s.resolve(r.path))
				if err != nil {
					return stderr.String() + "shell: " + r.path + ": " + err.Error() + "\n", 1
				}
				stdin = data
			}
		}
		out, errOut, c := s.exec(ctx, args, stdin)
		code = c

		// Resolve redirections in order so 2>&1 works both with and without a
		// file redirect and never leaks the fd target as an argument/file.
		outTarget, errTarget := "stdout", "stderr"
		outFile, errFile := "", ""
		outAppend, errAppend := false, false
		for _, r := range cmd.redirects {
			switch r.kind {
			case "out", "append":
				if r.fd == 2 {
					errTarget = "file"
					errFile = r.path
					errAppend = r.kind == "append"
				} else {
					outTarget = "file"
					outFile = r.path
					outAppend = r.kind == "append"
				}
			case "dup":
				if r.fd == 1 && r.dup == 2 {
					outTarget, outFile, outAppend = errTarget, errFile, errAppend
				} else if r.fd == 2 && r.dup == 1 {
					errTarget, errFile, errAppend = outTarget, outFile, outAppend
				}
			}
		}
		writeFile := func(path string, appendMode bool, content string) error {
			full := s.resolve(path)
			if appendMode {
				return s.fs.AppendString(full, content)
			}
			return s.fs.WriteString(full, content)
		}
		// If stdout and stderr land in the same file, write once to preserve
		// truncate/append semantics.
		if outTarget == "file" && errTarget == "file" && s.resolve(outFile) == s.resolve(errFile) {
			if err := writeFile(outFile, outAppend && errAppend, out+errOut); err != nil {
				stderr.WriteString("shell: " + outFile + ": " + err.Error() + "\n")
				code = 1
			}
			out, errOut = "", ""
		} else {
			if errTarget == "stdout" {
				out += errOut
				errOut = ""
			}
			if outTarget == "file" {
				if err := writeFile(outFile, outAppend, out); err != nil {
					stderr.WriteString("shell: " + outFile + ": " + err.Error() + "\n")
					code = 1
				}
				out = ""
			} else if outTarget == "stderr" {
				stderr.WriteString(out)
				out = ""
			}
			if errTarget == "file" {
				if err := writeFile(errFile, errAppend, errOut); err != nil {
					stderr.WriteString("shell: " + errFile + ": " + err.Error() + "\n")
					code = 1
				}
				errOut = ""
			} else if errTarget == "stderr" {
				stderr.WriteString(errOut)
				errOut = ""
			}
		}
		stdin = out
	}
	return stderr.String() + stdin, code
}

func (s *Shell) exec(ctx context.Context, args []string, stdin string) (string, string, int) {
	if len(args) == 0 {
		return "", "", 0
	}
	name := args[0]
	rest := args[1:]
	builtins := map[string]func(context.Context, []string, string) (string, string, int){
		"ls": s.cmdLs, "dir": s.cmdLs, "cat": s.cmdCat, "head": s.cmdHead, "tail": s.cmdTail,
		"wc": s.cmdWc, "grep": s.cmdGrep, "find": s.cmdFind, "mkdir": s.cmdMkdir, "touch": s.cmdTouch,
		"rm": s.cmdRm, "cp": s.cmdCp, "mv": s.cmdMv, "stat": s.cmdStat, "du": s.cmdDu, "tree": s.cmdTree,
		"echo": s.cmdEcho, "printf": s.cmdPrintf, "basename": s.cmdBasename, "dirname": s.cmdDirname,
		"realpath": s.cmdRealpath, "pwd": s.cmdPwd, "cd": s.cmdCd, "env": s.cmdEnv, "printenv": s.cmdPrintenv,
		"export": s.cmdExport, "unset": s.cmdUnset, "which": s.cmdWhich, "uname": s.cmdUname,
		"whoami": s.cmdWhoami, "id": s.cmdId, "hostname": s.cmdHostname, "date": s.cmdDate,
		"uptime": s.cmdUptime, "df": s.cmdDf, "ps": s.cmdPs, "sleep": s.cmdSleep, "true": func(context.Context, []string, string) (string, string, int) { return "", "", 0 },
		"false": func(context.Context, []string, string) (string, string, int) { return "", "", 1 },
		"clear": func(context.Context, []string, string) (string, string, int) { return "", "", 0 },
		"sort":  s.cmdSort, "uniq": s.cmdUniq, "cut": s.cmdCut, "tr": s.cmdTr, "sed": s.cmdSed,
		"seq": s.cmdSeq, "rev": s.cmdRev, "tee": s.cmdTee, "test": s.cmdTest, "[": s.cmdTest,
		"help": s.cmdHelp, "man": s.cmdHelp, "curl": s.cmdCurl, "wget": s.cmdWget, "chmod": func(context.Context, []string, string) (string, string, int) { return "", "", 0 },
		"json": s.cmdJSON, "jq": s.cmdJQ, "awk": s.cmdAwk, "diff": s.cmdDiff, "tar": s.cmdTar, "quota": s.cmdQuota,
		"python": s.cmdPython, "python3": s.cmdPython, "linux": s.cmdLinux,
	}
	if fn, ok := builtins[name]; ok {
		return fn(ctx, rest, stdin)
	}
	return "", "shell: command not found: " + name + "\n", 127
}

func (s *Shell) cmdLs(_ context.Context, args []string, _ string) (string, string, int) {
	long, all := false, false
	var paths []string
	for _, a := range args {
		switch a {
		case "-l":
			long = true
		case "-a":
			all = true
		case "-la", "-al":
			long, all = true, true
		default:
			if strings.HasPrefix(a, "-") {
				continue
			}
			paths = append(paths, a)
		}
	}
	if len(paths) == 0 {
		paths = []string{"."}
	}
	var sb strings.Builder
	code := 0
	for pi, p := range paths {
		if len(paths) > 1 {
			if pi > 0 {
				sb.WriteString("\n")
			}
			sb.WriteString(p + ":\n")
		}
		full := s.resolve(p)
		if data, err := s.fs.ReadFile(full); err == nil {
			if long {
				fmt.Fprintf(&sb, "- %8d %s\n", len(data), path.Base(full))
			} else {
				sb.WriteString(path.Base(full) + "\n")
			}
			continue
		}
		entries, err := s.fs.ReadDir(full)
		if err != nil {
			fmt.Fprintf(&sb, "ls: cannot access '%s': %v\n", p, err)
			code = 1
			continue
		}
		for _, e := range entries {
			if !all && strings.HasPrefix(e.Name, ".") {
				continue
			}
			if long {
				typ := "-"
				if e.IsDir {
					typ = "d"
				}
				fmt.Fprintf(&sb, "%s %8d %s\n", typ, e.Size, e.Name)
			} else {
				name := e.Name
				if e.IsDir {
					name += "/"
				}
				sb.WriteString(name + "\n")
			}
		}
	}
	return sb.String(), "", code
}

func (s *Shell) readInputs(files []string, stdin string) (string, string, int) {
	if len(files) == 0 || (len(files) == 1 && files[0] == "-") {
		return stdin, "", 0
	}
	var sb strings.Builder
	for _, f := range files {
		data, err := s.fs.ReadString(s.resolve(f))
		if err != nil {
			return "", "shell: " + f + ": " + err.Error() + "\n", 1
		}
		sb.WriteString(data)
	}
	return sb.String(), "", 0
}

func (s *Shell) cmdCat(_ context.Context, args []string, stdin string) (string, string, int) {
	number := false
	var files []string
	for _, a := range args {
		if a == "-n" {
			number = true
		} else {
			files = append(files, a)
		}
	}
	data, errOut, code := s.readInputs(files, stdin)
	if code != 0 {
		return "", errOut, code
	}
	if !number {
		return data, "", 0
	}
	lines := strings.Split(strings.TrimSuffix(data, "\n"), "\n")
	var sb strings.Builder
	for i, l := range lines {
		fmt.Fprintf(&sb, "%6d  %s\n", i+1, l)
	}
	return sb.String(), "", 0
}

func (s *Shell) headTail(args []string, stdin string, tail bool) (string, string, int) {
	n := 10
	bytesMode := false
	var files []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "-n" && i+1 < len(args) {
			i++
			v, err := strconv.Atoi(args[i])
			if err != nil {
				return "", "head/tail: invalid number: " + args[i] + "\n", 1
			}
			n = v
		} else if strings.HasPrefix(a, "-n") && len(a) > 2 {
			v, err := strconv.Atoi(a[2:])
			if err != nil {
				return "", "head/tail: invalid number: " + a[2:] + "\n", 1
			}
			n = v
		} else if a == "-c" && i+1 < len(args) {
			i++
			v, err := strconv.Atoi(args[i])
			if err != nil {
				return "", "head/tail: invalid number: " + args[i] + "\n", 1
			}
			n, bytesMode = v, true
		} else if strings.HasPrefix(a, "-c") && len(a) > 2 {
			v, err := strconv.Atoi(a[2:])
			if err != nil {
				return "", "head/tail: invalid number: " + a[2:] + "\n", 1
			}
			n, bytesMode = v, true
		} else if strings.HasPrefix(a, "--bytes=") {
			v, err := strconv.Atoi(strings.TrimPrefix(a, "--bytes="))
			if err != nil {
				return "", "head/tail: invalid number\n", 1
			}
			n, bytesMode = v, true
		} else if strings.HasPrefix(a, "-") && len(a) > 1 {
			if v, err := strconv.Atoi(a[1:]); err == nil {
				n = v
			}
		} else {
			files = append(files, a)
		}
	}
	data, errOut, code := s.readInputs(files, stdin)
	if code != 0 {
		return "", errOut, code
	}
	if bytesMode {
		if n < 0 {
			return "", "head/tail: negative byte count\n", 1
		}
		if n > len(data) {
			n = len(data)
		}
		if tail {
			return data[len(data)-n:], "", 0
		}
		return data[:n], "", 0
	}
	if data == "" {
		return "", "", 0
	}
	lines := strings.Split(strings.TrimSuffix(data, "\n"), "\n")
	if n < 0 {
		n = 0
	}
	if tail {
		if n < len(lines) {
			lines = lines[len(lines)-n:]
		}
	} else if n < len(lines) {
		lines = lines[:n]
	}
	return strings.Join(lines, "\n") + "\n", "", 0
}

func (s *Shell) cmdHead(_ context.Context, args []string, stdin string) (string, string, int) {
	return s.headTail(args, stdin, false)
}

func (s *Shell) cmdTail(_ context.Context, args []string, stdin string) (string, string, int) {
	return s.headTail(args, stdin, true)
}

func (s *Shell) cmdWc(_ context.Context, args []string, stdin string) (string, string, int) {
	var files []string
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			files = append(files, a)
		}
	}
	if len(files) == 0 {
		lines := strings.Count(stdin, "\n")
		if stdin != "" && !strings.HasSuffix(stdin, "\n") {
			lines++
		}
		return fmt.Sprintf("%d %d %d\n", lines, len(strings.Fields(stdin)), len(stdin)), "", 0
	}
	var sb strings.Builder
	for _, f := range files {
		data, err := s.fs.ReadString(s.resolve(f))
		if err != nil {
			return "", "wc: " + f + ": " + err.Error() + "\n", 1
		}
		lines := strings.Count(data, "\n")
		if data != "" && !strings.HasSuffix(data, "\n") {
			lines++
		}
		fmt.Fprintf(&sb, "%d %d %d %s\n", lines, len(strings.Fields(data)), len(data), f)
	}
	return sb.String(), "", 0
}

func (s *Shell) walkFiles(root string) ([]string, error) {
	full := s.resolve(root)
	if data, err := s.fs.ReadFile(full); err == nil {
		_ = data
		return []string{full}, nil
	}
	if _, err := s.fs.ReadDir(full); err != nil {
		return nil, err
	}
	var out []string
	var walk func(dir string) error
	walk = func(dir string) error {
		entries, err := s.fs.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if e.IsDir {
				if err := walk(e.Path); err != nil {
					return err
				}
			} else {
				out = append(out, e.Path)
			}
		}
		return nil
	}
	if err := walk(full); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Shell) cmdGrep(_ context.Context, args []string, stdin string) (string, string, int) {
	ignoreCase, number, invert, recursive, filesOnly, countOnly, quiet, fixed := false, false, false, false, false, false, false, false
	var rest []string
	for _, a := range args {
		if strings.HasPrefix(a, "--") {
			switch a {
			case "--ignore-case":
				ignoreCase = true
			case "--line-number":
				number = true
			case "--invert-match":
				invert = true
			case "--recursive":
				recursive = true
			case "--files-with-matches":
				filesOnly = true
			case "--count":
				countOnly = true
			case "--quiet", "--silent":
				quiet = true
			case "--fixed-strings":
				fixed = true
			}
			continue
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			for _, ch := range a[1:] {
				switch ch {
				case 'i':
					ignoreCase = true
				case 'n':
					number = true
				case 'v':
					invert = true
				case 'r', 'R':
					recursive = true
				case 'l':
					filesOnly = true
				case 'c':
					countOnly = true
				case 'q':
					quiet = true
				case 'F':
					fixed = true
				case 'E', 'e', 'H', 'h', 's':
					// accepted; -E is the default regexp dialect
				}
			}
		} else {
			rest = append(rest, a)
		}
	}
	if len(rest) == 0 {
		return "", "usage: grep [OPTION]... PATTERN [FILE]...\n", 2
	}
	pattern := rest[0]
	if fixed {
		pattern = regexp.QuoteMeta(pattern)
	}
	if ignoreCase {
		pattern = "(?i)" + pattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return "", "grep: " + err.Error() + "\n", 2
	}
	files := rest[1:]
	var targets []string
	var errBuf strings.Builder
	code := 0
	if recursive {
		roots := files
		if len(roots) == 0 {
			roots = []string{"."}
		}
		for _, root := range roots {
			list, err := s.walkFiles(root)
			if err != nil {
				errBuf.WriteString("grep: " + root + ": " + err.Error() + "\n")
				code = 2
				continue
			}
			targets = append(targets, list...)
		}
	} else if len(files) == 0 {
		targets = []string{""}
	} else {
		for _, f := range files {
			if f == "-" {
				targets = append(targets, "")
			} else {
				targets = append(targets, s.resolve(f))
			}
		}
	}
	var sb strings.Builder
	matchedAny := false
	multiple := len(targets) > 1
	for _, f := range targets {
		var data string
		display := f
		if f == "" {
			data = stdin
			display = "(standard input)"
		} else {
			d, err := s.fs.ReadString(f)
			if err != nil {
				errBuf.WriteString("grep: " + f + ": " + err.Error() + "\n")
				code = 2
				continue
			}
			data = d
		}
		lines := strings.Split(strings.TrimSuffix(data, "\n"), "\n")
		fileMatched := false
		count := 0
		for i, line := range lines {
			if data == "" && len(lines) == 1 && line == "" {
				continue
			}
			ok := re.MatchString(line)
			if invert {
				ok = !ok
			}
			if !ok {
				continue
			}
			fileMatched = true
			matchedAny = true
			count++
			if quiet {
				return "", errBuf.String(), 0
			}
			if countOnly || filesOnly {
				continue
			}
			prefix := ""
			if multiple && f != "" {
				prefix = display + ":"
			}
			if number {
				fmt.Fprintf(&sb, "%s%d:%s\n", prefix, i+1, line)
			} else {
				fmt.Fprintf(&sb, "%s%s\n", prefix, line)
			}
		}
		if filesOnly && fileMatched {
			sb.WriteString(display + "\n")
		} else if countOnly {
			if multiple && f != "" {
				fmt.Fprintf(&sb, "%s:%d\n", display, count)
			} else {
				fmt.Fprintf(&sb, "%d\n", count)
			}
		}
	}
	if code != 0 {
		return "", errBuf.String(), code
	}
	if !matchedAny {
		return sb.String(), errBuf.String(), 1
	}
	return sb.String(), errBuf.String(), 0
}

func (s *Shell) cmdFind(_ context.Context, args []string, _ string) (string, string, int) {
	root := "."
	namePat := ""
	typeFilter := ""
	maxDepth := -1
	i := 0
	if i < len(args) && !strings.HasPrefix(args[i], "-") {
		root = args[i]
		i++
	}
	for i < len(args) {
		switch args[i] {
		case "-name", "-iname":
			if i+1 < len(args) {
				namePat = args[i+1]
				i += 2
			} else {
				return "", "find: missing argument to " + args[i] + "\n", 2
			}
		case "-type":
			if i+1 < len(args) {
				typeFilter = args[i+1]
				i += 2
			} else {
				return "", "find: missing argument to -type\n", 2
			}
		case "-maxdepth":
			if i+1 < len(args) {
				n, err := strconv.Atoi(args[i+1])
				if err != nil {
					return "", "find: invalid maxdepth\n", 2
				}
				maxDepth = n
				i += 2
			} else {
				return "", "find: missing argument to -maxdepth\n", 2
			}
		default:
			i++
		}
	}
	base := s.resolve(root)
	if !s.fs.Exists(base) {
		return "", "find: '" + root + "': No such file or directory\n", 1
	}
	var out []string
	var errBuf strings.Builder
	matchName := func(name string) bool {
		if namePat == "" {
			return true
		}
		ok, err := path.Match(namePat, name)
		if err != nil {
			return false
		}
		return ok
	}
	matchType := func(isDir bool) bool {
		switch typeFilter {
		case "":
			return true
		case "f":
			return !isDir
		case "d":
			return isDir
		}
		return true
	}
	var walk func(dir string, depth int, display string) error
	walk = func(dir string, depth int, display string) error {
		entries, err := s.fs.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			childDisplay := path.Join(display, e.Name)
			if matchType(e.IsDir) && matchName(e.Name) {
				out = append(out, e.Path)
			}
			if e.IsDir && (maxDepth < 0 || depth < maxDepth) {
				if err := walk(e.Path, depth+1, childDisplay); err != nil {
					errBuf.WriteString("find: " + e.Path + ": " + err.Error() + "\n")
				}
			}
		}
		return nil
	}
	// root itself
	if base != "/" && matchType(false) && false {
		_ = base
	}
	if err := walk(base, 1, root); err != nil {
		return "", "find: " + root + ": " + err.Error() + "\n", 1
	}
	sort.Strings(out)
	if errBuf.Len() > 0 {
		return strings.Join(out, "\n") + "\n", errBuf.String(), 1
	}
	if len(out) == 0 {
		return "", "", 0
	}
	return strings.Join(out, "\n") + "\n", "", 0
}

func (s *Shell) cmdMkdir(_ context.Context, args []string, _ string) (string, string, int) {
	parents := false
	var paths []string
	for _, a := range args {
		if a == "-p" {
			parents = true
		} else {
			paths = append(paths, a)
		}
	}
	for _, p := range paths {
		full := s.resolve(p)
		if err := s.fs.MkdirAll(full); err != nil {
			return "", "mkdir: " + p + ": " + err.Error() + "\n", 1
		}
		_ = parents
	}
	return "", "", 0
}

func (s *Shell) cmdTouch(_ context.Context, args []string, _ string) (string, string, int) {
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			continue
		}
		full := s.resolve(a)
		if !s.fs.Exists(full) {
			if err := s.fs.WriteString(full, ""); err != nil {
				return "", "touch: " + a + ": " + err.Error() + "\n", 1
			}
		}
	}
	return "", "", 0
}

func (s *Shell) cmdRm(_ context.Context, args []string, _ string) (string, string, int) {
	recursive, force := false, false
	var paths []string
	for _, a := range args {
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			for _, ch := range a[1:] {
				if ch == 'r' || ch == 'R' {
					recursive = true
				}
				if ch == 'f' {
					force = true
				}
			}
		} else {
			paths = append(paths, a)
		}
	}
	for _, p := range paths {
		full := s.resolve(p)
		if !s.fs.Exists(full) {
			if force {
				continue
			}
			return "", "rm: cannot remove '" + p + "': No such file or directory\n", 1
		}
		if entries, err := s.fs.ReadDir(full); err == nil && len(entries) >= 0 {
			if _, err2 := s.fs.ReadFile(full); err2 != nil {
				if !recursive {
					return "", "rm: cannot remove '" + p + "': Is a directory\n", 1
				}
			}
		}
		if err := s.fs.Delete(full); err != nil {
			return "", "rm: cannot remove '" + p + "': " + err.Error() + "\n", 1
		}
	}
	return "", "", 0
}

func (s *Shell) cmdCp(_ context.Context, args []string, _ string) (string, string, int) {
	recursive := false
	var rest []string
	for _, a := range args {
		if a == "-r" || a == "-R" {
			recursive = true
		} else if !strings.HasPrefix(a, "-") {
			rest = append(rest, a)
		}
	}
	if len(rest) < 2 {
		return "", "usage: cp [-r] SOURCE DEST\n", 2
	}
	src := s.resolve(rest[0])
	dst := s.resolve(rest[1])
	if entries, err := s.fs.ReadDir(dst); err == nil && len(entries) >= 0 {
		if _, err2 := s.fs.ReadFile(dst); err2 != nil {
			dst = path.Join(dst, path.Base(src))
		}
	}
	var copyFile func(from, to string) (string, string, int)
	copyFile = func(from, to string) (string, string, int) {
		if data, err := s.fs.ReadFile(from); err == nil {
			if err := s.fs.WriteFile(to, data); err != nil {
				return "", "cp: " + err.Error() + "\n", 1
			}
			return "", "", 0
		}
		if !recursive {
			return "", "cp: -r not specified; omitting directory '" + from + "'\n", 1
		}
		for _, f := range s.fs.Walk(from) {
			rel := strings.TrimPrefix(f, from)
			target := path.Join(to, rel)
			if data, err := s.fs.ReadFile(f); err == nil {
				if err := s.fs.WriteFile(target, data); err != nil {
					return "", "cp: " + err.Error() + "\n", 1
				}
			}
		}
		return "", "", 0
	}
	return copyFile(src, dst)
}

func (s *Shell) cmdMv(_ context.Context, args []string, _ string) (string, string, int) {
	if len(args) < 2 {
		return "", "usage: mv SOURCE DEST\n", 2
	}
	src := s.resolve(args[0])
	dst := s.resolve(args[1])
	if entries, err := s.fs.ReadDir(dst); err == nil && len(entries) >= 0 {
		if _, err2 := s.fs.ReadFile(dst); err2 != nil {
			dst = path.Join(dst, path.Base(src))
		}
	}
	if err := s.fs.Rename(src, dst); err != nil {
		return "", "mv: " + err.Error() + "\n", 1
	}
	return "", "", 0
}

func (s *Shell) cmdStat(_ context.Context, args []string, _ string) (string, string, int) {
	format := ""
	var paths []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if (a == "-c" || a == "--format") && i+1 < len(args) {
			i++
			format = args[i]
			continue
		}
		if strings.HasPrefix(a, "--format=") {
			format = strings.TrimPrefix(a, "--format=")
			continue
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			continue
		}
		paths = append(paths, a)
	}
	if len(paths) == 0 {
		return "", "stat: missing operand\n", 1
	}
	var sb strings.Builder
	for _, a := range paths {
		full := s.resolve(a)
		var size int
		var kind string
		var entries int
		if data, err := s.fs.ReadFile(full); err == nil {
			size = len(data)
			kind = "regular file"
		} else if list, err := s.fs.ReadDir(full); err == nil {
			entries = len(list)
			kind = "directory"
		} else {
			return "", "stat: cannot stat '" + a + "': No such file or directory\n", 1
		}
		if format != "" {
			out := strings.NewReplacer("%n", a, "%s", strconv.Itoa(size), "%F", kind, "%b", strconv.Itoa(size)).Replace(format)
			sb.WriteString(out + "\n")
			continue
		}
		if kind == "regular file" {
			fmt.Fprintf(&sb, "  File: %s\n  Size: %d\n  Type: regular file\n", full, size)
		} else {
			fmt.Fprintf(&sb, "  File: %s\n  Type: directory\n  Entries: %d\n", full, entries)
		}
	}
	return sb.String(), "", 0
}

func (s *Shell) cmdDu(_ context.Context, args []string, _ string) (string, string, int) {
	human := false
	var paths []string
	for _, a := range args {
		if a == "-h" || a == "-sh" || a == "-hs" {
			human = true
		} else if !strings.HasPrefix(a, "-") {
			paths = append(paths, a)
		}
	}
	if len(paths) == 0 {
		paths = []string{"."}
	}
	var sb strings.Builder
	for _, p := range paths {
		full := s.resolve(p)
		total := 0
		if data, err := s.fs.ReadFile(full); err == nil {
			total = len(data)
		} else {
			for _, f := range s.fs.Walk(full) {
				if data, err := s.fs.ReadFile(f); err == nil {
					total += len(data)
				}
			}
		}
		if human {
			fmt.Fprintf(&sb, "%s\t%s\n", humanSize(total), p)
		} else {
			fmt.Fprintf(&sb, "%d\t%s\n", total, p)
		}
	}
	return sb.String(), "", 0
}

func humanSize(n int) string {
	if n < 1024 {
		return fmt.Sprintf("%dB", n)
	}
	if n < 1024*1024 {
		return fmt.Sprintf("%.1fK", float64(n)/1024)
	}
	return fmt.Sprintf("%.1fM", float64(n)/(1024*1024))
}

func (s *Shell) cmdTree(_ context.Context, args []string, _ string) (string, string, int) {
	root := "."
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		root = args[0]
	}
	var sb strings.Builder
	sb.WriteString(root + "\n")
	var walk func(dir, prefix string)
	walk = func(dir, prefix string) {
		entries, err := s.fs.ReadDir(dir)
		if err != nil {
			return
		}
		for i, e := range entries {
			last := i == len(entries)-1
			branch := "├── "
			next := prefix + "│   "
			if last {
				branch = "└── "
				next = prefix + "    "
			}
			sb.WriteString(prefix + branch + e.Name + "\n")
			if e.IsDir {
				walk(e.Path, next)
			}
		}
	}
	walk(s.resolve(root), "")
	return sb.String(), "", 0
}

func (s *Shell) cmdEcho(_ context.Context, args []string, _ string) (string, string, int) {
	newline := true
	if len(args) > 0 && args[0] == "-n" {
		newline = false
		args = args[1:]
	}
	out := strings.Join(args, " ")
	if newline {
		out += "\n"
	}
	return out, "", 0
}

func (s *Shell) cmdPrintf(_ context.Context, args []string, _ string) (string, string, int) {
	if len(args) == 0 {
		return "", "", 0
	}
	format := args[0]
	rest := args[1:]
	format = strings.ReplaceAll(format, `\n`, "\n")
	format = strings.ReplaceAll(format, `\t`, "\t")
	idx := 0
	for strings.Contains(format, "%s") && idx < len(rest) {
		format = strings.Replace(format, "%s", rest[idx], 1)
		idx++
	}
	return format, "", 0
}

func (s *Shell) cmdBasename(_ context.Context, args []string, _ string) (string, string, int) {
	if len(args) == 0 {
		return "", "", 0
	}
	return path.Base(args[0]) + "\n", "", 0
}

func (s *Shell) cmdDirname(_ context.Context, args []string, _ string) (string, string, int) {
	if len(args) == 0 {
		return "", "", 0
	}
	return path.Dir(args[0]) + "\n", "", 0
}

func (s *Shell) cmdRealpath(_ context.Context, args []string, _ string) (string, string, int) {
	var sb strings.Builder
	for _, a := range args {
		sb.WriteString(s.resolve(a) + "\n")
	}
	return sb.String(), "", 0
}

func (s *Shell) cmdPwd(_ context.Context, _ []string, _ string) (string, string, int) {
	return s.cwd + "\n", "", 0
}

func (s *Shell) cmdCd(_ context.Context, args []string, _ string) (string, string, int) {
	target := s.env["HOME"]
	if len(args) > 0 {
		target = args[0]
		if target == "-" {
			target = s.env["OLDPWD"]
		}
	}
	full := s.resolve(target)
	entries, err := s.fs.ReadDir(full)
	if err != nil {
		// maybe a file?
		if _, ferr := s.fs.ReadFile(full); ferr == nil {
			return "", "cd: " + target + ": Not a directory\n", 1
		}
		return "", "cd: " + target + ": No such file or directory\n", 1
	}
	_ = entries
	s.env["OLDPWD"] = s.cwd
	s.cwd = full
	s.env["PWD"] = full
	return "", "", 0
}

func (s *Shell) cmdEnv(_ context.Context, _ []string, _ string) (string, string, int) {
	return s.envString(), "", 0
}

func (s *Shell) envString() string {
	keys := make([]string, 0, len(s.env))
	for k := range s.env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&sb, "%s=%s\n", k, s.env[k])
	}
	return sb.String()
}

func (s *Shell) cmdPrintenv(_ context.Context, args []string, _ string) (string, string, int) {
	if len(args) == 0 {
		return s.envString(), "", 0
	}
	var sb strings.Builder
	for _, k := range args {
		if v, ok := s.env[k]; ok {
			sb.WriteString(v + "\n")
		}
	}
	return sb.String(), "", 0
}

func (s *Shell) cmdExport(_ context.Context, args []string, _ string) (string, string, int) {
	if len(args) == 0 {
		return s.envString(), "", 0
	}
	for _, a := range args {
		k, v, ok := strings.Cut(a, "=")
		if ok {
			s.env[k] = v
		} else {
			s.env[a] = ""
		}
	}
	return "", "", 0
}

func (s *Shell) cmdUnset(_ context.Context, args []string, _ string) (string, string, int) {
	for _, k := range args {
		delete(s.env, k)
	}
	return "", "", 0
}

func (s *Shell) cmdWhich(_ context.Context, args []string, _ string) (string, string, int) {
	var sb strings.Builder
	code := 0
	for _, a := range args {
		switch a {
		case "ls", "dir", "cat", "head", "tail", "wc", "grep", "find", "mkdir", "touch", "rm", "cp", "mv", "stat", "du", "tree", "echo", "printf", "basename", "dirname", "realpath", "pwd", "cd", "env", "printenv", "export", "unset", "which", "uname", "whoami", "id", "hostname", "date", "uptime", "df", "ps", "sleep", "true", "false", "clear", "sort", "uniq", "cut", "tr", "sed", "seq", "rev", "tee", "test", "[", "help", "man", "curl", "wget", "chmod", "json", "jq", "awk", "diff", "tar", "quota", "python", "python3", "linux":
			sb.WriteString("/bin/" + a + "\n")
		default:
			code = 1
		}
	}
	return sb.String(), "", code
}

func (s *Shell) cmdUname(_ context.Context, args []string, _ string) (string, string, int) {
	all := len(args) == 0
	for _, a := range args {
		if a == "-a" {
			all = true
		}
	}
	if all {
		return "Nene 2.0.0-wasm wasm nene\n", "", 0
	}
	if len(args) > 0 && args[0] == "-s" {
		return "Nene\n", "", 0
	}
	if len(args) > 0 && args[0] == "-n" {
		return s.env["HOSTNAME"] + "\n", "", 0
	}
	return "Nene\n", "", 0
}

func (s *Shell) cmdWhoami(_ context.Context, _ []string, _ string) (string, string, int) {
	return s.env["USER"] + "\n", "", 0
}

func (s *Shell) cmdId(_ context.Context, _ []string, _ string) (string, string, int) {
	return "uid=0(owner) gid=0(owner) groups=0(owner)\n", "", 0
}

func (s *Shell) cmdHostname(_ context.Context, _ []string, _ string) (string, string, int) {
	return s.env["HOSTNAME"] + "\n", "", 0
}

func (s *Shell) cmdDate(_ context.Context, args []string, _ string) (string, string, int) {
	now := time.Now()
	for _, a := range args {
		if strings.HasPrefix(a, "+") {
			return formatDate(now, a[1:]) + "\n", "", 0
		}
	}
	return now.Format("Mon Jan 2 15:04:05 MST 2006"), "", 0
}

func formatDate(t time.Time, f string) string {
	r := strings.NewReplacer(
		"%Y", t.Format("2006"), "%m", t.Format("01"), "%d", t.Format("02"),
		"%H", t.Format("15"), "%M", t.Format("04"), "%S", t.Format("05"),
		"%F", t.Format("2006-01-02"), "%T", t.Format("15:04:05"),
	)
	return r.Replace(f)
}

func (s *Shell) cmdUptime(_ context.Context, _ []string, _ string) (string, string, int) {
	return fmt.Sprintf("up %s\n", time.Since(s.started).Round(time.Second)), "", 0
}

func (s *Shell) cmdDf(_ context.Context, _ []string, _ string) (string, string, int) {
	files := s.fs.Walk("/")
	total := 0
	for _, f := range files {
		if data, err := s.fs.ReadFile(f); err == nil {
			total += len(data)
		}
	}
	return fmt.Sprintf("Filesystem  Files  Size\nvfs           %d  %s\n", len(files), humanSize(total)), "", 0
}

func (s *Shell) cmdPs(_ context.Context, _ []string, _ string) (string, string, int) {
	return "PID TTY          TIME CMD\n  1 ?        00:00:00 nene-agent\n", "", 0
}

func (s *Shell) cmdSleep(ctx context.Context, args []string, _ string) (string, string, int) {
	if len(args) == 0 {
		return "", "sleep: missing operand\n", 1
	}
	sec, err := strconv.ParseFloat(args[0], 64)
	if err != nil || sec < 0 {
		return "", "sleep: invalid time interval\n", 1
	}
	t := time.NewTimer(time.Duration(sec * float64(time.Second)))
	defer t.Stop()
	select {
	case <-ctx.Done():
		return "", "sleep: interrupted\n", 1
	case <-t.C:
		return "", "", 0
	}
}

func (s *Shell) cmdSort(_ context.Context, args []string, stdin string) (string, string, int) {
	reverse, numeric := false, false
	var files []string
	for _, a := range args {
		switch a {
		case "-r":
			reverse = true
		case "-n":
			numeric = true
		default:
			if !strings.HasPrefix(a, "-") {
				files = append(files, a)
			}
		}
	}
	data, errOut, code := s.readInputs(files, stdin)
	if code != 0 {
		return "", errOut, code
	}
	lines := strings.Split(strings.TrimSuffix(data, "\n"), "\n")
	sort.SliceStable(lines, func(i, j int) bool {
		if numeric {
			a, _ := strconv.ParseFloat(strings.TrimSpace(lines[i]), 64)
			b, _ := strconv.ParseFloat(strings.TrimSpace(lines[j]), 64)
			if reverse {
				return a > b
			}
			return a < b
		}
		if reverse {
			return lines[i] > lines[j]
		}
		return lines[i] < lines[j]
	})
	return strings.Join(lines, "\n") + "\n", "", 0
}

func (s *Shell) cmdUniq(_ context.Context, args []string, stdin string) (string, string, int) {
	count := false
	var files []string
	for _, a := range args {
		if a == "-c" {
			count = true
		} else if !strings.HasPrefix(a, "-") {
			files = append(files, a)
		}
	}
	data, errOut, code := s.readInputs(files, stdin)
	if code != 0 {
		return "", errOut, code
	}
	lines := strings.Split(strings.TrimSuffix(data, "\n"), "\n")
	var sb strings.Builder
	for i := 0; i < len(lines); {
		j := i + 1
		for j < len(lines) && lines[j] == lines[i] {
			j++
		}
		if count {
			fmt.Fprintf(&sb, "%7d %s\n", j-i, lines[i])
		} else {
			sb.WriteString(lines[i] + "\n")
		}
		i = j
	}
	return sb.String(), "", 0
}

func parseCutRanges(spec string) ([][2]int, error) {
	var ranges [][2]int
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if lo, hi, ok := strings.Cut(part, "-"); ok {
			start := 1
			if strings.TrimSpace(lo) != "" {
				n, err := strconv.Atoi(strings.TrimSpace(lo))
				if err != nil || n < 1 {
					return nil, fmt.Errorf("invalid range: %s", part)
				}
				start = n
			}
			end := -1
			if strings.TrimSpace(hi) != "" {
				n, err := strconv.Atoi(strings.TrimSpace(hi))
				if err != nil || n < start {
					return nil, fmt.Errorf("invalid range: %s", part)
				}
				end = n
			}
			ranges = append(ranges, [2]int{start, end})
		} else {
			n, err := strconv.Atoi(part)
			if err != nil || n < 1 {
				return nil, fmt.Errorf("invalid range: %s", part)
			}
			ranges = append(ranges, [2]int{n, n})
		}
	}
	if len(ranges) == 0 {
		return nil, fmt.Errorf("empty range")
	}
	return ranges, nil
}

func (s *Shell) cmdCut(_ context.Context, args []string, stdin string) (string, string, int) {
	delim := "\t"
	fields := "1"
	mode := "f"
	var files []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-d" && i+1 < len(args):
			i++
			delim = args[i]
		case strings.HasPrefix(a, "-d") && len(a) > 2:
			delim = a[2:]
		case a == "-f" && i+1 < len(args):
			i++
			fields = args[i]
			mode = "f"
		case strings.HasPrefix(a, "-f") && len(a) > 2:
			fields = a[2:]
			mode = "f"
		case a == "-c" && i+1 < len(args):
			i++
			fields = args[i]
			mode = "c"
		case strings.HasPrefix(a, "-c") && len(a) > 2:
			fields = a[2:]
			mode = "c"
		case strings.HasPrefix(a, "-"):
			// ignore unsupported flags
		default:
			files = append(files, a)
		}
	}
	ranges, err := parseCutRanges(fields)
	if err != nil {
		return "", "cut: " + err.Error() + "\n", 2
	}
	data, errOut, code := s.readInputs(files, stdin)
	if code != 0 {
		return "", errOut, code
	}
	if data == "" {
		return "", "", 0
	}
	selected := func(n int) bool {
		for _, r := range ranges {
			if n >= r[0] && (r[1] < 0 || n <= r[1]) {
				return true
			}
		}
		return false
	}
	var sb strings.Builder
	lines := strings.Split(strings.TrimSuffix(data, "\n"), "\n")
	for _, line := range lines {
		if mode == "c" {
			rs := []rune(line)
			var picked []rune
			for i, r := range rs {
				if selected(i + 1) {
					picked = append(picked, r)
				}
			}
			sb.WriteString(string(picked) + "\n")
			continue
		}
		parts := strings.Split(line, delim)
		var picked []string
		for i, part := range parts {
			if selected(i + 1) {
				picked = append(picked, part)
			}
		}
		sb.WriteString(strings.Join(picked, delim) + "\n")
	}
	return sb.String(), "", 0
}

func expandTrSet(s string) []rune {
	rs := []rune(s)
	var out []rune
	for i := 0; i < len(rs); i++ {
		if i+2 < len(rs) && rs[i+1] == '-' {
			for r := rs[i]; r <= rs[i+2]; r++ {
				out = append(out, r)
			}
			i += 2
			continue
		}
		out = append(out, rs[i])
	}
	return out
}

func (s *Shell) cmdTr(_ context.Context, args []string, stdin string) (string, string, int) {
	if len(args) < 2 {
		return "", "usage: tr SET1 SET2\n", 2
	}
	set1, set2 := expandTrSet(args[0]), expandTrSet(args[1])
	if len(set2) == 0 {
		return "", "tr: empty SET2\n", 1
	}
	var sb strings.Builder
	for _, r := range stdin {
		replaced := r
		for i, a := range set1 {
			if r == a {
				replaced = set2[min(i, len(set2)-1)]
				break
			}
		}
		sb.WriteRune(replaced)
	}
	return sb.String(), "", 0
}

func sedReplacement(repl string) string {
	var b strings.Builder
	for i := 0; i < len(repl); i++ {
		if repl[i] == '\\' && i+1 < len(repl) {
			next := repl[i+1]
			if next >= '0' && next <= '9' {
				b.WriteString("${" + string(next) + "}")
				i++
				continue
			}
			if next == '&' {
				b.WriteByte('&')
				i++
				continue
			}
			b.WriteByte(next)
			i++
			continue
		}
		if repl[i] == '&' {
			b.WriteString("${0}")
			continue
		}
		b.WriteByte(repl[i])
	}
	return b.String()
}

func replaceFirstRe(re *regexp.Regexp, line, repl string) (string, bool) {
	loc := re.FindStringSubmatchIndex(line)
	if loc == nil {
		return line, false
	}
	expanded := re.ExpandString(nil, repl, line, loc)
	return line[:loc[0]] + string(expanded) + line[loc[1]:], true
}

func (s *Shell) cmdSed(_ context.Context, args []string, stdin string) (string, string, int) {
	extended := false
	inPlace := false
	quiet := false
	var rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "-E" || a == "-r" {
			extended = true
		} else if a == "-i" || strings.HasPrefix(a, "-i") {
			inPlace = true
		} else if a == "-n" {
			quiet = true
		} else if a == "-e" && i+1 < len(args) {
			i++
			rest = append(rest, args[i])
		} else if strings.HasPrefix(a, "-") && len(a) > 1 && len(rest) == 0 {
			// ignore unknown flags only before expression
		} else {
			rest = append(rest, a)
		}
	}
	if len(rest) == 0 {
		return "", "usage: sed [-E] [-i] [-n] 's/old/new/[g][p]' [FILE...]\n", 2
	}
	_ = extended
	expr := rest[0]
	files := rest[1:]
	if !strings.HasPrefix(expr, "s") || len(expr) < 4 {
		return "", "sed: unsupported expression (only s/old/new/[g][p] is supported)\n", 2
	}
	sep := expr[1]
	parts := strings.Split(expr[2:], string(sep))
	if len(parts) < 2 {
		return "", "sed: invalid expression\n", 2
	}
	old, repl := parts[0], sedReplacement(parts[1])
	flags := ""
	if len(parts) > 2 {
		flags = parts[2]
	}
	global := strings.Contains(flags, "g")
	printMatch := strings.Contains(flags, "p")
	re, err := regexp.Compile(old)
	if err != nil {
		return "", "sed: " + err.Error() + "\n", 2
	}
	transform := func(data string) string {
		var sb strings.Builder
		lines := strings.Split(strings.TrimSuffix(data, "\n"), "\n")
		if data == "" {
			return ""
		}
		for _, line := range lines {
			var out string
			matched := re.MatchString(line)
			if global {
				out = re.ReplaceAllString(line, repl)
			} else if matched {
				out, _ = replaceFirstRe(re, line, repl)
			} else {
				out = line
			}
			if quiet {
				if printMatch && matched {
					sb.WriteString(out + "\n")
				}
			} else {
				sb.WriteString(out + "\n")
			}
		}
		return sb.String()
	}
	if len(files) == 0 || (len(files) == 1 && files[0] == "-") {
		data := stdin
		return transform(data), "", 0
	}
	var sb strings.Builder
	for _, f := range files {
		full := s.resolve(f)
		data, err := s.fs.ReadString(full)
		if err != nil {
			return "", "sed: " + f + ": " + err.Error() + "\n", 1
		}
		out := transform(data)
		if inPlace {
			if err := s.fs.WriteString(full, out); err != nil {
				return "", "sed: " + f + ": " + err.Error() + "\n", 1
			}
		} else {
			sb.WriteString(out)
		}
	}
	return sb.String(), "", 0
}

func (s *Shell) cmdSeq(_ context.Context, args []string, _ string) (string, string, int) {
	if len(args) == 0 {
		return "", "seq: missing operand\n", 1
	}
	start, end, step := 1, 0, 1
	if len(args) == 1 {
		end, _ = strconv.Atoi(args[0])
	} else if len(args) == 2 {
		start, _ = strconv.Atoi(args[0])
		end, _ = strconv.Atoi(args[1])
	} else {
		start, _ = strconv.Atoi(args[0])
		step, _ = strconv.Atoi(args[1])
		end, _ = strconv.Atoi(args[2])
	}
	if step == 0 {
		return "", "seq: invalid step\n", 1
	}
	var sb strings.Builder
	if step > 0 {
		for i := start; i <= end; i += step {
			fmt.Fprintf(&sb, "%d\n", i)
		}
	} else {
		for i := start; i >= end; i += step {
			fmt.Fprintf(&sb, "%d\n", i)
		}
	}
	return sb.String(), "", 0
}

func (s *Shell) cmdRev(_ context.Context, args []string, stdin string) (string, string, int) {
	data, errOut, code := s.readInputs(args, stdin)
	if code != 0 {
		return "", errOut, code
	}
	var sb strings.Builder
	for _, line := range strings.Split(strings.TrimSuffix(data, "\n"), "\n") {
		rs := []rune(line)
		for i := len(rs) - 1; i >= 0; i-- {
			sb.WriteRune(rs[i])
		}
		sb.WriteString("\n")
	}
	return sb.String(), "", 0
}

func (s *Shell) cmdTee(_ context.Context, args []string, stdin string) (string, string, int) {
	appendMode := false
	var files []string
	for _, a := range args {
		if a == "-a" {
			appendMode = true
		} else if !strings.HasPrefix(a, "-") {
			files = append(files, a)
		}
	}
	for _, f := range files {
		full := s.resolve(f)
		if appendMode {
			if existing, err := s.fs.ReadString(full); err == nil {
				stdin = existing + stdin
			}
		}
		if err := s.fs.WriteString(full, stdin); err != nil {
			return "", "tee: " + f + ": " + err.Error() + "\n", 1
		}
	}
	return stdin, "", 0
}

func (s *Shell) cmdTest(_ context.Context, args []string, _ string) (string, string, int) {
	if len(args) > 0 && args[len(args)-1] == "]" {
		args = args[:len(args)-1]
	}
	ok := false
	switch {
	case len(args) == 1:
		ok = args[0] != ""
	case len(args) == 2:
		full := s.resolve(args[1])
		switch args[0] {
		case "-e":
			ok = s.fs.Exists(full)
		case "-f":
			_, err := s.fs.ReadFile(full)
			ok = err == nil
		case "-d":
			if _, err := s.fs.ReadFile(full); err != nil {
				if _, err := s.fs.ReadDir(full); err == nil {
					ok = true
				}
			}
		case "-z":
			ok = args[1] == ""
		case "-n":
			ok = args[1] != ""
		}
	case len(args) == 3:
		switch args[1] {
		case "=":
			ok = args[0] == args[2]
		case "!=":
			ok = args[0] != args[2]
		case "-eq", "-ne", "-gt", "-lt", "-ge", "-le":
			a, _ := strconv.Atoi(args[0])
			b, _ := strconv.Atoi(args[2])
			switch args[1] {
			case "-eq":
				ok = a == b
			case "-ne":
				ok = a != b
			case "-gt":
				ok = a > b
			case "-lt":
				ok = a < b
			case "-ge":
				ok = a >= b
			case "-le":
				ok = a <= b
			}
		}
	}
	if ok {
		return "", "", 0
	}
	return "", "", 1
}

func shellCapabilities() map[string]any {
	commands := []map[string]any{
		{"name": "ls", "usage": "ls [-la] [path...]", "flags": []string{"-l", "-a", "-la"}},
		{"name": "cat", "usage": "cat [-n] [file...]", "flags": []string{"-n"}},
		{"name": "head", "usage": "head [-n N | -c N] [file...]", "flags": []string{"-n", "-c"}},
		{"name": "tail", "usage": "tail [-n N | -c N] [file...]", "flags": []string{"-n", "-c"}},
		{"name": "wc", "usage": "wc [file...]", "flags": []string{}},
		{"name": "grep", "usage": "grep [-i -n -v -c -l -q -r -F] PATTERN [file...]", "flags": []string{"-i", "-n", "-v", "-c", "-l", "-q", "-r", "-R", "-F", "-E"}},
		{"name": "find", "usage": "find [path] [-name PATTERN] [-type f|d] [-maxdepth N]", "flags": []string{"-name", "-iname", "-type", "-maxdepth"}},
		{"name": "cut", "usage": "cut [-d DELIM] [-f LIST | -c LIST] [file...]", "flags": []string{"-d", "-f", "-c"}},
		{"name": "sed", "usage": "sed [-E] [-i] [-n] 's/old/new/[g][p]' [file...]", "flags": []string{"-E", "-r", "-i", "-n", "-e"}},
		{"name": "sort", "usage": "sort [-r] [-n] [file...]", "flags": []string{"-r", "-n"}},
		{"name": "uniq", "usage": "uniq [-c] [file]", "flags": []string{"-c"}},
		{"name": "json", "usage": "json <get|set|delete|keys|pretty> ...", "flags": []string{"--json", "-j"}, "subcommands": []string{"get", "set", "delete", "keys", "pretty"}},
		{"name": "jq", "usage": "jq [-r] <filter> [file]", "flags": []string{"-r", "--raw-output"}, "note": "simple path filters like .a.b[0] and ."},
		{"name": "awk", "usage": "awk [-F sep] [-v var=val] 'program' [file...]", "flags": []string{"-F", "-v"}, "note": "patterns, BEGIN/END, print/printf, fields, variables, if/for/while, arithmetic, regex ~"},
		{"name": "diff", "usage": "diff [-u] [-U N] FILE1 FILE2", "flags": []string{"-u", "-U"}},
		{"name": "tar", "usage": "tar -c|-x|-t [-z] [-v] -f ARCHIVE [files...]", "flags": []string{"-c", "-x", "-t", "-f", "-z", "-v", "-C"}, "formats": []string{"ustar", "gzip"}},
		{"name": "stat", "usage": "stat [-c FORMAT] path...", "flags": []string{"-c", "--format"}, "format": []string{"%n", "%s", "%F", "%b"}},
		{"name": "quota", "usage": "quota", "flags": []string{}},
		{"name": "help", "usage": "help [--json]", "flags": []string{"--json", "-j"}},
		{"name": "python", "usage": "python [-c CODE | script.py | -] [args...]", "flags": []string{"-c", "-V", "--version"}, "runtime": "Pyodide CPython WebAssembly (official)"},
		{"name": "python3", "usage": "python3 [-c CODE | script.py | -] [args...]", "flags": []string{"-c", "-V", "--version"}, "runtime": "Pyodide CPython WebAssembly (official)"},
		{"name": "linux", "usage": "linux 'command' | linux --file /workspace/program [args...]", "flags": []string{"--file", "-f"}, "runtime": "LKL: Alpine Linux 3.25.1 (Linux 7.3.9, BusyBox, apk, network) in a lazy-loaded v86 VM with hibernate snapshots", "note": "real Alpine shell/userland, network (v86 fetch backend + userscript bridge) and x86 Linux binaries; /workspace is shared via 9p and synced with the Nene VFS; use only when the micro shell/python cannot do the job"},
		{"name": "curl", "usage": "curl [-s] [-X METHOD] [-H HEADER] [-d DATA] [-o FILE] URL", "flags": []string{"-s", "-X", "-H", "-d", "-o"}},
		{"name": "wget", "usage": "wget [-O FILE] URL", "flags": []string{"-O"}},
		{"name": "echo", "usage": "echo [-n] text...", "flags": []string{"-n"}},
		{"name": "printf", "usage": "printf FORMAT [args...]", "flags": []string{}},
		{"name": "seq", "usage": "seq [first [step]] last", "flags": []string{}},
		{"name": "mkdir", "usage": "mkdir [-p] path...", "flags": []string{"-p"}},
		{"name": "rm", "usage": "rm [-r] [-f] path...", "flags": []string{"-r", "-R", "-f"}},
		{"name": "cp", "usage": "cp [-r] SOURCE DEST", "flags": []string{"-r", "-R"}},
		{"name": "mv", "usage": "mv SOURCE DEST", "flags": []string{}},
		{"name": "touch", "usage": "touch path...", "flags": []string{}},
		{"name": "du", "usage": "du [-h] [path...]", "flags": []string{"-h"}},
		{"name": "tree", "usage": "tree [path]", "flags": []string{}},
	}
	return map[string]any{
		"name":    "Nene micro shell",
		"version": "2.0.0",
		"features": map[string]any{
			"pipes":                true,
			"redirects":            true,
			"chaining":             true,
			"variables":            true,
			"command_substitution": true,
			"arithmetic_expansion": true,
			"globs":                true,
			"append_chunking":      true,
		},
		"limits": map[string]any{
			"max_file_bytes":         vfs.MaxUserFileBytes,
			"max_file_bytes_human":   "64 MiB",
			"max_system_file_bytes":  vfs.MaxSystemFileBytes,
			"max_system_file_human":  "8 MiB",
			"max_user_disk_bytes":    vfs.MaxUserDiskBytes,
			"max_user_disk_human":    "512 MiB",
			"user_disk_roots":        []string{"/workspace", "/home", "/tmp", "/mnt"},
			"system_partition_roots": []string{"/etc", "/var", "/prompts", "/skills"},
			"append":                 true,
			"append_operator":        ">>",
		},
		"commands": commands,
		"notes": []string{
			"Write quota is enforced per file; failures return a clear max_file_bytes error and do not leave a partial file.",
			"Use >> to append incrementally instead of rewriting the whole file.",
			"find and grep report missing/unreadable paths on stderr and exit nonzero instead of silently returning empty output.",
			"Telegram Markdown tables are rendered to PNG by the host; images and VFS files can be embedded in replies.",
		},
	}
}

func (s *Shell) cmdHelp(_ context.Context, args []string, _ string) (string, string, int) {
	for _, a := range args {
		if a == "--json" || a == "-j" {
			data, err := json.MarshalIndent(shellCapabilities(), "", "  ")
			if err != nil {
				return "", "help: " + err.Error() + "\n", 1
			}
			return string(data) + "\n", "", 0
		}
	}
	return `Nene micro OS shell commands:
  file:   ls cat head tail wc grep find mkdir touch rm cp mv stat du tree tee
          basename dirname realpath pwd cd tar diff
  text:   echo printf sort uniq cut tr sed seq rev awk json jq
  lkl:    linux (LKL: real Alpine Linux 3.25 VM via v86: BusyBox/apk, network, Linux binaries; lazy load + hibernate)
  system: env printenv export unset which uname whoami id hostname date uptime df ps quota
          sleep true false clear test [ help
  net:    curl wget
  shell:  pipes |, redirection > >> <, chaining ; && ||, $VAR expansion,
          $(command) substitution, $((arithmetic)) expansion, globs
  help --json   machine-readable capability manifest (flags, limits, quota)
`, "", 0
}

func (s *Shell) cmdPython(ctx context.Context, args []string, stdin string) (string, string, int) {
	code := ""
	filename := "<stdin>"
	var argv []string
	var scriptArgs []string
	if len(args) == 0 {
		if stdin == "" {
			return "", "usage: python [-c CODE | script.py] [args...]\n", 2
		}
		code = stdin
		argv = []string{"-"}
	} else if args[0] == "-V" || args[0] == "--version" {
		return "Python 3 (Pyodide WebAssembly)\n", "", 0
	} else if args[0] == "-c" {
		if len(args) < 2 {
			return "", "python: argument expected for -c\n", 2
		}
		code = args[1]
		filename = "<string>"
		scriptArgs = args[2:]
		argv = append([]string{"-c"}, scriptArgs...)
	} else if args[0] == "-" {
		code = stdin
		filename = "<stdin>"
		scriptArgs = args[1:]
		argv = append([]string{"-"}, scriptArgs...)
	} else if strings.HasPrefix(args[0], "-") {
		return "", "python: unsupported option: " + args[0] + "\n", 2
	} else {
		filename = args[0]
		data, err := s.fs.ReadString(s.resolve(args[0]))
		if err != nil {
			return "", "python: " + args[0] + ": " + err.Error() + "\n", 2
		}
		code = data
		scriptArgs = args[1:]
		argv = append([]string{args[0]}, scriptArgs...)
	}
	files := map[string]string{}
	const pyMaxMountFile = 8 << 20
	const pyMaxMountTotal = 24 << 20
	mountSkipped := []string{}
	mountTotal := 0
	for _, p := range s.fs.Walk("/") {
		if data, err := s.fs.ReadFile(p); err == nil {
			if len(data) > pyMaxMountFile {
				mountSkipped = append(mountSkipped, p+": exceeds 8 MiB mount limit")
				continue
			}
			if mountTotal+len(data) > pyMaxMountTotal {
				mountSkipped = append(mountSkipped, p+": VFS mount budget 24 MiB exceeded")
				continue
			}
			mountTotal += len(data)
			files[p] = base64.StdEncoding.EncodeToString(data)
		}
	}
	filesJSON, _ := json.Marshal(files)
	res, err := runPythonBridge(ctx, code, stdin, argv, filename, string(filesJSON))
	if err != nil && res.Stdout == "" && res.Stderr == "" {
		res.Stderr = "python: " + err.Error() + "\n"
	}
	if len(mountSkipped) > 0 {
		res.Stderr += "python: " + strings.Join(mountSkipped, "\n") + "\n"
	}
	if res.ExitCode == 0 && err != nil {
		res.ExitCode = 1
	}
	// Apply Python-side VFS changes back into the Go VFS. /tmp inside
	// Pyodide is its own scratch space; VFS /tmp is mounted at /vfs/tmp and
	// synced back as /tmp/... by the host bridge.
	const pyMaxSyncFile = 8 << 20
	for p, b64 := range res.Files {
		data, decErr := base64.StdEncoding.DecodeString(b64)
		if decErr == nil && len(data) > pyMaxSyncFile {
			res.Stderr += "python: not synced " + p + ": exceeds 8 MiB sync limit\n"
			res.ExitCode = 1
			continue
		}
		if decErr != nil {
			res.Stderr += "python: sync " + p + ": " + decErr.Error() + "\n"
			res.ExitCode = 1
			continue
		}
		if writeErr := s.fs.WriteFile(p, data); writeErr != nil {
			res.Stderr += "python: write " + p + ": " + writeErr.Error() + "\n"
			res.ExitCode = 1
		}
	}
	for _, p := range res.Deleted {
		_ = s.fs.Delete(p)
	}
	return res.Stdout, res.Stderr, res.ExitCode
}

const (
	lklMaxBinaryBytes = 8 * 1024 * 1024
	lklWhitelistPath  = "/etc/nene-linux-whitelist.json"
	lklAuditLogPath   = "/workspace/.nene/linux-audit.log"
)

func (s *Shell) readLKLWhitelist() []string {
	data, err := s.fs.ReadFile(lklWhitelistPath)
	if err != nil {
		return nil
	}
	var obj struct {
		Allowed []string `json:"allowed_sha256"`
	}
	if err := json.Unmarshal(data, &obj); err == nil {
		return obj.Allowed
	}
	var arr []string
	if err := json.Unmarshal(data, &arr); err == nil {
		return arr
	}
	return nil
}

func (s *Shell) lklHashAllowed(hash string) bool {
	for _, h := range s.readLKLWhitelist() {
		if strings.EqualFold(h, hash) {
			return true
		}
	}
	return false
}

func (s *Shell) appendLKLAudit(action, path, hash string, size int, status string) {
	entry := map[string]any{
		"ts":     time.Now().UTC().Format(time.RFC3339Nano),
		"action": action,
		"path":   path,
		"sha256": hash,
		"size":   size,
		"status": status,
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return
	}
	_ = s.fs.AppendFile(lklAuditLogPath, append(line, '\n'))
}

func (s *Shell) cmdLinux(ctx context.Context, args []string, stdin string) (string, string, int) {
	if len(args) == 0 {
		return "LKL (Alpine Linux 3.25.1 VM, Linux 7.3.9, v86, network, lazy load + hibernate)\nUsage: linux 'command [args]'\n       linux --file /workspace/program [args...]\n", "", 0
	}
	if args[0] == "--allow" || args[0] == "--trust" {
		if len(args) < 2 {
			return "", "linux: --allow requires a VFS path\n", 2
		}
		path := s.resolve(args[1])
		data, err := s.fs.ReadFile(path)
		if err != nil {
			return "", "linux: " + args[1] + ": " + err.Error() + "\n", 1
		}
		if strings.HasSuffix(strings.ToLower(path), ".b64") {
			if decoded, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data))); decErr == nil {
				data = decoded
			}
		}
		sum := sha256.Sum256(data)
		hash := hex.EncodeToString(sum[:])
		list := s.readLKLWhitelist()
		found := false
		for _, h := range list {
			if strings.EqualFold(h, hash) {
				found = true
				break
			}
		}
		if !found {
			list = append(list, hash)
			raw, _ := json.MarshalIndent(map[string]any{"allowed_sha256": list}, "", "  ")
			if err := s.fs.WriteFile(lklWhitelistPath, append(raw, '\n')); err != nil {
				return "", "linux: write whitelist: " + err.Error() + "\n", 1
			}
		}
		s.appendLKLAudit("whitelist", path, hash, len(data), "allowed")
		return fmt.Sprintf("whitelisted %s\nsha256=%s\nsize=%d\n", path, hash, len(data)), "", 0
	}
	if args[0] == "--file" || args[0] == "-f" {
		if len(args) < 2 {
			return "", "linux: --file requires a VFS path\n", 2
		}
		path := s.resolve(args[1])
		data, err := s.fs.ReadFile(path)
		if err != nil {
			return "", "linux: " + args[1] + ": " + err.Error() + "\n", 1
		}
		if strings.HasSuffix(strings.ToLower(path), ".b64") {
			if decoded, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data))); decErr == nil {
				data = decoded
			}
		}
		if len(data) > lklMaxBinaryBytes {
			msg := fmt.Sprintf("linux: binary is %d bytes, exceeds %d byte limit\n", len(data), lklMaxBinaryBytes)
			s.appendLKLAudit("run", path, "", len(data), "rejected:too-large")
			return "", msg, 1
		}
		sum := sha256.Sum256(data)
		hash := hex.EncodeToString(sum[:])
		if !s.lklHashAllowed(hash) {
			s.appendLKLAudit("run", path, hash, len(data), "rejected:not-whitelisted")
			return "", fmt.Sprintf("linux: binary hash is not whitelisted\nsha256=%s\nRun: linux --allow %s\n", hash, args[1]), 1
		}
		name := path[strings.LastIndex(path, "/")+1:]
		name = strings.TrimSuffix(name, ".b64")
		if name == "" {
			name = "program"
		}
		encoded := base64.StdEncoding.EncodeToString(data)
		res, err := runLinuxHost(ctx, "", encoded, name, args[2:], 60000)
		if err != nil && res.Stderr == "" {
			res.Stderr = "linux: " + err.Error() + "\n"
		}
		status := "ok"
		if err != nil || res.ExitCode != 0 {
			status = fmt.Sprintf("failed:exit=%d", res.ExitCode)
		}
		s.appendLKLAudit("run", path, hash, len(data), status)
		return res.Stdout, res.Stderr, res.ExitCode
	}
	cmd := args[0]
	if len(args) > 1 {
		cmd = strings.Join(args, " ")
	}
	cmd = strings.ReplaceAll(cmd, "\x00", "")
	res, err := runLinuxHost(ctx, cmd, "", "", nil, 30000)
	if err != nil && res.Stderr == "" {
		res.Stderr = "linux: " + err.Error() + "\n"
	}
	if res.ExitCode == 0 && err != nil {
		res.ExitCode = 1
	}
	return res.Stdout, res.Stderr, res.ExitCode
}

func (s *Shell) cmdQuota(_ context.Context, _ []string, _ string) (string, string, int) {
	roots := map[string]int{"/workspace": 0, "/home": 0, "/tmp": 0, "/mnt": 0}
	userBytes := 0
	sysBytes := 0
	for _, p := range s.fs.Walk("/") {
		if data, err := s.fs.ReadFile(p); err == nil {
			if vfs.IsUserPath(p) {
				userBytes += len(data)
				for root := range roots {
					if p == root || strings.HasPrefix(p, root+"/") {
						roots[root] += len(data)
						break
					}
				}
			} else {
				sysBytes += len(data)
			}
		}
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "max_file_bytes=%d (64 MiB external user disk file)\n", vfs.MaxUserFileBytes)
	fmt.Fprintf(&sb, "max_system_file_bytes=%d (8 MiB system partition file)\n", vfs.MaxSystemFileBytes)
	fmt.Fprintf(&sb, "max_user_disk_bytes=%d (512 MiB total user disk)\n", vfs.MaxUserDiskBytes)
	fmt.Fprintf(&sb, "user_disk_roots=/workspace,/home,/tmp,/mnt\n")
	fmt.Fprintf(&sb, "user_disk_used_bytes=%d (\n", userBytes)
	fmt.Fprintf(&sb, "  /workspace=%d\n  /home=%d\n  /tmp=%d\n  /mnt=%d\n)\n",
		roots["/workspace"], roots["/home"], roots["/tmp"], roots["/mnt"])
	fmt.Fprintf(&sb, "system_partition_roots=/etc,/var,/prompts,/skills\n")
	fmt.Fprintf(&sb, "system_partition_used_bytes=%d\n", sysBytes)
	fmt.Fprintf(&sb, "total_bytes=%d\n", s.fs.TotalBytes())
	fmt.Fprintf(&sb, "append_supported=true\n")
	return sb.String(), "", 0
}

func (s *Shell) cmdCurl(ctx context.Context, args []string, stdin string) (string, string, int) {
	silent := false
	method := ""
	outFile := ""
	var headers []string
	var data string
	var url string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "-s", "-sS", "--silent":
			silent = true
		case "-X", "--request":
			if i+1 < len(args) {
				i++
				method = args[i]
			}
		case "-H", "--header":
			if i+1 < len(args) {
				i++
				headers = append(headers, args[i])
			}
		case "-d", "--data", "--data-raw":
			if i+1 < len(args) {
				i++
				data = args[i]
			}
		case "-o", "--output":
			if i+1 < len(args) {
				i++
				outFile = args[i]
			}
		default:
			if !strings.HasPrefix(a, "-") && url == "" {
				url = a
			}
		}
	}
	_ = silent
	if url == "" {
		return "", "curl: no URL specified\n", 2
	}
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		url = "http://" + url
	}
	if method == "" {
		if data != "" {
			method = "POST"
		} else {
			method = "GET"
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, url, strings.NewReader(data))
	if err != nil {
		return "", "curl: " + err.Error() + "\n", 1
	}
	for _, h := range headers {
		if k, v, ok := strings.Cut(h, ":"); ok {
			req.Header.Set(strings.TrimSpace(k), strings.TrimSpace(v))
		}
	}
	if data != "" && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}
	client := netbridge.NewClient(30 * time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return "", "curl: " + err.Error() + "\n", 1
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return "", "curl: " + err.Error() + "\n", 1
	}
	if outFile != "" {
		if err := s.fs.WriteFile(s.resolve(outFile), body); err != nil {
			return "", "curl: " + err.Error() + "\n", 1
		}
		return "", "", 0
	}
	return string(body), "", 0
}

func (s *Shell) cmdWget(ctx context.Context, args []string, stdin string) (string, string, int) {
	outFile := ""
	url := ""
	for i := 0; i < len(args); i++ {
		if args[i] == "-O" && i+1 < len(args) {
			i++
			outFile = args[i]
		} else if !strings.HasPrefix(args[i], "-") && url == "" {
			url = args[i]
		}
	}
	if url == "" {
		return "", "wget: missing URL\n", 2
	}
	if outFile == "" {
		outFile = path.Base(strings.SplitN(url, "?", 2)[0])
	}
	_, errOut, code := s.cmdCurl(ctx, []string{"-s", "-o", outFile, url}, stdin)
	return "", errOut, code
}

// DecodeBase64 is a helper for tests/tools that need to pass binary data.
func DecodeBase64(s string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(s)
}
