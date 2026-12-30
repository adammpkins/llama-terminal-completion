//go:build windows

package cli

import (
	"syscall"
	"unsafe"
)

// systemReducedMotion reports whether Windows has "Animation effects" off.
func systemReducedMotion() bool {
	const spiGetClientAreaAnimation = 0x1042
	var on int32 = 1
	proc := syscall.NewLazyDLL("user32.dll").NewProc("SystemParametersInfoW")
	if proc.Find() != nil {
		return false
	}
	ok, _, _ := proc.Call(spiGetClientAreaAnimation, 0, uintptr(unsafe.Pointer(&on)), 0)
	return ok != 0 && on == 0
}
