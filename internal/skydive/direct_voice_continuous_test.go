package skydive

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"testing"
	"time"
)

func synthTestTonePCM16K(freqHz float64, durMs int) []byte {
	n := 16000 * durMs / 1000
	out := make([]byte, n*2)
	for i := 0; i < n; i++ {
		s := int16(12000 * math.Sin(2*math.Pi*freqHz*float64(i)/16000.0))
		binary.LittleEndian.PutUint16(out[i*2:i*2+2], uint16(s))
	}
	return out
}

func TestListenDirectVoiceAudioFirstWAVCoalescing(t *testing.T) {
	mgr := NewManager(t.TempDir(), func() Settings {
		return Settings{
			VoiceTranscribe:  false,
			SystemAudioGuard: false,
		}
	}, nil)
	defer mgr.Close()

	// Seed 3 utterances in Audio-First mode (empty transcripts): #1 already consumed (afterSeq=1),
	// #2 and #3 spoken while the MCP model was busy executing the previous step.
	wav1 := encodePCM16WAV(synthTestTonePCM16K(220, 400), 16000, 1)
	wav2 := encodePCM16WAV(synthTestTonePCM16K(330, 500), 16000, 1)
	wav3 := encodePCM16WAV(synthTestTonePCM16K(440, 600), 16000, 1)

	mgr.mu.Lock()
	mgr.directVoice = true
	mgr.directUtteranceSeq = 3
	mgr.directUtterances = []DirectUtterance{
		{Seq: 1, DurationMs: 400, SampleRate: 16000, AudioBytes: len(wav1), AudioPrimary: true, WAVBytes: wav1},
		{Seq: 2, DurationMs: 500, SampleRate: 16000, AudioBytes: len(wav2), AudioPrimary: true, WAVBytes: wav2},
		{Seq: 3, DurationMs: 600, SampleRate: 16000, AudioBytes: len(wav3), AudioPrimary: true, WAVBytes: wav3},
	}
	mgr.mu.Unlock()

	trFalse := false
	res, err := mgr.ListenDirectVoice(context.Background(), DirectListenOptions{
		AfterSeq:      1,
		Timeout:       200 * time.Millisecond,
		KeepListening: true,
		Transcribe:    &trFalse,
	})
	if err != nil {
		t.Fatalf("ListenDirectVoice failed: %v", err)
	}
	if !res.Heard || res.Utterance == nil {
		t.Fatalf("expected coalesced utterance, got %+v", res)
	}
	if res.Utterance.Seq != 3 || !res.Utterance.AudioPrimary {
		t.Fatalf("expected seq=3 audioPrimary=true, got seq=%d audioPrimary=%v", res.Utterance.Seq, res.Utterance.AudioPrimary)
	}
	pcm, sr, ch, bps, perr := parseWAVPCM16(res.Utterance.WAVBytes)
	if perr != nil || sr != 16000 || ch != 1 || bps != 16 {
		t.Fatalf("expected valid 16kHz mono 16-bit WAV, got sr=%d ch=%d bps=%d err=%v", sr, ch, bps, perr)
	}
	// 500ms + 180ms gap + 600ms = 1280ms => 40960 PCM bytes.
	wantBytes := (16000 * (500 + 180 + 600) / 1000) * 2
	if len(pcm) != wantBytes {
		t.Fatalf("expected coalesced PCM length %d bytes (500ms+180ms+600ms), got %d bytes", wantBytes, len(pcm))
	}
}

func TestListenDirectVoiceContextCancelPreservesQueuedUtterance(t *testing.T) {
	mgr := NewManager(t.TempDir(), func() Settings {
		return Settings{
			VoiceTranscribe:  false,
			SystemAudioGuard: false,
		}
	}, nil)
	defer mgr.Close()

	mgr.mu.Lock()
	mgr.directVoice = true
	mgr.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := mgr.ListenDirectVoice(ctx, DirectListenOptions{
			AfterSeq:      0,
			Timeout:       5 * time.Second,
			KeepListening: true,
		})
		errCh <- err
	}()

	time.Sleep(40 * time.Millisecond)
	cancel()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled on client disconnect, got %v", err)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("ListenDirectVoice did not abort promptly on context.Canceled")
	}

	// Now enqueue an utterance and verify the cancelled waiter did NOT steal it and the next listen gets it intact.
	wav := encodePCM16WAV(synthTestTonePCM16K(300, 400), 16000, 1)
	mgr.mu.Lock()
	mgr.directUtteranceSeq = 1
	mgr.directUtterances = []DirectUtterance{
		{Seq: 1, DurationMs: 400, SampleRate: 16000, AudioBytes: len(wav), AudioPrimary: true, WAVBytes: wav},
	}
	mgr.mu.Unlock()

	res, err := mgr.ListenDirectVoice(context.Background(), DirectListenOptions{
		AfterSeq:      0,
		Timeout:       200 * time.Millisecond,
		KeepListening: true,
	})
	if err != nil || !res.Heard || res.Utterance == nil || res.Utterance.Seq != 1 {
		t.Fatalf("expected queued utterance seq=1 preserved after previous cancel, got res=%+v err=%v", res, err)
	}
}
