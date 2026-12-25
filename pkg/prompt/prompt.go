// Package prompt loads the agent's prompt-adjacent files from the OS VFS:
// AGENTS.md instructions, skills (SKILL.md), prompt templates and @ mentions.
package prompt

import (
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/nene-agent/nene/pkg/vfs"
)

type Template struct {
	Name         string
	Description  string
	ArgumentHint string
	Body         string
	Path         string
}

type Skill struct {
	Name                   string
	Description            string
	Location               string
	Body                   string
	DisableModelInvocation bool
}

type Doc struct {
	Path    string
	Content string
}

type Mention struct {
	Type    string
	Label   string
	Content string
	Path    string
}

type Engine struct {
	fs          *vfs.FS
	WorkDir     string
	AgentsFiles bool
}

func New(fs *vfs.FS, workDir string, agentsFiles bool) *Engine {
	if workDir == "" {
		workDir = "/workspace"
	}
	return &Engine{fs: fs, WorkDir: workDir, AgentsFiles: agentsFiles}
}

func (e *Engine) templateDirs() []string {
	return []string{path.Join(e.WorkDir, ".nene", "prompts"), "/prompts"}
}

func (e *Engine) skillDirs() []string {
	return []string{path.Join(e.WorkDir, ".nene", "skills"), "/skills"}
}

func parseFrontmatter(content string) (map[string]string, string) {
	fm := map[string]string{}
	if !strings.HasPrefix(content, "---\n") {
		return fm, content
	}
	rest := content[4:]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return fm, content
	}
	header := rest[:end]
	body := rest[end+4:]
	body = strings.TrimPrefix(body, "\n")
	for _, line := range strings.Split(header, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		v = strings.Trim(v, `"'`)
		if k != "" {
			fm[strings.ToLower(k)] = v
		}
	}
	return fm, body
}

// Templates returns prompt templates, project ones before global ones.
func (e *Engine) Templates() []Template {
	seen := map[string]bool{}
	var out []Template
	for _, dir := range e.templateDirs() {
		entries, err := e.fs.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			if ent.IsDir {
				continue
			}
			name, ok := strings.CutSuffix(ent.Name, ".md")
			if !ok || name == "" || seen[name] {
				continue
			}
			raw, err := e.fs.ReadString(ent.Path)
			if err != nil {
				continue
			}
			fm, body := parseFrontmatter(raw)
			desc := fm["description"]
			if desc == "" {
				for _, line := range strings.Split(body, "\n") {
					if t := strings.TrimSpace(line); t != "" {
						desc = t
						break
					}
				}
			}
			seen[name] = true
			out = append(out, Template{
				Name:         name,
				Description:  desc,
				ArgumentHint: fm["argument-hint"],
				Body:         strings.TrimRight(body, "\n"),
				Path:         ent.Path,
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (e *Engine) FindTemplate(name string) (Template, bool) {
	for _, t := range e.Templates() {
		if t.Name == name {
			return t, true
		}
	}
	return Template{}, false
}

// Skills returns skills from the project and global folders; of one name the
// first folder wins.
func (e *Engine) Skills() []Skill {
	seen := map[string]bool{}
	var out []Skill
	for _, dir := range e.skillDirs() {
		entries, err := e.fs.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			if !ent.IsDir {
				continue
			}
			loc := path.Join(ent.Path, "SKILL.md")
			raw, err := e.fs.ReadString(loc)
			if err != nil {
				continue
			}
			fm, body := parseFrontmatter(raw)
			name := fm["name"]
			if name == "" {
				name = ent.Name
			}
			desc := fm["description"]
			if desc == "" || seen[name] {
				continue
			}
			seen[name] = true
			out = append(out, Skill{
				Name:                   name,
				Description:            desc,
				Location:               loc,
				Body:                   strings.TrimSpace(body),
				DisableModelInvocation: strings.EqualFold(fm["disable-model-invocation"], "true"),
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (e *Engine) FindSkill(name string) (Skill, bool) {
	for _, s := range e.Skills() {
		if s.Name == name {
			return s, true
		}
	}
	return Skill{}, false
}

// AgentsDocs loads AGENTS.md / CLAUDE.md files from global and workspace paths.
func (e *Engine) AgentsDocs() []Doc {
	if !e.AgentsFiles {
		return nil
	}
	paths := []string{
		"/etc/AGENTS.md",
		"/AGENTS.md",
		path.Join(e.WorkDir, "AGENTS.md"),
		path.Join(e.WorkDir, "CLAUDE.md"),
	}
	seen := map[string]bool{}
	var docs []Doc
	for _, p := range paths {
		if seen[p] {
			continue
		}
		seen[p] = true
		raw, err := e.fs.ReadString(p)
		if err != nil {
			continue
		}
		if t := strings.TrimSpace(raw); t != "" {
			docs = append(docs, Doc{Path: p, Content: t})
		}
	}
	return docs
}

func (e *Engine) SystemSections() string {
	var parts []string
	if docs := e.AgentsDocs(); len(docs) > 0 {
		var sb strings.Builder
		sb.WriteString("## Project Instructions\n")
		total := 0
		for _, d := range docs {
			content := d.Content
			if total+len(content) > 24000 {
				if rem := 24000 - total; rem > 0 {
					content = content[:rem] + "\n…[truncated]"
				} else {
					break
				}
			}
			total += len(content)
			fmt.Fprintf(&sb, "<project_instructions path=%q>\n%s\n</project_instructions>\n", d.Path, content)
		}
		parts = append(parts, strings.TrimRight(sb.String(), "\n"))
	}
	if skills := e.Skills(); len(skills) > 0 {
		var sb strings.Builder
		sb.WriteString("## Skills\nSkills are self-contained instructions you can load when relevant. Read the SKILL.md file with `read_file`, or the user can mention one with `@skill:<name>`.\n\n")
		for _, s := range skills {
			fmt.Fprintf(&sb, "- **%s**: %s (location: %s)\n", s.Name, s.Description, s.Location)
		}
		parts = append(parts, strings.TrimRight(sb.String(), "\n"))
	}
	return strings.Join(parts, "\n\n")
}

// ExpandTemplate fills $1, $@, $ARGUMENTS, ${@:N} and ${N:-default}.
func ExpandTemplate(t Template, argLine string) string {
	args := splitArgs(argLine)
	body := t.Body
	var b strings.Builder
	for i := 0; i < len(body); {
		if body[i] != '$' {
			b.WriteByte(body[i])
			i++
			continue
		}
		rest := body[i:]
		switch {
		case strings.HasPrefix(rest, "$ARGUMENTS"):
			b.WriteString(argLine)
			i += len("$ARGUMENTS")
		case strings.HasPrefix(rest, "$@"):
			b.WriteString(argLine)
			i += len("$@")
		case strings.HasPrefix(rest, "${"):
			end := strings.IndexByte(rest, '}')
			if end < 0 {
				b.WriteByte('$')
				i++
				continue
			}
			expr := rest[2:end]
			b.WriteString(evalBraced(expr, args))
			i += end + 1
		case len(rest) >= 2 && rest[1] >= '1' && rest[1] <= '9':
			idx := int(rest[1] - '1')
			if idx < len(args) {
				b.WriteString(args[idx])
			}
			i += 2
		default:
			b.WriteByte('$')
			i++
		}
	}
	return b.String()
}

func evalBraced(expr string, args []string) string {
	if strings.HasPrefix(expr, "@:") {
		n := atoiDefault(expr[2:], 1)
		if n < 1 {
			n = 1
		}
		if n > len(args) {
			return ""
		}
		return strings.Join(args[n-1:], " ")
	}
	numPart, def, hasDef := strings.Cut(expr, ":-")
	n := atoiDefault(numPart, 1)
	if n < 1 {
		n = 1
	}
	if n <= len(args) && args[n-1] != "" {
		return args[n-1]
	}
	if hasDef {
		return def
	}
	return ""
}

func atoiDefault(s string, def int) int {
	n := 0
	if s == "" {
		return def
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return def
		}
		n = n*10 + int(r-'0')
	}
	return n
}

func splitArgs(line string) []string {
	var args []string
	var cur strings.Builder
	var quote rune
	has := false
	for _, r := range line {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
			has = true
		case r == '"' || r == '\'':
			quote = r
			has = true
		case r == ' ' || r == '\t' || r == '\n':
			if has {
				args = append(args, cur.String())
				cur.Reset()
				has = false
			}
		default:
			cur.WriteRune(r)
			has = true
		}
	}
	if has {
		args = append(args, cur.String())
	}
	return args
}

var mentionRE = regexp.MustCompile(`@(file|skill|person|memory):("[^"]+"|[^\s]+)`)

const (
	maxMentions     = 20
	maxMentionChars = 50 * 1024
	maxMentionTotal = 200 * 1024
	maxMentionLines = 2000
)

func (e *Engine) ExpandMentions(text string, extra func(kind, arg string) (string, bool)) (string, []Mention) {
	matches := mentionRE.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return text, nil
	}
	var mentions []Mention
	seen := map[string]bool{}
	total := 0
	for _, m := range matches {
		if len(mentions) >= maxMentions {
			break
		}
		kind := m[1]
		arg := strings.Trim(m[2], `"`)
		key := kind + ":" + arg
		if seen[key] {
			continue
		}
		seen[key] = true

		var content string
		var label, filePath string
		switch kind {
		case "file":
			filePath = arg
			if !strings.HasPrefix(filePath, "/") {
				filePath = path.Join(e.WorkDir, filePath)
			}
			raw, err := e.fs.ReadString(filePath)
			if err != nil {
				content = "failed: " + err.Error()
			} else {
				content = truncateLines(raw, maxMentionLines, maxMentionChars)
			}
			label = arg
		case "skill":
			if s, ok := e.FindSkill(arg); ok {
				content = s.Body
				filePath = s.Location
				label = s.Name
			} else {
				content = "failed: skill not found"
				label = arg
			}
		case "person", "memory":
			label = arg
			if extra != nil {
				if c, ok := extra(kind, arg); ok {
					content = c
				} else {
					content = "failed: not found"
				}
			} else {
				content = "failed: not available"
			}
		}
		if total+len(content) > maxMentionTotal {
			content = content[:max(0, maxMentionTotal-total)] + "\n…[cut: mention budget reached]"
		}
		total += len(content)
		mentions = append(mentions, Mention{Type: kind, Label: label, Content: content, Path: filePath})
	}
	if len(mentions) == 0 {
		return text, nil
	}

	var sb strings.Builder
	sb.WriteString(text)
	sb.WriteString("\n\n")
	for i, m := range mentions {
		if m.Path != "" {
			fmt.Fprintf(&sb, "<mention n=%q type=%q label=%q path=%q>\n%s\n</mention>\n", fmt.Sprint(i+1), m.Type, m.Label, m.Path, m.Content)
		} else {
			fmt.Fprintf(&sb, "<mention n=%q type=%q label=%q>\n%s\n</mention>\n", fmt.Sprint(i+1), m.Type, m.Label, m.Content)
		}
	}
	return strings.TrimRight(sb.String(), "\n"), mentions
}

func truncateLines(s string, maxLines, maxChars int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > maxLines {
		lines = lines[:maxLines]
		s = strings.Join(lines, "\n") + "\n…[truncated: too many lines]"
	}
	if len(s) > maxChars {
		s = s[:maxChars] + "\n…[truncated]"
	}
	return s
}
