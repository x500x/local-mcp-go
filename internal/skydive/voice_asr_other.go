//go:build !windows

package skydive

import (
	"context"
	"sync"
)

var (
	offlineTranscribeHookMu sync.RWMutex
	offlineTranscribeHook   func(ctx context.Context, wav []byte) (string, string, float64)
)

// SetOfflineTranscribeHookForTest overrides zero-config local offline WAV speech recognition in unit tests.
func SetOfflineTranscribeHookForTest(fn func(ctx context.Context, wav []byte) (string, string, float64)) {
	offlineTranscribeHookMu.Lock()
	offlineTranscribeHook = fn
	offlineTranscribeHookMu.Unlock()
}

func hasOfflineTranscribeHookForTest() bool {
	offlineTranscribeHookMu.RLock()
	has := offlineTranscribeHook != nil
	offlineTranscribeHookMu.RUnlock()
	return has
}

func transcribeOfflineLocalWAV(ctx context.Context, wav []byte) (string, string, float64) {
	offlineTranscribeHookMu.RLock()
	hook := offlineTranscribeHook
	offlineTranscribeHookMu.RUnlock()
	if hook != nil {
		return hook(ctx, wav)
	}
	return "", "", 0
}

func closeOfflineLocalASR() {}

func isRealDesktopAudioHost(_ Host) bool { return false }
