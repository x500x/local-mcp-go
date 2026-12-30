//go:build windows

package skydive

import (
	"syscall"
	"time"
)

var (
	sdKernel32         = syscall.NewLazyDLL("kernel32.dll")
	procGetTickCount64 = sdKernel32.NewProc("GetTickCount64")
)

// uptime returns monotonic milliseconds elapsed since Windows started.
func uptime() time.Duration {
	if procGetTickCount64.Find() == nil {
		ms, _, _ := procGetTickCount64.Call()
		if ms > 0 {
			return time.Duration(ms) * time.Millisecond
		}
	}
	return time.Since(launched)
}
