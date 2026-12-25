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

type pythonResult struct {
	OK       bool              `json:"ok"`
	Stdout   string            `json:"stdout"`
	Stderr   string            `json:"stderr"`
	ExitCode int               `json:"exitCode"`
	Error    string            `json:"error"`
	Files    map[string]string `json:"files"`
	Deleted  []string          `json:"deleted"`
}

var (
	pyOnce    sync.Once
	pyMu      sync.Mutex
	pySeq     uint64
	pyWaiters = map[string]chan pythonResult{}
)

func ensurePythonCallback() {
	pyOnce.Do(func() {
		js.Global().Set("nenePythonOnResult", js.FuncOf(func(this js.Value, args []js.Value) any {
			if len(args) < 2 {
				return nil
			}
			id := args[0].String()
			var res pythonResult
			if err := json.Unmarshal([]byte(args[1].String()), &res); err != nil {
				res = pythonResult{Error: err.Error()}
			}
			pyMu.Lock()
			ch := pyWaiters[id]
			delete(pyWaiters, id)
			pyMu.Unlock()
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

func runPythonBridge(ctx context.Context, code, stdin string, argv []string, filename, filesJSON string) (pythonRunResult, error) {
	ensurePythonCallback()
	host := js.Global().Get("neneHost")
	if host.IsUndefined() || host.IsNull() || host.Get("runPython").Type() != js.TypeFunction {
		return pythonRunResult{}, errors.New("python: host runtime bridge is not available")
	}
	id := fmt.Sprintf("py-%d", atomic.AddUint64(&pySeq, 1))
	argvJSON, _ := json.Marshal(argv)
	ch := make(chan pythonResult, 1)
	pyMu.Lock()
	pyWaiters[id] = ch
	pyMu.Unlock()
	host.Get("runPython").Invoke(id, code, stdin, string(argvJSON), filename, filesJSON)
	select {
	case <-ctx.Done():
		pyMu.Lock()
		delete(pyWaiters, id)
		pyMu.Unlock()
		return pythonRunResult{Stderr: "python: interrupted\n", ExitCode: 1}, ctx.Err()
	case res := <-ch:
		if !res.OK {
			msg := res.Error
			if msg == "" {
				msg = "python runtime failed"
			}
			return pythonRunResult{
				Stdout:   res.Stdout,
				Stderr:   res.Stderr + "python: " + msg + "\n",
				ExitCode: 1,
			}, errors.New(msg)
		}
		return pythonRunResult{
			Stdout:   res.Stdout,
			Stderr:   res.Stderr,
			ExitCode: res.ExitCode,
			Files:    res.Files,
			Deleted:  res.Deleted,
		}, nil
	}
}
