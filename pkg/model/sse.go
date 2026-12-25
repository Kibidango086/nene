package model

import (
	"bufio"
	"bytes"
	"io"
	"strings"
)

// SSEEvent is one server-sent event (eventsource-parser semantics).
type SSEEvent struct {
	Event string
	ID    string
	Data  string
}

// ParseSSE reads a text/event-stream from r and calls yield for every
// dispatched event. If yield returns false parsing stops. A trailing event
// without a blank line is dropped, per the SSE specification.
func ParseSSE(r io.Reader, yield func(SSEEvent) bool) error {
	br := bufio.NewReaderSize(r, 64*1024)
	var data strings.Builder
	hasData := false
	ev := SSEEvent{}
	first := true

	dispatch := func() bool {
		if !hasData {
			ev = SSEEvent{ID: ev.ID}
			return true
		}
		e := SSEEvent{Event: ev.Event, ID: ev.ID, Data: data.String()}
		data.Reset()
		hasData = false
		ev = SSEEvent{ID: ev.ID}
		return yield(e)
	}

	for {
		line, err := readSSELine(br)
		if len(line) > 0 || err == nil {
			if first {
				line = strings.TrimPrefix(line, "\uFEFF")
				first = false
			}
			if line == "" {
				if !dispatch() {
					return nil
				}
			} else if !strings.HasPrefix(line, ":") {
				field, value := line, ""
				if i := strings.IndexByte(line, ':'); i >= 0 {
					field, value = line[:i], line[i+1:]
					value = strings.TrimPrefix(value, " ")
				}
				switch field {
				case "data":
					if hasData {
						data.WriteByte('\n')
					}
					data.WriteString(value)
					hasData = true
				case "event":
					ev.Event = value
				case "id":
					if !strings.Contains(value, "\x00") {
						ev.ID = value
					}
				}
			}
		}
		if err != nil {
			if err != io.EOF {
				return err
			}
			// Drop an incomplete trailing event, matching eventsource-parser.
			return nil
		}
	}
}

// readSSELine reads a line terminated by \n, \r\n or \r.
func readSSELine(br *bufio.Reader) (string, error) {
	var buf bytes.Buffer
	for {
		b, err := br.ReadByte()
		if err != nil {
			if buf.Len() > 0 {
				return buf.String(), io.EOF
			}
			return "", err
		}
		if b == '\n' {
			return buf.String(), nil
		}
		if b == '\r' {
			if nb, err := br.Peek(1); err == nil && nb[0] == '\n' {
				br.ReadByte()
			}
			return buf.String(), nil
		}
		buf.WriteByte(b)
	}
}
