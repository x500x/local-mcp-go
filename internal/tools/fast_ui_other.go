//go:build !windows

package tools

import (
	"github.com/x500x/local-mcp-go/internal/core"
	"github.com/x500x/local-mcp-go/internal/skydive"
)

// FastUIContext is populated on Windows via sub-2ms pure-Go Win32 foreground/control inspection.
type FastUIContext struct {
	Engine    string `json:"engine"`
	ElapsedUs int64  `json:"elapsedUs"`
}

func captureFastDesktopUIContext() *FastUIContext {
	return nil
}

// BuildSkydiveScreenPerception returns nil on non-Windows platforms.
func BuildSkydiveScreenPerception(_ *core.RuntimeConfig, _ *skydive.Manager) *skydive.ScreenPerception {
	return nil
}
