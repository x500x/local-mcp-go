//go:build windows

package skydive

import (
	"context"
	"testing"
	"time"
)

func TestWindowsTTSWorkerSynthesizesValidWAV(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	wav, err := sharedWinTTS.synthesize(ctx, "你好，语音已就绪")
	if err != nil {
		t.Skipf("System.Speech synthesis unavailable in current environment: %v", err)
	}
	pcm, sr, ch, bits, perr := parseWAVPCM16(wav)
	if perr != nil || len(pcm) == 0 || sr <= 0 || ch <= 0 || bits != 16 {
		t.Fatalf("invalid synthesized WAV: err=%v pcmLen=%d sr=%d ch=%d bits=%d", perr, len(pcm), sr, ch, bits)
	}
}
