//go:build js && wasm

package netbridge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall/js"
	"time"
)

type headerResult struct {
	status int
	header http.Header
	err    error
}

type streamState struct {
	mu       sync.Mutex
	chunks   [][]byte
	finished bool
	err      error
	headers  *headerResult
	notify   chan struct{}
	closed   bool
	ctx      context.Context
	id       string
	timer    *time.Timer
}

func newStreamState(ctx context.Context, id string) *streamState {
	return &streamState{notify: make(chan struct{}), ctx: ctx, id: id}
}

func (s *streamState) signalLocked() {
	close(s.notify)
	s.notify = make(chan struct{})
}

func (s *streamState) appendChunk(data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	s.chunks = append(s.chunks, cp)
	s.signalLocked()
}

func removeStream(id string) {
	streamsMu.Lock()
	delete(streams, id)
	streamsMu.Unlock()
}

func (s *streamState) finish(err error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if err != nil {
		s.err = err
	}
	s.finished = true
	if s.timer != nil {
		s.timer.Stop()
	}
	s.signalLocked()
	s.mu.Unlock()
	removeStream(s.id)
}

func (s *streamState) setHeaders(status int, header http.Header) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.headers == nil {
		s.headers = &headerResult{status: status, header: header}
		s.signalLocked()
	}
}

func (s *streamState) waitHeaders(ctx context.Context) (*headerResult, error) {
	for {
		s.mu.Lock()
		if s.headers != nil {
			h := s.headers
			s.mu.Unlock()
			return h, nil
		}
		if s.err != nil {
			err := s.err
			s.mu.Unlock()
			return nil, err
		}
		if s.finished {
			s.mu.Unlock()
			return nil, errors.New("network request finished without response headers")
		}
		notify := s.notify
		s.mu.Unlock()
		select {
		case <-notify:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (s *streamState) Read(p []byte) (int, error) {
	for {
		s.mu.Lock()
		if len(s.chunks) > 0 {
			chunk := s.chunks[0]
			n := copy(p, chunk)
			if n == len(chunk) {
				s.chunks = s.chunks[1:]
			} else {
				s.chunks[0] = chunk[n:]
			}
			s.mu.Unlock()
			return n, nil
		}
		if s.finished {
			err := s.err
			s.mu.Unlock()
			if err != nil {
				return 0, err
			}
			return 0, io.EOF
		}
		if s.closed {
			s.mu.Unlock()
			return 0, io.ErrClosedPipe
		}
		notify := s.notify
		s.mu.Unlock()
		select {
		case <-notify:
		case <-s.ctx.Done():
			s.abort()
			return 0, s.ctx.Err()
		}
	}
}

func (s *streamState) abort() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.finished = true
	s.err = context.Canceled
	if s.timer != nil {
		s.timer.Stop()
	}
	s.signalLocked()
	s.mu.Unlock()
	removeStream(s.id)
	host := js.Global().Get("neneHost")
	if !host.IsUndefined() && !host.IsNull() {
		if fn := host.Get("netAbort"); fn.Type() == js.TypeFunction {
			fn.Invoke(s.id)
		}
	}
}

type streamBody struct {
	state *streamState
}

func (b *streamBody) Read(p []byte) (int, error) { return b.state.Read(p) }
func (b *streamBody) Close() error {
	b.state.abort()
	return nil
}

type jsTransport struct {
	timeout time.Duration
}

var (
	callbacksOnce sync.Once
	streamsMu     sync.Mutex
	streams       = map[string]*streamState{}
	reqCounter    uint64
)

func ensureCallbacks() {
	callbacksOnce.Do(func() {
		js.Global().Set("neneNetOnHeaders", js.FuncOf(func(this js.Value, args []js.Value) any {
			if len(args) < 3 {
				return nil
			}
			id := args[0].String()
			status := args[1].Int()
			headers := http.Header{}
			raw := args[2]
			if raw.Type() == js.TypeObject {
				keys := js.Global().Get("Object").Call("keys", raw)
				for i := 0; i < keys.Length(); i++ {
					k := keys.Index(i).String()
					v := raw.Get(k)
					if v.Type() == js.TypeString {
						headers.Set(k, v.String())
					} else if v.Type() == js.TypeObject {
						for j := 0; j < v.Length(); j++ {
							headers.Add(k, v.Index(j).String())
						}
					}
				}
			}
			streamsMu.Lock()
			st := streams[id]
			streamsMu.Unlock()
			if st != nil {
				st.setHeaders(status, headers)
			}
			return nil
		}))
		js.Global().Set("neneNetOnChunk", js.FuncOf(func(this js.Value, args []js.Value) any {
			if len(args) < 2 {
				return nil
			}
			id := args[0].String()
			b64 := args[1].String()
			data, err := base64.StdEncoding.DecodeString(b64)
			if err != nil {
				return nil
			}
			streamsMu.Lock()
			st := streams[id]
			streamsMu.Unlock()
			if st != nil {
				st.appendChunk(data)
			}
			return nil
		}))
		js.Global().Set("neneNetOnEnd", js.FuncOf(func(this js.Value, args []js.Value) any {
			if len(args) < 1 {
				return nil
			}
			id := args[0].String()
			streamsMu.Lock()
			st := streams[id]
			streamsMu.Unlock()
			if st != nil {
				st.finish(nil)
			}
			return nil
		}))
		js.Global().Set("neneNetOnError", js.FuncOf(func(this js.Value, args []js.Value) any {
			if len(args) < 2 {
				return nil
			}
			id := args[0].String()
			msg := args[1].String()
			streamsMu.Lock()
			st := streams[id]
			streamsMu.Unlock()
			if st != nil {
				st.finish(errors.New(msg))
			}
			return nil
		}))
	})
}

func NewClient(timeout time.Duration) *http.Client {
	ensureCallbacks()
	return &http.Client{Timeout: timeout, Transport: &jsTransport{timeout: timeout}}
}

func (t *jsTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ensureCallbacks()

	host := js.Global().Get("neneHost")
	if host.IsUndefined() || host.IsNull() {
		return nil, errors.New("Nene runtime host bridge is not available")
	}
	netStart := host.Get("netStart")
	if netStart.Type() != js.TypeFunction {
		return nil, errors.New("Nene runtime host does not provide netStart")
	}

	var bodyB64 string
	if req.Body != nil {
		data, err := io.ReadAll(req.Body)
		req.Body.Close()
		if err != nil {
			return nil, err
		}
		if len(data) > 0 {
			bodyB64 = base64.StdEncoding.EncodeToString(data)
		}
	}

	headers := map[string]string{}
	for k, vals := range req.Header {
		if len(vals) > 0 {
			headers[k] = strings.Join(vals, ", ")
		}
	}

	id := fmt.Sprintf("req-%d", atomic.AddUint64(&reqCounter, 1))
	state := newStreamState(req.Context(), id)

	streamsMu.Lock()
	streams[id] = state
	streamsMu.Unlock()

	opts := map[string]any{
		"url":     req.URL.String(),
		"method":  req.Method,
		"headers": headers,
	}
	if bodyB64 != "" {
		opts["body"] = bodyB64
	}
	optsJSON, _ := json.Marshal(opts)

	if t.timeout > 0 {
		state.timer = time.AfterFunc(t.timeout, state.abort)
	}

	netStart.Invoke(id, js.ValueOf(string(optsJSON)))

	hdr, err := state.waitHeaders(state.ctx)
	if err != nil {
		state.abort()
		return nil, err
	}

	resp := &http.Response{
		StatusCode:    hdr.status,
		Status:        fmt.Sprintf("%d %s", hdr.status, http.StatusText(hdr.status)),
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        hdr.header,
		Body:          &streamBody{state: state},
		ContentLength: -1,
		Request:       req,
	}
	if cl := hdr.header.Get("Content-Length"); cl != "" {
		if n, err := strconv.ParseInt(cl, 10, 64); err == nil {
			resp.ContentLength = n
		}
	}
	return resp, nil
}
