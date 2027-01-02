package skydive

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	// Curated Apache-2.0 open-source neural speech models hosted on domestic high-speed ModelScope CDN
	modelScopeStreamingZipformerBase = "https://modelscope.cn/models/pengzhendong/sherpa-onnx-streaming-zipformer-bilingual-zh-en/resolve/master"
	modelScopeSenseVoiceInt8Base     = "https://modelscope.cn/models/chriscrs/sherpa-onnx-sense-voice-zh-en-ja-ko-yue-int8-2024-07-17/resolve/master"
	modelScopeSileroVADURL           = "https://modelscope.cn/models/jkman2023/sherpa-onnx-qwen3-asr-0.6B-int8-2026-03-25/resolve/master/silero_vad.onnx"
	speakerCAMPlusPlusFileName       = "3dspeaker_speech_campplus_sv_zh-cn_16k-common.onnx"
	speakerCAMPlusPlusGitHubURL      = "https://github.com/k2-fsa/sherpa-onnx/releases/download/speaker-recongition-models/3dspeaker_speech_campplus_sv_zh-cn_16k-common.onnx"
	speakerCAMPlusPlusHFMirrorURL    = "https://hf-mirror.com/csukuangfj/speaker-embedding-models/resolve/main/3dspeaker_speech_campplus_sv_zh-cn_16k-common.onnx"

	// Official sherpa-onnx-core v1.13.8 Windows x64 wheel (standard ZIP archive containing sherpa-onnx-c-api.dll & onnxruntime.dll)
	sherpaCoreWin64WheelSHA256 = "5579e80196d516e6dae23c8f629292ce3142ab8869925d32b94612fd86f93733"
	sherpaCoreWin64AliyunURL   = "https://mirrors.aliyun.com/pypi/packages/94/38/64356ad97f68fffcf01fe7545407ad18a2ea86c1ffae5b0950f7fac73638/sherpa_onnx_core-1.13.8-py3-none-win_amd64.whl"
	sherpaCoreWin64PyPIURL     = "https://files.pythonhosted.org/packages/94/38/64356ad97f68fffcf01fe7545407ad18a2ea86c1ffae5b0950f7fac73638/sherpa_onnx_core-1.13.8-py3-none-win_amd64.whl"
)

// LocalNeuralASRStatus describes the installation, runtime health, and loaded models of LocalMCP's
// built-in open-source Sherpa-ONNX neural streaming speech & 3D-Speaker CAM++ voiceprint engine.
type LocalNeuralASRStatus struct {
	Supported             bool   `json:"supported"`
	RootDir               string `json:"rootDir"`
	RuntimeReady          bool   `json:"runtimeReady"`
	RuntimeDLLPath        string `json:"runtimeDllPath,omitempty"`
	RuntimeVersion        string `json:"runtimeVersion,omitempty"`
	StreamingInstalled    bool   `json:"streamingInstalled"`
	SenseVoiceInstalled   bool   `json:"senseVoiceInstalled"`
	SileroVADInstalled    bool   `json:"sileroVadInstalled"`
	SpeakerModelInstalled bool   `json:"speakerModelInstalled"`
	Loaded                bool   `json:"loaded"`
	Loading               bool   `json:"loading,omitempty"`
	ActiveMode          string `json:"activeMode"` // "dual_streaming_sensevoice" | "streaming_zipformer" | "sensevoice_int8" | "not_installed"
	ActiveLabel         string `json:"activeLabel"`
	Installing          bool   `json:"installing"`
	InstallStep         string `json:"installStep,omitempty"`
	InstallBytesDone    int64  `json:"installBytesDone,omitempty"`
	InstallBytesTotal   int64  `json:"installBytesTotal,omitempty"`
	InstallError        string `json:"installError,omitempty"`
}

// LocalNeuralASRBenchmarkResult reports measured end-to-end latency and RTF on the host CPU.
type LocalNeuralASRBenchmarkResult struct {
	OK              bool    `json:"ok"`
	Engine          string  `json:"engine"`
	RuntimeVersion  string  `json:"runtimeVersion,omitempty"`
	AudioDurationMs float64 `json:"audioDurationMs"`
	LoadMs          float64 `json:"loadMs"`
	StreamingStepMs float64 `json:"streamingStepMs,omitempty"`
	FinalDecodeMs   float64 `json:"finalDecodeMs"`
	RTF             float64 `json:"rtf"`
	Transcript      string  `json:"transcript,omitempty"`
	Error           string  `json:"error,omitempty"`
}

var (
	asrInstallMu         sync.Mutex
	asrInstalling        bool
	asrInstallStep       string
	asrInstallBytesDone  int64
	asrInstallBytesTotal int64
	asrInstallErr        string
)

// ResolveLocalASRRoot returns the shared directory (`~/.localmcp/asr` or `SKYDIVE_ASR_DIR`)
// where open-source Sherpa-ONNX C-API binaries and neural models live across LocalMCP upgrades.
func ResolveLocalASRRoot() string {
	if custom := strings.TrimSpace(os.Getenv("SKYDIVE_ASR_DIR")); custom != "" {
		return filepath.Clean(custom)
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(home, ".localmcp", "asr")
	}
	return filepath.Join(os.TempDir(), "localmcp-asr")
}

func checkSenseVoiceFiles(root string) (modelPath, tokensPath string, ok bool) {
	dir := filepath.Join(root, "models", "sense-voice-small-int8")
	m := filepath.Join(dir, "model.int8.onnx")
	t := filepath.Join(dir, "tokens.txt")
	if stM, err := os.Stat(m); err == nil && stM.Size() > 50<<20 {
		if stT, err := os.Stat(t); err == nil && stT.Size() > 1024 {
			return m, t, true
		}
	}
	return "", "", false
}

func checkStreamingZipformerFiles(root string) (enc, dec, join, tok, bpe string, ok bool) {
	dir := filepath.Join(root, "models", "streaming-zipformer-zh-en")
	enc = filepath.Join(dir, "encoder-epoch-99-avg-1.int8.onnx")
	dec = filepath.Join(dir, "decoder-epoch-99-avg-1.onnx")
	join = filepath.Join(dir, "joiner-epoch-99-avg-1.int8.onnx")
	tok = filepath.Join(dir, "tokens.txt")
	bpe = filepath.Join(dir, "bpe.vocab")
	for _, req := range []struct {
		p   string
		min int64
	}{
		{enc, 40 << 20},
		{dec, 1 << 20},
		{join, 512 << 10},
		{tok, 1024},
	} {
		if st, err := os.Stat(req.p); err != nil || st.Size() < req.min {
			return "", "", "", "", "", false
		}
	}
	if st, err := os.Stat(bpe); err != nil || st.Size() == 0 {
		bpe = ""
	}
	return enc, dec, join, tok, bpe, true
}

func checkSileroVADFile(root string) (string, bool) {
	p := filepath.Join(root, "models", "silero_vad.onnx")
	if st, err := os.Stat(p); err == nil && st.Size() > 100<<10 {
		return p, true
	}
	return "", false
}

func checkSpeakerEmbeddingFile(root string) (string, bool) {
	for _, cand := range []string{
		filepath.Join(root, "models", "speaker", speakerCAMPlusPlusFileName),
		filepath.Join(root, "models", speakerCAMPlusPlusFileName),
	} {
		if st, err := os.Stat(cand); err == nil && st.Size() > 15<<20 {
			return cand, true
		}
	}
	return "", false
}

// GetLocalNeuralASRStatus inspects installed open-source Sherpa-ONNX runtime DLLs, models, and active download state.
func GetLocalNeuralASRStatus() LocalNeuralASRStatus {
	root := ResolveLocalASRRoot()
	_, _, svOK := checkSenseVoiceFiles(root)
	_, _, _, _, _, stOK := checkStreamingZipformerFiles(root)
	_, vadOK := checkSileroVADFile(root)
	_, spkOK := checkSpeakerEmbeddingFile(root)
	dllPath, ver, loaded := sherpaRuntimeProbe(root)
	rtOK := dllPath != ""

	mode := "not_installed"
	label := "未安装开源神经语音模型（可在下方一键免费下载启用）"
	if rtOK {
		switch {
		case stOK && svOK:
			mode = "dual_streaming_sensevoice"
			label = "双通流式极速模式（Streaming Zipformer 20ms 实时出字 + SenseVoiceSmall INT8 标点/ITN 精修）"
		case stOK:
			mode = "streaming_zipformer"
			label = "双语真流式模式（Streaming Zipformer Zh-En · 20ms 实时出字 + 神经端点检测）"
		case svOK:
			mode = "sensevoice_int8"
			label = "SenseVoiceSmall INT8 极速模式（中英粤日韩 + 自动标点与数字 ITN）"
		default:
			label = "Sherpa-ONNX C-API 运行时已就绪，待下载语音模型"
		}
	}

	asrInstallMu.Lock()
	installing := asrInstalling
	step := asrInstallStep
	done := asrInstallBytesDone
	tot := asrInstallBytesTotal
	ierr := asrInstallErr
	asrInstallMu.Unlock()

	return LocalNeuralASRStatus{
		Supported:             runtime.GOOS == "windows" && runtime.GOARCH == "amd64",
		RootDir:               root,
		RuntimeReady:          rtOK,
		RuntimeDLLPath:        dllPath,
		RuntimeVersion:        ver,
		StreamingInstalled:    stOK,
		SenseVoiceInstalled:   svOK,
		SileroVADInstalled:    vadOK,
		SpeakerModelInstalled: spkOK,
		Loaded:                loaded,
		Loading:               sherpaIsLoading(),
		ActiveMode:            mode,
		ActiveLabel:           label,
		Installing:            installing,
		InstallStep:           step,
		InstallBytesDone:      done,
		InstallBytesTotal:     tot,
		InstallError:          ierr,
	}
}

// StartInstallLocalNeuralASR starts an asynchronous pure-Go download of the requested open-source
// Sherpa-ONNX runtime & models ("dual" [recommended], "streaming", "sensevoice", or "speaker").
func StartInstallLocalNeuralASR(preset string) error {
	if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
		return errors.New("built-in Sherpa-ONNX C-API auto-installer currently targets windows/amd64")
	}
	preset = cmp.Or(strings.ToLower(strings.TrimSpace(preset)), "dual")
	switch preset {
	case "dual", "streaming", "sensevoice", "speaker":
	default:
		return fmt.Errorf("unknown ASR preset %q (expected dual, streaming, sensevoice, or speaker)", preset)
	}

	asrInstallMu.Lock()
	if asrInstalling {
		asrInstallMu.Unlock()
		return nil
	}
	asrInstalling = true
	asrInstallStep = "正在初始化本地开源语音引擎目录..."
	asrInstallBytesDone = 0
	asrInstallBytesTotal = 0
	asrInstallErr = ""
	asrInstallMu.Unlock()

	go func() {
		err := runInstallLocalNeuralASR(context.Background(), preset)
		asrInstallMu.Lock()
		asrInstalling = false
		if err != nil {
			asrInstallErr = err.Error()
			asrInstallStep = "安装失败: " + err.Error()
		} else {
			asrInstallErr = ""
			asrInstallStep = "安装完成并已预热就绪"
		}
		asrInstallMu.Unlock()
		if err == nil {
			PrewarmLocalNeuralASR()
		}
	}()
	return nil
}

func setASRInstallProgress(step string, done, total int64) {
	asrInstallMu.Lock()
	if step != "" {
		asrInstallStep = step
	}
	asrInstallBytesDone = done
	asrInstallBytesTotal = total
	asrInstallMu.Unlock()
}

func downloadFileAtomicWithProgress(ctx context.Context, url, destPath, stepLabel string) error {
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "LocalMCP-Go/1.0")
	client := &http.Client{Timeout: 10 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d downloading %s", resp.StatusCode, url)
	}
	total := max(0, resp.ContentLength)
	setASRInstallProgress(stepLabel, 0, total)

	tmpPath := destPath + ".part"
	f, err := os.Create(tmpPath)
	if err != nil {
		return err
	}
	buf := make([]byte, 256*1024)
	var written int64
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				_ = f.Close()
				_ = os.Remove(tmpPath)
				return werr
			}
			written += int64(n)
			setASRInstallProgress(stepLabel, written, total)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = f.Close()
			_ = os.Remove(tmpPath)
			return rerr
		}
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, destPath)
}

func installSherpaRuntimeDLLs(ctx context.Context, root string) error {
	binDir := filepath.Join(root, "bin")
	capiDst := filepath.Join(binDir, "sherpa-onnx-c-api.dll")
	ortDst := filepath.Join(binDir, "onnxruntime.dll")
	if st1, err1 := os.Stat(capiDst); err1 == nil && st1.Size() > 1<<20 {
		if st2, err2 := os.Stat(ortDst); err2 == nil && st2.Size() > 1<<20 {
			return nil
		}
	}
	if existingDLL, _, _ := sherpaRuntimeProbe(root); existingDLL != "" {
		srcDir := filepath.Dir(existingDLL)
		_ = os.MkdirAll(binDir, 0o755)
		if b1, e1 := os.ReadFile(existingDLL); e1 == nil {
			if b2, e2 := os.ReadFile(filepath.Join(srcDir, "onnxruntime.dll")); e2 == nil {
				_ = os.WriteFile(capiDst, b1, 0o644)
				_ = os.WriteFile(ortDst, b2, 0o644)
				return nil
			}
		}
	}

	// Download official `sherpa_onnx_core-1.13.8-py3-none-win_amd64.whl` (standard ZIP) & verify SHA-256
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return err
	}
	whlTmp := filepath.Join(binDir, "sherpa_onnx_core.whl.tmp")
	defer os.Remove(whlTmp)

	var dlErr error
	for _, u := range []string{sherpaCoreWin64AliyunURL, sherpaCoreWin64PyPIURL} {
		dlErr = downloadFileAtomicWithProgress(ctx, u, whlTmp, "正在下载 Sherpa-ONNX v1.13.8 原生推理核心 (DLL)...")
		if dlErr == nil {
			break
		}
	}
	if dlErr != nil {
		return dlErr
	}
	raw, err := os.ReadFile(whlTmp)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(raw)
	if got := hex.EncodeToString(sum[:]); got != sherpaCoreWin64WheelSHA256 {
		return fmt.Errorf("sherpa_onnx_core SHA-256 mismatch: got %s, want %s", got, sherpaCoreWin64WheelSHA256)
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return err
	}
	foundCAPI, foundORT := false, false
	for _, zf := range zr.File {
		base := filepath.Base(zf.Name)
		if base != "sherpa-onnx-c-api.dll" && base != "onnxruntime.dll" {
			continue
		}
		rc, oerr := zf.Open()
		if oerr != nil {
			return oerr
		}
		data, rerr := io.ReadAll(io.LimitReader(rc, 64<<20))
		_ = rc.Close()
		if rerr != nil {
			return rerr
		}
		if err := os.WriteFile(filepath.Join(binDir, base), data, 0o644); err != nil {
			return err
		}
		if base == "sherpa-onnx-c-api.dll" {
			foundCAPI = true
		} else {
			foundORT = true
		}
	}
	if !foundCAPI || !foundORT {
		return errors.New("sherpa_onnx_core archive missing sherpa-onnx-c-api.dll or onnxruntime.dll")
	}
	return nil
}

func runInstallLocalNeuralASR(ctx context.Context, preset string) error {
	root := ResolveLocalASRRoot()
	if err := installSherpaRuntimeDLLs(ctx, root); err != nil {
		return err
	}
	if _, ok := checkSileroVADFile(root); !ok {
		_ = downloadFileAtomicWithProgress(ctx, modelScopeSileroVADURL, filepath.Join(root, "models", "silero_vad.onnx"), "正在下载 Silero VAD 神经端点模型...")
	}
	if preset == "dual" || preset == "streaming" {
		if _, _, _, _, _, ok := checkStreamingZipformerFiles(root); !ok {
			dir := filepath.Join(root, "models", "streaming-zipformer-zh-en")
			files := []struct {
				name  string
				label string
			}{
				{"tokens.txt", "正在下载 Streaming Zipformer 词表 (1/5)..."},
				{"bpe.vocab", "正在下载 Streaming Zipformer BPE 词表 (2/5)..."},
				{"joiner-epoch-99-avg-1.int8.onnx", "正在下载 Streaming Zipformer Joiner INT8 (3/5)..."},
				{"decoder-epoch-99-avg-1.onnx", "正在下载 Streaming Zipformer Decoder (4/5)..."},
				{"encoder-epoch-99-avg-1.int8.onnx", "正在下载 Streaming Zipformer 双语流式编码器 INT8 (5/5 · 173 MB)..."},
			}
			for _, f := range files {
				if err := downloadFileAtomicWithProgress(ctx, modelScopeStreamingZipformerBase+"/"+f.name, filepath.Join(dir, f.name), f.label); err != nil {
					return err
				}
			}
		}
	}
	if preset == "dual" || preset == "sensevoice" {
		if _, _, ok := checkSenseVoiceFiles(root); !ok {
			dir := filepath.Join(root, "models", "sense-voice-small-int8")
			if err := downloadFileAtomicWithProgress(ctx, modelScopeSenseVoiceInt8Base+"/tokens.txt", filepath.Join(dir, "tokens.txt"), "正在下载 SenseVoiceSmall 词表 (1/2)..."); err != nil {
				return err
			}
			if err := downloadFileAtomicWithProgress(ctx, modelScopeSenseVoiceInt8Base+"/model.int8.onnx", filepath.Join(dir, "model.int8.onnx"), "正在下载阿里通义 SenseVoiceSmall INT8 模型 (2/2 · 228 MB)..."); err != nil {
				return err
			}
		}
	}
	if preset == "dual" || preset == "speaker" {
		if _, ok := checkSpeakerEmbeddingFile(root); !ok {
			spkDst := filepath.Join(root, "models", "speaker", speakerCAMPlusPlusFileName)
			var spkErr error
			for _, u := range []string{speakerCAMPlusPlusGitHubURL, speakerCAMPlusPlusHFMirrorURL} {
				spkErr = downloadFileAtomicWithProgress(ctx, u, spkDst, "正在下载阿里 3D-Speaker CAM++ 中文 16kHz 深度声纹模型 (27 MB)...")
				if spkErr == nil {
					break
				}
			}
			if spkErr != nil && preset == "speaker" {
				return spkErr
			}
		}
	}
	return nil
}

// BenchmarkLocalNeuralASR measures real cold/warm loading, 20ms streaming step cost, and final decode latency
// on the host CPU using a cached real-speech 16 kHz sample (or caller-provided WAV / deterministic fallback).
func BenchmarkLocalNeuralASR(wav []byte) LocalNeuralASRBenchmarkResult {
	var pcm []byte
	sampleRate := 16000
	if len(wav) == 0 && runtime.GOOS == "windows" {
		samplePath := filepath.Join(ResolveLocalASRRoot(), "bench_sample.wav")
		if raw, err := os.ReadFile(samplePath); err == nil && len(raw) > 16000 {
			wav = raw
		} else if ps, err := exec.LookPath("powershell.exe"); err == nil {
			_ = os.MkdirAll(filepath.Dir(samplePath), 0o755)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			script := `Add-Type -AssemblyName System.Speech; $s = New-Object System.Speech.Synthesis.SpeechSynthesizer; $f = New-Object System.Speech.AudioFormat.SpeechAudioFormatInfo(16000, [System.Speech.AudioFormat.AudioBitsPerSample]::Sixteen, [System.Speech.AudioFormat.AudioChannel]::Mono); $s.SetOutputToWaveFile($env:BENCH_WAV_OUT, $f); $s.Speak("打开浏览器点击右上角设置按钮"); $s.Dispose()`
			cmd := exec.CommandContext(ctx, ps, "-NoProfile", "-NonInteractive", "-Command", script)
			cmd.Env = append(os.Environ(), "BENCH_WAV_OUT="+samplePath)
			_ = cmd.Run()
			cancel()
			if raw, rerr := os.ReadFile(samplePath); rerr == nil && len(raw) > 16000 {
				wav = raw
			}
		}
	}
	if len(wav) > 44 {
		if p, sr, ch, bps, err := parseWAVPCM16(wav); err == nil && sr > 0 && ch == 1 && bps == 16 {
			pcm = p
			sampleRate = sr
		}
	}
	if len(pcm) == 0 {
		// 2.0s synthetic speech-band harmonic test signal (16 kHz mono s16le)
		const nSamples = 32000
		pcm = make([]byte, nSamples*2)
		for i := 0; i < nSamples; i++ {
			t := float64(i) / 16000.0
			v := 0.25*math.Sin(2*math.Pi*180*t) + 0.15*math.Sin(2*math.Pi*520*t)
			s := int16(v * 32767)
			pcm[i*2] = byte(uint16(s))
			pcm[i*2+1] = byte(uint16(s) >> 8)
		}
	}
	durMs := float64(len(pcm)/2) * 1000.0 / float64(sampleRate)

	tLoad := time.Now()
	if err := ensureSherpaLoaded(); err != nil {
		return LocalNeuralASRBenchmarkResult{
			OK:              false,
			AudioDurationMs: durMs,
			Error:           err.Error(),
		}
	}
	loadMs := float64(time.Since(tLoad).Microseconds()) / 1000.0

	st := GetLocalNeuralASRStatus()
	txt, eng, stepMs, decMs, err := sherpaBenchmarkPCM16K(pcm, sampleRate)
	if err != nil {
		return LocalNeuralASRBenchmarkResult{
			OK:              false,
			Engine:          eng,
			RuntimeVersion:  st.RuntimeVersion,
			AudioDurationMs: durMs,
			LoadMs:          math.Round(loadMs*10) / 10,
			Error:           err.Error(),
		}
	}
	rtf := 0.0
	if durMs > 0 {
		rtf = math.Round((decMs/durMs)*10000) / 10000
	}
	return LocalNeuralASRBenchmarkResult{
		OK:              true,
		Engine:          eng,
		RuntimeVersion:  st.RuntimeVersion,
		AudioDurationMs: math.Round(durMs*10) / 10,
		LoadMs:          math.Round(loadMs*10) / 10,
		StreamingStepMs: math.Round(stepMs*100) / 100,
		FinalDecodeMs:   math.Round(decMs*10) / 10,
		RTF:             rtf,
		Transcript:      txt,
	}
}
