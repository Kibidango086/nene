//go:build !(js && wasm)

package shell

import (
	"context"
	"errors"
)

func runPythonBridge(context.Context, string, string, []string, string, string) (pythonRunResult, error) {
	return pythonRunResult{Stderr: "python: Pyodide WebAssembly runtime is only available in the browser\n", ExitCode: 1}, errors.New("python requires browser runtime")
}
