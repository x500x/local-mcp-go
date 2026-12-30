//go:build darwin && !cgo

package tray

import (
	"context"

	"github.com/x500x/local-mcp-go/internal/core"
)

// Run blocks cleanly until ctx is canceled on cross-compiled pure-Go darwin binaries (CGO_ENABLED=0),
// logging a clear diagnostic explaining that the native AppKit NSStatusItem requires the official
// macOS release bundle compiled with CGO_ENABLED=1.
func Run(ctx context.Context, _ Config) {
	core.LogInfo("tray", "pure-Go darwin build (CGO_ENABLED=0): native macOS menu bar item is disabled; use the official macOS .dmg/.app build (CGO_ENABLED=1) for menu bar UI")
	<-ctx.Done()
}
