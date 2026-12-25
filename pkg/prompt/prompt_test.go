package prompt

import (
	"strings"
	"testing"

	"github.com/nene-agent/nene/pkg/vfs"
)

func newEngine(t *testing.T) (*Engine, *vfs.FS) {
	t.Helper()
	fs, err := vfs.New(vfs.NewMemoryBackend())
	if err != nil {
		t.Fatal(err)
	}
	write := func(p, s string) {
		if err := fs.WriteString(p, s); err != nil {
			t.Fatal(err)
		}
	}
	write("/workspace/.nene/prompts/release.md", "---\ndescription: Cut a release\nargument-hint: <version>\n---\nRelease $1 now.\nAll: $ARGUMENTS\nRest: ${@:2}\nDefault: ${3:-patch}")
	write("/prompts/greet.md", "Hello $1 and $@")
	write("/workspace/AGENTS.md", "project rules")
	write("/etc/AGENTS.md", "global rules")
	write("/skills/deploy/SKILL.md", "---\nname: deploy\ndescription: Deploy things\n---\nDeploy steps")
	write("/workspace/.nene/skills/deploy/SKILL.md", "---\nname: deploy\ndescription: Project deploy\n---\nProject steps")
	write("/workspace/.nene/skills/nodesc/SKILL.md", "no frontmatter")
	write("/workspace/notes.txt", "file body here")
	return New(fs, "/workspace", true), fs
}

func TestTemplatesAndExpansion(t *testing.T) {
	e, _ := newEngine(t)
	if got := len(e.Templates()); got != 2 {
		t.Fatalf("templates = %d, want 2", got)
	}
	rel, ok := e.FindTemplate("release")
	if !ok || rel.Description != "Cut a release" || rel.ArgumentHint != "<version>" {
		t.Fatalf("release template = %#v, %v", rel, ok)
	}
	out := ExpandTemplate(rel, "v1.2 minor")
	for _, want := range []string{"Release v1.2 now.", "All: v1.2 minor", "Rest: minor", "Default: patch"} {
		if !strings.Contains(out, want) {
			t.Errorf("expanded template missing %q:\n%s", want, out)
		}
	}
	greet, _ := e.FindTemplate("greet")
	if out := ExpandTemplate(greet, "Alice"); !strings.Contains(out, "Hello Alice and Alice") {
		t.Errorf("greet = %q", out)
	}
}

func TestSkillsAndAgentsDocs(t *testing.T) {
	e, _ := newEngine(t)
	skills := e.Skills()
	if len(skills) != 1 || skills[0].Description != "Project deploy" {
		t.Fatalf("skills = %#v", skills)
	}
	docs := e.AgentsDocs()
	if len(docs) < 2 {
		t.Fatalf("agents docs = %#v", docs)
	}
	sections := e.SystemSections()
	if !strings.Contains(sections, "global rules") || !strings.Contains(sections, "project rules") || !strings.Contains(sections, "**deploy**") {
		t.Errorf("system sections:\n%s", sections)
	}
}

func TestExpandMentions(t *testing.T) {
	e, _ := newEngine(t)
	extra := func(kind, arg string) (string, bool) {
		if kind == "person" && arg == "alice" {
			return "Alice likes tea", true
		}
		return "", false
	}
	out, mentions := e.ExpandMentions("please read @file:notes.txt and @skill:deploy and @person:alice and @person:bob", extra)
	if len(mentions) != 4 {
		t.Fatalf("mentions = %#v", mentions)
	}
	for _, want := range []string{"<mention", "file body here", "Project steps", "Alice likes tea", "failed: not found"} {
		if !strings.Contains(out, want) {
			t.Errorf("expanded missing %q:\n%s", want, out)
		}
	}
}
