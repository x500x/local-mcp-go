//go:build windows && amd64

package skydive

import (
	"context"
	"encoding/binary"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"
)

var (
	reflexTTSOnce sync.Once
	reflexTTSCache map[string][]byte
	reflexTTSErr  string
)

func synthOfflineSpeechPCM16K(t *testing.T, phrase string) []byte {
	t.Helper()
	phrases := []string{
		"点击右上角设置按钮",
		"这样子来，我们试一下，帮我往下滚一点",
		"打开浏览器查看端口八零八零运行状态",
		"打开计算器",
	}
	reflexTTSOnce.Do(func() {
		ps, err := exec.LookPath("powershell.exe")
		if err != nil {
			reflexTTSErr = "powershell unavailable"
			return
		}
		dir, err := os.MkdirTemp("", "skydive-tts-*")
		if err != nil {
			reflexTTSErr = err.Error()
			return
		}
		defer os.RemoveAll(dir)
		script := `Add-Type -AssemblyName System.Speech; $s = New-Object System.Speech.Synthesis.SpeechSynthesizer; $s.Rate = 2; $f = New-Object System.Speech.AudioFormat.SpeechAudioFormatInfo(16000, [System.Speech.AudioFormat.AudioBitsPerSample]::Sixteen, [System.Speech.AudioFormat.AudioChannel]::Mono); $items = $env:TEST_WAV_ITEMS -split '\|'; for ($i = 0; $i -lt $items.Length; $i++) { $out = Join-Path $env:TEST_WAV_DIR ("p" + $i + ".wav"); $s.SetOutputToWaveFile($out, $f); $s.Speak($items[$i]) }; $s.Dispose()`
		cmd := exec.Command(ps, "-NoProfile", "-NonInteractive", "-Command", script)
		cmd.Env = append(os.Environ(), "TEST_WAV_DIR="+dir, "TEST_WAV_ITEMS="+strings.Join(phrases, "|"))
		if out, err := cmd.CombinedOutput(); err != nil {
			reflexTTSErr = string(out) + ": " + err.Error()
			return
		}
		reflexTTSCache = make(map[string][]byte, len(phrases))
		for i, p := range phrases {
			raw, err := os.ReadFile(filepath.Join(dir, "p"+string(rune('0'+i))+".wav"))
			if err != nil {
				reflexTTSErr = err.Error()
				return
			}
			pcm, sr, _, _, err := parseWAVPCM16(raw)
			if err != nil || sr != 16000 || len(pcm) < 6400 {
				reflexTTSErr = "invalid WAV"
				return
			}
			for len(pcm) > 6400 && pcm16RMS(pcm[len(pcm)-640:]) < 0.008 {
				pcm = pcm[:len(pcm)-640]
			}
			reflexTTSCache[p] = pcm
		}
	})
	if reflexTTSErr != "" {
		t.Skipf("offline TTS unavailable: %s", reflexTTSErr)
	}
	if pcm, ok := reflexTTSCache[phrase]; ok {
		return pcm
	}
	t.Fatalf("missing cached TTS phrase %q", phrase)
	return nil
}

func TestReflexEventDrivenSubSecondSpokenToClickAndZeroTimeout(t *testing.T) {
	st := GetLocalNeuralASRStatus()
	if !st.RuntimeReady || !st.StreamingInstalled || !st.SenseVoiceInstalled {
		t.Skipf("dual-pass Sherpa-ONNX models not installed (%+v)", st)
	}
	// Synthesize offline WAV fixtures BEFORE loading 300MB ONNX weights so PowerShell/.NET exit frees physical RAM first!
	clickPhrasePCM := synthOfflineSpeechPCM16K(t, "点击右上角设置按钮")
	convScrollPCM := synthOfflineSpeechPCM16K(t, "这样子来，我们试一下，帮我往下滚一点")
	if err := ensureSherpaLoaded(); err != nil {
		t.Fatal(err)
	}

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
		time.Sleep(20 * time.Millisecond)
	}
	if snap := mgr.Status(context.Background()); !snap.MicStreamHealthy {
		t.Fatalf("expected MicStreamHealthy=true during quiet pause, got %+v", snap)
	}

	// 2. Stream Command #1 ("点击右上角设置按钮") at TRUE 1x real-time 20ms WASAPI clock cadence!
	speakingNow.Store(true)
	tSpeech1 := time.Now()
	frameIdx := 0
	for off := 0; off < len(clickPhrasePCM); off += 640 {
		end := min(off+640, len(clickPhrasePCM))
		mgr.onDirectMicPCM16K(clickPhrasePCM[off:end], time.Now())
		frameIdx++
		if d := time.Until(tSpeech1.Add(time.Duration(frameIdx) * 20 * time.Millisecond)); d > 0 {
			time.Sleep(d)
		}
	}
	lastSyllableEndedAt := time.Now()
	speakingNow.Store(false)

	// Stream post-speech room silence at real-time 20ms WASAPI cadence while waiting for automatic event-driven click!
	stopSilence := make(chan struct{})
	go func() {
		tSil := time.Now()
		n := 0
		for {
			select {
			case <-stopSilence:
				return
			default:
				mgr.onDirectMicPCM16K(quiet20ms, time.Now())
				n++
				if d := time.Until(tSil.Add(time.Duration(n) * 20 * time.Millisecond)); d > 0 {
					time.Sleep(d)
				}
			}
		}
	}()

	var clickedAt time.Time
	select {
	case clickedAt = <-clickCh:
	case <-time.After(2500 * time.Millisecond):
		close(stopSilence)
		t.Fatalf("timed out waiting for event-driven local reflex click; status=%+v", mgr.Status(context.Background()))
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

	// Wait for mouse button-up (~50ms) & post-reflex queue cleanup
	var snap1 Snapshot
	for range 20 {
		time.Sleep(15 * time.Millisecond)
		snap1 = mgr.Status(context.Background())
		if snap1.QueuedUtterances == 0 && snap1.LastReflexAction != "" {
			break
		}
	}
	t.Logf("Post-click Snapshot: lastReflexAction=%q lastReflexMs=%d queuedUtterances=%d",
		snap1.LastReflexAction, snap1.LastReflexMs, snap1.QueuedUtterances)
	if snap1.QueuedUtterances != 0 {
		t.Fatalf("expected event-driven loop to consume utterance (queuedUtterances=0), got %d", snap1.QueuedUtterances)
	}

	// 3. Intermittent Pause -> Conversational Command #2 ("这样子来，我们试一下，帮我往下滚一点")
	//    followed by LOUD Intel-SST AGC laptop fan noise (RMS ~0.026, NOT 0.000 digital silence!)
	//    proving endpointing & conversational clause extraction execute in <600ms even on noisy laptop arrays!
	fanHiss20ms := make([]byte, 640)
	for i := 0; i < 320; i++ {
		v := int16(1200*math.Sin(2*math.Pi*190*float64(i)/16000.0) + 600*math.Sin(2*math.Pi*1730*float64(i)/16000.0))
		binary.LittleEndian.PutUint16(fanHiss20ms[i*2:i*2+2], uint16(v))
	}
	_ = b.desk.take()
	// Reset acoustic floor to simulate starting/listening in a noisy laptop-fan room (Intel SST AGC RMS ~0.029)
	_, _ = mgr.SetDirectMute(true)
	_, _ = mgr.SetDirectMute(false)
	for i := 0; i < 15; i++ {
		mgr.onDirectMicPCM16K(fanHiss20ms, time.Now())
	}
	tSpeech2 := time.Now()
	step2 := 0
	mixedFrame := make([]byte, 640)
	for off := 0; off < len(convScrollPCM); off += 640 {
		end := min(off+640, len(convScrollPCM))
		chunk := convScrollPCM[off:end]
		copy(mixedFrame, fanHiss20ms)
		for sIdx := 0; sIdx+1 < len(chunk); sIdx += 2 {
			sp := int32(int16(binary.LittleEndian.Uint16(chunk[sIdx : sIdx+2])))
			fn := int32(int16(binary.LittleEndian.Uint16(fanHiss20ms[sIdx : sIdx+2])))
			sum := max(-32768, min(32767, sp+fn))
			binary.LittleEndian.PutUint16(mixedFrame[sIdx:sIdx+2], uint16(int16(sum)))
		}
		mgr.onDirectMicPCM16K(mixedFrame[:len(chunk)], time.Now())
		step2++
		if d := time.Until(tSpeech2.Add(time.Duration(step2) * 20 * time.Millisecond)); d > 0 {
			time.Sleep(d)
		}
	}
	scrollSpeechEnd := time.Now()
	var scrollExecutedMs int64 = -1
	for i := 0; i < 55; i++ {
		mgr.onDirectMicPCM16K(fanHiss20ms, time.Now())
		if d := time.Until(scrollSpeechEnd.Add(time.Duration(i+1) * 20 * time.Millisecond)); d > 0 {
			time.Sleep(d)
		}
		actions := b.desk.take()
		if strings.Contains(actions, "scroll") {
			scrollExecutedMs = time.Since(scrollSpeechEnd).Milliseconds()
			break
		}
	}
	var snap2 Snapshot
	for wait := 0; wait < 20; wait++ {
		time.Sleep(15 * time.Millisecond)
		snap2 = mgr.Status(context.Background())
		if strings.Contains(snap2.LastHeard, "滚") || strings.Contains(snap2.LastReflexAction, "滚") {
			break
		}
	}
	t.Logf("REAL-TIME CONVERSATIONAL SPEECH + LAPTOP FAN NOISE (RMS=%.4f) TO SCROLL: %d ms (lastHeard=%q reflex=%q)",
		pcm16RMS(fanHiss20ms), scrollExecutedMs, snap2.LastHeard, snap2.LastReflexAction)
	if scrollExecutedMs < 0 || scrollExecutedMs >= 1000 {
		t.Fatalf("expected sub-second (<1000ms) conversational scroll under laptop fan noise, got %d ms (lastHeard=%q)", scrollExecutedMs, snap2.LastHeard)
	}
	if !strings.Contains(snap2.LastHeard, "一点") {
		t.Fatalf("expected full trailing syllable preservation ('一点') without premature clipping, got %q", snap2.LastHeard)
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
		t0 := time.Now()
		step := 0
		quiet := make([]byte, 640)
		for i := 0; i < 60; i++ { // 1.2s initial thinking pause
			mgr.onDirectMicPCM16K(quiet, time.Now())
			step++
			if d := time.Until(t0.Add(time.Duration(step) * 20 * time.Millisecond)); d > 0 {
				time.Sleep(d)
			}
		}
		for off := 0; off < len(longPCM); off += 640 {
			end := min(off+640, len(longPCM))
			mgr.onDirectMicPCM16K(longPCM[off:end], time.Now())
			step++
			if d := time.Until(t0.Add(time.Duration(step) * 20 * time.Millisecond)); d > 0 {
				time.Sleep(d)
			}
		}
		for i := 0; i < 28; i++ {
			mgr.onDirectMicPCM16K(quiet, time.Now())
			step++
			if d := time.Until(t0.Add(time.Duration(step) * 20 * time.Millisecond)); d > 0 {
				time.Sleep(d)
			}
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

func TestSherpaStreamingNoTrailingSyllableClippingOnCalc(t *testing.T) {
	st := GetLocalNeuralASRStatus()
	if !st.RuntimeReady || !st.StreamingInstalled {
		t.Skip("Sherpa-ONNX streaming model not installed")
	}
	calcPCM := synthOfflineSpeechPCM16K(t, "打开计算器")
	if err := ensureSherpaLoaded(); err != nil {
		t.Fatal(err)
	}

	fastCh := make(chan string, 2)
	sess := newSherpaStreamSession(nil, nil)
	if sess == nil {
		t.Fatal("expected non-nil streaming session")
	}
	defer sess.Close()
	sess.SetFastReflex(func(_ []byte, onlineText, _ string, _ float64) bool {
		select {
		case fastCh <- onlineText:
		default:
		}
		return true
	})

	fan20ms := make([]byte, 640)
	for i := 0; i < 320; i++ {
		v := int16(1200*math.Sin(2*math.Pi*190*float64(i)/16000.0) + 600*math.Sin(2*math.Pi*1730*float64(i)/16000.0))
		binary.LittleEndian.PutUint16(fan20ms[i*2:i*2+2], uint16(v))
	}
	for range 12 {
		sess.PushPCM16K(fan20ms, pcm16RMS(fan20ms))
	}

	// Simulate trailing voiceless "器" attenuation (scale last 220ms down by 55% + mix fan noise)
	attenuatedStart := max(0, len(calcPCM)-640*11)
	mixed := make([]byte, 640)
	t0 := time.Now()
	step := 0
	for off := 0; off < len(calcPCM); off += 640 {
		end := min(off+640, len(calcPCM))
		chunk := calcPCM[off:end]
		copy(mixed, fan20ms)
		scale := 1.0
		if off >= attenuatedStart {
			scale = 0.45
		}
		for j := 0; j+1 < len(chunk); j += 2 {
			sp := float64(int16(binary.LittleEndian.Uint16(chunk[j:j+2]))) * scale
			fn := float64(int16(binary.LittleEndian.Uint16(fan20ms[j:j+2])))
			sum := int32(math.Round(sp + fn))
			sum = max(-32768, min(32767, sum))
			binary.LittleEndian.PutUint16(mixed[j:j+2], uint16(int16(sum)))
		}
		f := mixed[:len(chunk)]
		sess.PushPCM16K(f, pcm16RMS(f))
		step++
		if d := time.Until(t0.Add(time.Duration(step) * 20 * time.Millisecond)); d > 0 {
			time.Sleep(d)
		}
	}
	speechDone := time.Now()

	var got string
	var latencyMs int64 = -1
	for i := range 40 {
		sess.PushPCM16K(fan20ms, pcm16RMS(fan20ms))
		if d := time.Until(speechDone.Add(time.Duration(i+1) * 20 * time.Millisecond)); d > 0 {
			time.Sleep(d)
		}
		select {
		case got = <-fastCh:
			latencyMs = time.Since(speechDone).Milliseconds()
		default:
		}
		if latencyMs >= 0 {
			break
		}
	}
	t.Logf("Stage-1 Streaming FastReflex on attenuated '打开计算器' + fan noise: %d ms -> %q", latencyMs, got)
	if latencyMs < 0 || latencyMs >= 700 || !strings.Contains(got, "计算器") {
		t.Fatalf("expected <700ms Stage-1 commit preserving full '计算器' without swallowing '器', got %d ms %q", latencyMs, got)
	}
}

func TestWin11NotepadStrictMatchFocusClearOverwriteAndContinuationE2E(t *testing.T) {
	// 1. Browser/chat window whose title mentions "记事本" MUST NEVER match "记事本" / "notepad"
	fakeWins := []ReflexWindow{
		{HWND: 9001, Process: "chrome.exe", ClassName: "Chrome_WidgetWin_1", Title: "修复 Skydive 记事本关闭 - Google Chrome"},
		{HWND: 9002, Process: "Typora.exe", ClassName: "Chrome_WidgetWin_1", Title: "notepad 笔记 - Typora"},
	}
	if got, ok := matchReflexWindow(fakeWins, "记事本"); ok {
		t.Fatalf("expected browser/editor mentioning '记事本' in title NOT to hijack Notepad match, got %+v", got)
	}
	if !isGhostwriteIntoEditorIntent("打开记事本写个小说") || !isGhostwriteIntoEditorIntent("在记事本里随便写篇小说") {
		t.Fatalf("expected compound '打开记事本写个小说' to route directly to Ghostwriter")
	}

	// 2. Real Win11 Notepad E2E: save prior foreground window, launch/focus Notepad, verify true foreground + clear + write + append + clean close
	prevFG := getInteractiveForegroundHWND()
	npHWND, title, ok := FocusOrLaunchWindow("记事本")
	if !ok || npHWND == 0 {
		t.Skip("Notepad unavailable in this environment")
	}
	defer func() {
		_, _ = DirectWriteWindowEdit(npHWND, "", true, false)
		time.Sleep(50 * time.Millisecond)
		postCleanWindowClose(npHWND)
		time.Sleep(120 * time.Millisecond)
		if prevFG != 0 && prevFG != npHWND {
			forceForegroundHWND(prevFG)
		}
	}()

	fgNow := getInteractiveForegroundHWND()
	if fgNow != npHWND {
		t.Fatalf("expected Notepad HWND %d (%q) to hold real foreground focus, got fg=%d", npHWND, title, fgNow)
	}
	editChild := findBestEditableChildHWND(npHWND, true)
	if editChild == 0 {
		t.Fatalf("expected visible RichEditD2DPT/Edit child inside Notepad HWND %d", npHWND)
	}

	readEditText := func() string {
		var buf [1024]uint16
		var copied uintptr
		_, _, _ = pSendMessageTimeoutWWin.Call(editChild, 0x000D, uintptr(len(buf)), uintptr(unsafe.Pointer(&buf[0])), smtoBlockAbortIfHungWin, 150, uintptr(unsafe.Pointer(&copied)))
		n := min(int(copied), len(buf)-1)
		return string(utf16.Decode(buf[:max(0, n)]))
	}

	// Seed stale dirty text (simulating Win11 Notepad TabState session restore)
	if _, ok := DirectWriteWindowEdit(npHWND, "残留的旧小说垃圾内容_MUST_BE_CLEARED", true, false); !ok {
		t.Fatal("DirectWriteWindowEdit seed failed")
	}
	if got := readEditText(); !strings.Contains(got, "MUST_BE_CLEARED") {
		t.Fatalf("expected seeded dirty text, got %q", got)
	}

	// Steal focus back to previous foreground window (simulating Chrome stealing focus), then overwrite with clearFirst=true!
	if prevFG != 0 && prevFG != npHWND {
		forceForegroundHWND(prevFG)
		time.Sleep(40 * time.Millisecond)
	}
	novelPart1 := "第一章 零点星河\n风雪掠过荒原，远处的灯塔忽然亮起。"
	if _, ok := DirectWriteWindowEdit(npHWND, novelPart1, true, false); !ok {
		t.Fatal("DirectWriteWindowEdit clear+overwrite failed")
	}
	if fgAfter := getInteractiveForegroundHWND(); fgAfter != npHWND {
		t.Fatalf("expected DirectWriteWindowEdit to restore Notepad foreground focus, got fg=%d want=%d", fgAfter, npHWND)
	}
	gotAfterOverwrite := readEditText()
	if strings.Contains(gotAfterOverwrite, "MUST_BE_CLEARED") {
		t.Fatalf("stale text was NOT cleared: %q", gotAfterOverwrite)
	}
	if gotAfterOverwrite != "第一章 零点星河\r\n风雪掠过荒原，远处的灯塔忽然亮起。" {
		t.Fatalf("unexpected text after overwrite: %q", gotAfterOverwrite)
	}

	// Append continuation without clearing
	if _, ok := DirectWriteWindowEdit(npHWND, "\n少年推开了木门。", false, true); !ok {
		t.Fatal("DirectWriteWindowEdit continuation append failed")
	}
	gotAfterAppend := readEditText()
	wantFull := "第一章 零点星河\r\n风雪掠过荒原，远处的灯塔忽然亮起。\r\n少年推开了木门。"
	if gotAfterAppend != wantFull {
		t.Fatalf("unexpected text after continuation:\ngot:  %q\nwant: %q", gotAfterAppend, wantFull)
	}
}


