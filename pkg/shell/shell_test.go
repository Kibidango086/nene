package shell

import (
	"context"
	"strings"
	"testing"

	"github.com/nene-agent/nene/pkg/vfs"
)

func newShell(t *testing.T) *Shell {
	t.Helper()
	fs, err := vfs.New(vfs.NewMemoryBackend())
	if err != nil {
		t.Fatal(err)
	}
	return New(fs)
}

func run(t *testing.T, sh *Shell, cmd string) string {
	t.Helper()
	out, code := sh.Run(context.Background(), cmd)
	if code != 0 {
		t.Fatalf("command %q exited %d: %s", cmd, code, out)
	}
	return out
}

func TestShellFileCommands(t *testing.T) {
	sh := newShell(t)
	if got := strings.TrimSpace(run(t, sh, "pwd")); got != "/workspace" {
		t.Fatalf("pwd = %q", got)
	}
	run(t, sh, "mkdir -p src/pkg")
	run(t, sh, "echo hello world > src/a.txt")
	if got := strings.TrimSpace(run(t, sh, "cat src/a.txt")); got != "hello world" {
		t.Fatalf("cat = %q", got)
	}
	run(t, sh, "printf 'line1\\nline2\\nline3\\n' > src/b.txt")
	if got := strings.TrimSpace(run(t, sh, "head -n 2 src/b.txt")); got != "line1\nline2" {
		t.Fatalf("head = %q", got)
	}
	if got := strings.TrimSpace(run(t, sh, "tail -n 1 src/b.txt")); got != "line3" {
		t.Fatalf("tail = %q", got)
	}
	if got := strings.TrimSpace(run(t, sh, "wc -l src/b.txt")); !strings.HasPrefix(got, "3 ") {
		t.Fatalf("wc = %q", got)
	}
	run(t, sh, "cp src/a.txt src/c.txt")
	run(t, sh, "mv src/c.txt src/d.txt")
	if got := strings.TrimSpace(run(t, sh, "ls src")); !strings.Contains(got, "d.txt") || !strings.Contains(got, "a.txt") {
		t.Fatalf("ls = %q", got)
	}
	if got := strings.TrimSpace(run(t, sh, "basename src/a.txt")); got != "a.txt" {
		t.Fatalf("basename = %q", got)
	}
	if got := strings.TrimSpace(run(t, sh, "dirname src/a.txt")); got != "src" {
		t.Fatalf("dirname = %q", got)
	}
	if got := strings.TrimSpace(run(t, sh, "find . -name '*.txt'")); !strings.Contains(got, "/workspace/src/a.txt") {
		t.Fatalf("find = %q", got)
	}
	if got := run(t, sh, "grep -n line2 src/b.txt"); !strings.Contains(got, "2:line2") {
		t.Fatalf("grep = %q", got)
	}
	run(t, sh, "rm src/d.txt")
	if _, code := sh.Run(context.Background(), "cat src/d.txt"); code == 0 {
		t.Fatal("file should be removed")
	}
}

func TestShellPipesRedirectsAndEnv(t *testing.T) {
	sh := newShell(t)
	run(t, sh, "printf 'b\\na\\nc\\na\\n' > list.txt")
	out := run(t, sh, "sort list.txt | uniq -c")
	if !strings.Contains(out, "2 a") || !strings.Contains(out, "1 b") {
		t.Fatalf("sort|uniq = %q", out)
	}
	out = run(t, sh, "cat list.txt | tr a-z A-Z | head -n 1")
	if strings.TrimSpace(out) != "B" {
		t.Fatalf("pipeline = %q", out)
	}
	run(t, sh, "echo one > out.txt && echo two >> out.txt")
	if got := strings.TrimSpace(run(t, sh, "cat out.txt")); got != "one\ntwo" {
		t.Fatalf("redirect append = %q", got)
	}
	if got := strings.TrimSpace(run(t, sh, "export GREET=hi && echo $GREET")); got != "hi" {
		t.Fatalf("env = %q", got)
	}
	if got := strings.TrimSpace(run(t, sh, "echo a:b:c | cut -d : -f 2")); got != "b" {
		t.Fatalf("cut = %q", got)
	}
	if got := strings.TrimSpace(run(t, sh, "echo hello | sed 's/hello/world/g'")); got != "world" {
		t.Fatalf("sed = %q", got)
	}
	if got := strings.TrimSpace(run(t, sh, "seq 1 3 | tail -n 1")); got != "3" {
		t.Fatalf("seq = %q", got)
	}
	if got := strings.TrimSpace(run(t, sh, "test -f out.txt && echo yes")); got != "yes" {
		t.Fatalf("test = %q", got)
	}
	// cd persists in the shell state
	run(t, sh, "mkdir sub")
	run(t, sh, "cd sub")
	if got := strings.TrimSpace(run(t, sh, "pwd")); got != "/workspace/sub" {
		t.Fatalf("cd = %q", got)
	}
	if _, code := sh.Run(context.Background(), "false"); code != 1 {
		t.Fatal("false should exit 1")
	}
	if _, code := sh.Run(context.Background(), "no_such_command"); code != 127 {
		t.Fatal("unknown command should exit 127")
	}
}

func TestShellMisc(t *testing.T) {
	sh := newShell(t)
	for _, cmd := range []string{"uname -a", "whoami", "id", "hostname", "date +%F", "uptime", "df", "ps", "tree", "du -h", "stat /workspace", "help"} {
		if out := run(t, sh, cmd); strings.TrimSpace(out) == "" {
			t.Errorf("%q produced no output", cmd)
		}
	}
}

func TestShellAdvancedFeatures(t *testing.T) {
	sh := newShell(t)
	// command substitution and arithmetic expansion
	if got := strings.TrimSpace(run(t, sh, "echo $(echo hi)")); got != "hi" {
		t.Fatalf("command substitution = %q", got)
	}
	if got := strings.TrimSpace(run(t, sh, "echo $((2+3*4))")); got != "14" {
		t.Fatalf("arithmetic expansion = %q", got)
	}
	if got := strings.TrimSpace(run(t, sh, "echo $(echo $(echo nested))")); got != "nested" {
		t.Fatalf("nested substitution = %q", got)
	}
	// byte/char ranges
	run(t, sh, "printf 'abcdef\\nsecondline\\n' > bytes.txt")
	if got := run(t, sh, "head -c 3 bytes.txt"); got != "abc" {
		t.Fatalf("head -c = %q", got)
	}
	if got := run(t, sh, "tail -c 3 bytes.txt"); got != "ne\n" {
		t.Fatalf("tail -c = %q", got)
	}
	if got := strings.TrimSpace(run(t, sh, "head -n 1 bytes.txt | cut -c 2-4")); got != "bcd" {
		t.Fatalf("cut -c = %q", got)
	}
	// grep -c and fail loud
	if got := strings.TrimSpace(run(t, sh, "printf 'a\\nb\\na\\n' > g.txt && grep -c a g.txt")); got != "2" {
		t.Fatalf("grep -c = %q", got)
	}
	if _, code := sh.Run(context.Background(), "grep a /no/such/file"); code == 0 {
		t.Fatal("grep missing file should fail")
	}
	if _, code := sh.Run(context.Background(), "find /no/such/dir -type f"); code == 0 {
		t.Fatal("find missing root should fail")
	}
	// sed -E
	if got := strings.TrimSpace(run(t, sh, "printf 'abc123\\n' | sed -E 's/([a-z]+)([0-9]+)/\\2-\\1/'")); got != "123-abc" {
		t.Fatalf("sed -E = %q", got)
	}
	// stat -c
	if got := strings.TrimSpace(run(t, sh, "stat -c %s bytes.txt")); got == "" || strings.Contains(got, "No such") {
		t.Fatalf("stat -c = %q", got)
	}
	// json and jq
	run(t, sh, `printf '{"a":{"b":[1,2]},"name":"nene"}' > data.json`)
	if got := strings.TrimSpace(run(t, sh, "json get .a.b[1] data.json")); got != "2" {
		t.Fatalf("json get = %q", got)
	}
	if got := strings.TrimSpace(run(t, sh, "json get .name data.json")); got != "nene" {
		t.Fatalf("json get string = %q", got)
	}
	run(t, sh, "json set .a.b[0] 9 data.json")
	if got := strings.TrimSpace(run(t, sh, "jq -r .a.b[0] data.json")); got != "9" {
		t.Fatalf("json set/jq = %q", got)
	}
	if got := strings.TrimSpace(run(t, sh, "json keys .a data.json")); got != "b" {
		t.Fatalf("json keys = %q", got)
	}
	// awk
	run(t, sh, "printf 'alice 10\\nbob 20\\ncarol 5\\n' > scores.txt")
	if got := strings.TrimSpace(run(t, sh, "awk '{sum+=$2} END {print sum}' scores.txt")); got != "35" {
		t.Fatalf("awk sum = %q", got)
	}
	if got := strings.TrimSpace(run(t, sh, "awk '$2 > 10 {print $1}' scores.txt")); got != "bob" {
		t.Fatalf("awk filter = %q", got)
	}
	if got := strings.TrimSpace(run(t, sh, "awk 'BEGIN {for(i=1;i<=3;i++) printf \"%d \", i}'")); got != "1 2 3" {
		t.Fatalf("awk for/printf = %q", got)
	}
	// diff -u
	run(t, sh, "printf 'one\\ntwo\\nthree\\n' > a.txt")
	run(t, sh, "printf 'one\\nTWO\\nthree\\n' > b.txt")
	out, code := sh.Run(context.Background(), "diff -u a.txt b.txt")
	if code != 1 || !strings.Contains(out, "-two") || !strings.Contains(out, "+TWO") {
		t.Fatalf("diff = code %d out %q", code, out)
	}
	// tar create/list/extract
	run(t, sh, "mkdir -p arc/sub && echo hello > arc/sub/x.txt")
	run(t, sh, "tar -czf test.tar.gz arc")
	if got := strings.TrimSpace(run(t, sh, "tar -tzf test.tar.gz")); !strings.Contains(got, "arc/sub/x.txt") {
		t.Fatalf("tar list = %q", got)
	}
	run(t, sh, "mkdir out && tar -xzf test.tar.gz -C out")
	if got := strings.TrimSpace(run(t, sh, "cat out/arc/sub/x.txt")); got != "hello" {
		t.Fatalf("tar extract = %q", got)
	}
	// help --json
	manifest := run(t, sh, "help --json")
	if !strings.Contains(manifest, `"max_file_bytes"`) || !strings.Contains(manifest, `"command_substitution": true`) {
		t.Fatalf("help --json = %q", manifest[:200])
	}
	// quota error + append
	if _, code := sh.Run(context.Background(), "seq 1 12000000 > big.txt"); code == 0 {
		t.Fatal("large file should exceed quota")
	}
	if _, code := sh.Run(context.Background(), "wc -l big.txt"); code == 0 {
		t.Fatal("failed write should not leave a partial file")
	}
	run(t, sh, "printf 'a' > chunk.txt")
	run(t, sh, "printf 'b' >> chunk.txt")
	run(t, sh, "printf 'c' >> chunk.txt")
	if got := strings.TrimSpace(run(t, sh, "cat chunk.txt")); got != "abc" {
		t.Fatalf("append chunks = %q", got)
	}
}

func TestShellFdRedirection2To1(t *testing.T) {
	sh := newShell(t)
	out, code := sh.Run(context.Background(), "cat /missing 2>&1 | head -n 1")
	if code != 0 || !strings.Contains(out, "missing") {
		t.Fatalf("2>&1 pipe = code %d out %q", code, out)
	}
	// Make sure fd tokens are not treated as filenames/arguments.
	lsOut := run(t, sh, "ls")
	if strings.Contains(lsOut, "&1") || strings.Contains(lsOut, "2") {
		t.Fatalf("redirection leaked into files: %q", lsOut)
	}
	// Both stdout and stderr redirected into the same file.
	sh.Run(context.Background(), "cat /missing > both.txt 2>&1")
	data := run(t, sh, "cat both.txt")
	if !strings.Contains(data, "missing") {
		t.Fatalf("both.txt = %q", data)
	}
	// 1>&2 sends stdout to stderr and does not create files.
	out, code = sh.Run(context.Background(), "echo oops 1>&2")
	if code != 0 || !strings.Contains(out, "oops") {
		t.Fatalf("1>&2 = code %d out %q", code, out)
	}
}

func TestQuotaBreakdownAndReclaim(t *testing.T) {
	sh := newShell(t)
	run(t, sh, "printf '12345' > /tmp/q.txt && mkdir -p /workspace/q && printf 'abc' > /workspace/q/a.txt")
	out := run(t, sh, "quota")
	for _, want := range []string{"user_disk_roots=/workspace,/home,/tmp,/mnt", "/workspace=3", "/tmp=5", "system_partition_roots=/etc,/var,/prompts,/skills"} {
		if !strings.Contains(out, want) {
			t.Errorf("quota missing %q:\n%s", want, out)
		}
	}
	run(t, sh, "rm -f /tmp/q.txt /workspace/q/a.txt")
	out = run(t, sh, "quota")
	for _, want := range []string{"/tmp=0", "/workspace=0", "user_disk_used_bytes=0"} {
		if !strings.Contains(out, want) {
			t.Errorf("quota after delete missing %q:\n%s", want, out)
		}
	}
}
