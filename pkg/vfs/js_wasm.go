//go:build js && wasm

package vfs

import (
	"encoding/base64"
	"fmt"
	"syscall/js"
)

// JSBackend persists files through window.neneHost.storage* (localStorage in
// the browser host).
type JSBackend struct {
	prefix string
}

func NewJSBackend(prefix string) *JSBackend {
	return &JSBackend{prefix: prefix}
}

func (b *JSBackend) host() js.Value {
	return js.Global().Get("neneHost")
}

func (b *JSBackend) LoadAll() (map[string][]byte, error) {
	host := b.host()
	if host.IsUndefined() || host.IsNull() {
		return map[string][]byte{}, nil
	}
	fn := host.Get("storageLoadAll")
	if fn.Type() != js.TypeFunction {
		return map[string][]byte{}, nil
	}
	res := fn.Invoke(b.prefix)
	if res.IsUndefined() || res.IsNull() {
		return map[string][]byte{}, nil
	}
	out := map[string][]byte{}
	keys := res.Get("keys")
	if keys.Type() == js.TypeObject {
		n := keys.Length()
		for i := 0; i < n; i++ {
			path := keys.Index(i).String()
			val := res.Get("values").Get(path)
			if val.Type() != js.TypeString {
				continue
			}
			data, err := base64.StdEncoding.DecodeString(val.String())
			if err != nil {
				continue
			}
			out[path] = data
		}
	}
	return out, nil
}

func (b *JSBackend) Save(path string, data []byte) error {
	host := b.host()
	if host.IsUndefined() || host.IsNull() {
		return nil
	}
	fn := host.Get("storageSave")
	if fn.Type() != js.TypeFunction {
		return nil
	}
	fn.Invoke(b.prefix, path, base64.StdEncoding.EncodeToString(data))
	return nil
}

func (b *JSBackend) Delete(path string) error {
	host := b.host()
	if host.IsUndefined() || host.IsNull() {
		return nil
	}
	fn := host.Get("storageDelete")
	if fn.Type() != js.TypeFunction {
		return nil
	}
	fn.Invoke(b.prefix, path)
	return nil
}

var _ = fmt.Sprintf
