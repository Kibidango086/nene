package shell

import (
	"fmt"
	"strings"
)

type linuxRunResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// uuencode encodes data in the traditional uuencode format accepted by
// busybox uudecode inside the Linux VM.
func uuencode(name string, data []byte) string {
	var b strings.Builder
	fmt.Fprintf(&b, "begin 644 %s\n", name)
	for off := 0; off < len(data); off += 45 {
		end := off + 45
		if end > len(data) {
			end = len(data)
		}
		chunk := data[off:end]
		b.WriteByte(byte(32 + len(chunk)))
		for i := 0; i < len(chunk); i += 3 {
			var c0, c1, c2 byte
			c0 = chunk[i]
			if i+1 < len(chunk) {
				c1 = chunk[i+1]
			}
			if i+2 < len(chunk) {
				c2 = chunk[i+2]
			}
			b.WriteByte(uuChar(c0 >> 2))
			b.WriteByte(uuChar((c0&0x03)<<4 | c1>>4))
			b.WriteByte(uuChar((c1&0x0f)<<2 | c2>>6))
			b.WriteByte(uuChar(c2 & 0x3f))
		}
		b.WriteByte('\n')
	}
	b.WriteString("`\nend\n")
	return b.String()
}

func uuChar(v byte) byte {
	c := v + 32
	if c == 32 {
		return '`'
	}
	return c
}
