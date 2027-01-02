//go:build !windows

package tools

import "context"

// PrewarmFastUIA is a no-op on non-Windows platforms.
func PrewarmFastUIA() {}

// CloseFastUIA is a no-op on non-Windows platforms.
func CloseFastUIA() {}

// CaptureFastUIAWindow returns nil on non-Windows platforms.
func CaptureFastUIAWindow(_ context.Context, _ int64, _ int) *FastUIASnapshot {
	return nil
}

// ActFastUIAElement returns an unsupported result on non-Windows platforms.
func ActFastUIAElement(_ context.Context, _ FastUIAActRequest) *FastUIAActResult {
	return &FastUIAActResult{OK: false, NeedsFallback: true, Error: "fast UIA is only available on Windows"}
}

// LookupCachedFastUIAElement returns false on non-Windows platforms.
func LookupCachedFastUIAElement(_, _ string) (FastUIAElement, int64, bool) {
	return FastUIAElement{}, 0, false
}

// GetLastFastUIASnapshot returns nil on non-Windows platforms.
func GetLastFastUIASnapshot() *FastUIASnapshot {
	return nil
}

// SetFastUIAHooksForTest is a stub on non-Windows platforms.
func SetFastUIAHooksForTest(
	_ func(ctx context.Context, hwnd int64, maxElements int) *FastUIASnapshot,
	_ func(ctx context.Context, req FastUIAActRequest) *FastUIAActResult,
) {
}
