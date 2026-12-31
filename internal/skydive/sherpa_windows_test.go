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
	"testing"
	"time"
	"unsafe"
)

func TestSherpaCAPIStructLayoutExactABI(t *testing.T) {
	if got := unsafe.Sizeof(cSherpaFeatureConfig{}); got != 8 {
		t.Fatalf("sizeof(cSherpaFeatureConfig) = %d, want 8", got)
	}
	if got := unsafe.Sizeof(cSherpaOnlineModelConfig{}); got != 136 {
		t.Fatalf("sizeof(cSherpaOnlineModelConfig) = %d, want 136", got)
	}
	if got := unsafe.Sizeof(cSherpaOnlineRecognizerConfig{}); got != 272 {
		t.Fatalf("sizeof(cSherpaOnlineRecognizerConfig) = %d, want 272", got)
	}

	var onCfg cSherpaOnlineRecognizerConfig
	for _, tc := range []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"FeatConfig", unsafe.Offsetof(onCfg.FeatConfig), 0},
		{"ModelConfig", unsafe.Offsetof(onCfg.ModelConfig), 8},
		{"ModelConfig.Tokens", unsafe.Offsetof(onCfg.ModelConfig.Tokens), 48},
		{"ModelConfig.NumThreads", unsafe.Offsetof(onCfg.ModelConfig.NumThreads), 56},
		{"ModelConfig.Provider", unsafe.Offsetof(onCfg.ModelConfig.Provider), 64},
		{"ModelConfig.ModelingUnit", unsafe.Offsetof(onCfg.ModelConfig.ModelingUnit), 88},
		{"ModelConfig.BpeVocab", unsafe.Offsetof(onCfg.ModelConfig.BpeVocab), 96},
		{"DecodingMethod", unsafe.Offsetof(onCfg.DecodingMethod), 144},
		{"EnableEndpoint", unsafe.Offsetof(onCfg.EnableEndpoint), 156},
		{"Rule1MinTrailingSilence", unsafe.Offsetof(onCfg.Rule1MinTrailingSilence), 160},
		{"Rule2MinTrailingSilence", unsafe.Offsetof(onCfg.Rule2MinTrailingSilence), 164},
		{"Rule3MinUtteranceLength", unsafe.Offsetof(onCfg.Rule3MinUtteranceLength), 168},
		{"Hr", unsafe.Offsetof(onCfg.Hr), 248},
	} {
		if tc.got != tc.want {
			t.Fatalf("OnlineRecognizerConfig.%s offset = %d, want %d", tc.name, tc.got, tc.want)
		}
	}

	if got := unsafe.Sizeof(cSherpaOfflineModelConfig{}); got != 504 {
		t.Fatalf("sizeof(cSherpaOfflineModelConfig) = %d, want 504", got)
	}
	var offCfg cSherpaOfflineRecognizerConfig
	for _, tc := range []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"FeatConfig", unsafe.Offsetof(offCfg.FeatConfig), 0},
		{"ModelConfig", unsafe.Offsetof(offCfg.ModelConfig), 8},
		{"ModelConfig.Tokens", unsafe.Offsetof(offCfg.ModelConfig.Tokens), 96},
		{"ModelConfig.NumThreads", unsafe.Offsetof(offCfg.ModelConfig.NumThreads), 104},
		{"ModelConfig.Provider", unsafe.Offsetof(offCfg.ModelConfig.Provider), 112},
		{"ModelConfig.SenseVoice", unsafe.Offsetof(offCfg.ModelConfig.SenseVoice), 152},
		{"LmConfig", unsafe.Offsetof(offCfg.LmConfig), 512},
		{"DecodingMethod", unsafe.Offsetof(offCfg.DecodingMethod), 528},
		{"MaxActivePaths", unsafe.Offsetof(offCfg.MaxActivePaths), 536},
		{"Hr", unsafe.Offsetof(offCfg.Hr), 584},
		{"TailSafetyPad", unsafe.Offsetof(offCfg.TailSafetyPad), 608},
	} {
		if tc.got != tc.want {
			t.Fatalf("OfflineRecognizerConfig.%s offset = %d, want %d", tc.name, tc.got, tc.want)
		}
	}
}

func TestSherpaNativeDualPassLiveSpeechAndNoiseImmunity(t *testing.T) {
	st := GetLocalNeuralASRStatus()
	if !st.RuntimeReady || (!st.StreamingInstalled && !st.SenseVoiceInstalled) {
		t.Skipf("local Sherpa-ONNX models not installed (%+v)", st)
	}

	// Generate a real ~3.2s Mandarin + English spoken PCM16K clip via Windows SAPI TTS (100% offline!)
	tmpWav := filepath.Join(t.TempDir(), "real_speech.wav")
	ps, err := exec.LookPath("powershell.exe")
	if err != nil {
		t.Skip("powershell unavailable for offline TTS fixture generation")
	}
	genScript := `
Add-Type -AssemblyName System.Speech
$s = New-Object System.Speech.Synthesis.SpeechSynthesizer
$fmt = New-Object System.Speech.AudioFormat.SpeechAudioFormatInfo(16000, [System.Speech.AudioFormat.AudioBitsPerSample]::Sixteen, [System.Speech.AudioFormat.AudioChannel]::Mono)
$s.SetOutputToWaveFile($env:TEST_WAV_OUT, $fmt)
$s.Speak("打开浏览器点击右上角设置按钮")
$s.Dispose()
`
	cmd := exec.Command(ps, "-NoProfile", "-NonInteractive", "-Command", genScript)
	cmd.Env = append(os.Environ(), "TEST_WAV_OUT="+tmpWav)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("offline TTS fixture generation unavailable: %v (%s)", err, string(out))
	}
	wavBytes, err := os.ReadFile(tmpWav)
	if err != nil {
		t.Fatal(err)
	}
	speechPCM, sr, _, _, err := parseWAVPCM16(wavBytes)
	if err != nil || sr != 16000 || len(speechPCM) < 16000 {
		t.Fatalf("invalid generated speech WAV: sr=%d len=%d err=%v", sr, len(speechPCM), err)
	}
	audioDurMs := float64(len(speechPCM)/2) * 1000.0 / 16000.0

	// 1. Warm up & measure pure-Go in-process SenseVoiceSmall INT8 latency
	if err := ensureSherpaLoaded(); err != nil {
		t.Fatalf("ensureSherpaLoaded failed: %v", err)
	}
	t0 := time.Now()
	svTxt, svEng, svConf := sherpaRecognizePCM16K(speechPCM, 16000)
	warmDecodeMs := float64(time.Since(t0).Microseconds()) / 1000.0
	t.Logf("Warm in-process Sherpa decode: %.1f ms for %.0f ms audio (RTF=%.4f) engine=%s conf=%.2f -> %q",
		warmDecodeMs, audioDurMs, warmDecodeMs/audioDurMs, svEng, svConf, svTxt)
	if !strings.Contains(svTxt, "浏览器") || !strings.Contains(svTxt, "设置") {
		t.Fatalf("unexpected recognition output: %q", svTxt)
	}

	// 2. Test full 20ms Streaming Session:
	//    (a) Inject loud keyboard-click / white-noise burst -> MUST produce ZERO false utterances!
	//    (b) Inject real speech + 400ms trailing silence -> MUST emit progressive live partials AND commit final punctuated transcript!
	var (
		mu       sync.Mutex
		partials []string
		finals   []string
		engines  []string
	)
	doneCh := make(chan struct{}, 1)
	sess := newSherpaStreamSession(
		func(p string) {
			if p == "" {
				return
			}
			mu.Lock()
			partials = append(partials, p)
			mu.Unlock()
		},
		func(_ []byte, text, engine string, _ float64) {
			mu.Lock()
			finals = append(finals, text)
			engines = append(engines, engine)
			mu.Unlock()
			select {
			case doneCh <- struct{}{}:
			default:
			}
		},
	)
	if sess == nil {
		t.Fatal("expected non-nil sherpaStreamSession")
	}
	defer sess.Close()

	// (a) 260ms loud non-speech click/buzz noise + 700ms silence
	noiseFrames := make([]byte, 16000*2) // 1s total
	for i := 0; i < 16000*260/1000; i++ {
		// High-frequency clicks + 60Hz hum (no human phonemes)
		v := int16(7500 * math.Sin(2*math.Pi*2900*float64(i)/16000.0))
		binary.LittleEndian.PutUint16(noiseFrames[i*2:i*2+2], uint16(v))
	}
	for off := 0; off < len(noiseFrames); off += 640 {
		end := min(off+640, len(noiseFrames))
		f := noiseFrames[off:end]
		sess.PushPCM16K(f, pcm16RMS(f))
	}
	time.Sleep(150 * time.Millisecond)
	mu.Lock()
	if len(finals) != 0 {
		mu.Unlock()
		t.Fatalf("expected keyboard/click noise burst to produce 0 false utterances, got %v", finals)
	}
	mu.Unlock()

	// (b) Feed real spoken command in 20ms frames + 420ms trailing silence
	paddedSpeech := append(append([]byte{}, speechPCM...), make([]byte, 16000*420/1000*2)...)
	tFeedEnd := time.Time{}
	for off := 0; off < len(paddedSpeech); off += 640 {
		end := min(off+640, len(paddedSpeech))
		f := paddedSpeech[off:end]
		sess.PushPCM16K(f, pcm16RMS(f))
	}
	tFeedEnd = time.Now()

	select {
	case <-doneCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for streaming session final commit")
	}
	postFeedLatencyMs := float64(time.Since(tFeedEnd).Microseconds()) / 1000.0

	mu.Lock()
	gotPartials := append([]string{}, partials...)
	gotFinals := append([]string{}, finals...)
	gotEngines := append([]string{}, engines...)
	mu.Unlock()

	t.Logf("Streaming partials (%d updates): %v", len(gotPartials), gotPartials)
	t.Logf("Final committed in %.1f ms after last frame: %q (engine=%v)", postFeedLatencyMs, gotFinals, gotEngines)

	if st.StreamingInstalled && len(gotPartials) < 2 {
		t.Fatalf("expected >=2 progressive live partial caption updates during speech, got %v", gotPartials)
	}
	if len(gotFinals) != 1 || !strings.Contains(gotFinals[0], "浏览器") || !strings.Contains(gotFinals[0], "设置") {
		t.Fatalf("unexpected final committed utterance: %v", gotFinals)
	}
}

func TestSherpaManagerDirectVoiceZeroWaitAndBenchmark(t *testing.T) {
	st := GetLocalNeuralASRStatus()
	if !st.RuntimeReady || (!st.StreamingInstalled && !st.SenseVoiceInstalled) {
		t.Skipf("local Sherpa-ONNX models not installed (%+v)", st)
	}

	// 1. Verify /admin BenchmarkLocalNeuralASR self-test (including real speech synthesis & RTF)
	bench := BenchmarkLocalNeuralASR(nil)
	t.Logf("BenchmarkLocalNeuralASR: %+v", bench)
	if !bench.OK || bench.FinalDecodeMs <= 0 || bench.RTF <= 0 || bench.RTF > 0.35 {
		t.Fatalf("unexpected benchmark result: %+v", bench)
	}

	// 2. Verify full Manager Direct-Voice pipeline with mixed Mandarin + ITN digits
	//    even when BaseURL points to a closed port (zero network timeout, 0ms listen wait after commit!)
	ps, err := exec.LookPath("powershell.exe")
	if err != nil {
		t.Skip("powershell unavailable for offline TTS fixture generation")
	}
	tmpWav := filepath.Join(t.TempDir(), "itn_speech.wav")
	genScript := `Add-Type -AssemblyName System.Speech; $s = New-Object System.Speech.Synthesis.SpeechSynthesizer; $f = New-Object System.Speech.AudioFormat.SpeechAudioFormatInfo(16000, [System.Speech.AudioFormat.AudioBitsPerSample]::Sixteen, [System.Speech.AudioFormat.AudioChannel]::Mono); $s.SetOutputToWaveFile($env:TEST_WAV_OUT, $f); $s.Speak("查看端口八零八零运行状态"); $s.Dispose()`
	cmd := exec.Command(ps, "-NoProfile", "-NonInteractive", "-Command", genScript)
	cmd.Env = append(os.Environ(), "TEST_WAV_OUT="+tmpWav)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("offline TTS fixture generation unavailable: %v (%s)", err, string(out))
	}
	rawWav, err := os.ReadFile(tmpWav)
	if err != nil {
		t.Fatal(err)
	}
	pcm, sr, _, _, err := parseWAVPCM16(rawWav)
	if err != nil || sr != 16000 {
		t.Fatalf("invalid WAV: sr=%d err=%v", sr, err)
	}

	mgr := NewManager(t.TempDir(), func() Settings {
		// Deliberately point BaseURL at an unreachable port and VoiceTranscribe=false (default):
		// ListenDirectVoice(Transcribe: true) MUST return immediately using the pre-populated Sherpa transcript!
		return Settings{BaseURL: "http://127.0.0.1:39991", HUD: false, VoiceTranscribe: false}
	}, nil)
	defer mgr.Close()

	padded := append(append([]byte{}, pcm...), make([]byte, 16000*400/1000*2)...)
	mgr.InjectRealSpeechPCM16KForTest(padded)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	wantTranscribe := true
	lres, err := mgr.ListenDirectVoice(ctx, DirectListenOptions{
		Timeout:    2500 * time.Millisecond,
		Transcribe: &wantTranscribe,
	})
	if err != nil || !lres.Heard || lres.Utterance == nil {
		t.Fatalf("expected heard utterance from Manager Direct-Voice pipeline, got res=%+v err=%v", lres, err)
	}
	t.Logf("Manager Direct-Voice Utterance: transcript=%q engine=%s conf=%.2f dur=%dms",
		lres.Utterance.Transcript, lres.Utterance.TranscriptEngine, lres.Utterance.TranscriptConfidence, lres.Utterance.DurationMs)
	if !strings.Contains(lres.Utterance.Transcript, "端口") || (!strings.Contains(lres.Utterance.Transcript, "8080") && !strings.Contains(lres.Utterance.Transcript, "八零八零")) {
		t.Fatalf("unexpected transcript from Manager Direct-Voice: %q", lres.Utterance.Transcript)
	}
	if !strings.HasPrefix(lres.Utterance.TranscriptEngine, "sherpa-onnx:") {
		t.Fatalf("expected sherpa-onnx engine, got %q", lres.Utterance.TranscriptEngine)
	}
}
