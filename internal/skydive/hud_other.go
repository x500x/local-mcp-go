//go:build !windows

package skydive

func hostInitHUD(_ func(HUDAction), _ func(string)) {}

func hostUpdateHUD(_ HUDState, _ func(HUDAction), _ func(string)) {}

func hostCloseHUD() {}

func isPointOnHUDWindow(_, _ int32) bool { return false }

func isHUDTypingFocused() bool { return false }
