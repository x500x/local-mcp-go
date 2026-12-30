//go:build !windows

package skydive

func hostUpdateHUD(_ HUDState, _ func(HUDAction)) {}

func hostCloseHUD() {}

func isPointOnHUDWindow(_, _ int32) bool { return false }
