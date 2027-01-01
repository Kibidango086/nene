//go:build js && wasm

package scheduler

import (
	"fmt"
	"syscall/js"
	"time"
)

func localLocation() *time.Location {
	offset := js.Global().Get("Date").New().Call("getTimezoneOffset").Int()
	// JS getTimezoneOffset is minutes west of UTC (UTC+8 => -480).
	secs := -offset * 60
	sign := "+"
	if secs < 0 {
		sign = "-"
		secs = -secs
	}
	name := fmt.Sprintf("UTC%s%02d:%02d", sign, secs/3600, (secs%3600)/60)
	return time.FixedZone(name, -offset*60)
}
