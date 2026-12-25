//go:build !(js && wasm)

// Package netbridge creates HTTP clients. In WebAssembly builds the client
// talks to the browser host (fetch + Tampermonkey bridge); in native builds
// (tests) it is the standard net/http client.
package netbridge

import (
	"net/http"
	"time"
)

func NewClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout}
}
