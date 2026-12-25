//go:build !(js && wasm)

// Command nene runs only as WebAssembly inside the Nene runtime environment.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "Nene runs only as WebAssembly inside its micro OS runtime environment.")
	fmt.Fprintln(os.Stderr, "Build it with: GOOS=js GOARCH=wasm go build -o web/nene.wasm ./cmd/nene")
	os.Exit(1)
}
