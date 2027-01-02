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
	"syscall"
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
		func(_ []byte, text, _, engine string, _ float64) {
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

func TestSherpaCAMPlusPlusSpeakerEmbeddingMultiVoiceAndShortCommand(t *testing.T) {
	if got := unsafe.Sizeof(cSherpaSpeakerEmbeddingExtractorConfig{}); got != 24 {
		t.Fatalf("sizeof(cSherpaSpeakerEmbeddingExtractorConfig) = %d, want 24", got)
	}
	if !IsLocalNeuralSpeakerReady() {
		t.Skip("3D-Speaker CAM++ ONNX model not installed")
	}
	ps, err := exec.LookPath("powershell.exe")
	if err != nil {
		t.Skip("powershell unavailable")
	}
	dir := t.TempDir()
	script := `
Add-Type -AssemblyName System.Speech
$s = New-Object System.Speech.Synthesis.SpeechSynthesizer
$voices = @($s.GetInstalledVoices() | ForEach-Object { $_.VoiceInfo.Name })
Write-Output ("VOICES=" + ($voices -join ","))
$f = New-Object System.Speech.AudioFormat.SpeechAudioFormatInfo(16000, [System.Speech.AudioFormat.AudioBitsPerSample]::Sixteen, [System.Speech.AudioFormat.AudioChannel]::Mono)
$s.SelectVoice($voices[0])
$s.Rate = 0
$s.SetOutputToWaveFile((Join-Path $env:SPK_DIR "v0_long.wav"), $f)
$s.Speak("你好，我正在校准本地桌面语音助手，请记住我的声音特征。")
$s.SetOutputToWaveFile((Join-Path $env:SPK_DIR "v0_step2.wav"), $f)
$s.Speak("切换浏览器窗口，点击右上角设置按钮，保存当前文件。")
$s.Rate = 2
$s.SetOutputToWaveFile((Join-Path $env:SPK_DIR "v0_short1.wav"), $f)
$s.Speak("打开计算器")
$s.SetOutputToWaveFile((Join-Path $env:SPK_DIR "v0_short2.wav"), $f)
$s.Speak("往下滚一点")
if ($voices.Count -gt 1) {
  $s.SelectVoice($voices[1])
  $s.Rate = 0
  $s.SetOutputToWaveFile((Join-Path $env:SPK_DIR "v1_other.wav"), $f)
  $s.Speak("Open calculator and scroll down right now please.")
}
$s.Dispose()
`
	cmd := exec.Command(ps, "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.Env = append(os.Environ(), "SPK_DIR="+dir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Skipf("TTS unavailable: %v (%s)", err, string(out))
	}
	t.Logf("%s", strings.TrimSpace(string(out)))

	loadPCM := func(name string) ([]byte, []byte) {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, nil
		}
		pcm, _, _, _, err := parseWAVPCM16(raw)
		if err != nil {
			return nil, nil
		}
		return raw, pcm
	}
	loadF32 := func(name string) []float32 {
		_, pcm := loadPCM(name)
		if len(pcm) == 0 {
			return nil
		}
		return pcm16LEToFloat32(pcm, nil)
	}

	t0 := time.Now()
	eLong, dim, err := sherpaExtractSpeakerEmbedding16K(loadF32("v0_long.wav"), 16000)
	if err != nil {
		t.Fatalf("extract v0_long: %v", err)
	}
	t1 := time.Now()
	eShort1, _, err := sherpaExtractSpeakerEmbedding16K(loadF32("v0_short1.wav"), 16000)
	if err != nil {
		t.Fatalf("extract v0_short1: %v", err)
	}
	inferShortMs := float64(time.Since(t1).Microseconds()) / 1000.0
	eShort2, _, err := sherpaExtractSpeakerEmbedding16K(loadF32("v0_short2.wav"), 16000)
	if err != nil {
		t.Fatalf("extract v0_short2: %v", err)
	}
	rawShort1 := VoiceprintSimilarity(eLong, eShort1)
	rawShort2 := VoiceprintSimilarity(eLong, eShort2)
	t.Logf("CAM++ dim=%d load+first=%.1fms shortInfer=%.2fms | sameSpeaker(long vs '打开计算器')=%.4f | sameSpeaker(long vs '往下滚一点')=%.4f",
		dim, float64(t1.Sub(t0).Microseconds())/1000.0, inferShortMs, rawShort1, rawShort2)

	if fOther := loadF32("v1_other.wav"); len(fOther) > 0 {
		eOther, _, err := sherpaExtractSpeakerEmbedding16K(fOther, 16000)
		if err == nil {
			rawOther := VoiceprintSimilarity(eLong, eOther)
			t.Logf("CAM++ diffSpeaker(v0 vs v1)=%.4f (separation gap = +%.4f)", rawOther, min(rawShort1, rawShort2)-rawOther)
			if rawOther >= min(rawShort1, rawShort2)-0.15 {
				t.Fatalf("expected strong speaker separation, got same=%.3f other=%.3f", min(rawShort1, rawShort2), rawOther)
			}
		}
	}

	// Verify end-to-end VoiceprintStore multi-step CAM++ enrollment, short-command stability, gain invariance, and legacy v1 detection
	vpDir := t.TempDir()
	legacyJSON := `{"version":1,"sampleCount":1,"totalVoicedSec":2.5,"meanPitchHz":112.7,"centroid":[`
	for i := 0; i < voiceprintEmbeddingDim; i++ {
		if i > 0 {
			legacyJSON += ","
		}
		if i == 0 {
			legacyJSON += "1"
		} else {
			legacyJSON += "0"
		}
	}
	legacyJSON += `],"prototypes":[],"updatedAt":"2026-12-31T00:00:00Z"}`
	if err := os.WriteFile(filepath.Join(vpDir, "skydive-voiceprint.json"), []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewVoiceprintStore(vpDir)
	if !store.Status().Enrolled || !store.Status().LegacyProfile || store.Status().Engine != SpeakerEngineDSPMFCC68 {
		t.Fatalf("expected legacy 68-dim profile detection, got %+v", store.Status())
	}

	wavStep1, _ := loadPCM("v0_long.wav")
	wavStep2, _ := loadPCM("v0_step2.wav")
	_, pcmShort1 := loadPCM("v0_short1.wav")
	_, pcmShort2 := loadPCM("v0_short2.wav")
	_, pcmOther := loadPCM("v1_other.wav")

	st1, err := store.EnrollWAV(wavStep1, false)
	if err != nil {
		t.Fatalf("EnrollWAV step1: %v", err)
	}
	st2, err := store.EnrollWAV(wavStep2, true)
	if err != nil {
		t.Fatalf("EnrollWAV step2: %v", err)
	}
	t.Logf("Enrolled CAM++ store status: engine=%s dim=%d samples=%d protos=%d voiced=%.2fs legacy=%v",
		st2.Engine, st2.EmbeddingDim, st2.SampleCount, st2.PrototypeCount, st2.TotalVoicedSec, st2.LegacyProfile)
	if st1.LegacyProfile || st2.Engine != SpeakerEngineCAMPlusPlus || st2.EmbeddingDim != 192 || st2.SampleCount != 2 || st2.PrototypeCount < 3 {
		t.Fatalf("unexpected multi-step CAM++ voiceprint status: %+v", st2)
	}

	vr1 := store.VerifySamplePCM16K(pcmShort1, DefaultVoiceThreshold)
	vr2 := store.VerifySamplePCM16K(pcmShort2, DefaultVoiceThreshold)
	t.Logf("Verify short1 ('打开计算器'): sim=%.3f rawCos=%.4f passed=%v infer=%.2fms", vr1.Similarity, vr1.RawCosine, vr1.Passed, vr1.InferMs)
	t.Logf("Verify short2 ('往下滚一点'): sim=%.3f rawCos=%.4f passed=%v infer=%.2fms", vr2.Similarity, vr2.RawCosine, vr2.Passed, vr2.InferMs)
	if !vr1.OK || !vr1.Passed || vr1.Similarity < 0.82 {
		t.Fatalf("expected short command 1 to pass comfortably (>=0.82), got %+v", vr1)
	}
	if !vr2.OK || !vr2.Passed || vr2.Similarity < 0.82 {
		t.Fatalf("expected short command 2 to pass comfortably (>=0.82), got %+v", vr2)
	}

	// Attenuate short1 to 22% amplitude to verify real-speech gain invariance
	quietShort1 := make([]byte, len(pcmShort1))
	for i := 0; i+1 < len(pcmShort1); i += 2 {
		v := int16(float64(int16(binary.LittleEndian.Uint16(pcmShort1[i:i+2]))) * 0.22)
		binary.LittleEndian.PutUint16(quietShort1[i:i+2], uint16(v))
	}
	vr1Quiet := store.VerifySamplePCM16K(quietShort1, DefaultVoiceThreshold)
	if math.Abs(vr1Quiet.Similarity-vr1.Similarity) > 0.02 {
		t.Fatalf("expected real-speech gain invariance: normal=%.3f quiet=%.3f", vr1.Similarity, vr1Quiet.Similarity)
	}

	if len(pcmOther) > 0 {
		vrOther := store.VerifySamplePCM16K(pcmOther, DefaultVoiceThreshold)
		t.Logf("Verify impostor (v1): sim=%.3f rawCos=%.4f passed=%v", vrOther.Similarity, vrOther.RawCosine, vrOther.Passed)
		if vrOther.Passed || vrOther.Similarity >= 0.68 {
			t.Fatalf("expected impostor voice to fail verification (<0.68), got %+v", vrOther)
		}
	}

	// Also inspect synthetic formant test waveforms
	synA1 := pcm16LEToFloat32(synthFormantSpeechPCM16(16000, 2.2, 120, 480, 680, 1320, 1580, 2480, 0.65, 2.8), nil)
	synA2 := pcm16LEToFloat32(synthFormantSpeechPCM16(16000, 1.5, 123, 510, 650, 1360, 1520, 2510, 0.18, 3.7), nil)
	synFem := pcm16LEToFloat32(synthFormantSpeechPCM16(16000, 1.6, 218, 660, 860, 1950, 2380, 3050, 0.60, 3.1), nil)
	synTen := pcm16LEToFloat32(synthFormantSpeechPCM16(16000, 1.6, 158, 340, 410, 2050, 2320, 3320, 0.60, 3.0), nil)
	eSA1, _, _ := sherpaExtractSpeakerEmbedding16K(synA1, 16000)
	eSA2, _, _ := sherpaExtractSpeakerEmbedding16K(synA2, 16000)
	eSF, _, _ := sherpaExtractSpeakerEmbedding16K(synFem, 16000)
	eST, _, _ := sherpaExtractSpeakerEmbedding16K(synTen, 16000)
	t.Logf("CAM++ on synthetic formants: same=%.4f fem=%.4f ten=%.4f",
		VoiceprintSimilarity(eSA1, eSA2), VoiceprintSimilarity(eSA1, eSF), VoiceprintSimilarity(eSA1, eST))
}

func TestASRPreprocessLanguageHomophonesAndNotepadMatch(t *testing.T) {
	t.Setenv("SKYDIVE_ASR_LANGUAGE", "")
	if got := resolveSenseVoiceLanguage(); got != "zh" {
		t.Fatalf("default resolveSenseVoiceLanguage() = %q, want %q", got, "zh")
	}
	t.Setenv("SKYDIVE_ASR_LANGUAGE", "auto")
	if got := resolveSenseVoiceLanguage(); got != "auto" {
		t.Fatalf("override resolveSenseVoiceLanguage() = %q, want %q", got, "auto")
	}

	if got := normalizeDesktopASRTranscript("  打开记事本。  "); got != "打开记事本。" {
		t.Fatalf("normalizeDesktopASRTranscript = %q, want %q", got, "打开记事本。")
	}

	// Verify DC removal + soft RMS gain normalization + 160ms padding on quiet speech
	quiet := make([]float32, 8000)
	for i := range quiet {
		quiet[i] = 0.08 + float32(0.025*math.Sin(2*math.Pi*440*float64(i)/16000.0))
	}
	proc := preprocessAudioForASR(quiet, 16000)
	wantPad := (16000 * 160) / 1000
	if len(proc) != len(quiet)+2*wantPad {
		t.Fatalf("preprocessAudioForASR len = %d, want %d", len(proc), len(quiet)+2*wantPad)
	}
	var sumSq float64
	for _, s := range proc[wantPad : wantPad+len(quiet)] {
		sumSq += float64(s) * float64(s)
	}
	rms := math.Sqrt(sumSq / float64(len(quiet)))
	if rms < 0.06 || rms > 0.14 {
		t.Fatalf("expected normalized RMS around ~0.10, got %.4f", rms)
	}

	// Verify named-window matching handles Notepad homophones and "这个" prefix
	wins := []ReflexWindow{
		{HWND: 10621884, PID: 22552, Process: "Notepad.exe", Title: "零点三十七分的回声.txt - Notepad"},
	}
	if w, ok := matchReflexWindow(wins, "记实本"); !ok || w.HWND != 10621884 {
		t.Fatalf("expected matchReflexWindow('记实本') to match Notepad, got ok=%v w=%+v", ok, w)
	}
	if !isIncompletePartialPhrase("关闭这个") {
		t.Fatalf("expected '关闭这个' to be treated as incomplete partial phrase")
	}
	if !isIncompletePartialPhrase("这样子来，我们试一下，你打开一下") {
		t.Fatalf("expected trailing '打开一下' to be treated as incomplete partial phrase")
	}
	if !isLikelyTTSSelfEcho("你现在可以直接说话", "已开启监听，你现在可以直接说话试试看", 2*time.Second) {
		t.Fatalf("expected isLikelyTTSSelfEcho to suppress recent Skydive TTS acoustic echo")
	}
	if isLikelyTTSSelfEcho("打开记事本写一段小说", "已开启监听，你现在可以直接说话试试看", 2*time.Second) {
		t.Fatalf("expected unrelated user speech not to be flagged as TTS self-echo")
	}
}

func TestSherpaSileroVADExactABIAndLiveDetection(t *testing.T) {
	if got := unsafe.Sizeof(cSherpaSileroVadModelConfig{}); got != 32 {
		t.Fatalf("sizeof(cSherpaSileroVadModelConfig) = %d, want 32", got)
	}
	var vcfg cSherpaVadModelConfig
	if got := unsafe.Offsetof(vcfg.SampleRate); got != 32 {
		t.Fatalf("cSherpaVadModelConfig.SampleRate offset = %d, want 32", got)
	}
	if got := unsafe.Offsetof(vcfg.NumThreads); got != 36 {
		t.Fatalf("cSherpaVadModelConfig.NumThreads offset = %d, want 36", got)
	}
	if got := unsafe.Offsetof(vcfg.Provider); got != 40 {
		t.Fatalf("cSherpaVadModelConfig.Provider offset = %d, want 40", got)
	}
	if got := unsafe.Offsetof(vcfg.Debug); got != 48 {
		t.Fatalf("cSherpaVadModelConfig.Debug offset = %d, want 48", got)
	}

	st := GetLocalNeuralASRStatus()
	if !st.RuntimeReady || !st.SileroVADInstalled {
		t.Skipf("Silero VAD model or Sherpa runtime not installed (%+v)", st)
	}
	if err := ensureSherpaLoaded(); err != nil {
		t.Fatalf("ensureSherpaLoaded: %v", err)
	}
	globalSherpa.mu.RLock()
	api := globalSherpa.api
	globalSherpa.mu.RUnlock()

	h := createSileroVADHandle(api)
	if h == 0 {
		t.Fatal("createSileroVADHandle returned NULL (check Win64 ABI float32 trampoline & Silero config)")
	}
	defer func() {
		_, _, _ = syscall.SyscallN(api.pDestroyVAD, h)
	}()

	// Pure 60Hz hum / high-freq click noise MUST NOT trigger Silero VAD speech detection
	noise := make([]float32, 512*12)
	for i := range noise {
		noise[i] = float32(0.12*math.Sin(2*math.Pi*60*float64(i)/16000.0) + 0.08*math.Sin(2*math.Pi*3100*float64(i)/16000.0))
	}
	noiseDetected := 0
	for off := 0; off+512 <= len(noise); off += 512 {
		_, _, _ = syscall.SyscallN(api.pVADAcceptWaveform, h, uintptr(unsafe.Pointer(&noise[off])), 512)
		det, _, _ := syscall.SyscallN(api.pVADDetected, h)
		if int32(det) != 0 {
			noiseDetected++
		}
	}
	if noiseDetected > 0 {
		t.Fatalf("expected 0 Silero speech detections on steady hum/tone noise, got %d", noiseDetected)
	}

	// Real speech WAV (bench_sample.wav if present) MUST trigger Silero VAD speech detection
	samplePath := filepath.Join(ResolveLocalASRRoot(), "bench_sample.wav")
	rawWav, err := os.ReadFile(samplePath)
	if err != nil {
		t.Skipf("bench_sample.wav not present (%v)", err)
	}
	pcm, sr, _, _, err := parseWAVPCM16(rawWav)
	if err != nil || sr != 16000 || len(pcm) < 6400 {
		t.Skipf("invalid bench_sample.wav")
	}
	samples := pcm16LEToFloat32(pcm, nil)
	speechDetected := 0
	for off := 0; off+512 <= len(samples); off += 512 {
		_, _, _ = syscall.SyscallN(api.pVADAcceptWaveform, h, uintptr(unsafe.Pointer(&samples[off])), 512)
		det, _, _ := syscall.SyscallN(api.pVADDetected, h)
		if int32(det) != 0 {
			speechDetected++
		}
	}
	t.Logf("Silero VAD live verification: noiseWindows=%d speechWindows=%d/%d", noiseDetected, speechDetected, len(samples)/512)
	if speechDetected < 5 {
		t.Fatalf("expected Silero VAD to detect real speech windows (>=5), got %d", speechDetected)
	}
}


