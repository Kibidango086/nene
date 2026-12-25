package memory

import (
	"bufio"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/nene-agent/nene/pkg/vfs"
)

const (
	maxLongTermBytes = 1 << 20
	maxDailyBytes    = 1 << 20
	maxPersonBytes   = 256 << 10
)

var dateRE = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// Files is the human-editable file memory store in the OS VFS:
//
//	/home/MEMORY.md   curated long-term memory
//	/home/memory/YYYY-MM-DD.md   daily notes
//	/home/people/<name>.md   people profiles
type Files struct {
	fs   *vfs.FS
	root string
}

func NewFiles(fs *vfs.FS) *Files {
	return &Files{fs: fs, root: "/home"}
}

func (f *Files) Root() string              { return f.root }
func (f *Files) MemoryPath() string        { return path.Join(f.root, "MEMORY.md") }
func (f *Files) notesDir() string          { return path.Join(f.root, "memory") }
func (f *Files) peopleDir() string         { return path.Join(f.root, "people") }
func (f *Files) dailyPath(d string) string { return path.Join(f.notesDir(), d+".md") }

func (f *Files) ReadLongTerm() (string, error) {
	s, err := f.fs.ReadString(f.MemoryPath())
	if errors.Is(err, vfs.ErrNotExist) {
		return "", nil
	}
	return s, err
}

func (f *Files) WriteLongTerm(content string) error {
	if len(content) > maxLongTermBytes {
		return fmt.Errorf("MEMORY.md is too large (%d bytes, max %d)", len(content), maxLongTermBytes)
	}
	return f.fs.WriteString(f.MemoryPath(), content)
}

func (f *Files) AppendLongTerm(text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	existing, err := f.ReadLongTerm()
	if err != nil {
		return err
	}
	if len(existing)+len(text)+8 > maxLongTermBytes {
		return fmt.Errorf("MEMORY.md would exceed %d bytes", maxLongTermBytes)
	}
	var sb strings.Builder
	sb.WriteString(existing)
	if existing != "" && !strings.HasSuffix(existing, "\n") {
		sb.WriteString("\n")
	}
	if existing == "" {
		sb.WriteString("# Memory\n\n")
	}
	sb.WriteString(text)
	if !strings.HasSuffix(text, "\n") {
		sb.WriteString("\n")
	}
	return f.fs.WriteString(f.MemoryPath(), sb.String())
}

func (f *Files) AppendDaily(date, text string) error {
	if date == "" {
		date = time.Now().Format("2006-01-02")
	}
	if !dateRE.MatchString(date) {
		return fmt.Errorf("date must be YYYY-MM-DD")
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	p := f.dailyPath(date)
	existing, err := f.fs.ReadString(p)
	if err != nil && !errors.Is(err, vfs.ErrNotExist) {
		return err
	}
	if len(existing)+len(text)+8 > maxDailyBytes {
		return fmt.Errorf("MEMORY.md would exceed %d bytes", maxLongTermBytes)
	}
	var sb strings.Builder
	sb.WriteString(existing)
	if existing == "" {
		sb.WriteString("# " + date + "\n\n")
	} else if !strings.HasSuffix(existing, "\n") {
		sb.WriteString("\n")
	}
	sb.WriteString(text)
	if !strings.HasSuffix(text, "\n") {
		sb.WriteString("\n")
	}
	return f.fs.WriteString(p, sb.String())
}

func (f *Files) ReadDaily(date string) (string, bool, error) {
	if !dateRE.MatchString(date) {
		return "", false, fmt.Errorf("date must be YYYY-MM-DD")
	}
	s, err := f.fs.ReadString(f.dailyPath(date))
	if errors.Is(err, vfs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return s, true, nil
}

func slugName(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	var b strings.Builder
	lastDash := false
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r > 127:
			b.WriteRune(r)
			lastDash = false
		case r == ' ' || r == '-' || r == '_' || r == '.':
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		out = "person"
	}
	return out
}

func (f *Files) personPath(name string) string {
	return path.Join(f.peopleDir(), slugName(name)+".md")
}

func (f *Files) AppendPerson(name, text string, fields map[string]string) error {
	name = strings.TrimSpace(name)
	text = strings.TrimSpace(text)
	if name == "" || text == "" {
		return fmt.Errorf("name and text are required")
	}
	p := f.personPath(name)
	existing, err := f.fs.ReadString(p)
	if err != nil && !errors.Is(err, vfs.ErrNotExist) {
		return err
	}
	var sb strings.Builder
	if existing == "" {
		sb.WriteString("---\n")
		sb.WriteString("name: " + strings.TrimSpace(name) + "\n")
		keys := make([]string, 0, len(fields))
		for k := range fields {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := strings.TrimSpace(fields[k])
			if v != "" {
				sb.WriteString(k + ": " + v + "\n")
			}
		}
		sb.WriteString("---\n\n")
		sb.WriteString("# " + strings.TrimSpace(name) + "\n\n")
	} else {
		if len(existing)+len(text)+8 > maxPersonBytes {
			return fmt.Errorf("MEMORY.md would exceed %d bytes", maxLongTermBytes)
		}
		sb.WriteString(existing)
		if !strings.HasSuffix(existing, "\n") {
			sb.WriteString("\n")
		}
	}
	line := text
	if !strings.HasPrefix(line, "- ") && !strings.HasPrefix(line, "#") {
		line = "- " + line
	}
	sb.WriteString(line)
	sb.WriteString("\n")
	return f.fs.WriteString(p, sb.String())
}

func (f *Files) ReadPerson(name string) (string, bool, error) {
	s, err := f.fs.ReadString(f.personPath(name))
	if errors.Is(err, vfs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return s, true, nil
}

func parseFrontmatter(content string) map[string]string {
	out := map[string]string{}
	if !strings.HasPrefix(content, "---\n") {
		return out
	}
	rest := content[4:]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return out
	}
	for _, line := range strings.Split(rest[:end], "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		v = strings.Trim(v, `"'`)
		if k != "" {
			out[k] = v
		}
	}
	return out
}

func (f *Files) FindPerson(telegramID, username string) (name, content string, ok bool) {
	username = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(username), "@"))
	for _, n := range f.ListPeople() {
		raw, err := f.fs.ReadString(path.Join(f.peopleDir(), n+".md"))
		if err != nil {
			continue
		}
		fm := parseFrontmatter(raw)
		if telegramID != "" && fm["telegram_id"] == telegramID {
			return n, raw, true
		}
		if username != "" && strings.ToLower(strings.TrimPrefix(fm["username"], "@")) == username {
			return n, raw, true
		}
	}
	return "", "", false
}

func (f *Files) ListNotes() []string {
	entries, err := f.fs.ReadDir(f.notesDir())
	if err != nil {
		return nil
	}
	var dates []string
	for _, e := range entries {
		if e.IsDir {
			continue
		}
		d, ok := strings.CutSuffix(e.Name, ".md")
		if ok && dateRE.MatchString(d) {
			dates = append(dates, d)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(dates)))
	return dates
}

func (f *Files) ListPeople() []string {
	entries, err := f.fs.ReadDir(f.peopleDir())
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if e.IsDir {
			continue
		}
		n, ok := strings.CutSuffix(e.Name, ".md")
		if ok && n != "" {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	return names
}

func (f *Files) Search(query string, limit int) []FileHit {
	terms := strings.Fields(strings.ToLower(query))
	if len(terms) == 0 {
		return nil
	}
	if limit <= 0 {
		limit = 20
	}

	var files []string
	files = append(files, f.MemoryPath())
	for _, d := range f.ListNotes() {
		files = append(files, f.dailyPath(d))
	}
	for _, n := range f.ListPeople() {
		files = append(files, path.Join(f.peopleDir(), n+".md"))
	}

	type lineRef struct {
		path string
		line int
		text string
	}
	var refs []lineRef
	var rows []wordRow
	for _, p := range files {
		content, err := f.fs.ReadString(p)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(strings.NewReader(content))
		sc.Buffer(make([]byte, 64*1024), maxLongTermBytes)
		lineNo := 0
		for sc.Scan() {
			lineNo++
			text := strings.TrimSpace(sc.Text())
			if text == "" {
				continue
			}
			id := fmt.Sprintf("%s:%d", p, lineNo)
			refs = append(refs, lineRef{path: p, line: lineNo, text: text})
			rows = append(rows, wordRow{id: id, text: text})
		}
	}

	byID := make(map[string]lineRef, len(refs))
	for _, r := range refs {
		byID[fmt.Sprintf("%s:%d", r.path, r.line)] = r
	}
	ranked := rankByWords(query, rows)
	hits := make([]FileHit, 0, min(limit, len(ranked)))
	for _, s := range ranked {
		r, ok := byID[s.id]
		if !ok {
			continue
		}
		text := r.text
		if len(text) > 400 {
			text = text[:400] + "…"
		}
		hits = append(hits, FileHit{Path: r.path, Line: r.line, Text: text, Score: s.score})
		if len(hits) >= limit {
			break
		}
	}
	return hits
}

func (f *Files) ContextBlock(now time.Time, telegramID, username string) string {
	var parts []string
	if longTerm, err := f.ReadLongTerm(); err == nil && strings.TrimSpace(longTerm) != "" {
		parts = append(parts, "### MEMORY.md\n"+truncateRunes(longTerm, 6000))
	}
	if now.IsZero() {
		now = time.Now()
	}
	if note, ok, _ := f.ReadDaily(now.Format("2006-01-02")); ok && strings.TrimSpace(note) != "" {
		parts = append(parts, "### Today's note\n"+truncateRunes(note, 2000))
	}
	if name, content, ok := f.FindPerson(telegramID, username); ok {
		parts = append(parts, "### Person: "+name+"\n"+truncateRunes(content, 4000))
	}
	if len(parts) == 0 {
		return ""
	}
	return "## Memory Files\nThe following notes are from your file memory (MEMORY.md, daily notes and people profiles). Use `memory_note` to update them.\n\n" + strings.Join(parts, "\n\n")
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "\n…[truncated]"
}
