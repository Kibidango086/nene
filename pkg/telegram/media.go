package telegram

import (
	"encoding/base64"
	"mime"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
)

type telegramPhoto struct {
	URL     string
	Data    []byte
	Name    string
	Caption string
}

type telegramDocument struct {
	URL     string
	Data    []byte
	Name    string
	Caption string
}

type parsedTelegramContent struct {
	Text      string
	Tables    []string
	Photos    []telegramPhoto
	Documents []telegramDocument
}

var (
	mdImageRE  = regexp.MustCompile(`!\[([^\]]*)\]\(([^)\s]+)(?:\s+"[^"]*")?\)`)
	mdLinkRE   = regexp.MustCompile(`\[([^\]]+)\]\(([^)\s]+)(?:\s+"[^"]*")?\)`)
	tableSepRE = regexp.MustCompile(`^\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)+\|?$`)
	barePathRE = regexp.MustCompile(`(?m)(^|[\s(])(/(?:workspace|home|tmp|var|prompts|skills|etc)/[^\s)\]，。；、]+)`)
)

func isVFSRef(ref string) bool {
	if strings.HasPrefix(ref, "vfs:") {
		return true
	}
	if strings.HasPrefix(ref, "/") {
		return true
	}
	return false
}

func isSendableVFSPath(p string) bool {
	clean := path.Clean(p)
	// Never auto-send runtime configuration or state files.
	for _, blocked := range []string{"/etc/", "/var/"} {
		if strings.HasPrefix(clean, blocked) {
			return false
		}
	}
	return clean == "/workspace" || strings.HasPrefix(clean, "/workspace/") ||
		strings.HasPrefix(clean, "/home/") || strings.HasPrefix(clean, "/tmp/") ||
		strings.HasPrefix(clean, "/prompts/") || strings.HasPrefix(clean, "/skills/")
}

func vfsPath(ref string) string {
	ref = strings.TrimPrefix(ref, "vfs:")
	if decoded, err := url.PathUnescape(ref); err == nil {
		ref = decoded
	}
	if !strings.HasPrefix(ref, "/") {
		ref = "/workspace/" + ref
	}
	return ref
}

func looksLikeBase64(s string) bool {
	clean := strings.ReplaceAll(strings.ReplaceAll(s, "\n", ""), "\r", "")
	clean = strings.TrimSpace(clean)
	if len(clean) < 16 {
		return false
	}
	for _, r := range clean {
		if !((r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '+' || r == '/' || r == '=') {
			return false
		}
	}
	return true
}

func mediaKind(data []byte, name string) (mimeType string, isPhoto bool) {
	mimeType = mime.TypeByExtension(strings.ToLower(path.Ext(name)))
	if mimeType == "" {
		mimeType = http.DetectContentType(data)
	}
	mimeType = strings.ToLower(strings.Split(mimeType, ";")[0])
	switch mimeType {
	case "image/jpeg", "image/png", "image/webp":
		return mimeType, true
	case "image/gif":
		// Telegram photos accept GIF too, but documents preserve animation.
		return mimeType, true
	default:
		return mimeType, false
	}
}

func readVFSMedia(ref string, readFile func(string) (string, error)) ([]byte, string, string, bool) {
	if readFile == nil || !isVFSRef(ref) {
		return nil, "", "", false
	}
	p := vfsPath(ref)
	if !isSendableVFSPath(p) {
		return nil, "", "", false
	}
	raw, err := readFile(p)
	if err != nil {
		return nil, "", "", false
	}
	name := path.Base(p)
	var data []byte
	var mimeType string
	if strings.HasPrefix(raw, "data:") {
		comma := strings.Index(raw, ",")
		if comma < 0 {
			return nil, "", "", false
		}
		meta := raw[5:comma]
		payload := raw[comma+1:]
		if strings.Contains(meta, ";base64") {
			b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(payload))
			if err != nil {
				return nil, "", "", false
			}
			data = b
		} else {
			decoded, err := url.QueryUnescape(payload)
			if err != nil {
				decoded = payload
			}
			data = []byte(decoded)
		}
		mimeType = strings.Split(meta, ";")[0]
	} else if strings.HasSuffix(strings.ToLower(name), ".b64") {
		b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(raw))
		if err != nil {
			return nil, "", "", false
		}
		data = b
		name = strings.TrimSuffix(name, ".b64")
	} else if strings.HasSuffix(strings.ToLower(name), ".svg") {
		data = []byte(raw)
	} else if strings.HasPrefix(http.DetectContentType([]byte(raw)), "image/") && looksLikeBase64(raw) {
		b, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(raw), "\n", ""), "\r", ""))
		if err == nil && len(b) > 0 {
			data = b
		} else {
			data = []byte(raw)
		}
	} else {
		data = []byte(raw)
	}
	if len(data) == 0 {
		return nil, "", "", false
	}
	if mimeType == "" {
		mimeType, _ = mediaKind(data, name)
	}
	return data, name, mimeType, true
}

func extractFencedBlocks(text string) (string, []string) {
	re := regexp.MustCompile("(?s)```[^\\n]*\\n?.*?```")
	var blocks []string
	i := 0
	out := re.ReplaceAllStringFunc(text, func(m string) string {
		placeholder := "\x00CODE" + itoa(i) + "\x00"
		i++
		blocks = append(blocks, m)
		return placeholder
	})
	return out, blocks
}

func restoreFencedBlocks(text string, blocks []string) string {
	for i, b := range blocks {
		text = strings.ReplaceAll(text, "\x00CODE"+itoa(i)+"\x00", b)
	}
	return text
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func stripTables(text string) (string, []string) {
	lines := strings.Split(text, "\n")
	var out []string
	var tables []string
	for i := 0; i < len(lines); {
		if strings.Contains(lines[i], "|") && i+1 < len(lines) && tableSepRE.MatchString(strings.TrimSpace(lines[i+1])) {
			start := i
			i += 2
			for i < len(lines) && strings.Contains(lines[i], "|") && strings.TrimSpace(lines[i]) != "" {
				i++
			}
			tables = append(tables, strings.Join(lines[start:i], "\n"))
			continue
		}
		out = append(out, lines[i])
		i++
	}
	return strings.Join(out, "\n"), tables
}

// parseTelegramContent separates prose from Markdown tables, images and VFS
// files so Telegram can deliver tables as images, images as photos, and files
// as documents.
func parseTelegramContent(text string, readFile func(string) (string, error)) parsedTelegramContent {
	res := parsedTelegramContent{}
	protected, codeBlocks := extractFencedBlocks(text)

	protected, res.Tables = stripTables(protected)

	protected = mdImageRE.ReplaceAllStringFunc(protected, func(m string) string {
		parts := mdImageRE.FindStringSubmatch(m)
		if len(parts) < 3 {
			return m
		}
		alt, ref := parts[1], parts[2]
		if strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://") {
			res.Photos = append(res.Photos, telegramPhoto{URL: ref, Caption: alt})
			return ""
		}
		if strings.HasPrefix(ref, "data:image/") {
			comma := strings.Index(ref, ",")
			if comma > 0 && strings.Contains(ref[:comma], ";base64") {
				if b, err := base64.StdEncoding.DecodeString(ref[comma+1:]); err == nil {
					ext := ".png"
					if strings.Contains(ref[:comma], "jpeg") {
						ext = ".jpg"
					} else if strings.Contains(ref[:comma], "webp") {
						ext = ".webp"
					}
					res.Photos = append(res.Photos, telegramPhoto{Data: b, Name: "image" + ext, Caption: alt})
					return ""
				}
			}
			return ""
		}
		if data, name, mimeType, ok := readVFSMedia(ref, readFile); ok {
			if mimeType == "image/svg+xml" || !strings.HasPrefix(mimeType, "image/") {
				res.Documents = append(res.Documents, telegramDocument{Data: data, Name: name, Caption: alt})
			} else {
				res.Photos = append(res.Photos, telegramPhoto{Data: data, Name: name, Caption: alt})
			}
			return ""
		}
		return ""
	})

	protected = mdLinkRE.ReplaceAllStringFunc(protected, func(m string) string {
		parts := mdLinkRE.FindStringSubmatch(m)
		if len(parts) < 3 {
			return m
		}
		label, ref := parts[1], parts[2]
		if !strings.HasPrefix(ref, "vfs:") {
			return m
		}
		if data, name, mimeType, ok := readVFSMedia(ref, readFile); ok {
			if strings.HasPrefix(mimeType, "image/") && mimeType != "image/svg+xml" {
				res.Photos = append(res.Photos, telegramPhoto{Data: data, Name: name, Caption: label})
			} else {
				res.Documents = append(res.Documents, telegramDocument{Data: data, Name: name, Caption: label})
			}
			return label
		}
		return m
	})

	res.Text = restoreFencedBlocks(strings.TrimSpace(protected), codeBlocks)
	return res
}
