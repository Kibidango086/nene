//go:build js && wasm

package kernel

import (
	"encoding/base64"
	"syscall/js"

	"github.com/nene-agent/nene/config"
)

// loadHostConfigKey retrieves the host-held AES key and installs it for
// /etc/nene.json encryption at rest.
func loadHostConfigKey() {
	host := js.Global().Get("neneHost")
	if host.IsUndefined() || host.IsNull() {
		return
	}
	fn := host.Get("configKey")
	if fn.Type() != js.TypeFunction {
		return
	}
	val := fn.Invoke()
	if val.Type() != js.TypeString || val.String() == "" {
		return
	}
	key, err := base64.StdEncoding.DecodeString(val.String())
	if err == nil {
		config.SetEncryptionKey(key)
	}
}
