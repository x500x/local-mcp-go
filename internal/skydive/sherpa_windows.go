//go:build windows && amd64

package skydive

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Exact 64-bit Windows C-ABI structs matching sherpa-onnx v1.13.x `c-api.h`
// (verified via cffi offset assertions and sherpa_windows_test.go).

type cSherpaFeatureConfig struct {
	SampleRate int32
	FeatureDim int32
}

type cSherpaOnlineTransducerConfig struct {
	Encoder *byte
	Decoder *byte
	Joiner  *byte
}

type cSherpaOnlineParaformerConfig struct {
	Encoder *byte
	Decoder *byte
}

type cSherpaOnlineSingleModelConfig struct {
	Model *byte
}

type cSherpaOnlineModelConfig struct {
	Transducer    cSherpaOnlineTransducerConfig  // offset 0 (24B)
	Paraformer    cSherpaOnlineParaformerConfig  // offset 24 (16B)
	Zipformer2Ctc cSherpaOnlineSingleModelConfig // offset 40 (8B)
	Tokens        *byte                          // offset 48 (8B)
	NumThreads    int32                          // offset 56 (4B)
	_             int32
	Provider      *byte // offset 64 (8B)
	Debug         int32 // offset 72 (4B)
	_             int32
	ModelType     *byte // offset 80 (8B)
	ModelingUnit  *byte // offset 88 (8B)
	BpeVocab      *byte // offset 96 (8B)
	TokensBuf     *byte // offset 104 (8B)
	TokensBufSize int32 // offset 112 (4B)
	_             int32
	NemoCtc       cSherpaOnlineSingleModelConfig // offset 120 (8B)
	ToneCtc       cSherpaOnlineSingleModelConfig // offset 128 (8B)
}

type cSherpaOnlineCtcFstDecoderConfig struct {
	Graph     *byte
	MaxActive int32
	_         int32
}

type cSherpaHomophoneReplacerConfig struct {
	DictDir  *byte
	Lexicon  *byte
	RuleFsts *byte
}

type cSherpaOnlineRecognizerConfig struct {
	FeatConfig              cSherpaFeatureConfig             // offset 0 (8B)
	ModelConfig             cSherpaOnlineModelConfig         // offset 8 (136B)
	DecodingMethod          *byte                            // offset 144 (8B)
	MaxActivePaths          int32                            // offset 152 (4B)
	EnableEndpoint          int32                            // offset 156 (4B)
	Rule1MinTrailingSilence float32                          // offset 160 (4B)
	Rule2MinTrailingSilence float32                          // offset 164 (4B)
	Rule3MinUtteranceLength float32                          // offset 168 (4B)
	_                       int32                            // pad to 176
	HotwordsFile            *byte                            // offset 176 (8B)
	HotwordsScore           float32                          // offset 184 (4B)
	_                       int32                            // pad to 192
	CtcFstDecoderConfig     cSherpaOnlineCtcFstDecoderConfig // offset 192 (16B)
	RuleFsts                *byte                            // offset 208 (8B)
	RuleFars                *byte                            // offset 216 (8B)
	BlankPenalty            float32                          // offset 224 (4B)
	_                       int32                            // pad to 232
	HotwordsBuf             *byte                            // offset 232 (8B)
	HotwordsBufSize         int32                            // offset 240 (4B)
	_                       int32                            // pad to 248
	Hr                      cSherpaHomophoneReplacerConfig   // offset 248 (24B) -> total 272B
}

type cSherpaOfflineSenseVoiceConfig struct {
	Model    *byte
	Language *byte
	UseItn   int32
	_        int32
}

type cSherpaOfflineModelConfig struct {
	Transducer    [24]byte                       // offset 0
	Paraformer    [8]byte                        // offset 24
	NemoCtc       [8]byte                        // offset 32
	Whisper       [48]byte                       // offset 40
	Tdnn          [8]byte                        // offset 88
	Tokens        *byte                          // offset 96
	NumThreads    int32                          // offset 104
	Debug         int32                          // offset 108
	Provider      *byte                          // offset 112
	ModelType     *byte                          // offset 120
	ModelingUnit  *byte                          // offset 128
	BpeVocab      *byte                          // offset 136
	TelespeechCtc *byte                          // offset 144
	SenseVoice    cSherpaOfflineSenseVoiceConfig // offset 152 (24B -> ends at 176)
	RestSubModels [328]byte                      // offset 176..504 (total 504B)
}

type cSherpaOfflineLMConfig struct {
	Model *byte
	Scale float32
	_     int32
}

type cSherpaOfflineRecognizerConfig struct {
	FeatConfig     cSherpaFeatureConfig           // offset 0 (8B)
	ModelConfig    cSherpaOfflineModelConfig      // offset 8 (504B)
	LmConfig       cSherpaOfflineLMConfig         // offset 512 (16B)
	DecodingMethod *byte                          // offset 528 (8B)
	MaxActivePaths int32                          // offset 536 (4B)
	_              int32                          // pad to 544
	HotwordsFile   *byte                          // offset 544 (8B)
	HotwordsScore  float32                        // offset 552 (4B)
	_              int32                          // pad to 560
	RuleFsts       *byte                          // offset 560 (8B)
	RuleFars       *byte                          // offset 568 (8B)
	BlankPenalty   float32                        // offset 576 (4B)
	_              int32                          // pad to 584
	Hr             cSherpaHomophoneReplacerConfig // offset 584 (24B) -> 608B
	TailSafetyPad  [128]byte                      // forward-compat zero pad
}

type cSherpaOnlineResult struct {
	Text *byte // offset 0
}

type cSherpaOfflineResult struct {
	Text *byte // offset 0
}

type cSherpaSpeakerEmbeddingExtractorConfig struct {
	Model      *byte // offset 0 (8B)
	NumThreads int32 // offset 8 (4B)
	Debug      int32 // offset 12 (4B)
	Provider   *byte // offset 16 (8B) -> total 24B
}

// Exact 64-bit Windows C-ABI structs for SherpaOnnxVoiceActivityDetector (sherpa-onnx v1.13.x c-api.h).
type cSherpaSileroVadModelConfig struct {
	Model              *byte   // offset 0  (8B)
	Threshold          float32 // offset 8  (4B)
	MinSilenceDuration float32 // offset 12 (4B)
	MinSpeechDuration  float32 // offset 16 (4B)
	WindowSize         int32   // offset 20 (4B)
	MaxSpeechDuration  float32 // offset 24 (4B)
	_                  int32   // pad to 32B
}

type cSherpaVadModelConfig struct {
	SileroVad     cSherpaSileroVadModelConfig // offset 0  (32B)
	SampleRate    int32                       // offset 32 (4B)
	NumThreads    int32                       // offset 36 (4B)
	Provider      *byte                       // offset 40 (8B)
	Debug         int32                       // offset 48 (4B)
	_             int32                       // pad to 56B
	TailSafetyPad [128]byte                   // zero-initialized ten_vad / fire_red_vad forward-compat pad
}

func callPtrFloat32TrampolineAddr() uintptr

type sherpaCAPITable struct {
	dllPath string
	version string
	handle  windows.Handle

	pGetVersionStr                  uintptr
	pCreateOnlineRecognizer         uintptr
	pDestroyOnlineRecognizer        uintptr
	pCreateOnlineStream             uintptr
	pDestroyOnlineStream            uintptr
	pOnlineStreamAcceptWaveform     uintptr
	pIsOnlineStreamReady            uintptr
	pDecodeOnlineStream             uintptr
	pGetOnlineStreamResult          uintptr
	pDestroyOnlineRecognizerResult  uintptr
	pOnlineStreamReset              uintptr
	pOnlineStreamInputFinished      uintptr
	pOnlineStreamIsEndpoint         uintptr
	pCreateOfflineRecognizer        uintptr
	pDestroyOfflineRecognizer       uintptr
	pCreateOfflineStream            uintptr
	pDestroyOfflineStream           uintptr
	pAcceptWaveformOffline          uintptr
	pDecodeOfflineStream            uintptr
	pGetOfflineStreamResult         uintptr
	pDestroyOfflineRecognizerResult uintptr

	pCreateSpeakerExtractor          uintptr
	pDestroySpeakerExtractor         uintptr
	pSpeakerExtractorDim             uintptr
	pSpeakerExtractorCreateStream    uintptr
	pSpeakerExtractorIsReady         uintptr
	pSpeakerExtractorCompute         uintptr
	pSpeakerExtractorDestroyEmbed    uintptr

	pCreateVAD         uintptr
	pDestroyVAD        uintptr
	pVADAcceptWaveform uintptr
	pVADDetected       uintptr
	pVADEmpty          uintptr
	pVADPop            uintptr
	pVADClear          uintptr
	pVADReset          uintptr
	pVADFlush          uintptr
}

type sherpaNativeEngine struct {
	loadMu     sync.Mutex   // serializes cold DLL/ONNX model initialization without blocking Status() probes
	mu         sync.RWMutex // held only for <1us pointer reads/writes
	loading    atomic.Bool  // true while models are actively initializing into memory
	api        *sherpaCAPITable
	onlineRec  uintptr
	offlineRec uintptr
	speakerExt uintptr
	speakerDim int
	decodeMu   sync.Mutex // serializes offline SenseVoice decode across concurrent callers
	speakerMu  sync.Mutex // serializes 3D-Speaker CAM++ embedding extraction across concurrent callers
}

func sherpaIsLoading() bool {
	return globalSherpa.loading.Load()
}

var globalSherpa sherpaNativeEngine

type cStringArena struct {
	bufs [][]byte
}

func (a *cStringArena) ptr(s string) *byte {
	if s == "" {
		return nil
	}
	b := append([]byte(s), 0)
	a.bufs = append(a.bufs, b)
	return &b[0]
}

func cHeapPtr[T any](addr uintptr) *T {
	if addr == 0 {
		return nil
	}
	return (*T)(*(*unsafe.Pointer)(unsafe.Pointer(&addr)))
}

func cGoString(p *byte) string {
	if p == nil {
		return ""
	}
	const maxLen = 64 * 1024
	sl := unsafe.Slice(p, maxLen)
	for i, b := range sl {
		if b == 0 {
			return string(sl[:i])
		}
	}
	return string(sl)
}

var (
	sherpaDLLCacheMu   sync.Mutex
	sherpaDLLCacheRoot string
	sherpaDLLCachePath string
	sherpaDLLCacheAt   time.Time
)

func validSherpaDLLPair(c string) bool {
	if c == "" {
		return false
	}
	st, err := os.Stat(c)
	if err != nil || st.IsDir() || st.Size() <= 512<<10 {
		return false
	}
	ort := filepath.Join(filepath.Dir(c), "onnxruntime.dll")
	stOrt, errOrt := os.Stat(ort)
	return errOrt == nil && !stOrt.IsDir() && stOrt.Size() > 512<<10
}

func discoverSherpaCAPIDLL(root string) string {
	// 1. Fast path: check canonical <root>/bin/sherpa-onnx-c-api.dll immediately before any PATH scan.
	primary := filepath.Join(root, "bin", "sherpa-onnx-c-api.dll")
	if validSherpaDLLPair(primary) {
		return primary
	}

	now := time.Now()
	sherpaDLLCacheMu.Lock()
	if sherpaDLLCacheRoot == root && now.Sub(sherpaDLLCacheAt) < 5*time.Second {
		cached := sherpaDLLCachePath
		sherpaDLLCacheMu.Unlock()
		if cached == "" || validSherpaDLLPair(cached) {
			return cached
		}
	} else {
		sherpaDLLCacheMu.Unlock()
	}

	found := ""
	if exe, err := os.Executable(); err == nil && exe != "" {
		exeDir := filepath.Dir(exe)
		for _, c := range []string{
			filepath.Join(exeDir, "asr", "bin", "sherpa-onnx-c-api.dll"),
			filepath.Join(exeDir, "sherpa-onnx-c-api.dll"),
		} {
			if validSherpaDLLPair(c) {
				found = c
				break
			}
		}
	}
	if found == "" {
		for _, pyExe := range []string{`D:\python\python.exe`, `C:\Python313\python.exe`, `C:\Python312\python.exe`} {
			c := filepath.Join(filepath.Dir(pyExe), "Lib", "site-packages", "sherpa_onnx", "lib", "sherpa-onnx-c-api.dll")
			if validSherpaDLLPair(c) {
				found = c
				break
			}
		}
	}
	if found == "" {
		if p, err := exec.LookPath("sherpa-onnx-c-api.dll"); err == nil && validSherpaDLLPair(p) {
			found = p
		}
	}
	if found == "" {
		if pyPath, err := exec.LookPath("python.exe"); err == nil && pyPath != "" && !strings.Contains(strings.ToLower(pyPath), "windowsapps") {
			c := filepath.Join(filepath.Dir(pyPath), "Lib", "site-packages", "sherpa_onnx", "lib", "sherpa-onnx-c-api.dll")
			if validSherpaDLLPair(c) {
				found = c
			}
		}
	}

	sherpaDLLCacheMu.Lock()
	sherpaDLLCacheRoot = root
	sherpaDLLCachePath = found
	sherpaDLLCacheAt = now
	sherpaDLLCacheMu.Unlock()
	return found
}

func loadSherpaCAPITable(dllPath string) (*sherpaCAPITable, error) {
	u16, err := windows.UTF16PtrFromString(dllPath)
	if err != nil {
		return nil, err
	}
	h, err := windows.LoadLibraryEx(dllPath, 0, windows.LOAD_WITH_ALTERED_SEARCH_PATH)
	_ = u16
	if err != nil {
		return nil, fmt.Errorf("LoadLibraryEx(%s): %w", dllPath, err)
	}
	t := &sherpaCAPITable{
		dllPath: dllPath,
		handle:  h,
	}
	resolve := func(sym string, dst *uintptr) error {
		addr, gerr := windows.GetProcAddress(h, sym)
		if gerr != nil || addr == 0 {
			return fmt.Errorf("missing symbol %s in %s: %v", sym, dllPath, gerr)
		}
		*dst = addr
		return nil
	}
	for _, item := range []struct {
		name string
		dst  *uintptr
	}{
		{"SherpaOnnxGetVersionStr", &t.pGetVersionStr},
		{"SherpaOnnxCreateOnlineRecognizer", &t.pCreateOnlineRecognizer},
		{"SherpaOnnxDestroyOnlineRecognizer", &t.pDestroyOnlineRecognizer},
		{"SherpaOnnxCreateOnlineStream", &t.pCreateOnlineStream},
		{"SherpaOnnxDestroyOnlineStream", &t.pDestroyOnlineStream},
		{"SherpaOnnxOnlineStreamAcceptWaveform", &t.pOnlineStreamAcceptWaveform},
		{"SherpaOnnxIsOnlineStreamReady", &t.pIsOnlineStreamReady},
		{"SherpaOnnxDecodeOnlineStream", &t.pDecodeOnlineStream},
		{"SherpaOnnxGetOnlineStreamResult", &t.pGetOnlineStreamResult},
		{"SherpaOnnxDestroyOnlineRecognizerResult", &t.pDestroyOnlineRecognizerResult},
		{"SherpaOnnxOnlineStreamReset", &t.pOnlineStreamReset},
		{"SherpaOnnxOnlineStreamInputFinished", &t.pOnlineStreamInputFinished},
		{"SherpaOnnxOnlineStreamIsEndpoint", &t.pOnlineStreamIsEndpoint},
		{"SherpaOnnxCreateOfflineRecognizer", &t.pCreateOfflineRecognizer},
		{"SherpaOnnxDestroyOfflineRecognizer", &t.pDestroyOfflineRecognizer},
		{"SherpaOnnxCreateOfflineStream", &t.pCreateOfflineStream},
		{"SherpaOnnxDestroyOfflineStream", &t.pDestroyOfflineStream},
		{"SherpaOnnxAcceptWaveformOffline", &t.pAcceptWaveformOffline},
		{"SherpaOnnxDecodeOfflineStream", &t.pDecodeOfflineStream},
		{"SherpaOnnxGetOfflineStreamResult", &t.pGetOfflineStreamResult},
		{"SherpaOnnxDestroyOfflineRecognizerResult", &t.pDestroyOfflineRecognizerResult},
	} {
		if err := resolve(item.name, item.dst); err != nil {
			_ = windows.FreeLibrary(h)
			return nil, err
		}
	}
	// Optional 3D-Speaker / WeSpeaker & Silero VAD C-API symbols (present in sherpa-onnx v1.13.x+)
	for _, opt := range []struct {
		name string
		dst  *uintptr
	}{
		{"SherpaOnnxCreateSpeakerEmbeddingExtractor", &t.pCreateSpeakerExtractor},
		{"SherpaOnnxDestroySpeakerEmbeddingExtractor", &t.pDestroySpeakerExtractor},
		{"SherpaOnnxSpeakerEmbeddingExtractorDim", &t.pSpeakerExtractorDim},
		{"SherpaOnnxSpeakerEmbeddingExtractorCreateStream", &t.pSpeakerExtractorCreateStream},
		{"SherpaOnnxSpeakerEmbeddingExtractorIsReady", &t.pSpeakerExtractorIsReady},
		{"SherpaOnnxSpeakerEmbeddingExtractorComputeEmbedding", &t.pSpeakerExtractorCompute},
		{"SherpaOnnxSpeakerEmbeddingExtractorDestroyEmbedding", &t.pSpeakerExtractorDestroyEmbed},
		{"SherpaOnnxCreateVoiceActivityDetector", &t.pCreateVAD},
		{"SherpaOnnxDestroyVoiceActivityDetector", &t.pDestroyVAD},
		{"SherpaOnnxVoiceActivityDetectorAcceptWaveform", &t.pVADAcceptWaveform},
		{"SherpaOnnxVoiceActivityDetectorDetected", &t.pVADDetected},
		{"SherpaOnnxVoiceActivityDetectorEmpty", &t.pVADEmpty},
		{"SherpaOnnxVoiceActivityDetectorPop", &t.pVADPop},
		{"SherpaOnnxVoiceActivityDetectorClear", &t.pVADClear},
		{"SherpaOnnxVoiceActivityDetectorReset", &t.pVADReset},
		{"SherpaOnnxVoiceActivityDetectorFlush", &t.pVADFlush},
	} {
		_ = resolve(opt.name, opt.dst)
	}
	r0, _, _ := syscall.SyscallN(t.pGetVersionStr)
	if r0 != 0 {
		t.version = cGoString(cHeapPtr[byte](r0))
	}
	return t, nil
}

func sherpaRuntimeProbe(root string) (dllPath, version string, loaded bool) {
	globalSherpa.mu.RLock()
	api := globalSherpa.api
	hasRec := globalSherpa.onlineRec != 0 || globalSherpa.offlineRec != 0
	globalSherpa.mu.RUnlock()
	if api != nil {
		return api.dllPath, api.version, hasRec
	}
	p := discoverSherpaCAPIDLL(root)
	return p, "", false
}

func optimalSherpaThreads() int32 {
	n := runtime.NumCPU() / 2
	return int32(max(2, min(4, n)))
}

func ensureSherpaLoaded() error {
	root := ResolveLocalASRRoot()
	enc, dec, join, onTok, onBpe, stOK := checkStreamingZipformerFiles(root)
	svModel, svTok, svOK := checkSenseVoiceFiles(root)
	if !stOK && !svOK {
		return errors.New("no Sherpa-ONNX speech models installed under " + filepath.Join(root, "models"))
	}

	// Fast path without acquiring loadMu when requested recognizers are already hot in memory.
	globalSherpa.mu.RLock()
	hotAPI := globalSherpa.api
	hotOn := globalSherpa.onlineRec
	hotOff := globalSherpa.offlineRec
	globalSherpa.mu.RUnlock()
	if hotAPI != nil && (!stOK || hotOn != 0) && (!svOK || hotOff != 0) {
		return nil
	}

	globalSherpa.loadMu.Lock()
	defer globalSherpa.loadMu.Unlock()

	globalSherpa.mu.RLock()
	api := globalSherpa.api
	curOn := globalSherpa.onlineRec
	curOff := globalSherpa.offlineRec
	globalSherpa.mu.RUnlock()

	if api != nil && (!stOK || curOn != 0) && (!svOK || curOff != 0) {
		return nil
	}

	globalSherpa.loading.Store(true)
	defer globalSherpa.loading.Store(false)

	if api == nil {
		dllPath := discoverSherpaCAPIDLL(root)
		if dllPath == "" {
			return errors.New("sherpa-onnx-c-api.dll not found (click 1-click install in /admin Skydive panel)")
		}
		loadedAPI, err := loadSherpaCAPITable(dllPath)
		if err != nil {
			return err
		}
		api = loadedAPI
		globalSherpa.mu.Lock()
		globalSherpa.api = api
		globalSherpa.mu.Unlock()
	}

	threads := optimalSherpaThreads()
	needOn := stOK && curOn == 0
	needOff := svOK && curOff == 0

	loadOnline := func() (uintptr, error) {
		var arena cStringArena
		var cfg cSherpaOnlineRecognizerConfig
		cfg.FeatConfig.SampleRate = 16000
		cfg.FeatConfig.FeatureDim = 80
		cfg.ModelConfig.Transducer.Encoder = arena.ptr(enc)
		cfg.ModelConfig.Transducer.Decoder = arena.ptr(dec)
		cfg.ModelConfig.Transducer.Joiner = arena.ptr(join)
		cfg.ModelConfig.Tokens = arena.ptr(onTok)
		cfg.ModelConfig.NumThreads = threads
		cfg.ModelConfig.Provider = arena.ptr("cpu")
		if onBpe != "" {
			cfg.ModelConfig.ModelingUnit = arena.ptr("cjkchar+bpe")
			cfg.ModelConfig.BpeVocab = arena.ptr(onBpe)
		}
		cfg.DecodingMethod = arena.ptr("greedy_search")
		cfg.EnableEndpoint = 1
		cfg.Rule1MinTrailingSilence = 2.0
		cfg.Rule2MinTrailingSilence = 0.55
		cfg.Rule3MinUtteranceLength = 18.0

		rec, _, _ := syscall.SyscallN(api.pCreateOnlineRecognizer, uintptr(unsafe.Pointer(&cfg)))
		runtime.KeepAlive(arena)
		runtime.KeepAlive(&cfg)
		if rec == 0 {
			return 0, errors.New("SherpaOnnxCreateOnlineRecognizer returned NULL")
		}
		_, _ = decodeOnlineWholeBuffer(api, rec, make([]float32, 3200), 16000)
		globalSherpa.mu.Lock()
		globalSherpa.onlineRec = rec
		globalSherpa.mu.Unlock()
		return rec, nil
	}

	loadOffline := func() (uintptr, error) {
		var arena cStringArena
		var cfg cSherpaOfflineRecognizerConfig
		cfg.FeatConfig.SampleRate = 16000
		cfg.FeatConfig.FeatureDim = 80
		cfg.ModelConfig.Tokens = arena.ptr(svTok)
		cfg.ModelConfig.NumThreads = threads
		cfg.ModelConfig.Provider = arena.ptr("cpu")
		cfg.ModelConfig.SenseVoice.Model = arena.ptr(svModel)
		cfg.ModelConfig.SenseVoice.Language = arena.ptr(resolveSenseVoiceLanguage())
		cfg.ModelConfig.SenseVoice.UseItn = 1
		cfg.DecodingMethod = arena.ptr("greedy_search")

		rec, _, _ := syscall.SyscallN(api.pCreateOfflineRecognizer, uintptr(unsafe.Pointer(&cfg)))
		runtime.KeepAlive(arena)
		runtime.KeepAlive(&cfg)
		if rec == 0 {
			return 0, errors.New("SherpaOnnxCreateOfflineRecognizer(SenseVoiceSmall) returned NULL")
		}
		_ = decodeSenseVoiceOfflineLocked(api, rec, make([]float32, 3200), 16000)
		globalSherpa.mu.Lock()
		globalSherpa.offlineRec = rec
		globalSherpa.mu.Unlock()
		return rec, nil
	}

	var errOn, errOff error
	if needOn && needOff {
		// Load Streaming Zipformer + SenseVoiceSmall INT8 concurrently to cut cold ONNX session build time.
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			var r uintptr
			r, errOn = loadOnline()
			if r != 0 {
				curOn = r
			}
		}()
		go func() {
			defer wg.Done()
			var r uintptr
			r, errOff = loadOffline()
			if r != 0 {
				curOff = r
			}
		}()
		wg.Wait()
	} else if needOn {
		curOn, errOn = loadOnline()
	} else if needOff {
		curOff, errOff = loadOffline()
	}

	if errOn != nil && curOff == 0 {
		return errOn
	}
	if errOff != nil && curOn == 0 {
		return errOff
	}
	if curOn == 0 && curOff == 0 {
		return errors.New("no Sherpa-ONNX recognizer initialized")
	}
	return nil
}

var prewarmOnce sync.Mutex

// PrewarmLocalNeuralASR preloads available local open-source Sherpa-ONNX ASR & 3D-Speaker CAM++ models in the background
// so the very first spoken command experiences 0ms cold-start delay.
func PrewarmLocalNeuralASR() {
	root := ResolveLocalASRRoot()
	_, _, svOK := checkSenseVoiceFiles(root)
	_, _, _, _, _, stOK := checkStreamingZipformerFiles(root)
	_, spkOK := checkSpeakerEmbeddingFile(root)
	if (!svOK && !stOK && !spkOK) || discoverSherpaCAPIDLL(root) == "" {
		return
	}
	go func() {
		prewarmOnce.Lock()
		defer prewarmOnce.Unlock()
		if svOK || stOK {
			_ = ensureSherpaLoaded()
		}
		if spkOK {
			_ = ensureSherpaSpeakerLoaded()
		}
	}()
}

func ensureSherpaSpeakerLoaded() error {
	globalSherpa.mu.RLock()
	hotAPI := globalSherpa.api
	hotExt := globalSherpa.speakerExt
	hotDim := globalSherpa.speakerDim
	globalSherpa.mu.RUnlock()
	if hotAPI != nil && hotExt != 0 && hotDim > 0 {
		return nil
	}

	root := ResolveLocalASRRoot()
	spkModel, ok := checkSpeakerEmbeddingFile(root)
	if !ok {
		return errors.New("3D-Speaker CAM++ model not installed under " + filepath.Join(root, "models", "speaker"))
	}

	globalSherpa.loadMu.Lock()
	defer globalSherpa.loadMu.Unlock()

	globalSherpa.mu.RLock()
	api := globalSherpa.api
	curExt := globalSherpa.speakerExt
	curDim := globalSherpa.speakerDim
	globalSherpa.mu.RUnlock()
	if api != nil && curExt != 0 && curDim > 0 {
		return nil
	}

	if api == nil {
		dllPath := discoverSherpaCAPIDLL(root)
		if dllPath == "" {
			return errors.New("sherpa-onnx-c-api.dll not found")
		}
		loadedAPI, err := loadSherpaCAPITable(dllPath)
		if err != nil {
			return err
		}
		api = loadedAPI
		globalSherpa.mu.Lock()
		globalSherpa.api = api
		globalSherpa.mu.Unlock()
	}

	if api.pCreateSpeakerExtractor == 0 || api.pSpeakerExtractorDim == 0 ||
		api.pSpeakerExtractorCreateStream == 0 || api.pSpeakerExtractorIsReady == 0 ||
		api.pSpeakerExtractorCompute == 0 || api.pSpeakerExtractorDestroyEmbed == 0 {
		return errors.New("sherpa-onnx-c-api.dll missing SpeakerEmbeddingExtractor exports")
	}

	var arena cStringArena
	var cfg cSherpaSpeakerEmbeddingExtractorConfig
	cfg.Model = arena.ptr(spkModel)
	cfg.NumThreads = max(1, min(2, optimalSherpaThreads()))
	cfg.Debug = 0
	cfg.Provider = arena.ptr("cpu")

	ext, _, _ := syscall.SyscallN(api.pCreateSpeakerExtractor, uintptr(unsafe.Pointer(&cfg)))
	runtime.KeepAlive(arena)
	runtime.KeepAlive(&cfg)
	if ext == 0 {
		return errors.New("SherpaOnnxCreateSpeakerEmbeddingExtractor returned NULL")
	}
	dimR, _, _ := syscall.SyscallN(api.pSpeakerExtractorDim, ext)
	dim := int(int32(dimR))
	if dim <= 0 || dim > 4096 {
		_, _, _ = syscall.SyscallN(api.pDestroySpeakerExtractor, ext)
		return fmt.Errorf("invalid speaker embedding dimension %d", dim)
	}

	// 1-time 0.4s zero-buffer warm-up so ONNX arenas are pre-allocated before first live verification
	if st, _, _ := syscall.SyscallN(api.pSpeakerExtractorCreateStream, ext); st != 0 {
		warm := make([]float32, 6400)
		_, _, _ = syscall.SyscallN(api.pOnlineStreamAcceptWaveform, st, 16000, uintptr(unsafe.Pointer(&warm[0])), uintptr(int32(len(warm))))
		runtime.KeepAlive(warm)
		_, _, _ = syscall.SyscallN(api.pOnlineStreamInputFinished, st)
		if rdy, _, _ := syscall.SyscallN(api.pSpeakerExtractorIsReady, ext, st); int32(rdy) != 0 {
			if vecPtr, _, _ := syscall.SyscallN(api.pSpeakerExtractorCompute, ext, st); vecPtr != 0 {
				_, _, _ = syscall.SyscallN(api.pSpeakerExtractorDestroyEmbed, vecPtr)
			}
		}
		_, _, _ = syscall.SyscallN(api.pDestroyOnlineStream, st)
	}

	globalSherpa.mu.Lock()
	globalSherpa.speakerExt = ext
	globalSherpa.speakerDim = dim
	globalSherpa.mu.Unlock()
	return nil
}

// IsLocalNeuralSpeakerReady reports whether Sherpa-ONNX C-API and the 3D-Speaker CAM++ neural voiceprint model are ready.
func IsLocalNeuralSpeakerReady() bool {
	globalSherpa.mu.RLock()
	hot := globalSherpa.speakerExt != 0 && globalSherpa.speakerDim > 0
	globalSherpa.mu.RUnlock()
	if hot {
		return true
	}
	root := ResolveLocalASRRoot()
	if discoverSherpaCAPIDLL(root) == "" {
		return false
	}
	_, ok := checkSpeakerEmbeddingFile(root)
	return ok
}

func sherpaExtractSpeakerEmbedding16K(samples []float32, sampleRate int) ([]float64, int, error) {
	if len(samples) < 2400 {
		return nil, 0, errors.New("audio clip too short for neural speaker embedding")
	}
	if sampleRate <= 0 {
		sampleRate = 16000
	}
	if err := ensureSherpaSpeakerLoaded(); err != nil {
		return nil, 0, err
	}
	globalSherpa.mu.RLock()
	api := globalSherpa.api
	ext := globalSherpa.speakerExt
	dim := globalSherpa.speakerDim
	globalSherpa.mu.RUnlock()
	if api == nil || ext == 0 || dim <= 0 {
		return nil, 0, errors.New("speaker extractor not initialized")
	}

	globalSherpa.speakerMu.Lock()
	defer globalSherpa.speakerMu.Unlock()

	stream, _, _ := syscall.SyscallN(api.pSpeakerExtractorCreateStream, ext)
	if stream == 0 {
		return nil, 0, errors.New("SherpaOnnxSpeakerEmbeddingExtractorCreateStream returned NULL")
	}
	defer syscall.SyscallN(api.pDestroyOnlineStream, stream)

	_, _, _ = syscall.SyscallN(
		api.pOnlineStreamAcceptWaveform,
		stream,
		uintptr(int32(sampleRate)),
		uintptr(unsafe.Pointer(&samples[0])),
		uintptr(int32(len(samples))),
	)
	runtime.KeepAlive(samples)
	_, _, _ = syscall.SyscallN(api.pOnlineStreamInputFinished, stream)

	rdy, _, _ := syscall.SyscallN(api.pSpeakerExtractorIsReady, ext, stream)
	if int32(rdy) == 0 {
		return nil, 0, errors.New("speaker embedding stream not ready (audio too short)")
	}
	vecPtr, _, _ := syscall.SyscallN(api.pSpeakerExtractorCompute, ext, stream)
	if vecPtr == 0 {
		return nil, 0, errors.New("SherpaOnnxSpeakerEmbeddingExtractorComputeEmbedding returned NULL")
	}
	defer syscall.SyscallN(api.pSpeakerExtractorDestroyEmbed, vecPtr)

	cFloats := unsafe.Slice(cHeapPtr[float32](vecPtr), dim)
	out := make([]float64, dim)
	for i := 0; i < dim; i++ {
		out[i] = float64(cFloats[i])
	}
	return l2Normalize(out), dim, nil
}

// IsLocalNeuralASRReady reports whether Sherpa-ONNX C-API and at least one local neural ASR model exist on disk.
func IsLocalNeuralASRReady() bool {
	globalSherpa.mu.RLock()
	hot := globalSherpa.onlineRec != 0 || globalSherpa.offlineRec != 0
	globalSherpa.mu.RUnlock()
	if hot {
		return true
	}
	root := ResolveLocalASRRoot()
	if discoverSherpaCAPIDLL(root) == "" {
		return false
	}
	_, _, svOK := checkSenseVoiceFiles(root)
	_, _, _, _, _, stOK := checkStreamingZipformerFiles(root)
	return svOK || stOK
}

// HasLocalStreamingNeuralASR reports whether the 20ms frame-by-frame Streaming Zipformer model is available.
func HasLocalStreamingNeuralASR() bool {
	globalSherpa.mu.RLock()
	hot := globalSherpa.onlineRec != 0
	globalSherpa.mu.RUnlock()
	if hot {
		return true
	}
	root := ResolveLocalASRRoot()
	if discoverSherpaCAPIDLL(root) == "" {
		return false
	}
	_, _, _, _, _, stOK := checkStreamingZipformerFiles(root)
	return stOK
}

func pcm16LEToFloat32(pcm []byte, dst []float32) []float32 {
	n := len(pcm) / 2
	if cap(dst) < n {
		dst = make([]float32, n)
	} else {
		dst = dst[:n]
	}
	for i := 0; i < n; i++ {
		s := int16(uint16(pcm[i*2]) | uint16(pcm[i*2+1])<<8)
		dst[i] = float32(s) / 32768.0
	}
	return dst
}

func resolveSenseVoiceLanguage() string {
	lang := strings.ToLower(strings.TrimSpace(os.Getenv("SKYDIVE_ASR_LANGUAGE")))
	switch lang {
	case "auto", "zh", "en", "ja", "ko", "yue":
		return lang
	default:
		// Default to "zh" instead of "auto": SenseVoiceSmall still handles Chinese+English code-switching
		// accurately under "zh" while avoiding yue/ja/ko language-ID misrouting on short laptop-mic clips.
		return "zh"
	}
}

func preprocessAudioForASR(samples []float32, sampleRate int) []float32 {
	if len(samples) == 0 {
		return nil
	}
	if sampleRate <= 0 {
		sampleRate = 16000
	}
	// 1. Remove DC offset and apply gentle ~80Hz 1st-order high-pass filter to attenuate laptop fan rumble.
	var mean float64
	for _, s := range samples {
		mean += float64(s)
	}
	mean /= float64(len(samples))

	const hpAlpha = 0.968 // ~80Hz cutoff at 16 kHz
	filtered := make([]float32, len(samples))
	var prevX, prevY float64
	var sumSq, peak float64
	for i, s := range samples {
		x := float64(s) - mean
		y := x - prevX + hpAlpha*prevY
		prevX = x
		prevY = y
		filtered[i] = float32(y)
		sumSq += y * y
		if a := math.Abs(y); a > peak {
			peak = a
		}
	}

	// 2. Soft RMS gain normalization (target RMS 0.10, max gain 4.5x, peak cap 0.95) for quiet/far-field laptop mics.
	rms := math.Sqrt(sumSq / float64(len(samples)))
	if rms >= 0.004 && rms < 0.10 && peak > 0 {
		gain := min(0.10/rms, 4.5)
		if peak*gain > 0.95 {
			gain = 0.95 / peak
		}
		if gain > 1.05 {
			g32 := float32(gain)
			for i := range filtered {
				v := filtered[i] * g32
				if v > 0.98 {
					v = 0.98
				} else if v < -0.98 {
					v = -0.98
				}
				filtered[i] = v
			}
		}
	}

	// 3. Pad 160ms of clean silence on both ends so SenseVoice SANM never clips initial or final syllables.
	pad := max(0, (sampleRate*160)/1000)
	if pad == 0 {
		return filtered
	}
	out := make([]float32, pad+len(filtered)+pad)
	copy(out[pad:], filtered)
	return out
}

func normalizeDesktopASRTranscript(text string) string {
	return cleanTranscribedText(text)
}

func createSileroVADHandle(api *sherpaCAPITable) uintptr {
	if api == nil || api.pCreateVAD == 0 || api.pDestroyVAD == 0 || api.pVADAcceptWaveform == 0 || api.pVADDetected == 0 {
		return 0
	}
	vadPath, ok := checkSileroVADFile(ResolveLocalASRRoot())
	if !ok {
		return 0
	}
	var arena cStringArena
	var cfg cSherpaVadModelConfig
	cfg.SileroVad.Model = arena.ptr(vadPath)
	cfg.SileroVad.Threshold = 0.45
	cfg.SileroVad.MinSilenceDuration = 0.12
	cfg.SileroVad.MinSpeechDuration = 0.10
	cfg.SileroVad.WindowSize = 512
	cfg.SileroVad.MaxSpeechDuration = 20.0
	cfg.SampleRate = 16000
	cfg.NumThreads = 1
	cfg.Provider = arena.ptr("cpu")
	cfg.Debug = 0

	// Call SherpaOnnxCreateVoiceActivityDetector(&cfg, 15.0f) via our g0 Win64 ABI trampoline (RCX + XMM1).
	h, _, _ := syscall.SyscallN(
		callPtrFloat32TrampolineAddr(),
		api.pCreateVAD,
		uintptr(unsafe.Pointer(&cfg)),
		uintptr(math.Float32bits(15.0)),
	)
	runtime.KeepAlive(arena)
	runtime.KeepAlive(&cfg)
	return h
}

type streamingHPFilter struct {
	prevX float64
	prevY float64
}

func (f *streamingHPFilter) processInPlace(samples []float32) {
	const alpha = 0.968 // ~80Hz 1st-order high-pass filter @ 16 kHz to suppress laptop fan rumble
	for i, s := range samples {
		x := float64(s)
		y := x - f.prevX + alpha*f.prevY
		f.prevX = x
		f.prevY = y
		if y > 0.98 {
			y = 0.98
		} else if y < -0.98 {
			y = -0.98
		}
		samples[i] = float32(y)
	}
}

func isCompleteQuickCommandPartial(s string) bool {
	clean := trimCommandPolitePrefix(s)
	if clean == "" || isIncompletePartialPhrase(clean) {
		return false
	}
	norm := stripPunctAndSpace(clean)
	// Keep only terminal single-step reflexes here (exclude "打开浏览器"/"打开记事本" etc. because users
	// frequently chain them after a ~250ms comma pause: "打开浏览器，点击右上角设置按钮" / "打开记事本，写篇小说").
	switch norm {
	case "往下滚", "向下滚", "往下滑", "向下滑", "下一页", "往上滚", "向上滚", "往上滑", "向上滑", "上一页",
		"滚到底", "回到顶部", "返回", "后退", "前进", "刷新", "刷新页面",
		"复制", "粘贴", "全选", "撤销", "重做", "保存", "回车", "确认", "取消",
		"新建标签页", "关闭标签页", "关闭窗口", "最小化", "最大化", "显示桌面", "切换窗口",
		"停", "停下", "停一下", "别写了", "可以停了", "你可以停了", "停止监听", "关闭语音", "退出语音":
		return true
	}
	return false
}

func decodeSenseVoiceOfflineLocked(api *sherpaCAPITable, offlineRec uintptr, samples []float32, sampleRate int) string {
	if api == nil || offlineRec == 0 || len(samples) == 0 {
		return ""
	}
	procSamples := preprocessAudioForASR(samples, sampleRate)
	if len(procSamples) == 0 {
		return ""
	}
	globalSherpa.decodeMu.Lock()
	defer globalSherpa.decodeMu.Unlock()

	stream, _, _ := syscall.SyscallN(api.pCreateOfflineStream, offlineRec)
	if stream == 0 {
		return ""
	}
	defer syscall.SyscallN(api.pDestroyOfflineStream, stream)

	_, _, _ = syscall.SyscallN(
		api.pAcceptWaveformOffline,
		stream,
		uintptr(int32(sampleRate)),
		uintptr(unsafe.Pointer(&procSamples[0])),
		uintptr(int32(len(procSamples))),
	)
	runtime.KeepAlive(procSamples)
	_, _, _ = syscall.SyscallN(api.pDecodeOfflineStream, offlineRec, stream)

	resPtr, _, _ := syscall.SyscallN(api.pGetOfflineStreamResult, stream)
	if resPtr == 0 {
		return ""
	}
	defer syscall.SyscallN(api.pDestroyOfflineRecognizerResult, resPtr)
	res := cHeapPtr[cSherpaOfflineResult](resPtr)
	return normalizeDesktopASRTranscript(cGoString(res.Text))
}

func getOnlineStreamText(api *sherpaCAPITable, onlineRec, stream uintptr) string {
	resPtr, _, _ := syscall.SyscallN(api.pGetOnlineStreamResult, onlineRec, stream)
	if resPtr == 0 {
		return ""
	}
	defer syscall.SyscallN(api.pDestroyOnlineRecognizerResult, resPtr)
	res := cHeapPtr[cSherpaOnlineResult](resPtr)
	return normalizeDesktopASRTranscript(cGoString(res.Text))
}

func decodeOnlineWholeBuffer(api *sherpaCAPITable, onlineRec uintptr, samples []float32, sampleRate int) (text string, avgStepMs float64) {
	if api == nil || onlineRec == 0 || len(samples) == 0 {
		return "", 0
	}
	stream, _, _ := syscall.SyscallN(api.pCreateOnlineStream, onlineRec)
	if stream == 0 {
		return "", 0
	}
	defer syscall.SyscallN(api.pDestroyOnlineStream, stream)

	chunk := max(320, sampleRate/50) // 20ms chunks
	var steps int
	var sumUs int64
	for off := 0; off < len(samples); off += chunk {
		end := min(off+chunk, len(samples))
		sub := samples[off:end]
		t0 := time.Now()
		_, _, _ = syscall.SyscallN(
			api.pOnlineStreamAcceptWaveform,
			stream,
			uintptr(int32(sampleRate)),
			uintptr(unsafe.Pointer(&sub[0])),
			uintptr(int32(len(sub))),
		)
		runtime.KeepAlive(sub)
		for {
			rdy, _, _ := syscall.SyscallN(api.pIsOnlineStreamReady, onlineRec, stream)
			if int32(rdy) == 0 {
				break
			}
			_, _, _ = syscall.SyscallN(api.pDecodeOnlineStream, onlineRec, stream)
		}
		sumUs += time.Since(t0).Microseconds()
		steps++
	}
	_, _, _ = syscall.SyscallN(api.pOnlineStreamInputFinished, stream)
	for {
		rdy, _, _ := syscall.SyscallN(api.pIsOnlineStreamReady, onlineRec, stream)
		if int32(rdy) == 0 {
			break
		}
		_, _, _ = syscall.SyscallN(api.pDecodeOnlineStream, onlineRec, stream)
	}
	if steps > 0 {
		avgStepMs = (float64(sumUs) / 1000.0) / float64(steps)
	}
	return getOnlineStreamText(api, onlineRec, stream), avgStepMs
}

func sherpaRecognizePCM16K(pcm16k []byte, sampleRate int) (text, engine string, conf float64) {
	if len(pcm16k) < 640 {
		return "", "", 0
	}
	if sampleRate <= 0 {
		sampleRate = 16000
	}
	if err := ensureSherpaLoaded(); err != nil {
		return "", "", 0
	}
	globalSherpa.mu.RLock()
	api := globalSherpa.api
	offRec := globalSherpa.offlineRec
	onRec := globalSherpa.onlineRec
	globalSherpa.mu.RUnlock()

	samples := pcm16LEToFloat32(pcm16k, nil)
	if offRec != 0 {
		if txt := decodeSenseVoiceOfflineLocked(api, offRec, samples, sampleRate); txt != "" {
			return txt, "sherpa-onnx:sense-voice-small-int8", 0.99
		}
		return "", "", 0
	}
	if onRec != 0 {
		if txt, _ := decodeOnlineWholeBuffer(api, onRec, samples, sampleRate); txt != "" {
			return txt, "sherpa-onnx:streaming-zipformer-zh-en", 0.96
		}
	}
	return "", "", 0
}

func sherpaBenchmarkPCM16K(pcm16k []byte, sampleRate int) (text, engine string, avgStepMs, finalDecodeMs float64, err error) {
	if err := ensureSherpaLoaded(); err != nil {
		return "", "", 0, 0, err
	}
	globalSherpa.mu.RLock()
	api := globalSherpa.api
	offRec := globalSherpa.offlineRec
	onRec := globalSherpa.onlineRec
	globalSherpa.mu.RUnlock()

	samples := pcm16LEToFloat32(pcm16k, nil)
	var onlineTxt string
	var onlineTotalMs float64
	if onRec != 0 {
		tOn := time.Now()
		onlineTxt, avgStepMs = decodeOnlineWholeBuffer(api, onRec, samples, sampleRate)
		onlineTotalMs = float64(time.Since(tOn).Microseconds()) / 1000.0
	}
	if offRec != 0 {
		tOff := time.Now()
		svTxt := decodeSenseVoiceOfflineLocked(api, offRec, samples, sampleRate)
		offMs := float64(time.Since(tOff).Microseconds()) / 1000.0
		if onRec != 0 {
			engine = "sherpa-onnx:dual-streaming-sensevoice-int8"
		} else {
			engine = "sherpa-onnx:sense-voice-small-int8"
		}
		if svTxt != "" {
			return svTxt, engine, avgStepMs, offMs, nil
		}
	}
	if onRec != 0 {
		return onlineTxt, "sherpa-onnx:streaming-zipformer-zh-en", avgStepMs, onlineTotalMs, nil
	}
	return "", "none", 0, 0, errors.New("no recognizer loaded")
}

// ============================================================================
// Real-Time 20ms Streaming Session (Streaming Zipformer + SenseVoice Pass-2)
// ============================================================================

type sherpaFrameCmd struct {
	kind   uint8 // 0 = audio frame, 1 = flush, 2 = reset
	pcm16k []byte
	rms    float64
}

type sherpaStreamSession struct {
	ch              chan sherpaFrameCmd
	stopCh          chan struct{}
	closeOnce       sync.Once
	wg              sync.WaitGroup
	skipOfflinePass atomic.Bool
	fastMu          sync.RWMutex
	onFastReflex    func(pcm16k []byte, onlineText, engine string, conf float64) bool
}

// SetSkipOfflinePass toggles Audio-First fast commit: skips the ~300-600ms SenseVoice offline Pass-2
// and tail-flush decode so multimodal clients (e.g. Gemini Web) receive raw 16 kHz audio/wav immediately
// after Silero VAD endpointing while keeping real-time Zipformer captions & instant spoken stop active.
func (s *sherpaStreamSession) SetSkipOfflinePass(skip bool) {
	if s == nil {
		return
	}
	s.skipOfflinePass.Store(skip)
}

func (s *sherpaStreamSession) SetFastReflex(fn func(pcm16k []byte, onlineText, engine string, conf float64) bool) {
	if s == nil {
		return
	}
	s.fastMu.Lock()
	s.onFastReflex = fn
	s.fastMu.Unlock()
}

func (s *sherpaStreamSession) getFastReflex() func(pcm16k []byte, onlineText, engine string, conf float64) bool {
	if s == nil {
		return nil
	}
	s.fastMu.RLock()
	fn := s.onFastReflex
	s.fastMu.RUnlock()
	return fn
}

func newSherpaStreamSession(
	onPartial func(partial string),
	onFinal func(pcm16k []byte, text, streamingText, engine string, conf float64),
) *sherpaStreamSession {
	if !IsLocalNeuralASRReady() {
		return nil
	}
	s := &sherpaStreamSession{
		ch:     make(chan sherpaFrameCmd, 1024),
		stopCh: make(chan struct{}),
	}
	s.wg.Add(1)
	go s.loop(onPartial, onFinal)
	return s
}

func (s *sherpaStreamSession) PushPCM16K(pcm16k []byte, rms float64) bool {
	if s == nil || len(pcm16k) == 0 {
		return false
	}
	select {
	case <-s.stopCh:
		return false
	default:
	}
	cp := bytes.Clone(pcm16k)
	select {
	case s.ch <- sherpaFrameCmd{kind: 0, pcm16k: cp, rms: rms}:
		return true
	default:
		return true
	}
}

func (s *sherpaStreamSession) Flush() {
	if s == nil {
		return
	}
	select {
	case s.ch <- sherpaFrameCmd{kind: 1}:
	default:
	}
}

func (s *sherpaStreamSession) Reset() {
	if s == nil {
		return
	}
	select {
	case s.ch <- sherpaFrameCmd{kind: 2}:
	default:
	}
}

func (s *sherpaStreamSession) Close() {
	if s == nil {
		return
	}
	s.closeOnce.Do(func() {
		close(s.stopCh)
		s.wg.Wait()
	})
}

func (s *sherpaStreamSession) loop(
	onPartial func(partial string),
	onFinal func(pcm16k []byte, text, streamingText, engine string, conf float64),
) {
	defer s.wg.Done()
	if err := ensureSherpaLoaded(); err != nil {
		return
	}
	globalSherpa.mu.RLock()
	api := globalSherpa.api
	onRec := globalSherpa.onlineRec
	offRec := globalSherpa.offlineRec
	globalSherpa.mu.RUnlock()
	if api == nil || (onRec == 0 && offRec == 0) {
		return
	}

	var stream uintptr
	newStream := func() uintptr {
		if onRec == 0 {
			return 0
		}
		st, _, _ := syscall.SyscallN(api.pCreateOnlineStream, onRec)
		return st
	}
	destroyStream := func() {
		if stream != 0 {
			_, _, _ = syscall.SyscallN(api.pDestroyOnlineStream, stream)
			stream = 0
		}
	}
	defer destroyStream()

	stream = newStream()
	sileroVAD := createSileroVADHandle(api)
	defer func() {
		if sileroVAD != 0 && api.pDestroyVAD != 0 {
			_, _, _ = syscall.SyscallN(api.pDestroyVAD, sileroVAD)
		}
	}()

	var (
		floatScratch        []float32
		vadScratch          []float32
		vadAccum            = make([]float32, 0, 1024)
		sileroSpeech        bool
		hpFilter            streamingHPFilter
		tailZeros           = make([]float32, 5120) // 320ms Zipformer right-context flush pad (fast endpointing without clipping tail)
		preRoll             [][]byte
		uttBuf              bytes.Buffer
		uttActive           bool
		uttFrames           int
		quietFrames         int
		relQuietFrames      int
		stablePartialFrames int
		uttPeakRMS          float64
		noiseRMS            = 0.003
		noiseSeeded         bool
		onsetFrames         int
		lastPartial         string
		fallbackVAD         = newFastDirectUtteranceVAD()
		lastRollAt          time.Time
	)

	feedSileroFrame := func(pcm []byte) (usedNeural bool, speaking bool) {
		if sileroVAD == 0 {
			return false, false
		}
		vadScratch = pcm16LEToFloat32(pcm, vadScratch)
		vadAccum = append(vadAccum, vadScratch...)
		const win = 512 // 32ms @ 16 kHz (Silero VAD native frame)
		for len(vadAccum) >= win {
			_, _, _ = syscall.SyscallN(
				api.pVADAcceptWaveform,
				sileroVAD,
				uintptr(unsafe.Pointer(&vadAccum[0])),
				uintptr(int32(win)),
			)
			runtime.KeepAlive(vadAccum)
			rem := copy(vadAccum, vadAccum[win:])
			vadAccum = vadAccum[:rem]
			det, _, _ := syscall.SyscallN(api.pVADDetected, sileroVAD)
			sileroSpeech = int32(det) != 0
			// Drain finished internal VAD segments so long-lived sessions never fill the 15s internal ring buffer.
			if api.pVADEmpty != 0 && api.pVADPop != 0 {
				for {
					emp, _, _ := syscall.SyscallN(api.pVADEmpty, sileroVAD)
					if int32(emp) != 0 {
						break
					}
					_, _, _ = syscall.SyscallN(api.pVADPop, sileroVAD)
				}
			}
		}
		return true, sileroSpeech
	}

	emitPartial := func(txt string) {
		if txt == lastPartial {
			return
		}
		lastPartial = txt
		if txt != "" {
			stablePartialFrames = 0
		}
		if onPartial != nil {
			onPartial(txt)
		}
	}

	resetUtterance := func(recreateOnline bool) {
		uttBuf.Reset()
		uttActive = false
		uttFrames = 0
		quietFrames = 0
		relQuietFrames = 0
		stablePartialFrames = 0
		uttPeakRMS = 0
		onsetFrames = 0
		hpFilter = streamingHPFilter{}
		emitPartial("")
		if sileroVAD != 0 && api.pVADReset != 0 {
			_, _, _ = syscall.SyscallN(api.pVADReset, sileroVAD)
			vadAccum = vadAccum[:0]
			sileroSpeech = false
		}
		if stream != 0 {
			if recreateOnline {
				destroyStream()
				stream = newStream()
			} else {
				_, _, _ = syscall.SyscallN(api.pOnlineStreamReset, onRec, stream)
			}
		}
	}

	commitActiveUtterance := func() {
		pcm := bytes.Clone(uttBuf.Bytes())
		onlineText := lastPartial
		skipOffline := s.skipOfflinePass.Load()
		if stream != 0 && !skipOffline {
			// Feed right-context silence + InputFinished so trailing syllable flushes cleanly when transcribing.
			_, _, _ = syscall.SyscallN(
				api.pOnlineStreamAcceptWaveform,
				stream,
				16000,
				uintptr(unsafe.Pointer(&tailZeros[0])),
				uintptr(int32(len(tailZeros))),
			)
			_, _, _ = syscall.SyscallN(api.pOnlineStreamInputFinished, stream)
			for {
				rdy, _, _ := syscall.SyscallN(api.pIsOnlineStreamReady, onRec, stream)
				if int32(rdy) == 0 {
					break
				}
				_, _, _ = syscall.SyscallN(api.pDecodeOnlineStream, onRec, stream)
			}
			if flushed := getOnlineStreamText(api, onRec, stream); flushed != "" {
				onlineText = flushed
			}
		}
		resetUtterance(true)

		if len(pcm) < 640*6 {
			return
		}
		if skipOffline {
			// Audio-First fast commit (<1ms post-VAD): deliver lossless raw PCM/WAV straight to audio-capable
			// models (Gemini Web, etc.) without stalling 300-600ms on SenseVoice offline Pass-2.
			if onFinal != nil {
				onFinal(pcm, onlineText, onlineText, "audio-first", 0)
			}
			return
		}
		// Stage-1 O(1) Streaming-Pass Fast Reflex (~10ms post-endpoint):
		// Execute non-dictation single-step desktop actions immediately from Streaming Zipformer's online transcript
		// without waiting 180-850ms for Pass-2 offline SenseVoiceSmall re-decoding!
		if onlineText != "" && !isDictationReflexCandidate(onlineText) {
			if fastFn := s.getFastReflex(); fastFn != nil && fastFn(pcm, onlineText, "sherpa-onnx:streaming-zipformer-zh-en", 0.96) {
				return
			}
		}
		finalTxt := onlineText
		engName := "sherpa-onnx:streaming-zipformer-zh-en"
		conf := 0.96

		// Pass 2: Fast in-process SenseVoiceSmall INT8 refinement (~80-140ms) for punctuation, ITN & English casing
		if offRec != 0 {
			samples := pcm16LEToFloat32(pcm, nil)
			if svTxt := decodeSenseVoiceOfflineLocked(api, offRec, samples, 16000); svTxt != "" {
				finalTxt = svTxt
				if onRec != 0 {
					engName = "sherpa-onnx:dual-streaming-sensevoice-int8"
				} else {
					engName = "sherpa-onnx:sense-voice-small-int8"
				}
				conf = 0.99
			}
		}
		if finalTxt == "" {
			return
		}
		if onFinal != nil {
			onFinal(pcm, finalTxt, onlineText, engName, conf)
		}
	}

	for {
		select {
		case <-s.stopCh:
			return
		case cmd := <-s.ch:
			// Hot-upgrade check if SenseVoice finished downloading mid-session
			if offRec == 0 {
				globalSherpa.mu.RLock()
				offRec = globalSherpa.offlineRec
				globalSherpa.mu.RUnlock()
			}

			switch cmd.kind {
			case 1: // Flush
				if onRec != 0 {
					if uttActive && lastPartial != "" {
						commitActiveUtterance()
					} else {
						resetUtterance(false)
					}
				} else if pcm, ok := fallbackVAD.flush(); ok && len(pcm) > 0 {
					emitPartial("")
					samples := pcm16LEToFloat32(pcm, nil)
					if txt := decodeSenseVoiceOfflineLocked(api, offRec, samples, 16000); txt != "" && onFinal != nil {
						onFinal(pcm, txt, "", "sherpa-onnx:sense-voice-small-int8", 0.99)
					}
				}

			case 2: // Reset
				fallbackVAD = newFastDirectUtteranceVAD()
				preRoll = nil
				noiseSeeded = false
				resetUtterance(false)

			case 0: // 20ms PCM16K audio frame
				if onRec == 0 {
					// Single-model SenseVoiceSmall pseudo-streaming mode (rolling 320ms partial + fast VAD commit)
					uttPCM, ready := fallbackVAD.feed(cmd.pcm16k, cmd.rms)
					if ready && len(uttPCM) > 0 {
						emitPartial("")
						samples := pcm16LEToFloat32(uttPCM, nil)
						if txt := decodeSenseVoiceOfflineLocked(api, offRec, samples, 16000); txt != "" && onFinal != nil {
							onFinal(uttPCM, txt, "", "sherpa-onnx:sense-voice-small-int8", 0.99)
						}
					} else if fallbackVAD.active && fallbackVAD.frames >= 15 && time.Since(lastRollAt) >= 320*time.Millisecond {
						snap := bytes.Clone(fallbackVAD.buf.Bytes())
						samples := pcm16LEToFloat32(snap, nil)
						if part := decodeSenseVoiceOfflineLocked(api, offRec, samples, 16000); part != "" {
							emitPartial(part)
						}
						lastRollAt = time.Now()
					}
					continue
				}

				// Dual-pass or pure Streaming Zipformer mode:
				// Feed Silero neural VAD (when installed) for fan-noise/keyboard immunity and crisp speech boundaries,
				// falling back gracefully to adaptive RMS tracking when silero_vad.onnx is absent.
				useNeuralVAD, neuralSpeech := feedSileroFrame(cmd.pcm16k)

				if !uttActive && !noiseSeeded && cmd.rms < 0.050 {
					noiseRMS = max(0.002, cmd.rms)
					noiseSeeded = true
				}
				startThresh := max(0.0085, min(noiseRMS*1.38, 0.046))
				keepThresh := max(0.0065, min(noiseRMS*1.15, 0.038))

				if !uttActive {
					preRoll = append(preRoll, cmd.pcm16k)
					if len(preRoll) > 22 { // 440ms pre-roll cushion so initial consonant is never clipped
						preRoll = slices.Clone(preRoll[len(preRoll)-22:])
					}
					voiceStart := false
					if useNeuralVAD {
						if neuralSpeech && cmd.rms >= 0.0035 {
							voiceStart = true
						}
					} else if cmd.rms >= startThresh {
						onsetFrames++
						if onsetFrames >= 3 { // 60ms voice onset
							voiceStart = true
						}
					} else {
						onsetFrames = 0
					}
					if voiceStart {
						uttActive = true
						uttFrames = 0
						quietFrames = 0
						relQuietFrames = 0
						stablePartialFrames = 0
						uttPeakRMS = cmd.rms
						hpFilter = streamingHPFilter{}
						uttBuf.Reset()
						if stream == 0 {
							stream = newStream()
						}
						for _, pr := range preRoll {
							_, _ = uttBuf.Write(pr)
							uttFrames++
							floatScratch = pcm16LEToFloat32(pr, floatScratch)
							hpFilter.processInPlace(floatScratch)
							_, _, _ = syscall.SyscallN(
								api.pOnlineStreamAcceptWaveform,
								stream,
								16000,
								uintptr(unsafe.Pointer(&floatScratch[0])),
								uintptr(int32(len(floatScratch))),
							)
							runtime.KeepAlive(floatScratch)
						}
						preRoll = nil
						for {
							rdy, _, _ := syscall.SyscallN(api.pIsOnlineStreamReady, onRec, stream)
							if int32(rdy) == 0 {
								break
							}
							_, _, _ = syscall.SyscallN(api.pDecodeOnlineStream, onRec, stream)
						}
						if cur := getOnlineStreamText(api, onRec, stream); cur != "" {
							emitPartial(cur)
						}
					} else {
						// Track real laptop AGC / cooling-fan room floor up to 0.050 so fan noise never blocks silence detection!
						noiseRMS = max(0.001, min(0.050, noiseRMS*0.92+cmd.rms*0.08))
					}
					continue
				}

				// Active utterance: feed 20ms frame immediately into Streaming Zipformer (with 80Hz fan-rumble high-pass filter)
				_, _ = uttBuf.Write(cmd.pcm16k)
				uttFrames++
				if cmd.rms > uttPeakRMS {
					uttPeakRMS = cmd.rms
				}
				relQuietCeil := keepThresh
				if uttPeakRMS >= 0.08 {
					relQuietCeil = max(keepThresh, min(0.042, uttPeakRMS*0.22))
				}
				if cmd.rms < relQuietCeil {
					relQuietFrames++
				} else {
					relQuietFrames = 0
				}
				if useNeuralVAD {
					// Require both Silero speech probability AND energy above the calibrated steady fan/room floor,
					// so continuous harmonic fan whine (e.g. 190Hz+1730Hz laptop blower) cannot latch Silero forever
					// once the user's voice drops back to ambient noise level.
					if neuralSpeech && cmd.rms >= keepThresh {
						quietFrames = 0
					} else {
						quietFrames++
					}
				} else {
					if cmd.rms >= keepThresh {
						quietFrames = 0
					} else {
						quietFrames++
					}
				}

				floatScratch = pcm16LEToFloat32(cmd.pcm16k, floatScratch)
				hpFilter.processInPlace(floatScratch)
				_, _, _ = syscall.SyscallN(
					api.pOnlineStreamAcceptWaveform,
					stream,
					16000,
					uintptr(unsafe.Pointer(&floatScratch[0])),
					uintptr(int32(len(floatScratch))),
				)
				runtime.KeepAlive(floatScratch)

				prevPartial := lastPartial
				decodedStep := false
				for {
					rdy, _, _ := syscall.SyscallN(api.pIsOnlineStreamReady, onRec, stream)
					if int32(rdy) == 0 {
						break
					}
					_, _, _ = syscall.SyscallN(api.pDecodeOnlineStream, onRec, stream)
					decodedStep = true
				}
				if decodedStep {
					if cur := getOnlineStreamText(api, onRec, stream); cur != "" {
						emitPartial(cur)
					}
				}
				if lastPartial != "" && lastPartial == prevPartial {
					stablePartialFrames++
				}
				if lastPartial == "" && uttFrames >= 46 && cmd.rms < 0.048 {
					noiseRMS = max(0.001, min(0.050, noiseRMS*0.85+cmd.rms*0.15))
				}

				ep, _, _ := syscall.SyscallN(api.pOnlineStreamIsEndpoint, onRec, stream)
				isEndpoint := int32(ep) != 0
				incomplete := isIncompletePartialPhrase(lastPartial)
				quickCmd := !incomplete && isCompleteQuickCommandPartial(lastPartial)

				// Silero VAD + ambient floor gating gives crisp speech boundaries while preserving ~250-300ms
				// natural Chinese comma pauses ("打开浏览器，点击右上角设置按钮") without premature mid-sentence chopping.
				needQuiet := 24         // 480ms fallback without Silero
				needEndpointQuiet := 18 // 360ms fallback without Silero
				needNeuralHold := 26
				if useNeuralVAD {
					needQuiet = 14         // 280ms post-speech drop (snappy endpointing while bridging short pauses)
					needEndpointQuiet = 10 // 200ms with Zipformer acoustic endpoint confirmation
					needNeuralHold = 16
				}
				if quickCmd {
					if useNeuralVAD {
						needQuiet = 9         // 180ms for terminal reflexes ("往下滚", "刷新", "你可以停了")
						needEndpointQuiet = 7 // 140ms
					} else {
						needQuiet = 16
						needEndpointQuiet = 12
					}
				} else if incomplete {
					if useNeuralVAD {
						needQuiet = 30         // 600ms bridge across incomplete stems ("打开一下...", "帮我...")
						needEndpointQuiet = 24 // 480ms
						needNeuralHold = 32
					} else {
						needQuiet = 38
						needEndpointQuiet = 30
						needNeuralHold = 40
					}
				}
				// When harmonic laptop-fan whine latches Silero's RNN state after speech drops back to room floor,
				// allow Zipformer's acoustic endpoint + relative quiet / stable partial tokens to release cleanly.
				rmsQuietNeed := needEndpointQuiet
				if useNeuralVAD {
					rmsQuietNeed = max(14, needEndpointQuiet+6)
				}
				neuralQuietFallback := isEndpoint && (relQuietFrames >= rmsQuietNeed || (stablePartialFrames >= needNeuralHold && cmd.rms < uttPeakRMS*0.35))
				shouldCommit := lastPartial != "" && (
					(isEndpoint && quietFrames >= needEndpointQuiet) ||
						quietFrames >= needQuiet ||
						neuralQuietFallback ||
						uttFrames >= 750)

				switch {
				case shouldCommit:
					commitActiveUtterance()
				case lastPartial == "" && (isEndpoint || quietFrames >= 24 || uttFrames >= 80):
					// Noise burst / unadapted fan hum with ZERO recognized human words -> discard silently!
					resetUtterance(false)
				}
			}
		}
	}
}

func isIncompletePartialPhrase(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return true
	}
	switch s {
	case "刷新", "返回", "后退", "前进", "复制", "粘贴", "全选", "撤销", "重做", "保存", "回车", "确认", "取消", "放大", "缩小":
		return false
	}
	if utf8.RuneCountInString(s) <= 2 {
		return true
	}
	for _, suf := range []string{
		"把", "将", "在", "到", "的", "和", "与", "打开", "打开一下", "关闭", "关闭一下", "关掉", "关掉一下", "启动", "运行", "点击", "点击一下", "点一下", "双击", "右键", "输入", "打字", "搜索", "查找", "切换到",
		"这个", "那个", "但是", "不过", "因为", "所以", "然后", "接着", "如果", "就是", "觉得", "发现",
		"这样子来", "这样子", "我们试一下", "试一下", "试试看", "先试一下", "那我们", "我们来", "帮我", "请帮我", "麻烦帮我",
		"计算", "记事", "浏览", "资源", "任务", "任务管理", "控制面", "系统设", "右上", "左上", "右下", "左下",
	} {
		if strings.HasSuffix(s, suf) {
			return true
		}
	}
	lastRune, _ := utf8.DecodeLastRuneInString(s)
	if unicode.IsDigit(lastRune) || strings.ContainsRune("零一二三四五六七八九十百千万", lastRune) {
		return true
	}
	return false
}

func closeSherpaEngine() {
	globalSherpa.mu.Lock()
	defer globalSherpa.mu.Unlock()
	if globalSherpa.api != nil {
		if globalSherpa.onlineRec != 0 {
			_, _, _ = syscall.SyscallN(globalSherpa.api.pDestroyOnlineRecognizer, globalSherpa.onlineRec)
			globalSherpa.onlineRec = 0
		}
		if globalSherpa.offlineRec != 0 {
			_, _, _ = syscall.SyscallN(globalSherpa.api.pDestroyOfflineRecognizer, globalSherpa.offlineRec)
			globalSherpa.offlineRec = 0
		}
		if globalSherpa.speakerExt != 0 && globalSherpa.api.pDestroySpeakerExtractor != 0 {
			_, _, _ = syscall.SyscallN(globalSherpa.api.pDestroySpeakerExtractor, globalSherpa.speakerExt)
			globalSherpa.speakerExt = 0
			globalSherpa.speakerDim = 0
		}
		_ = windows.FreeLibrary(globalSherpa.api.handle)
		globalSherpa.api = nil
	}
}
