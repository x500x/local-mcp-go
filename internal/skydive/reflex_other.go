//go:build !windows

package skydive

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
