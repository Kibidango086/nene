//go:build js && wasm

// Command nene is the WebAssembly runtime kernel that hosts the Nene personal agent. It boots the kernel,
// exposes window.neneOS to the JS host and keeps the Go runtime alive.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"syscall/js"

	"github.com/nene-agent/nene/pkg/kernel"
	"github.com/nene-agent/nene/pkg/vfs"
)

func emit(event string, payload any) {
	host := js.Global().Get("neneHost")
	if host.IsUndefined() || host.IsNull() {
		return
	}
	fn := host.Get("onEvent")
	if fn.Type() != js.TypeFunction {
		return
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	fn.Invoke(event, string(data))
}

func main() {
	fs, err := vfs.New(vfs.NewJSBackend("neneos:"))
	if err != nil {
		emit("fatal", map[string]any{"error": "vfs: " + err.Error()})
		select {}
	}
	k, err := kernel.Boot(context.Background(), fs, emit)
	if err != nil {
		emit("fatal", map[string]any{"error": err.Error()})
		fmt.Println("nene boot failed:", err)
		select {}
	}
	kernel.RegisterJS(k)
	emit("js-ready", map[string]any{"version": kernel.Version})
	select {}
}
