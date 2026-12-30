//go:build !windows

package skydive

import (
	"context"
	"errors"
)

func localOfflineTranscribeWAV(_ context.Context, _ []byte, _ string) (string, error) {
	return "", errors.New("offline speech recognizer unavailable on this platform")
}

func prewarmHostTTS() {}

func closeHostTTS() {}

