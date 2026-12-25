//go:build !(js && wasm)

package shell

import (
	"context"
	"errors"
)

func runLinuxHost(context.Context, string, string, string, []string, int) (linuxRunResult, error) {
	return linuxRunResult{ExitCode: 1, Stderr: "linux: v86 Linux VM is only available in the browser runtime\n"}, errors.New("linux requires browser runtime")
}
