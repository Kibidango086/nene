//go:build !(js && wasm)

package telegram

import "errors"

func renderTablePNG(string) ([]byte, error) {
	return nil, errors.New("table image rendering requires the browser runtime")
}
