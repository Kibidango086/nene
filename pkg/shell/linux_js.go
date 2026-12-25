//go:build js && wasm

package shell

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"syscall/js"
)

type linuxBridgeResult struct {
	OK       bool   `json:"ok"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	ExitCode int    `json:"exitCode"`
	Error    string `json:"error"`
}

var (
	linuxOnce    sync.Once
	linuxMu      sync.Mutex
	linuxSeq     uint64
	linuxWaiters = map[string]chan linuxBridgeResult{}
)

func ensureLinuxCallback() {
	linuxOnce.Do(func() {
		js.Global().Set("neneLinuxOnResult", js.FuncOf(func(this js.Value, args []js.Value) any {
			if len(args) < 2 {
				return nil
			}
			id := args[0].String()
			var res linuxBridgeResult
			if err := json.Unmarshal([]byte(args[1].String()), &res); err != nil {
				res = linuxBridgeResult{Error: err.Error()}
			}
			linuxMu.Lock()
			ch := linuxWaiters[id]
			delete(linuxWaiters, id)
			linuxMu.Unlock()
			if ch != nil {
				select {
				case ch <- res:
				default:
				}
			}
			return nil
		}))
	})
}

func runLinuxHost(ctx context.Context, command, encodedBinary, name string, args []string, timeoutMs int) (linuxRunResult, error) {
	ensureLinuxCallback()
	host := js.Global().Get("neneHost")
	if host.IsUndefined() || host.IsNull() {
		return linuxRunResult{ExitCode: 1}, errors.New("linux: runtime host bridge is not available")
	}
	id := fmt.Sprintf("linux-%d", atomic.AddUint64(&linuxSeq, 1))
	ch := make(chan linuxBridgeResult, 1)
	linuxMu.Lock()
	linuxWaiters[id] = ch
	linuxMu.Unlock()
	if encodedBinary != "" {
		fn := host.Get("runLinuxBinary")
		if fn.Type() != js.TypeFunction {
			linuxMu.Lock()
			delete(linuxWaiters, id)
			linuxMu.Unlock()
			return linuxRunResult{ExitCode: 1}, errors.New("linux: binary runner is not available")
		}
		argsJSON, _ := json.Marshal(args)
		fn.Invoke(id, encodedBinary, name, string(argsJSON), timeoutMs)
	} else {
		fn := host.Get("runLinux")
		if fn.Type() != js.TypeFunction {
			linuxMu.Lock()
			delete(linuxWaiters, id)
			linuxMu.Unlock()
			return linuxRunResult{ExitCode: 1}, errors.New("linux: VM bridge is not available")
		}
		fn.Invoke(id, command, timeoutMs)
	}
	select {
	case <-ctx.Done():
		linuxMu.Lock()
		delete(linuxWaiters, id)
		linuxMu.Unlock()
		return linuxRunResult{ExitCode: 1}, ctx.Err()
	case res := <-ch:
		if !res.OK {
			msg := res.Error
			if msg == "" {
				msg = "Linux VM failed"
			}
			return linuxRunResult{Stdout: res.Stdout, Stderr: res.Stderr + "linux: " + msg + "\n", ExitCode: 1}, errors.New(msg)
		}
		return linuxRunResult{Stdout: res.Stdout, Stderr: res.Stderr, ExitCode: res.ExitCode}, nil
	}
}
