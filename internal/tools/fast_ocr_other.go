//go:build !windows

package tools

import (
	"context"

	"github.com/x500x/local-mcp-go/internal/core"
)

// ScreenTextItem represents one visible phrase or control label with 1:1 desktop click coordinates.
type ScreenTextItem struct {
	Text   string `json:"text"`
	ClickX int    `json:"clickX"`
	ClickY int    `json:"clickY"`
	X      int    `json:"x"`
	Y      int    `json:"y"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

// SetScreenOCRHookForTest is a cross-platform stub for deterministic OCR tests.
func SetScreenOCRHookForTest(_ func(ctx context.Context, imgBytes []byte) []ScreenTextItem) {}

// PrewarmScreenOCR is a cross-platform stub.
func PrewarmScreenOCR() {}

// CloseScreenOCR is a cross-platform stub.
func CloseScreenOCR() {}

func extractBridgeScreenTextFromFrameBase64(_ string, _, _, _, _ float64, _ map[string]any, _ core.AuthContext) []ScreenTextItem {
	return nil
}

func enrichResultWithBridgeScreenText(res core.ToolResult, _ map[string]any, _ core.AuthContext) core.ToolResult {
	return res
}
