package tool

import (
	"fmt"
	"path"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/nene-agent/nene/pkg/vfs"
)

const (
	// modelOutputBudget is how many characters of a tool result the model sees.
	modelOutputBudget = 20000
	// archiveOutputLimit caps the full output saved to the VFS.
	archiveOutputLimit = 4_000_000
)

var (
	ansiRe         = regexp.MustCompile(`\x1b(?:[@-Z\\-_]|\[[0-?]*[ -/]*[@-~])`)
	secretPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\b(authorization["']?[\s]*[:=][\s]*["']?(?:bearer|token)[\s]+)([^\s"',}]{8,})`),
		regexp.MustCompile(`\b(sk-[A-Za-z0-9_\-]{12,})`),
		regexp.MustCompile(`(?i)\b((?:api[_-]?key|apikey|access[_-]?token|secret|password|passwd|token)["']?[\s]*[=:][\s]*["']?)([^\s"',}]{6,})`),
		regexp.MustCompile(`\b(Bearer\s+)([A-Za-z0-9._\-]{12,})`),
		regexp.MustCompile(`\b(gh[pousr]_[A-Za-z0-9]{20,})`),
		regexp.MustCompile(`\b(AKIA[0-9A-Z]{16})\b`),
	}
	archiveSeq uint64
)

func maskSecretValue(v string, keep int) string {
	r := []rune(v)
	if keep > len(r) {
		keep = len(r)
	}
	if keep <= 0 {
		return "…[redacted]"
	}
	return string(r[:keep]) + "…[redacted]"
}

// redactSecrets masks credentials in tool output and archived output. It covers
// Authorization headers, Bearer tokens, sk- keys, keyed api_key/token/password
// values and common cloud/GitHub token shapes.
func redactSecrets(text string) string {
	if text == "" {
		return text
	}
	out := text
	// Authorization: Bearer xxx
	out = secretPatterns[0].ReplaceAllStringFunc(out, func(m string) string {
		g := secretPatterns[0].FindStringSubmatch(m)
		if len(g) < 3 || strings.Contains(g[2], "[redacted]") {
			return m
		}
		return g[1] + maskSecretValue(g[2], 4)
	})
	out = secretPatterns[1].ReplaceAllStringFunc(out, func(m string) string {
		if strings.Contains(m, "[redacted]") {
			return m
		}
		return maskSecretValue(m, 5)
	})
	out = secretPatterns[2].ReplaceAllStringFunc(out, func(m string) string {
		g := secretPatterns[2].FindStringSubmatch(m)
		if len(g) < 3 || strings.Contains(g[2], "[redacted]") {
			return m
		}
		lower := strings.ToLower(g[2])
		if lower == "true" || lower == "false" || lower == "null" || lower == "none" {
			return m
		}
		return g[1] + maskSecretValue(g[2], 3)
	})
	out = secretPatterns[3].ReplaceAllStringFunc(out, func(m string) string {
		g := secretPatterns[3].FindStringSubmatch(m)
		if len(g) < 3 || strings.Contains(g[2], "[redacted]") {
			return m
		}
		return g[1] + maskSecretValue(g[2], 4)
	})
	out = secretPatterns[4].ReplaceAllStringFunc(out, func(m string) string {
		if strings.Contains(m, "[redacted]") {
			return m
		}
		return maskSecretValue(m, 6)
	})
	out = secretPatterns[5].ReplaceAllStringFunc(out, func(m string) string {
		if strings.Contains(m, "[redacted]") {
			return m
		}
		return maskSecretValue(m, 4)
	})
	return out
}

// normalizeToolOutput strips ANSI escape sequences, normalizes line endings and
// collapses carriage-return progress redraws to their last frame.
func normalizeToolOutput(text string) string {
	if text == "" {
		return text
	}
	s := ansiRe.ReplaceAllString(text, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if !strings.Contains(line, "\r") {
			out = append(out, line)
			continue
		}
		frames := strings.Split(line, "\r")
		nonEmpty := 0
		for _, f := range frames {
			if strings.TrimSpace(f) != "" {
				nonEmpty++
			}
		}
		last := frames[len(frames)-1]
		if nonEmpty > 1 {
			last = fmt.Sprintf("%s [%d progress redraws collapsed]", last, nonEmpty-1)
		}
		out = append(out, last)
	}
	return strings.Join(out, "\n")
}

func clipOutputForModel(text string, budget int) (string, int) {
	n := utf8.RuneCountInString(text)
	if budget <= 0 || n <= budget {
		return text, 0
	}
	runes := []rune(text)
	headBudget := budget * 3 / 10
	tailBudget := budget - headBudget
	elided := n - headBudget - tailBudget
	marker := fmt.Sprintf("\n... [%d chars omitted in the middle] ...\n", elided)
	return string(runes[:headBudget]) + marker + string(runes[n-tailBudget:]), elided
}

func archiveToolOutput(fs *vfs.FS, toolName, text string) string {
	if fs == nil || text == "" {
		return ""
	}
	dir := "/workspace/.nene/tool-output"
	if err := fs.MkdirAll(dir); err != nil {
		return ""
	}
	archived, _ := clipOutputForModel(text, archiveOutputLimit)
	seq := atomic.AddUint64(&archiveSeq, 1)
	name := fmt.Sprintf("%s-%d-%d.txt", sanitizeFileName(toolName), time.Now().UnixMilli(), seq)
	p := path.Join(dir, name)
	if err := fs.WriteString(p, archived); err != nil {
		return ""
	}
	return p
}

func sanitizeFileName(s string) string {
	s = strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, s)
	if s == "" {
		return "tool"
	}
	return s
}

// SanitizeResult makes any tool result safe and useful for the model: liveness
// (loud errors kept, redacted credentials), normalized output, middle-clipped
// with the full redacted text archived in the VFS so the model can grep it.
func SanitizeResult(fs *vfs.FS, toolName string, res Result) Result {
	text := res.Content
	if res.IsError && strings.TrimSpace(text) == "" {
		text = toolName + ": tool execution failed"
	}
	text = normalizeToolOutput(text)
	text = redactSecrets(text)
	if n := utf8.RuneCountInString(text); n > modelOutputBudget {
		runes := []rune(text)
		headBudget := modelOutputBudget * 3 / 10
		tailBudget := modelOutputBudget - headBudget
		elided := n - headBudget - tailBudget
		archive := archiveToolOutput(fs, toolName, text)
		notice := fmt.Sprintf("... [%d chars omitted from the middle; ", elided)
		if archive != "" {
			notice += "full output saved to " + archive + " (use read_file/grep if needed)] ..."
		} else {
			notice += "output too long to archive] ..."
		}
		text = string(runes[:headBudget]) + "\n" + notice + "\n" + string(runes[n-tailBudget:])
	}
	res.Content = text
	return res
}
