//go:build windows && amd64

package skydive

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func synthOfflineSpeechPCM16K(t *testing.T, phrase string) []byte {
	t.Helper()
	ps, err := exec.LookPath("powershell.exe")
	if err != nil {
		t.Skip("powershell unavailable for offline TTS fixture")
	}
	tmpWav := filepath.Join(t.TempDir(), "tts.wav")
	script := `Add-Type -AssemblyName System.Speech; $s = New-Object System.Speech.Synthesis.SpeechSynthesizer; $s.Rate = 2; $f = New-Object System.Speech.AudioFormat.SpeechAudioFormatInfo(16000, [System.Speech.AudioFormat.AudioBitsPerSample]::Sixteen, [System.Speech.AudioFormat.AudioChannel]::Mono); $s.SetOutputToWaveFile($env:TEST_WAV_OUT, $f); $s.Speak($env:TEST_WAV_TEXT); $s.Dispose()`
	cmd := exec.Command(ps, "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.Env = append(os.Environ(), "TEST_WAV_OUT="+tmpWav, "TEST_WAV_TEXT="+phrase)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("offline TTS unavailable: %v (%s)", err, string(out))
	}
	raw, err := os.ReadFile(tmpWav)
	if err != nil {
		t.Fatal(err)
	}
	pcm, sr, _, _, err := parseWAVPCM16(raw)
	if err != nil || sr != 16000 || len(pcm) < 6400 {
		t.Fatalf("invalid synthesized WAV: sr=%d len=%d err=%v", sr, len(pcm), err)
	}
	// Trim trailing synthetic silence from SAPI file tail so we know the exact millisecond the last syllable ends!
	for len(pcm) > 6400 && pcm16RMS(pcm[len(pcm)-640:]) < 0.008 {
		pcm = pcm[:len(pcm)-640]
	}
	return pcm
}

func TestReflexEventDrivenSubSecondSpokenToClickAndZeroTimeout(t *testing.T) {
	st := GetLocalNeuralASRStatus()
	if !st.RuntimeReady || !st.StreamingInstalled || !st.SenseVoiceInstalled {
		t.Skipf("dual-pass Sherpa-ONNX models not installed (%+v)", st)
	}
	if err := ensureSherpaLoaded(); err != nil {
		t.Fatal(err)
	}

	clickPhrasePCM := synthOfflineSpeechPCM16K(t, "点击右上角设置按钮")
	scrollPhrasePCM := synthOfflineSpeechPCM16K(t, "往下滚")

	mgr := NewManager(t.TempDir(), func() Settings {
		return Settings{HUD: false, Speed: Fast}
	}, nil)
	defer mgr.Close()

	clickCh := make(chan time.Time, 4)
	b := &box{grants: [3]Grant{Granted, Granted, Granted}}
	b.arranged = []Display{{ID: 1, Name: "Main", Main: true, Rect: Rect{X: 0, Y: 0, W: 1920, H: 1080}}}
	b.desk.pressing = func() {
		select {
		case clickCh <- time.Now():
		default:
		}
	}

	mgr.mu.Lock()
	eng := mgr.ensureEngineLocked()
	eng.Host = b
	mgr.host = b
	mgr.directVoice = true
	mgr.mu.Unlock()

	var speakingNow atomic.Bool
	var preindexedWhileSpeaking atomic.Bool
	mgr.SetScreenPerception(&ScreenPerception{
		AllowAction: func() bool { return true },
		CaptureUI: func() (ReflexUISnapshot, error) {
			return ReflexUISnapshot{
				ScreenWidth:  1920,
				ScreenHeight: 1080,
				Controls: []ReflexControl{
					// Bottom-left distractor "设置" — spatial hint "右上角" MUST disambiguate to top-right!
					{HWND: 101, Role: "button", Text: "设置", Enabled: true, Bounds: ReflexBounds{X: 80, Y: 960, Width: 60, Height: 32, ClickX: 110, ClickY: 976}},
				},
			}, nil
		},
		CaptureOCR: func(_ context.Context) ([]ReflexOCRItem, error) {
			if speakingNow.Load() {
				preindexedWhileSpeaking.Store(true)
			}
			// Simulate realistic 35ms WinRT OCR latency — because PreindexScreenAsync runs WHILE speaking,
			// post-speech wait for OCR is 0ms!
			time.Sleep(35 * time.Millisecond)
			return []ReflexOCRItem{
				{Text: "文件", ClickX: 60, ClickY: 36, X: 40, Y: 24, Width: 40, Height: 24},
				{Text: "设置", ClickX: 1860, ClickY: 42, X: 1836, Y: 28, Width: 48, Height: 28},
			}, nil
		},
	})

	// 1. Simulate quiet pause before user speaks (verifies zero timeout & micStreamHealthy telemetry)
	quiet20ms := make([]byte, 640)
	for i := 0; i < 10; i++ {
		mgr.onDirectMicPCM16K(quiet20ms, time.Now())
		time.Sleep(5 * time.Millisecond)
	}
	if snap := mgr.Status(context.Background()); !snap.MicStreamHealthy {
		t.Fatalf("expected MicStreamHealthy=true during quiet pause, got %+v", snap)
	}

	// 2. Stream Command #1 ("点击右上角设置按钮") at TRUE 1x real-time 20ms microphone cadence!
	speakingNow.Store(true)
	for off := 0; off < len(clickPhrasePCM); off += 640 {
		end := min(off+640, len(clickPhrasePCM))
		mgr.onDirectMicPCM16K(clickPhrasePCM[off:end], time.Now())
		time.Sleep(18 * time.Millisecond)
	}
	lastSyllableEndedAt := time.Now()
	speakingNow.Store(false)

	// Stream post-speech room silence at real-time 20ms cadence while waiting for automatic event-driven click!
	stopSilence := make(chan struct{})
	go func() {
		for {
			select {
			case <-stopSilence:
				return
			default:
				mgr.onDirectMicPCM16K(quiet20ms, time.Now())
				time.Sleep(20 * time.Millisecond)
			}
		}
	}()

	var clickedAt time.Time
	select {
	case clickedAt = <-clickCh:
	case <-time.After(2500 * time.Millisecond):
		close(stopSilence)
		t.Fatal("timed out waiting for event-driven local reflex click")
	}
	close(stopSilence)

	postSpeechWallMs := clickedAt.Sub(lastSyllableEndedAt).Milliseconds()
	t.Logf("REAL-TIME END-TO-END POST-SPEECH TO DESKTOP CLICK: %d ms (preindexedDuringSpeech=%v, cursor=(%.0f,%.0f))",
		postSpeechWallMs, preindexedWhileSpeaking.Load(), b.desk.x, b.desk.y)

	if !preindexedWhileSpeaking.Load() {
		t.Fatalf("expected speculative WinRT OCR pre-indexing to trigger while user was still speaking")
	}
	if int(b.desk.x) != 1860 || int(b.desk.y) != 42 {
		t.Fatalf("expected spatial click at top-right (1860, 42), got (%.0f, %.0f)", b.desk.x, b.desk.y)
	}
	if postSpeechWallMs >= 1000 {
		t.Fatalf("expected sub-second (<1000ms) real-time spoken-to-click response, got %d ms", postSpeechWallMs)
	}

	// Wait briefly for post-reflex queue cleanup & status stamp
	time.Sleep(40 * time.Millisecond)
	snap1 := mgr.Status(context.Background())
	t.Logf("Post-click Snapshot: lastReflexAction=%q lastReflexMs=%d queuedUtterances=%d",
		snap1.LastReflexAction, snap1.LastReflexMs, snap1.QueuedUtterances)
	if snap1.QueuedUtterances != 0 {
		t.Fatalf("expected event-driven loop to consume utterance (queuedUtterances=0), got %d", snap1.QueuedUtterances)
	}

	// 3. Intermittent Pause -> Command #2 ("往下滚") with ZERO listen() call!
	_ = b.desk.take()
	for off := 0; off < len(scrollPhrasePCM); off += 640 {
		end := min(off+640, len(scrollPhrasePCM))
		mgr.onDirectMicPCM16K(scrollPhrasePCM[off:end], time.Now())
		time.Sleep(18 * time.Millisecond)
	}
	scrollSpeechEnd := time.Now()
	var scrollExecutedMs int64 = -1
	for i := 0; i < 45; i++ {
		mgr.onDirectMicPCM16K(quiet20ms, time.Now())
		time.Sleep(20 * time.Millisecond)
		actions := b.desk.take()
		if strings.Contains(actions, "scroll") {
			scrollExecutedMs = time.Since(scrollSpeechEnd).Milliseconds()
			break
		}
	}
	t.Logf("REAL-TIME END-TO-END POST-SPEECH TO SCROLL: %d ms", scrollExecutedMs)
	if scrollExecutedMs < 0 || scrollExecutedMs >= 1000 {
		t.Fatalf("expected sub-second (<1000ms) spoken scroll execution, got %d ms", scrollExecutedMs)
	}

	// 4. Verify HUDActionClose ('x') stops directVoice recording instead of leaving mic open in background!
	mgr.HandleHUDAction(HUDActionClose)
	if afterClose := mgr.Status(context.Background()); afterClose.DirectVoice || afterClose.HUD.Recording {
		t.Fatalf("expected HUDActionClose to stop microphone recording, got DirectVoice=%v Recording=%v",
			afterClose.DirectVoice, afterClose.HUD.Recording)
	}
}

func TestListenDirectVoiceDynamicMidSentenceExtensionNoFalseTimeout(t *testing.T) {
	st := GetLocalNeuralASRStatus()
	if !st.RuntimeReady || !st.StreamingInstalled || !st.SenseVoiceInstalled {
		t.Skip("Sherpa-ONNX models not installed")
	}
	if err := ensureSherpaLoaded(); err != nil {
		t.Fatal(err)
	}

	longPCM := synthOfflineSpeechPCM16K(t, "打开浏览器查看端口八零八零运行状态")
	mgr := NewManager(t.TempDir(), func() Settings {
		return Settings{HUD: false}
	}, nil)
	defer mgr.Close()

	b := &box{grants: [3]Grant{Granted, Granted, Granted}}
	mgr.mu.Lock()
	eng := mgr.ensureEngineLocked()
	eng.Host = b
	mgr.host = b
	mgr.directVoice = true
	mgr.mu.Unlock()

	// Start speaking at t=1.2s so the ~2.5s utterance crosses ListenDirectVoice's initial 2.1s timeout!
	go func() {
		quiet := make([]byte, 640)
		for i := 0; i < 60; i++ { // 1.2s initial thinking pause
			mgr.onDirectMicPCM16K(quiet, time.Now())
			time.Sleep(20 * time.Millisecond)
		}
		for off := 0; off < len(longPCM); off += 640 {
			end := min(off+640, len(longPCM))
			mgr.onDirectMicPCM16K(longPCM[off:end], time.Now())
			time.Sleep(20 * time.Millisecond)
		}
		for i := 0; i < 28; i++ {
			mgr.onDirectMicPCM16K(quiet, time.Now())
			time.Sleep(20 * time.Millisecond)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tr := true
	res, err := mgr.ListenDirectVoice(ctx, DirectListenOptions{
		Timeout:       2100 * time.Millisecond,
		KeepListening: true,
		Transcribe:    &tr,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Mid-sentence dynamic extension result: heard=%v timedOut=%v transcript=%q",
		res.Heard, res.TimedOut, func() string {
			if res.Utterance != nil {
				return res.Utterance.Transcript
			}
			return ""
		}())
	if !res.Heard || res.TimedOut || res.Utterance == nil || !strings.Contains(res.Utterance.Transcript, "浏览器") {
		t.Fatalf("expected dynamic mid-sentence extension to capture full speech without timing out, got %+v", res)
	}
}
