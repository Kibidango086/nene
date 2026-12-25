//go:build js && wasm

package telegram

import (
	"encoding/base64"
	"errors"
	"syscall/js"
)

// renderTablePNG asks the browser host to render a Markdown table to PNG
// using canvas (which has access to system CJK fonts and full text layout).
func renderTablePNG(markdown string) ([]byte, error) {
	fn := js.Global().Get("neneRenderTablePNG")
	if fn.Type() != js.TypeFunction {
		return nil, errors.New("table image renderer is not available")
	}
	res := fn.Invoke(markdown)
	if res.Type() != js.TypeString || res.String() == "" {
		return nil, errors.New("table renderer returned no image")
	}
	data, err := base64.StdEncoding.DecodeString(res.String())
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, errors.New("empty table image")
	}
	return data, nil
}
