//go:build !(js && wasm)

package scheduler

import "time"

func localLocation() *time.Location { return time.Local }
