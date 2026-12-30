//go:build !windows

package tools

// FastUIContext is populated on Windows via sub-2ms pure-Go Win32 foreground/control inspection.
type FastUIContext struct {
	Engine    string `json:"engine"`
	ElapsedUs int64  `json:"elapsedUs"`
}

func captureFastDesktopUIContext() *FastUIContext {
	return nil
}
