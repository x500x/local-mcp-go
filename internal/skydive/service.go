package skydive

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/x500x/local-mcp-go/internal/skydive/driver"
	"github.com/x500x/local-mcp-go/internal/skydive/memory"
	"github.com/x500x/local-mcp-go/internal/skydive/record"
	"github.com/x500x/local-mcp-go/internal/skydive/turn"
)

const (
	// DefaultMagpieGateway is Magpie's default local LLM gateway address.
	DefaultMagpieGateway = "http://127.0.0.1:3425"
)

// ModelOption describes an available model for Skydive sessions.
type ModelOption struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Provider string `json:"provider,omitempty"`
	Source   string `json:"source,omitempty"` // "builtin-plugin" | "gateway" | "local-offline"
	Kind     string `json:"kind,omitempty"`   // "chat" | "transcription"
	Mode     string `json:"mode"`             // "direct" (turn-based stills), "live", or "webrtc"
	Vision   bool   `json:"vision"`
	Tools    bool   `json:"tools"`
	Free     bool   `json:"free,omitempty"`
}

// StepLog summarizes one completed turn-based driver step for UI/MCP inspection.
type StepLog struct {
	Step    int      `json:"step"`
	LookMs  int64    `json:"lookMs"`
	ThinkMs int64    `json:"thinkMs"`
	ActMs   int64    `json:"actMs"`
	Did     []string `json:"did,omitempty"`
	Say     string   `json:"say,omitempty"`
	Error   string   `json:"error,omitempty"`
	At      string   `json:"at"`
}

// Settings holds runtime-configurable Skydive preferences.
type Settings struct {
	BaseURL          string  `json:"baseUrl"`
	APIKey           string  `json:"-"`
	HasAPIKey        bool    `json:"hasApiKey"`
	Account          string  `json:"account,omitempty"`
	Model            string  `json:"model"`
	TranscribeModel  string  `json:"transcribeModel,omitempty"`
	Mode             string  `json:"mode"`  // "auto", "direct", "webrtc"
	Speed            Speed   `json:"speed"` // "deliberate", "balanced", "fast"
	Display          uint32  `json:"display"`
	Voice            bool    `json:"voice"`
	VoiceSpeak       bool    `json:"voiceSpeak"`
	VoiceTranscribe  bool    `json:"voiceTranscribe"`
	VoiceLock        bool    `json:"voiceLock"`
	VoiceThreshold   float64 `json:"voiceThreshold"`
	SystemAudioGuard bool    `json:"systemAudioGuard"`
	Remember         bool    `json:"remember"`
	HideWindows      bool    `json:"hideWindows"`
	HUD              bool    `json:"hud"`
	Instructions     string  `json:"instructions,omitempty"`
	Folder           string  `json:"folder,omitempty"`
}

// Snapshot represents the full observable state of the Skydive manager.
type Snapshot struct {
	Available          bool                 `json:"available"`
	WebRTCSupported    bool                 `json:"webrtcSupported"`
	Platform           string               `json:"platform"`
	Seq                int64                `json:"seq"`
	SessionID          string               `json:"sessionId,omitempty"`
	State              string               `json:"state"`
	Reason             string               `json:"reason,omitempty"`
	Error              string               `json:"error,omitempty"`
	Label              string               `json:"label,omitempty"`
	Prompt             string               `json:"prompt,omitempty"`
	LastHeard          string               `json:"lastHeard,omitempty"`
	LastReflexAction   string               `json:"lastReflexAction,omitempty"`
	LastReflexMs       int64                `json:"lastReflexMs,omitempty"`
	Voice              bool                 `json:"voice"`
	Muted              bool                 `json:"muted"`
	MicLevel           float64              `json:"micLevel"`
	RecentMicPeak      float64              `json:"recentMicPeak,omitempty"`
	MicStreamHealthy   bool                 `json:"micStreamHealthy"`
	McpDirectReady     bool                 `json:"mcpDirectReady"`
	McpVoiceReady      bool                 `json:"mcpVoiceReady"`
	DirectVoice        bool                 `json:"directVoice"`
	QueuedUtterances   int                  `json:"queuedUtterances,omitempty"`
	LatestUtteranceSeq int64                `json:"latestUtteranceSeq,omitempty"`
	ModeHint           string               `json:"modeHint,omitempty"`
	HUD                HUDState             `json:"hud"`
	Voiceprint         VoiceprintStatus     `json:"voiceprint"`
	AudioGuard         AudioGuardTelemetry  `json:"audioGuard"`
	MicHealth          MicHardwareHealth    `json:"micHealth"`
	ActiveModel        string               `json:"activeModel,omitempty"`
	ActiveMode         string               `json:"activeMode,omitempty"`
	ActiveGateway      string               `json:"activeGateway,omitempty"`
	ShowsDrawings      bool                 `json:"showsDrawings"`
	CircuitBreaker     bool                 `json:"circuitBreaker"`
	CircuitReason      string               `json:"circuitReason,omitempty"`
	HumanYielding      bool                 `json:"humanYielding"`
	TapActive          bool                 `json:"tapActive"`
	ReviewMs           float64              `json:"reviewMs,omitempty"`
	MemoryKept         bool                 `json:"memoryKept"`
	HideWindows        bool                 `json:"hideWindows"`
	MagpieDetected     bool                 `json:"magpieDetected"`
	StandaloneMode     string               `json:"standaloneMode,omitempty"` // "mcp_zero_config" | "builtin_plugin" | "custom_api" | "external_magpie"
	PluginProviders    PluginGatewaySummary `json:"pluginProviders"`
	LocalNeuralASR     LocalNeuralASRStatus `json:"localNeuralAsr"`
	Settings           Settings             `json:"settings"`
	Displays           []Display            `json:"displays"`
	Grants             []string             `json:"grants"`
	Steps              []StepLog            `json:"steps,omitempty"`
	TypedHistory       []string             `json:"typedHistory,omitempty"`
	UpdatedAt          string               `json:"updatedAt"`
}

// StartRequest specifies parameters for starting or continuing a Skydive task.
type StartRequest struct {
	Prompt          string
	Model           string
	TranscribeModel string
	BaseURL         string
	APIKey          string
	Account         string
	Mode            string // "auto" | "direct" | "live" | "webrtc"
	Speed           Speed
	Display         *uint32
	Voice           *bool
	Muted           bool
	Instructions    string
	Folder          string
	HideWindows     *bool
	NewSession      bool
}

// Manager coordinates the in-process Skydive Engine, Host, Direct/WebRTC links, memory, and diagnostics.
type Manager struct {
	settingsFn  func() Settings
	privacy     *PrivacyHook
	pluginGW    PluginGateway
	memoryDir   string
	book        memory.Book
	record      record.Log
	voiceprints *VoiceprintStore
	audioGuard  *AudioGuard

	mu               sync.Mutex
	eng              *Engine
	host             Host
	seq              int64
	sessionID        string
	state            string
	reason           string
	errText          string
	label            string
	prompt           string
	lastHeard        string
	voice            bool
	muted            bool
	micLevel         float64
	activeModel      string
	activeTransModel string
	activeMode       string
	activeGW         string
	activeAPIKey     string
	activeAccount    string
	activeHideWin    bool
	hideWinAtomic    atomic.Bool
	subloopAtomic    atomic.Bool
	shows            bool
	reviewMs         float64
	steps            []StepLog
	updatedAt        time.Time
	waiters          map[chan struct{}]struct{}

	pendingBinder offerBinder

	directMu       sync.Mutex
	circuitBreaker bool
	circuitReason  string
	circuitAt      time.Time
	directInkShown bool
	tapActive      bool
	tapIdleTimer   *time.Timer
	directTaken    [2]hand
	directPressed  bool
	directKeyed    time.Time
	directLastEsc  time.Time

	directVoice           bool
	directVoicePersistent bool
	directMuted           bool
	directVoiceTimer      *time.Timer
	directVAD             *utteranceVAD
	directSherpa          *sherpaStreamSession
	livePartial           string
	directUtteranceSeq    int64
	directUtterances      []DirectUtterance
	lastReflexAction      string
	lastReflexMs          int64
	recentMicPeak         float64
	lastMicFrameAt        time.Time
	lastSpeechActivityAt  time.Time
	lastSpokenText        string
	lastSpokenAt          time.Time
	lastAssistantAt       time.Time
	reflexCache           reflexScreenCache

	warmScreenActive  bool
	warmScreenDisplay uint32
	warmScreenFrame   Frame
	warmScreenThumbs  int
	warmScreenGen     uint64
	warmScreenTimer   *time.Timer

	magpieMu        sync.Mutex
	magpieCachedURL string
	magpieCachedOK  bool
	magpieOKAtomic  atomic.Bool
	magpieCheckedAt time.Time
	magpieProbing   bool

	micHealthMu     sync.Mutex
	micHealthCached MicHardwareHealth
	micHealthAt     time.Time

	transcribeMu sync.Mutex
	cachedVT     *voiceTranscriber
	cachedVTKey  string

	hudVisible       bool
	hudDismissed     bool
	hudCompact       bool
	hudSpeaking      bool
	hudReply         string
	hudCustomStatus  string
	hudUpdatedAt       time.Time
	hudLastLevelPush   time.Time
	lastMCPListenAt    time.Time
	mcpHybridReflex    bool
	recentLocalActions []LocalReflexRecord

	semanticMu            sync.Mutex
	semanticWG            sync.WaitGroup
	semanticCancel        context.CancelFunc
	semanticActive        atomic.Bool
	semanticEndpointReady atomic.Bool
	semanticCache         semanticDiscoveryCache
	lastOpenedApp         string
	lastOpenedAt          time.Time
	lastGhostwriteText    string
}

// NewManager creates a Skydive Manager storing 30-day task memory under artifactDir/skydive-memory.
func NewManager(artifactDir string, settingsFn func() Settings, privacy *PrivacyHook) *Manager {
	memDir := ""
	if strings.TrimSpace(artifactDir) != "" {
		memDir = filepath.Join(artifactDir, "skydive-memory")
	}
	vpStore := NewVoiceprintStore(strings.TrimSpace(artifactDir))
	m := &Manager{
		settingsFn:  settingsFn,
		privacy:     privacy,
		memoryDir:   memDir,
		book:        memory.Book{Dir: memDir},
		voiceprints: vpStore,
		state:       Idle,
		updatedAt:   time.Now(),
		waiters:     make(map[chan struct{}]struct{}),
	}
	m.audioGuard = NewAudioGuard(vpStore, func() AudioGuardConfig {
		cfg := m.currentSettings()
		return AudioGuardConfig{
			VoiceLock:        cfg.VoiceLock,
			VoiceThreshold:   cfg.VoiceThreshold,
			SystemAudioGuard: cfg.SystemAudioGuard,
		}
	}, func(reason string) {
		m.record.Add("audio guard: %s", reason)
		m.mu.Lock()
		m.notifyLocked()
		m.mu.Unlock()
	})
	if m.currentSettings().HUD {
		m.InitDesktopHUD()
	}
	if flag.Lookup("test.v") == nil {
		go func() {
			cfg := m.currentSettings()
			_ = m.cachedMagpieDetected(context.Background(), cfg.BaseURL, cfg.APIKey)
		}()
	}
	return m
}

// SetPluginGateway attaches LocalMCP's built-in standalone Magpie provider plugin gateway so Skydive
// can use vision & speech-transcription plugins directly even when external Magpie is not installed.
func (m *Manager) SetPluginGateway(gw PluginGateway) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.pluginGW = gw
	m.mu.Unlock()
}

func (m *Manager) pluginGateway() PluginGateway {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	gw := m.pluginGW
	m.mu.Unlock()
	return gw
}

func (m *Manager) hasPluginVisionModels() bool {
	gw := m.pluginGateway()
	if gw == nil {
		return false
	}
	return gw.Summary().VisionModels > 0
}

// IsActive reports whether a Skydive session is currently active (not idle and not ended).
func (m *Manager) IsActive() bool {
	if m == nil {
		return false
	}
	if m.mu.TryLock() {
		live := m.state != "" && m.state != Idle && m.state != Ended
		m.subloopAtomic.Store(live)
		m.mu.Unlock()
		return live
	}
	return m.subloopAtomic.Load()
}

// SetActiveHideWindows updates the active session's window-hiding policy immediately.
func (m *Manager) SetActiveHideWindows(hide bool) {
	if m == nil {
		return
	}
	m.hideWinAtomic.Store(hide)
	m.mu.Lock()
	m.activeHideWin = hide
	m.notifyLocked()
	m.mu.Unlock()
}

// EffectiveHideWindows returns Skydive's dedicated window-hiding setting (default false / visible)
// while a Skydive session is active, or globalFallback when Skydive is idle.
// Uses non-blocking TryLock + atomic fallback so shell/command tools can never block on Manager.mu.
func (m *Manager) EffectiveHideWindows(globalFallback bool) bool {
	if m == nil {
		return globalFallback
	}
	if m.mu.TryLock() {
		live := m.state != "" && m.state != Idle && m.state != Ended
		hw := m.activeHideWin
		m.subloopAtomic.Store(live)
		m.hideWinAtomic.Store(hw)
		m.mu.Unlock()
		if live {
			return hw
		}
		return globalFallback
	}
	if m.subloopAtomic.Load() {
		return m.hideWinAtomic.Load()
	}
	return globalFallback
}

// Close stops any active Skydive session and releases held keys/buttons/hooks.
func (m *Manager) Close() {
	m.CancelActiveSemanticTask()
	m.semanticWG.Wait()
	m.StopHumanTap()
	m.StopWarmScreen()
	m.stopDirectVoiceAndHush()
	hostCloseHUD()
	closeOfflineLocalASR()
	closeHostTTS()
	m.mu.Lock()
	eng := m.eng
	host := m.host
	m.directInkShown = false
	m.mu.Unlock()
	if host != nil {
		host.ClearDrawings()
		host.LetGo()
	}
	if eng != nil {
		eng.Do(Order{Do: "end", Reason: "shutdown"})
	}
}

func (m *Manager) ensureEngineLocked() *Engine {
	if m.eng != nil {
		return m.eng
	}
	eng := &Engine{
		AudioGuard:  m.audioGuard,
		OnUserInput: m.onDirectUserInput,
		OnSpeech:    m.onEngineSpeechState,
	}
	host := NewHost(eng)
	eng.Host = host
	eng.Tell = m.onEngineNote
	eng.NewLink = m.newSessionLink
	m.eng = eng
	m.host = host
	return eng
}

func (m *Manager) notifyLocked() {
	m.seq++
	m.updatedAt = time.Now()
	for ch := range m.waiters {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (m *Manager) currentSettings() Settings {
	if m.settingsFn != nil {
		s := m.settingsFn()
		s.HasAPIKey = strings.TrimSpace(s.APIKey) != ""
		if s.Speed == "" {
			s.Speed = Balanced
		}
		if s.Mode == "" {
			s.Mode = "auto"
		}
		s.VoiceThreshold = NormalizeVoiceThreshold(s.VoiceThreshold)
		return s
	}
	return Settings{
		BaseURL:          DefaultMagpieGateway,
		Mode:             "auto",
		Speed:            Balanced,
		VoiceThreshold:   DefaultVoiceThreshold,
		SystemAudioGuard: true,
		Remember:         true,
		HUD:              true,
	}
}

const (
	warmScreenIdleTimeout = 30 * time.Second
	magpieProbeCacheTTL   = 15 * time.Second
	micHealthCacheTTL     = 5 * time.Second
)

func (m *Manager) cachedMicHealth(force bool) MicHardwareHealth {
	if m == nil {
		return inspectHostMicHealth()
	}
	now := time.Now()
	m.micHealthMu.Lock()
	if !force && !m.micHealthAt.IsZero() && now.Sub(m.micHealthAt) < micHealthCacheTTL {
		cached := m.micHealthCached
		m.micHealthMu.Unlock()
		return cached
	}
	m.micHealthMu.Unlock()

	fresh := inspectHostMicHealth()
	m.micHealthMu.Lock()
	m.micHealthCached = fresh
	m.micHealthAt = time.Now()
	m.micHealthMu.Unlock()
	return fresh
}

var fastMagpieProbeClient = &http.Client{
	Timeout: 2500 * time.Millisecond,
	Transport: &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout: 150 * time.Millisecond,
		}).DialContext,
		ResponseHeaderTimeout: 2000 * time.Millisecond,
		DisableKeepAlives:     true,
	},
}

func (m *Manager) cachedMagpieDetected(_ context.Context, baseURL, apiKey string) bool {
	if m == nil {
		return false
	}
	v1 := normalizeV1BaseURL(cmp.Or(strings.TrimSpace(baseURL), DefaultMagpieGateway))
	now := time.Now()

	m.magpieMu.Lock()
	hadValue := m.magpieCachedURL == v1 && !m.magpieCheckedAt.IsZero()
	if hadValue && now.Sub(m.magpieCheckedAt) < magpieProbeCacheTTL {
		ok := m.magpieCachedOK
		m.magpieMu.Unlock()
		return ok
	}
	prevOK := false
	if hadValue {
		prevOK = m.magpieCachedOK
	}
	var doneCh chan bool
	if !m.magpieProbing {
		m.magpieProbing = true
		ch := make(chan bool, 1)
		doneCh = ch
		key := strings.TrimSpace(apiKey)
		if key == "" && strings.Contains(v1, "127.0.0.1:3425") {
			key = "magpie"
		}
		go func() {
			pctx, cancel := context.WithTimeout(context.Background(), 2200*time.Millisecond)
			defer cancel()
			reachable := false
			if req, err := http.NewRequestWithContext(pctx, http.MethodGet, v1+"/models", nil); err == nil {
				if key != "" {
					req.Header.Set("Authorization", "Bearer "+key)
				}
				if resp, rerr := fastMagpieProbeClient.Do(req); rerr == nil {
					_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
					_ = resp.Body.Close()
					reachable = resp.StatusCode >= 200 && resp.StatusCode < 300
				}
			}
			m.magpieMu.Lock()
			m.magpieCachedURL = v1
			m.magpieCachedOK = reachable
			m.magpieOKAtomic.Store(reachable)
			m.magpieCheckedAt = time.Now()
			m.magpieProbing = false
			m.magpieMu.Unlock()
			ch <- reachable
		}()
	}
	m.magpieMu.Unlock()

	if hadValue || doneCh == nil {
		return prevOK
	}
	// On the very first check for a URL, wait up to 45ms so an active local gateway (e.g. 127.0.0.1)
	// resolves synchronously in ~2ms while a closed Windows loopback port doesn't stall Status() for 500-800ms.
	select {
	case ok := <-doneCh:
		return ok
	case <-time.After(45 * time.Millisecond):
		return false
	}
}

func (m *Manager) ensureWarmScreenDirectLocked(host Host, sh shot, thumbs []Thumb) error {
	if host == nil {
		return errors.New("skydive host unavailable")
	}
	needStart := !m.warmScreenActive ||
		m.warmScreenDisplay != sh.ID ||
		m.warmScreenFrame != sh.frame ||
		m.warmScreenThumbs != len(thumbs)
	if needStart {
		if err := host.StartScreen(sh.Display, sh.frame, thumbs, 25, 0, nil); err != nil {
			m.warmScreenActive = false
			return err
		}
		m.warmScreenActive = true
		m.warmScreenDisplay = sh.ID
		m.warmScreenFrame = sh.frame
		m.warmScreenThumbs = len(thumbs)
	}
	m.warmScreenGen++
	gen := m.warmScreenGen
	if m.warmScreenTimer != nil {
		m.warmScreenTimer.Stop()
	}
	m.warmScreenTimer = time.AfterFunc(warmScreenIdleTimeout, func() {
		m.expireWarmScreen(gen)
	})
	return nil
}

func (m *Manager) expireWarmScreen(gen uint64) {
	if m == nil {
		return
	}
	m.directMu.Lock()
	defer m.directMu.Unlock()
	if !m.warmScreenActive || m.warmScreenGen != gen {
		return
	}
	// Keep warm desktop capture alive while direct voice listening is active so spoken turns reuse
	// warm frames in <20ms instead of paying a ~700ms cold StartScreen stall mid-conversation.
	m.mu.Lock()
	voiceLive := m.directVoice && !m.directMuted
	m.mu.Unlock()
	if voiceLive {
		m.warmScreenTimer = time.AfterFunc(warmScreenIdleTimeout, func() {
			m.expireWarmScreen(gen)
		})
		return
	}
	m.warmScreenActive = false
	m.warmScreenTimer = nil
	if !m.IsSubloopActive() {
		m.mu.Lock()
		host := m.host
		m.mu.Unlock()
		if host != nil {
			host.StopScreen()
		}
	}
}

// StopWarmScreen stops the idle-expiring warm screen tap used by direct MCP frame captures.
func (m *Manager) StopWarmScreen() {
	if m == nil {
		return
	}
	m.directMu.Lock()
	wasWarm := m.warmScreenActive
	m.warmScreenActive = false
	m.warmScreenGen++
	if m.warmScreenTimer != nil {
		m.warmScreenTimer.Stop()
		m.warmScreenTimer = nil
	}
	m.directMu.Unlock()

	if wasWarm && !m.IsSubloopActive() {
		m.mu.Lock()
		host := m.host
		m.mu.Unlock()
		if host != nil {
			host.StopScreen()
		}
	}
}

// DiscoverModels returns all available vision+tool models and speech-transcription models across BOTH:
//  1. LocalMCP's built-in standalone Magpie provider plugin host (works without Magpie installed!), and
//  2. Any reachable OpenAI-compatible HTTP gateway at baseURL (such as custom API, Basalt, or external Magpie).
func (m *Manager) DiscoverModels(ctx context.Context, baseURL, apiKey string) (gatewayReachable bool, pluginReady bool, visionModels []ModelOption, transcribeModels []ModelOption, err error) {
	seenVision := map[string]bool{}
	seenASR := map[string]bool{}

	if asrSt := GetLocalNeuralASRStatus(); asrSt.RuntimeReady && (asrSt.StreamingInstalled || asrSt.SenseVoiceInstalled) {
		id := "sherpa-onnx/dual-streaming-sensevoice"
		lbl := "[内置开源极速流式 · 毫秒级] Sherpa-ONNX (Zipformer 实时字幕 + SenseVoiceSmall INT8)"
		switch asrSt.ActiveMode {
		case "streaming_zipformer":
			id = "sherpa-onnx/streaming-zipformer-zh-en"
			lbl = "[内置开源极速流式 · 20ms] Sherpa-ONNX Streaming Zipformer Zh-En"
		case "sensevoice_int8":
			id = "sherpa-onnx/sense-voice-small-int8"
			lbl = "[内置开源极速引擎] Sherpa-ONNX SenseVoiceSmall INT8 (中英粤日韩+标点/ITN)"
		}
		seenASR[id] = true
		transcribeModels = append(transcribeModels, ModelOption{
			ID:       id,
			Label:    lbl,
			Provider: "sherpa-onnx",
			Source:   "builtin-sherpa",
			Kind:     "transcription",
			Mode:     "direct",
			Free:     true,
		})
	}

	if gw := m.pluginGateway(); gw != nil {
		if pModels, _ := gw.Models(ctx, false); len(pModels) > 0 {
			for _, pm := range pModels {
				switch pm.Kind {
				case "transcription":
					if !seenASR[pm.ID] {
						seenASR[pm.ID] = true
						pluginReady = true
						transcribeModels = append(transcribeModels, ModelOption{
							ID:       pm.ID,
							Label:    fmt.Sprintf("[内置插件 · %s] %s", cmp.Or(pm.ProviderName, pm.Provider), pm.Label),
							Provider: pm.Provider,
							Source:   "builtin-plugin",
							Kind:     "transcription",
							Mode:     "direct",
						})
					}
				case "chat":
					vis := pm.Vision || looksLikeVisionModel(pm.ID)
					if vis && pm.Tools && !seenVision[pm.ID] {
						seenVision[pm.ID] = true
						pluginReady = true
						visionModels = append(visionModels, ModelOption{
							ID:       pm.ID,
							Label:    fmt.Sprintf("[内置插件 · %s] %s", cmp.Or(pm.ProviderName, pm.Provider), pm.Label),
							Provider: pm.Provider,
							Source:   "builtin-plugin",
							Kind:     "chat",
							Mode:     "direct",
							Vision:   true,
							Tools:    true,
							Free:     pm.Free,
						})
					}
				}
			}
		}
	}

	gwOK, gwModels, gwErr := ProbeLocalMagpie(ctx, baseURL, apiKey)
	gatewayReachable = gwOK
	for _, gm := range gwModels {
		if seenVision[gm.ID] {
			continue
		}
		seenVision[gm.ID] = true
		gm.Source = "gateway"
		gm.Kind = "chat"
		visionModels = append(visionModels, gm)
	}
	if gwOK {
		// Also probe `/models?kind=transcription` on HTTP gateway for ASR options
		v1 := normalizeV1BaseURL(cmp.Or(strings.TrimSpace(baseURL), DefaultMagpieGateway))
		pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		if req, rerr := http.NewRequestWithContext(pctx, http.MethodGet, v1+"/models?kind=transcription", nil); rerr == nil {
			key := strings.TrimSpace(apiKey)
			if key == "" && strings.Contains(v1, "127.0.0.1:3425") {
				key = "magpie"
			}
			if key != "" {
				req.Header.Set("Authorization", "Bearer "+key)
			}
			if resp, derr := http.DefaultClient.Do(req); derr == nil {
				raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
				_ = resp.Body.Close()
				var parsed struct {
					Data []struct {
						ID      string `json:"id"`
						OwnedBy string `json:"owned_by"`
						Kind    string `json:"kind"`
					} `json:"data"`
				}
				if json.Unmarshal(raw, &parsed) == nil {
					for _, item := range parsed.Data {
						id := strings.TrimSpace(item.ID)
						if id == "" || seenASR[id] {
							continue
						}
						low := strings.ToLower(id)
						if item.Kind == "transcription" || strings.Contains(low, "transcri") || strings.Contains(low, "whisper") || strings.Contains(low, "asr") {
							seenASR[id] = true
							transcribeModels = append(transcribeModels, ModelOption{
								ID:       id,
								Label:    "[HTTP 网关] " + id,
								Provider: item.OwnedBy,
								Source:   "gateway",
								Kind:     "transcription",
								Mode:     "direct",
							})
						}
					}
				}
			}
		}
		cancel()
	}

	if !pluginReady && !gatewayReachable {
		err = gwErr
	}
	return gatewayReachable, pluginReady, visionModels, transcribeModels, err
}

// ProbeLocalMagpie checks whether a Magpie or OpenAI-compatible gateway is reachable at baseURL.
func ProbeLocalMagpie(ctx context.Context, baseURL, apiKey string) (reachable bool, models []ModelOption, err error) {
	v1 := normalizeV1BaseURL(cmp.Or(strings.TrimSpace(baseURL), DefaultMagpieGateway))
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(cctx, http.MethodGet, v1+"/models", nil)
	if err != nil {
		return false, nil, err
	}
	key := strings.TrimSpace(apiKey)
	if key == "" && strings.Contains(v1, "127.0.0.1:3425") {
		key = "magpie"
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false, nil, fmt.Errorf("HTTP %d from %s/models", resp.StatusCode, v1)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return true, nil, err
	}
	var parsed struct {
		Data []struct {
			ID              string   `json:"id"`
			DisplayName     string   `json:"display_name"`
			MagpieLabel     string   `json:"magpie_label"`
			OwnedBy         string   `json:"owned_by"`
			Free            bool     `json:"free"`
			ToolCall        *bool    `json:"tool_call"`
			NativeEndpoints []string `json:"native_endpoints"`
			Modalities      struct {
				Input []string `json:"input"`
			} `json:"modalities"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &parsed) != nil {
		return true, nil, nil
	}

	out := make([]ModelOption, 0, len(parsed.Data)+2)
	for _, item := range parsed.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			continue
		}
		hasImage := slices.Contains(item.Modalities.Input, "image")
		hasTools := item.ToolCall == nil || *item.ToolCall
		if !hasImage && len(item.Modalities.Input) == 0 {
			hasImage = looksLikeVisionModel(id)
		}
		if !hasImage || !hasTools {
			continue
		}
		mode := "direct"
		if strings.HasPrefix(id, "sd-") {
			mode = "webrtc"
		} else if IsLiveRealtimeModel(id) {
			mode = "live"
		} else if len(item.NativeEndpoints) > 0 && !slices.Contains(item.NativeEndpoints, "/v1/chat/completions") {
			// Skip /v1/responses-only entries (such as xingchiapi/stream-guard) that 404 or hang on /v1/chat/completions.
			continue
		}
		label := cmp.Or(strings.TrimSpace(item.MagpieLabel), strings.TrimSpace(item.DisplayName), id)
		out = append(out, ModelOption{
			ID:       id,
			Label:    label,
			Provider: item.OwnedBy,
			Mode:     mode,
			Vision:   true,
			Tools:    hasTools,
			Free:     item.Free,
		})
	}
	if WebRTCSupported {
		out = append(out,
			ModelOption{ID: ModelDefault, Label: "ChatGPT Skydive (sd-fast · WebRTC /realtime/sd)", Provider: "chatgpt", Mode: "webrtc", Vision: true, Tools: true},
			ModelOption{ID: ModelFastest, Label: "ChatGPT Skydive Fastest (sd-ultrafast · WebRTC /realtime/sd)", Provider: "chatgpt", Mode: "webrtc", Vision: true, Tools: true},
		)
	}
	return true, out, nil
}

func looksLikeVisionModel(id string) bool {
	low := strings.ToLower(strings.TrimSpace(id))
	if idx := strings.LastIndexByte(low, '/'); idx >= 0 && idx+1 < len(low) {
		low = low[idx+1:]
	}
	// Exclude text-only / reasoning-only / audio-only model families unless explicitly marked VL/vision/omni.
	if !strings.Contains(low, "vl") && !strings.Contains(low, "vision") && !strings.Contains(low, "omni") {
		for _, nonVis := range []string{"deepseek", "coder", "embed", "rerank", "whisper", "transcribe", "tts", "bge-"} {
			if strings.Contains(low, nonVis) {
				return false
			}
		}
	}
	for _, kw := range []string{"vl", "vision", "omni", "gemini", "gpt-4o", "gpt-4.1", "gpt-5", "gpt-6", "claude-3", "claude-4", "claude-sonnet", "claude-opus", "kimi-k2.5", "kimi-k3", "glm-4v", "glm-4.6v", "glm-5", "pixtral", "step-1v", "step-2v", "qwen3-vl", "qwen4-vl", "qwen2.5-vl"} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func visionModelPriority(id string) int {
	low := strings.ToLower(strings.TrimSpace(id))
	score := 1
	switch {
	case strings.Contains(low, "glm-5.3-flash") || strings.Contains(low, "gemini") || strings.Contains(low, "claude-sonnet"):
		score = 3
	case strings.Contains(low, "gpt-5") || strings.Contains(low, "gpt-4o") || strings.Contains(low, "vl") || strings.Contains(low, "omni") || strings.Contains(low, "flash"):
		score = 2
	}
	if strings.HasPrefix(low, "auto/") || strings.HasPrefix(low, "workbuddy/") {
		score++
	}
	return score
}

type offerBinder interface {
	BindOffer(offerBody string) (statusCode int, answerBody string)
}

func resolveEffectiveMode(mode, model string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "live", "realtime", "gemini-live", "openai-realtime":
		return "live"
	case "webrtc":
		return "webrtc"
	case "direct":
		return "direct"
	default:
		if IsLiveRealtimeModel(model) {
			return "live"
		}
		if !turn.ByStills(model) && WebRTCSupported {
			return "webrtc"
		}
		return "direct"
	}
}

func gatewayOrigin(baseURL string) string {
	u := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if u == "" {
		return DefaultMagpieGateway
	}
	u = strings.TrimSuffix(u, "/v1")
	u = strings.TrimSuffix(u, "/realtime/sd")
	return u
}

func (m *Manager) newSessionLink(on LinkEvents) (Link, error) {
	m.mu.Lock()
	mode := m.activeMode
	model := m.activeModel
	transModel := m.activeTransModel
	gw := m.activeGW
	sessKey := m.activeAPIKey
	sessAcc := m.activeAccount
	eng := m.eng
	m.mu.Unlock()

	cfg := m.currentSettings()
	apiKey := cmp.Or(strings.TrimSpace(sessKey), cfg.APIKey)
	account := cmp.Or(strings.TrimSpace(sessAcc), cfg.Account)
	if mode == "webrtc" {
		m.mu.Lock()
		m.pendingBinder = nil
		m.mu.Unlock()
		return NewWebRTCLink(on)
	}
	if mode == "live" {
		silent := !cfg.VoiceSpeak
		var playFn func(pcm []byte, sr, ch int) error
		if !silent {
			playFn = func(pcm []byte, sr, ch int) error {
				if eng == nil {
					return nil
				}
				return eng.PlayStreamPCM(pcm, sr, ch)
			}
		}
		ll, sid := NewLiveLink(LiveLinkOptions{
			BaseURL:      gw,
			APIKey:       apiKey,
			Account:      account,
			Model:        model,
			SilentVoice:  silent,
			Instructions: cfg.Instructions,
			Platform:     PlatformName(),
			Privacy:      m.privacy,
			AudioGuard:   m.audioGuard,
			PlayAudio:    playFn,
			FlushAudio: func() {
				if eng != nil {
					eng.FlushStreamPCM()
				}
			},
			OnHeard:      m.onHeardTranscript,
			OnReplyDelta: m.onLiveReplyDelta,
			OnStep:       m.onDriverStep,
		}, on)
		m.mu.Lock()
		m.pendingBinder = ll.(*liveLink)
		m.sessionID = sid
		m.mu.Unlock()
		return ll, nil
	}

	var past *memory.Tasks
	if cfg.Remember {
		past = m.book.Tasks(gw, model)
	}
	dl, sid := NewDirectLink(DirectLinkOptions{
		BaseURL:         gw,
		APIKey:          apiKey,
		Account:         account,
		Model:           model,
		TranscribeModel: cmp.Or(strings.TrimSpace(transModel), strings.TrimSpace(cfg.TranscribeModel)),
		Platform:        PlatformName(),
		Memory:          past,
		Keeps:           func() bool { return m.currentSettings().Remember },
		Privacy:         m.privacy,
		PluginGateway:   m.pluginGateway(),
		AudioGuard:      m.audioGuard,
		OnStep:          m.onDriverStep,
		OnPartialHeard:  m.onDirectLivePartial,
		OnHeard:         m.onHeardTranscript,
	}, on)
	m.mu.Lock()
	m.pendingBinder = dl.(*directLink)
	m.sessionID = sid
	m.mu.Unlock()
	return dl, nil
}

func (m *Manager) onLiveReplyDelta(fullText string, done bool) {
	txt := strings.TrimSpace(fullText)
	if txt == "" {
		return
	}
	now := time.Now()
	m.mu.Lock()
	m.hudReply = txt
	m.hudCompact = false
	m.hudDismissed = false
	m.hudVisible = true
	shouldSync := done || now.Sub(m.hudUpdatedAt) >= 75*time.Millisecond
	if shouldSync {
		m.hudUpdatedAt = now
	}
	m.notifyLocked()
	m.mu.Unlock()
	if shouldSync {
		m.syncHUD(false)
	}
}

func (m *Manager) onHeardTranscript(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	m.record.Add("voice transcript received (%d bytes)", len(text))
	m.mu.Lock()
	m.livePartial = ""
	m.lastHeard = text
	m.prompt = text
	m.errText = ""
	m.notifyLocked()
	m.mu.Unlock()
	m.syncHUD(false)
	if m.currentSettings().Remember {
		_ = memory.AddTypedIn(m.memoryDir, text, time.Now())
	}
}

func (m *Manager) onDriverStep(st driver.Step) {
	errStr := ""
	if st.Err != nil {
		errStr = st.Err.Error()
	}
	entry := StepLog{
		Step:    st.N,
		LookMs:  st.Look.Milliseconds(),
		ThinkMs: st.Think.Milliseconds(),
		ActMs:   st.Act.Milliseconds(),
		Did:     slices.Clone(st.Did),
		Say:     st.Say,
		Error:   errStr,
		At:      time.Now().Format(time.RFC3339),
	}
	m.record.Add("step %d: look %d ms, think %d ms, act %d ms, actions %d", st.N, entry.LookMs, entry.ThinkMs, entry.ActMs, len(st.Did))
	m.mu.Lock()
	if say := strings.TrimSpace(st.Say); say != "" {
		m.hudReply = say
		m.hudCompact = false
		m.hudDismissed = false
		m.hudVisible = true
	}
	m.steps = append(m.steps, entry)
	if len(m.steps) > 120 {
		m.steps = slices.Clone(m.steps[len(m.steps)-120:])
	}
	m.notifyLocked()
	m.mu.Unlock()
	m.syncHUD(false)
}

func (m *Manager) onEngineNote(n Note) {
	switch n.Note {
	case "fact":
		m.record.Add("%s", n.Body)
		return
	case "offer":
		go m.handleSessionOffer(n.Body)
		return
	case "loud":
		m.mu.Lock()
		m.micLevel = n.Level
		m.notifyLocked()
		m.mu.Unlock()
		m.syncHUD(true)
		return
	case "state":
		m.mu.Lock()
		m.state = n.State
		m.subloopAtomic.Store(n.State != "" && n.State != Idle && n.State != Ended)
		m.reason = n.Reason
		m.voice = n.Voice
		m.muted = n.Muted
		if n.State == Ended || n.State == Idle {
			m.hudSpeaking = false
		}
		if (!n.Voice || n.Muted || n.State == Ended || n.State == Idle) && (!m.directVoice || m.directMuted) {
			m.micLevel = 0
		}
		if n.Error != "" {
			m.errText = n.Error
		} else if n.State == Ready || n.State == Working || n.State == Connecting {
			m.errText = ""
		}
		m.label = n.Label
		m.shows = n.Shows
		if n.State != Reviewing {
			m.reviewMs = 0
		}
		m.notifyLocked()
		m.mu.Unlock()
		m.syncHUD(false)
		m.record.Add("state -> %s%s", record.Word(n.State), record.Because(n.Reason, n.Error))
	case "review":
		m.mu.Lock()
		m.reviewMs = n.MS
		m.notifyLocked()
		m.mu.Unlock()
		m.syncHUD(false)
		m.record.Add("review requested for %.0f ms", n.MS)
	case "error":
		m.mu.Lock()
		m.errText = cmp.Or(n.Error, n.Reason)
		if m.errText != "" {
			m.hudReply = "错误：" + m.errText
		}
		m.notifyLocked()
		m.mu.Unlock()
		m.syncHUD(false)
		m.record.Add("error%s", record.Because(n.Reason, n.Error))
	}
}

func (m *Manager) handleSessionOffer(offerBody string) {
	m.mu.Lock()
	binder := m.pendingBinder
	eng := m.eng
	gw := m.activeGW
	m.mu.Unlock()
	if eng == nil {
		return
	}
	if binder != nil {
		code, ans := binder.BindOffer(offerBody)
		eng.Do(Order{Do: "answer", Status: code, Body: ans})
		return
	}

	// WebRTC /realtime/sd signaling against Magpie or configured gateway
	cfg := m.currentSettings()
	sigURL := gatewayOrigin(gw) + SignalPath
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sigURL, strings.NewReader(offerBody))
	if err != nil {
		eng.Do(Order{Do: "answer", Status: http.StatusBadRequest, Body: fmt.Sprintf(`{"error":{"message":%q}}`, err.Error())})
		return
	}
	req.Header.Set("Content-Type", "application/json")
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" && strings.Contains(sigURL, "127.0.0.1:3425") {
		apiKey = "magpie"
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	if acc := strings.TrimSpace(cfg.Account); acc != "" {
		req.Header.Set("X-Magpie-Account", acc)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		eng.Do(Order{Do: "answer", Status: http.StatusBadGateway, Body: fmt.Sprintf(`{"error":{"message":%q}}`, err.Error())})
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	var ans Answer
	if json.Unmarshal(body, &ans) == nil && ans.Session.ID != "" {
		m.mu.Lock()
		m.sessionID = ans.Session.ID
		m.notifyLocked()
		m.mu.Unlock()
	}
	eng.Do(Order{Do: "answer", Status: resp.StatusCode, Body: string(body)})
}

// Start launches a new Skydive session (or sends prompt to an active compatible session unless NewSession is true).
func (m *Manager) Start(ctx context.Context, req StartRequest) (Snapshot, error) {
	if err := m.CheckDirectGuard(0, false); err != nil {
		return m.Status(ctx), err
	}
	m.StopWarmScreen()
	m.stopDirectVoiceAndHush()
	cfg := m.currentSettings()
	baseURL := cmp.Or(strings.TrimSpace(req.BaseURL), strings.TrimSpace(cfg.BaseURL), DefaultMagpieGateway)
	apiKey := cmp.Or(strings.TrimSpace(req.APIKey), cfg.APIKey)
	model := cmp.Or(strings.TrimSpace(req.Model), strings.TrimSpace(cfg.Model))
	reqMode := cmp.Or(strings.TrimSpace(req.Mode), strings.TrimSpace(cfg.Mode), "auto")
	speed := cmp.Or(req.Speed, cfg.Speed, Balanced)
	display := cfg.Display
	if req.Display != nil {
		display = *req.Display
	}
	hideWin := cfg.HideWindows
	if req.HideWindows != nil {
		hideWin = *req.HideWindows
	}
	voice := cfg.Voice
	if req.Voice != nil {
		voice = *req.Voice
	}
	transModel := cmp.Or(strings.TrimSpace(req.TranscribeModel), strings.TrimSpace(cfg.TranscribeModel))

	// Auto-select default model for live / webrtc / direct when model is unspecified:
	// prefers LocalMCP's built-in standalone Magpie provider plugins first (when external gateway isn't explicitly customized),
	// then any reachable HTTP gateway.
	lowReqMode := strings.ToLower(reqMode)
	isReqLive := lowReqMode == "live" || lowReqMode == "realtime" || lowReqMode == "gemini-live" || lowReqMode == "openai-realtime"
	if model == "" && !isReqLive && lowReqMode != "webrtc" {
		_, _, discovered, _, _ := m.DiscoverModels(ctx, baseURL, apiKey)
		bestPrio := 0
		for _, mo := range discovered {
			if mo.Mode == "direct" || mo.Mode == "live" {
				p := visionModelPriority(mo.ID)
				if mo.Source == "builtin-plugin" {
					p += 1 // Prefer standalone in-process plugin models when user hasn't picked an explicit model
				}
				if p > bestPrio {
					bestPrio = p
					model = mo.ID
				}
			}
		}
	}
	if model == "" {
		if isReqLive {
			if DetectLiveFlavor(baseURL, "", apiKey) == LiveFlavorGemini {
				model = "models/gemini-2.5-flash-native-audio-preview-12-2025"
			} else {
				model = "gpt-4o-realtime-preview"
			}
		} else if lowReqMode == "webrtc" && WebRTCSupported {
			model = ModelDefault
		} else {
			return m.Status(ctx), errors.New("no local vision model configured or discovered for autonomous sub-loop (MCP direct desktop/voice works zero-config without this; to use local sub-loop delegation without Magpie, install & sign in to a Magpie provider plugin in /admin -> Plugins, or configure SKYDIVE_BASE_URL + SKYDIVE_MODEL)")
		}
	}

	effMode := resolveEffectiveMode(reqMode, model)
	if effMode == "live" && req.Voice == nil {
		voice = true
	}
	if effMode == "webrtc" && !WebRTCSupported {
		return m.Status(ctx), errors.New("WebRTC /realtime/sd is unsupported on this platform; choose a vision model in direct or live mode")
	}

	m.mu.Lock()
	eng := m.ensureEngineLocked()
	live := m.state != "" && m.state != Idle && m.state != Ended
	sameSession := live && !req.NewSession && m.activeModel == model && m.activeMode == effMode && m.activeGW == baseURL
	m.mu.Unlock()

	if strings.TrimSpace(req.Prompt) != "" && cfg.Remember {
		_ = memory.AddTypedIn(m.memoryDir, req.Prompt, time.Now())
	}

	if live && !sameSession {
		eng.Do(Order{Do: "end", Reason: "restart"})
		// Wait briefly for previous session to transition to Ended
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			m.mu.Lock()
			st := m.state
			m.mu.Unlock()
			if st == Idle || st == Ended {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
	}

	if !sameSession {
		m.mu.Lock()
		m.activeModel = model
		m.activeTransModel = transModel
		m.activeMode = effMode
		m.activeGW = baseURL
		m.activeAPIKey = apiKey
		m.activeAccount = cmp.Or(strings.TrimSpace(req.Account), cfg.Account)
		m.activeHideWin = hideWin
		m.hideWinAtomic.Store(hideWin)
		m.voice = voice
		m.muted = req.Muted
		m.micLevel = 0
		m.lastHeard = ""
		m.errText = ""
		m.reason = ""
		m.label = ""
		m.prompt = strings.TrimSpace(req.Prompt)
		m.hudDismissed = false
		m.hudVisible = true
		m.hudCustomStatus = ""
		m.steps = nil
		m.sessionID = "sd_" + newID()
		m.notifyLocked()
		m.mu.Unlock()
		m.syncHUD(false)

		eng.Do(Order{
			Do: "start",
			Config: &Config{
				Model:        model,
				Speed:        speed,
				Display:      display,
				Voice:        voice,
				Muted:        req.Muted,
				Instructions: cmp.Or(strings.TrimSpace(req.Instructions), cfg.Instructions),
				Folder:       cmp.Or(strings.TrimSpace(req.Folder), cfg.Folder),
				SilentVoice:  !cfg.VoiceSpeak,
				Drawing:      DrawingNames(),
				Speech:       turn.Speech{Known: []string{"zh-CN", "en-US"}},
			},
		})
	} else {
		if req.HideWindows != nil {
			m.hideWinAtomic.Store(hideWin)
			m.mu.Lock()
			m.activeHideWin = hideWin
			m.notifyLocked()
			m.mu.Unlock()
		}
		if req.Voice != nil {
			eng.Do(Order{Do: "voice", On: voice})
			if voice && req.Muted {
				eng.Do(Order{Do: "mute", On: true})
			}
		}
		if strings.TrimSpace(req.Prompt) != "" {
			m.mu.Lock()
			m.prompt = strings.TrimSpace(req.Prompt)
			m.errText = ""
			m.notifyLocked()
			m.mu.Unlock()
		}
	}

	if p := strings.TrimSpace(req.Prompt); p != "" {
		eng.Do(Order{Do: "text", Text: p})
	}
	return m.Status(ctx), nil
}

// Order sends a control command ("text", "pause", "resume", "stop", "end", "approve", "reject", "clear", "speed", "display", "letgo") to the active Engine.
func (m *Manager) Order(ctx context.Context, o Order) Snapshot {
	if o.Do == "stop" || o.Do == "end" {
		m.CancelActiveSemanticTask()
	}
	cleanText := strings.TrimSpace(o.Text)
	m.mu.Lock()
	eng := m.ensureEngineLocked()
	host := m.host
	if o.Do == "clear" {
		m.directInkShown = false
	}
	if o.Do == "text" && cleanText != "" {
		m.prompt = cleanText
	}
	m.mu.Unlock()

	if o.Do == "clear" && host != nil {
		host.ClearDrawings()
	}
	if o.Do == "letgo" && host != nil {
		host.LetGo()
	}
	if o.Do == "text" && cleanText != "" && m.currentSettings().Remember {
		_ = memory.AddTypedIn(m.memoryDir, o.Text, time.Now())
	}
	eng.Do(o)
	return m.Status(ctx)
}

// Wait blocks until Seq > afterSeq (or, when waitTurnDone is true, until the task leaves Connecting/Working/Yielding/Reviewing into Ready/Paused/Ended), bounded by ctx.
func (m *Manager) Wait(ctx context.Context, afterSeq int64, waitTurnDone bool) Snapshot {
	ch := make(chan struct{}, 1)
	m.mu.Lock()
	m.waiters[ch] = struct{}{}
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.waiters, ch)
		m.mu.Unlock()
	}()

	for {
		m.mu.Lock()
		seq := m.seq
		st := m.state
		stepsCount := len(m.steps)
		errTxt := m.errText
		directHeard := (st == "" || st == Idle || st == Ended) && m.directVoice && len(m.directUtterances) > 0
		m.mu.Unlock()

		if !waitTurnDone {
			if seq > afterSeq {
				return m.Status(ctx)
			}
		} else {
			if directHeard && seq > afterSeq {
				return m.Status(ctx)
			}
			if st == Ended || st == Paused || errTxt != "" {
				return m.Status(ctx)
			}
			if st == Ready && (stepsCount > 0 || seq > afterSeq+2) {
				return m.Status(ctx)
			}
		}
		select {
		case <-ctx.Done():
			return m.Status(context.Background())
		case <-ch:
		}
	}
}

// Status returns an up-to-date Snapshot of Skydive's state, displays, grants, and gateway probe.
func (m *Manager) Status(ctx context.Context) Snapshot {
	cfg := m.currentSettings()
	var vpStatus VoiceprintStatus
	if m.voiceprints != nil {
		vpStatus = m.voiceprints.Status()
	}
	var guardTele AudioGuardTelemetry
	if m.audioGuard != nil {
		guardTele = m.audioGuard.Telemetry()
	}
	memKept := m.book.Kept()
	typedHist := memory.TypedIn(m.memoryDir, time.Now())
	magpieOK := m.cachedMagpieDetected(ctx, cfg.BaseURL, cfg.APIKey)
	var plugSummary PluginGatewaySummary
	if pgw := m.pluginGateway(); pgw != nil {
		plugSummary = pgw.Summary()
	}
	rawBaseURL := strings.TrimSpace(cfg.BaseURL)
	isDefaultMagpieURL := rawBaseURL == "" || strings.Contains(rawBaseURL, "127.0.0.1:3425")
	explicitMagpieConfig := strings.Contains(rawBaseURL, "127.0.0.1:3425") || strings.TrimSpace(cfg.Model) != ""
	standaloneMode := "mcp_zero_config"
	switch {
	case plugSummary.SignedInProviders > 0 && (plugSummary.VisionModels > 0 || plugSummary.TranscribeModels > 0):
		standaloneMode = "builtin_plugin"
	case !isDefaultMagpieURL && (magpieOK || cfg.HasAPIKey):
		standaloneMode = "custom_api"
	case magpieOK && explicitMagpieConfig:
		standaloneMode = "external_magpie"
	}

	m.mu.Lock()
	eng := m.ensureEngineLocked()
	host := m.host
	hideWin := cfg.HideWindows
	if m.state != "" && m.state != Idle && m.state != Ended {
		hideWin = m.activeHideWin
	}
	effState := cmp.Or(m.state, Idle)
	effVoice := m.voice
	effMuted := m.muted
	if (m.state == "" || m.state == Idle || m.state == Ended) && m.directVoice {
		effState = Listening
		effVoice = true
		effMuted = m.directMuted
	}
	snap := Snapshot{
		Available:          Available,
		WebRTCSupported:    WebRTCSupported,
		Platform:           PlatformName(),
		Seq:                m.seq,
		SessionID:          m.sessionID,
		State:              effState,
		Reason:             m.reason,
		Error:              m.errText,
		Label:              m.label,
		Prompt:             m.prompt,
		LastHeard:          m.lastHeard,
		LastReflexAction:   m.lastReflexAction,
		LastReflexMs:       m.lastReflexMs,
		Voice:              effVoice,
		Muted:              effMuted,
		MicLevel:           m.micLevel,
		RecentMicPeak:      m.recentMicPeak,
		MicStreamHealthy:   !m.lastMicFrameAt.IsZero() && time.Since(m.lastMicFrameAt) < 5*time.Second,
		McpDirectReady:     Available,
		DirectVoice:        m.directVoice,
		QueuedUtterances:   len(m.directUtterances),
		LatestUtteranceSeq: m.directUtteranceSeq,
		ModeHint:           MCPDirectModeHint,
		HUD:                m.computeHUDStateLocked(cfg),
		Voiceprint:         vpStatus,
		AudioGuard:         guardTele,
		ActiveModel:        m.activeModel,
		ActiveMode:         m.activeMode,
		ActiveGateway:      m.activeGW,
		ShowsDrawings:      m.shows || m.directInkShown,
		CircuitBreaker:     m.circuitBreaker,
		CircuitReason:      m.circuitReason,
		HumanYielding:      m.state == Yielding || m.directHumanYieldingLocked(onBoth, time.Now()),
		TapActive:          m.tapActive,
		ReviewMs:           m.reviewMs,
		MemoryKept:         memKept,
		HideWindows:        hideWin,
		MagpieDetected:     magpieOK,
		StandaloneMode:     standaloneMode,
		PluginProviders:    plugSummary,
		LocalNeuralASR:     GetLocalNeuralASRStatus(),
		Settings:           cfg,
		Steps:              slices.Clone(m.steps),
		TypedHistory:       typedHist,
		UpdatedAt:          m.updatedAt.Format(time.RFC3339),
	}
	_ = eng
	m.mu.Unlock()

	if host != nil {
		snap.Displays = host.Displays()
		snap.Grants = []string{
			grantLabel(host.Permission(ScreenRecording, false)),
			grantLabel(host.Permission(Accessibility, false)),
			grantLabel(host.Permission(Microphone, false)),
		}
	}
	micHealth := m.cachedMicHealth(false)
	snap.MicHealth = micHealth
	snap.McpVoiceReady = micHealth.DeviceCount > 0 && micHealth.PrivacyAllowed
	if len(snap.Grants) >= 3 {
		if micHealth.DeviceCount <= 0 || !micHealth.PrivacyAllowed {
			snap.Grants[2] = "denied"
		} else if micHealth.Supported && micHealth.EndpointMuted {
			snap.Grants[2] = "muted"
		}
	}
	return snap
}

func grantLabel(g Grant) string {
	switch g {
	case Granted:
		return "granted"
	case Denied:
		return "denied"
	default:
		return "not_asked"
	}
}

// Forget clears all persisted Skydive task memory and typed history.
func (m *Manager) Forget() error {
	m.record.Add("memory forgotten by user")
	return m.book.Forget()
}

// VoiceprintStatus returns the current local speaker profile summary.
func (m *Manager) VoiceprintStatus() VoiceprintStatus {
	if m == nil || m.voiceprints == nil {
		return VoiceprintStatus{}
	}
	return m.voiceprints.Status()
}

// UnmuteMicrophone unmutes the host operating system's default capture endpoint when muted.
func (m *Manager) UnmuteMicrophone() (MicHardwareHealth, error) {
	mh, err := unmuteHostMicrophone()
	if m != nil {
		m.micHealthMu.Lock()
		m.micHealthCached = mh
		m.micHealthAt = time.Now()
		m.micHealthMu.Unlock()
	}
	if err != nil {
		if m != nil {
			m.record.Add("mic unmute failed: %v", err)
		}
		return mh, err
	}
	if m != nil {
		m.record.Add("host microphone unmuted (volume=%.0f%%)", mh.EndpointVolume*100)
		m.mu.Lock()
		m.notifyLocked()
		m.mu.Unlock()
	}
	return mh, nil
}

// EnrollVoiceFromWAV enrolls or appends a speaker voiceprint sample from a 16-bit PCM WAV byte slice.
func (m *Manager) EnrollVoiceFromWAV(wav []byte, appendSample bool) (VoiceprintStatus, error) {
	if m == nil || m.voiceprints == nil {
		return VoiceprintStatus{}, errors.New("voiceprint store not initialized")
	}
	st, err := m.voiceprints.EnrollWAV(wav, appendSample)
	if err != nil {
		m.record.Add("voiceprint WAV enroll failed: %v", err)
		return st, err
	}
	m.record.Add("voiceprint enrolled from WAV (samples=%d, voiced=%.2fs)", st.SampleCount, st.TotalVoicedSec)
	m.mu.Lock()
	m.notifyLocked()
	m.mu.Unlock()
	return st, nil
}

// EnrollVoiceFromHostMic captures speech from the host microphone (reusing a live Skydive mic stream if active,
// or opening a standalone 16 kHz capture otherwise) and enrolls or appends the speaker voiceprint.
func (m *Manager) EnrollVoiceFromHostMic(ctx context.Context, duration time.Duration, appendSample bool) (VoiceprintStatus, error) {
	if m == nil || m.voiceprints == nil {
		return VoiceprintStatus{}, errors.New("voiceprint store not initialized")
	}
	if duration < 2*time.Second {
		duration = 4 * time.Second
	}
	if duration > 12*time.Second {
		duration = 12 * time.Second
	}
	pcm16k, err := m.captureOrTapHostMicPCM16K(ctx, duration)
	if err != nil {
		return m.voiceprints.Status(), err
	}
	st, err := m.voiceprints.EnrollPCM16K(pcm16k, appendSample)
	if err != nil {
		m.record.Add("voiceprint host-mic enroll failed: %v", err)
		return st, err
	}
	m.record.Add("voiceprint enrolled from host mic (engine=%s, dim=%d, samples=%d, protos=%d, voiced=%.2fs)",
		st.Engine, st.EmbeddingDim, st.SampleCount, st.PrototypeCount, st.TotalVoicedSec)
	m.mu.Lock()
	m.notifyLocked()
	m.mu.Unlock()
	return st, nil
}

func (m *Manager) captureOrTapHostMicPCM16K(ctx context.Context, duration time.Duration) ([]byte, error) {
	if m.audioGuard != nil {
		if tapped, ok := m.audioGuard.TapLiveMicPCM16K(ctx, duration); ok && len(tapped) > 0 {
			return tapped, nil
		}
	}
	captured, err := captureStandaloneHostMicPCM16K(ctx, duration)
	if err != nil {
		m.record.Add("host mic capture failed: %v", err)
		return nil, err
	}
	return captured, nil
}

func (m *Manager) verifyPCM16KSample(pcm16k []byte) VoiceprintVerifyResult {
	cfg := m.currentSettings()
	res := m.voiceprints.VerifySamplePCM16K(pcm16k, cfg.VoiceThreshold)
	if res.OK && IsLocalNeuralASRReady() {
		if txt, _, _ := sherpaRecognizePCM16K(pcm16k, voiceprintSampleRate); txt != "" {
			res.Transcript = cleanTranscribedText(txt)
		}
	}
	if res.OK {
		m.record.Add("voiceprint self-test (%s, sim=%.3f, rawCos=%.4f, thr=%.2f, passed=%v, voiced=%.2fs, infer=%.1fms, text=%q)",
			res.Engine, res.Similarity, res.RawCosine, res.Threshold, res.Passed, res.VoicedSec, res.InferMs, res.Transcript)
	}
	return res
}

// VerifyVoiceFromWAV runs a live speaker verification self-test on a 16-bit PCM WAV clip without executing desktop commands.
func (m *Manager) VerifyVoiceFromWAV(wav []byte) (VoiceprintVerifyResult, error) {
	if m == nil || m.voiceprints == nil {
		return VoiceprintVerifyResult{}, errors.New("voiceprint store not initialized")
	}
	pcm16k, err := decodeWAVToMono16K(wav)
	if err != nil {
		return VoiceprintVerifyResult{OK: false, Message: err.Error()}, err
	}
	res := m.verifyPCM16KSample(pcm16k)
	if !res.OK {
		return res, errors.New(res.Message)
	}
	return res, nil
}

// VerifyVoiceFromHostMic captures a short phrase from the host microphone and runs speaker verification + ASR preview.
func (m *Manager) VerifyVoiceFromHostMic(ctx context.Context, duration time.Duration) (VoiceprintVerifyResult, error) {
	if m == nil || m.voiceprints == nil {
		return VoiceprintVerifyResult{}, errors.New("voiceprint store not initialized")
	}
	if duration < 1500*time.Millisecond {
		duration = 3 * time.Second
	}
	if duration > 8*time.Second {
		duration = 8 * time.Second
	}
	pcm16k, err := m.captureOrTapHostMicPCM16K(ctx, duration)
	if err != nil {
		return VoiceprintVerifyResult{OK: false, Message: err.Error()}, err
	}
	res := m.verifyPCM16KSample(pcm16k)
	if !res.OK {
		return res, errors.New(res.Message)
	}
	return res, nil
}

// ClearVoiceprint deletes the persisted local speaker voiceprint profile.
func (m *Manager) ClearVoiceprint() error {
	if m == nil || m.voiceprints == nil {
		return nil
	}
	if err := m.voiceprints.Clear(); err != nil {
		return err
	}
	m.record.Add("voiceprint cleared by user")
	m.mu.Lock()
	m.notifyLocked()
	m.mu.Unlock()
	return nil
}

// DiagnosticReport renders a zero-PII diagnostic report matching upstream Skydive's report format.
func (m *Manager) DiagnosticReport(appVersion string) string {
	cfg := m.currentSettings()
	vp := m.VoiceprintStatus()
	var b strings.Builder
	fmt.Fprintf(&b, "LocalMCP Skydive Diagnostic Report\n")
	fmt.Fprintf(&b, "Version: %s (%s/%s)\n", appVersion, runtime.GOOS, runtime.GOARCH)
	fmt.Fprintf(&b, "Platform: %s (WebRTC=%v)\n", PlatformName(), WebRTCSupported)
	fmt.Fprintf(&b, "Mode: %s | Speed: %s | Memory: %v | HideWindows: %v | HUD: %v\n", record.Word(cfg.Mode), record.Word(string(cfg.Speed)), cfg.Remember, cfg.HideWindows, cfg.HUD)
	fmt.Fprintf(&b, "VoiceTranscribe: %v | VoiceLock: %v (enrolled=%v, samples=%d, threshold=%.2f) | SystemAudioGuard: %v\n\n", cfg.VoiceTranscribe, cfg.VoiceLock, vp.Enrolled, vp.SampleCount, cfg.VoiceThreshold, cfg.SystemAudioGuard)
	lines := m.record.Lines()
	if len(lines) == 0 {
		b.WriteString("(no events recorded yet)\n")
		return b.String()
	}
	for _, l := range lines {
		fmt.Fprintf(&b, "%s  %s\n", l.At.Format("15:04:05.000"), l.Text)
	}
	return b.String()
}

// ExecResult summarizes direct command execution via Skydive's Executor.
type ExecResult struct {
	OK          bool     `json:"ok"`
	Display     uint32   `json:"display"`
	Width       int      `json:"width"`
	Height      int      `json:"height"`
	Results     []Result `json:"results"`
	Held        []string `json:"held"`
	StillBase64 string   `json:"stillBase64,omitempty"`
	MimeType    string   `json:"mimeType,omitempty"`
}

// ExecCommands runs one or more Skydive protocol commands (e.g. computer.click, computer.move, computer.drag,
// computer.type, computer.hotkey, computer.ink) directly on the host desktop and optionally captures a settled still.
func (m *Manager) ExecCommands(ctx context.Context, rawCommands []json.RawMessage, speed Speed, displayID uint32, captureStill bool) (ExecResult, error) {
	return m.ExecCommandsWithYield(ctx, rawCommands, speed, displayID, captureStill, true)
}

// ExecCommandsWithYield runs Skydive protocol commands directly on the host desktop with optional human-takeover yield enforcement.
func (m *Manager) ExecCommandsWithYield(ctx context.Context, rawCommands []json.RawMessage, speed Speed, displayID uint32, captureStill bool, yieldOnHuman bool) (ExecResult, error) {
	if len(rawCommands) == 0 {
		return ExecResult{}, errors.New("commands array must not be empty")
	}
	if err := m.CheckDirectGuard(0, false); err != nil {
		return ExecResult{}, err
	}
	if yieldOnHuman {
		m.EnsureHumanTap()
		m.WaitForActiveUserSpeech(900 * time.Millisecond)
	}

	m.directMu.Lock()
	defer m.directMu.Unlock()

	m.mu.Lock()
	_ = m.ensureEngineLocked()
	host := m.host
	sessionLive := m.state != "" && m.state != Idle && m.state != Ended
	m.mu.Unlock()

	ds := host.Displays()
	sh, ok := shotOf(ds, displayID, 0)
	if !ok {
		return ExecResult{}, errors.New("no display detected")
	}
	if speed == "" {
		speed = m.currentSettings().Speed
	}
	if speed == "" {
		speed = Balanced
	}
	curShot := sh
	if !sessionLive && (captureStill || m.warmScreenActive) {
		if err := m.ensureWarmScreenDirectLocked(host, curShot, curShot.thumbs(curShot.frame)); err != nil {
			return ExecResult{}, err
		}
	}

	ex := &Executor{
		Desk:  host,
		Frame: func(_ time.Time) Frame { return curShot.frame },
		Speed: func() Speed { return speed },
		Allowed: func(u Update) error {
			need := needs(u.Command)
			if err := m.CheckDirectGuard(need, yieldOnHuman && need != 0); err != nil {
				return err
			}
			return nil
		},
		Thumb: func(_ time.Time, x, y float64) (uint32, bool) {
			if !curShot.frame.InStrip(x, y) {
				return 0, false
			}
			id, _ := curShot.thumbAt(curShot.frame, y)
			return id, true
		},
		Turn: func(id uint32) error {
			next, ok := shotOf(host.Displays(), displayID, id)
			if !ok || next.ID != id {
				return fails("execution_failed", "that display is gone")
			}
			curShot = next
			if sessionLive || (!captureStill && !m.warmScreenActive) {
				return nil
			}
			return m.ensureWarmScreenDirectLocked(host, curShot, curShot.thumbs(curShot.frame))
		},
	}
	defer ex.ReleaseAll()

	now := time.Now()
	results := make([]Result, 0, len(rawCommands))
	allOK := true
	drewAny := false
	clearedAll := false
	for i, raw := range rawCommands {
		// Normalize shorthand {"type":"click",...} -> {"type":"computer.click",...}
		norm := normalizeCommandType(raw)
		cmd, perr := ParseCommand(norm)
		if perr == nil && IsDrawing(cmd) {
			if cmd.Kind() == "annotations.clear" || cmd.Kind() == "clear" {
				clearedAll = true
				drewAny = false
			} else {
				drewAny = true
			}
		}
		id := fmt.Sprintf("cmd_%d", i+1)
		u := Update{
			ID:      id,
			Seen:    now,
			Got:     time.Now(),
			Command: cmd,
			Err:     perr,
		}
		err := ex.Run(ctx, u)
		res := ResultOf(id, uptime(), err)
		if res.Status != "succeeded" {
			allOK = false
		}
		results = append(results, res)
		if err != nil {
			break
		}
	}
	if clearedAll || drewAny {
		m.mu.Lock()
		if clearedAll && !drewAny {
			m.directInkShown = false
		} else if drewAny {
			m.directInkShown = true
		}
		m.notifyLocked()
		m.mu.Unlock()
	}

	out := ExecResult{
		OK:      allOK,
		Display: curShot.ID,
		Width:   curShot.frame.W,
		Height:  curShot.frame.H,
		Results: results,
		Held:    ex.Held(),
	}
	if captureStill {
		jpg, _, err := host.Still(ctx, 80*time.Millisecond, 800*time.Millisecond)
		if err == nil && len(jpg) > 0 {
			if m.privacy != nil && m.privacy.Enabled != nil && m.privacy.Enabled() && m.privacy.MaskJPEG != nil {
				jpg = m.privacy.MaskJPEG(jpg)
			}
			out.StillBase64 = base64.StdEncoding.EncodeToString(jpg)
			out.MimeType = turn.StillType
		}
	}
	return out, nil
}

func normalizeCommandType(raw json.RawMessage) json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return raw
	}
	var typ string
	if rt, ok := m["type"]; ok && json.Unmarshal(rt, &typ) == nil && typ != "" {
		if !strings.HasPrefix(typ, "computer.") {
			b, _ := json.Marshal("computer." + typ)
			m["type"] = b
			var out bytes.Buffer
			enc := json.NewEncoder(&out)
			enc.SetEscapeHTML(false)
			if enc.Encode(m) == nil {
				return bytes.TrimSpace(out.Bytes())
			}
		}
		return raw
	}
	// Also accept {"do":"click",...} shorthand
	if rd, ok := m["do"]; ok && json.Unmarshal(rd, &typ) == nil && typ != "" {
		delete(m, "do")
		b, _ := json.Marshal("computer." + strings.TrimPrefix(typ, "computer."))
		m["type"] = b
		var out bytes.Buffer
		enc := json.NewEncoder(&out)
		enc.SetEscapeHTML(false)
		if enc.Encode(m) == nil {
			return bytes.TrimSpace(out.Bytes())
		}
	}
	return raw
}

// RunEngineStdio runs Skydive's standalone Order/Note JSON-lines engine over in/out
// (invoked by `localmcp skydive-engine`, compatible with upstream Magpie's EngineCommand).
func RunEngineStdio(in io.Reader, out io.Writer) int {
	if in == nil {
		in = os.Stdin
	}
	if out == nil {
		out = os.Stdout
	}
	n := newNotes(out)
	e := &Engine{
		Tell:    n.put,
		NewLink: NewWebRTCLink,
	}
	e.Host = NewHost(e)
	done := make(chan struct{})
	go func() {
		e.Orders(in, nil)
		close(done)
	}()
	<-done
	e.Do(Order{Do: "end"})
	n.flush(time.Second)
	return 0
}
