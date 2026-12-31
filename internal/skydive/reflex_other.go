//go:build !windows

package skydive

func isNativeDesktopHost(_ Host) bool {
	return false
}

func reflexWindowShowState(_ string) bool {
	return false
}

func reflexActivateMatchingWindow(_ []ReflexWindow, _ string) (string, bool) {
	return "", false
}

func reflexCloseForegroundWindow() bool {
	return false
}

func reflexCloseMatchingWindow(_ []ReflexWindow, _ string) (string, bool) {
	return "", false
}

func reflexLaunchKnownTarget(_ string) (string, bool) {
	return "", false
}

// LaunchDesktopTargetForeground is a non-Windows stub (callers fall back to OpenInOS).
func LaunchDesktopTargetForeground(_ string) bool {
	return false
}

// FocusOrLaunchWindow is a non-Windows stub.
func FocusOrLaunchWindow(_ string) (uintptr, string, bool) {
	return 0, "", false
}

// DirectWriteWindowEdit is a non-Windows stub.
func DirectWriteWindowEdit(_ uintptr, _ string, _ bool, _ bool) (int, bool) {
	return 0, false
}
