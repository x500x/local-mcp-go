//go:build windows

package skydive

import (
	"context"
	"encoding/binary"
	"math"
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

func TestWindowsMicHealthAndStereoPhaseSafeDownmix(t *testing.T) {
	mh := inspectHostMicHealth()
	if mh.DeviceCount > 0 && mh.DeviceName == "" {
		t.Fatalf("expected non-empty deviceName when deviceCount=%d", mh.DeviceCount)
	}
	if !isVirtualOrLoopbackMicName("麦克风 (ToDesk Virtual Audio)") || !isVirtualOrLoopbackMicName("立体声混音 (Realtek Audio)") {
		t.Fatalf("expected virtual/loopback microphone names to be classified as virtual")
	}
	if isVirtualOrLoopbackMicName("麦克风阵列 (适用于数字麦克风的英特尔® 智音技术)") {
		t.Fatalf("expected physical Intel SST DMIC array not to be classified as virtual")
	}

	// Build a 1.5s 16 kHz stereo WAV with phase-inverted channels (R = -L), which cancels to zero under naive (L+R)/2.
	const sr = 16000
	const frames = sr * 3 / 2
	stereo := make([]byte, frames*4)
	for i := 0; i < frames; i++ {
		tm := float64(i) / sr
		var sig float64
		for h := 1; h <= 12; h++ {
			sig += math.Sin(2*math.Pi*145.0*float64(h)*tm) / float64(h)
		}
		l := int16(max(-32767.0, min(32767.0, sig*10000.0)))
		r := -l
		binary.LittleEndian.PutUint16(stereo[i*4:i*4+2], uint16(l))
		binary.LittleEndian.PutUint16(stereo[i*4+2:i*4+4], uint16(r))
	}
	mono := downmixStereoS16LEPhaseSafe(stereo)
	if rms := pcm16RMS(mono); rms < 0.10 {
		t.Fatalf("expected phase-inverted stereo DMIC downmix to preserve speech energy, got rms=%.5f", rms)
	}
	wav := encodePCM16WAV(stereo, sr, 2)
	emb, pitch, voiced, err := ExtractVoiceprintWAV(wav)
	if err != nil || len(emb) != voiceprintEmbeddingDim || voiced < 1.0 || pitch < 65 {
		t.Fatalf("expected phase-inverted stereo WAV voiceprint extraction to succeed: err=%v dim=%d pitch=%.1f voiced=%.2f", err, len(emb), pitch, voiced)
	}
}
