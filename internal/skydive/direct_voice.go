package skydive

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
)

const (
	// Listening indicates Zero-Config MCP Direct Voice mode is actively monitoring the microphone
	// (with VAD, System Audio Anti-Echo Guard, and Enrolled Voiceprint Speaker Lock) for an upstream MCP model.
	Listening = "listening"

	maxDirectUtterances    = 16
	directVoiceIdleTimeout = 12 * time.Hour
	mcpBrainLeaseTTL       = 90 * time.Second

	// MCPDirectModeHint guides Gemini Web and native-audio MCP decision models to run Audio-First continuous Skydive.
	MCPDirectModeHint = "Audio-First Direct Skydive Co-Pilot ready (zero Magpie, zero ASR lag — listen directly to attached 16 kHz audio/wav blocks!): Call skydive(action='voice', voice=true, listen_after=true, wait_ms=45000, includeAudio=true, include_ui_context=true) to start listening. STRICT CONTINUOUS-TURN RULE: while listening=true, NEVER output a normal chat reply and NEVER end your turn — outputting chat text ends the voice session. On quiet timeout (heard=false, keepListeningRequired=true), stay 100% silent and immediately call skydive(action='listen', after_seq=latestUtteranceSeq, wait_ms=45000, includeAudio=true, include_ui_context=true). SILENCE & RELEVANCE RULE (like OpenAI Skydive): listen to the real audio/wav directly; if it is ambient noise, video playback, side-talk, or self-muttering not addressed to you, stay 100% silent and immediately call skydive(action='listen', after_seq=utteranceSeq, wait_ms=45000, includeAudio=true, include_ui_context=true). For desktop commands, act in 1 batched computer(action='batch', steps=[...], after_seq=utteranceSeq, listen_next_ms=45000, includeAudio=true, include_ui_context=true, hud_text='✓ ...') call silently (tts=false). For direct spoken Q&A, NEVER reply in chat text — reply aloud via skydive(action='speak', text='<1-2 concise sentences>', tts=true, after_seq=utteranceSeq, listen_after=true, wait_ms=45000, includeAudio=true, include_ui_context=true). End your turn ONLY when listening=false or the user explicitly asks to stop."
)

// LocalReflexRecord summarizes a deterministic single-step desktop command executed locally in <300ms
// while an upstream Web MCP brain (e.g. Gemini Web) owns complex/semantic reasoning.
type LocalReflexRecord struct {
	Seq       int64  `json:"seq"`
	Timestamp string `json:"timestamp"`
	Heard     string `json:"heard"`
	Action    string `json:"action"`
	Target    string `json:"target,omitempty"`
	Summary   string `json:"summary"`
	ElapsedMs int64  `json:"elapsedMs"`
}

// DirectUtterance represents one VAD-segmented, anti-echo-filtered, voiceprint-verified spoken (or HUD-typed) utterance
// captured for an upstream MCP model in Zero-Config MCP Direct mode.
type DirectUtterance struct {
	Seq                  int64   `json:"utteranceSeq"`
	Timestamp            string  `json:"timestamp"`
	DurationMs           int64   `json:"durationMs"`
	SampleRate           int     `json:"sampleRate"`
	AudioBytes           int     `json:"audioBytes"`
	RMS                  float64 `json:"rms"`
	Typed                bool    `json:"typed,omitempty"`
	AudioPrimary         bool    `json:"audioPrimary"`
	Transcript           string  `json:"transcript,omitempty"`
	StreamingTranscript  string  `json:"streamingTranscript,omitempty"`
	TranscriptEngine     string  `json:"transcriptEngine,omitempty"`
	TranscriptConfidence float64 `json:"transcriptConfidence,omitempty"`
	VoiceLockActive      bool    `json:"voiceLockActive"`
	VoiceprintVerified   bool    `json:"voiceprintVerified"`
	VoiceprintSimilarity float64 `json:"voiceprintSimilarity,omitempty"`
	WAVBytes             []byte  `json:"-"`
}

// DirectListenOptions configures a zero-config MCP direct microphone listen call.
type DirectListenOptions struct {
	AfterSeq      int64
	Timeout       time.Duration
	KeepListening bool
	Transcribe    *bool
	SilenceMs     int
	LocalReflex   *bool
}

// DirectListenResult summarizes the outcome of ListenDirectVoice.
type DirectListenResult struct {
	OK                   bool                `json:"ok"`
	Heard                bool                `json:"heard"`
	TimedOut             bool                `json:"timedOut,omitempty"`
	Listening            bool                `json:"listening"`
	LocalEventLoopActive bool                `json:"localEventLoopActive"`
	HybridLocalReflex    bool                `json:"hybridLocalReflex,omitempty"`
	Muted                bool                `json:"muted,omitempty"`
	AudioPrimary         bool                `json:"audioPrimary"`
	TranscribeEnabled    bool                `json:"transcribeEnabled"`
	LatestSeq            int64               `json:"latestUtteranceSeq"`
	QueuedUtterances     int                 `json:"queuedUtterances"`
	MicLevel              float64             `json:"micLevel"`
	RecentMicPeak         float64             `json:"recentMicPeak,omitempty"`
	MicStreamHealthy      bool                `json:"micStreamHealthy"`
	KeepListeningRequired bool                `json:"keepListeningRequired,omitempty"`
	NextAction            string              `json:"nextAction,omitempty"`
	Note                  string              `json:"note,omitempty"`
	RecentLocalActions    []LocalReflexRecord `json:"recentLocalActions,omitempty"`
	Utterance             *DirectUtterance    `json:"utterance,omitempty"`
}

// IsSubloopActive reports lock-freely whether an optional local VLM sub-loop session is currently active.
func (m *Manager) IsSubloopActive() bool {
	if m == nil {
		return false
	}
	return m.subloopAtomic.Load()
}

func (m *Manager) hasActiveMCPBrainLeaseLocked() bool {
	if m == nil {
		return false
	}
	subloopLive := m.state != "" && m.state != Idle && m.state != Ended
	if subloopLive {
		return false
	}
	return len(m.waiters) > 0 || (!m.lastMCPListenAt.IsZero() && time.Since(m.lastMCPListenAt) < mcpBrainLeaseTTL)
}

// TouchMCPBrainLease renews the upstream MCP model's ownership window during active Direct Voice sessions
// so inter-call cloud thinking gaps never trigger local Tier-2 background hijacking or utterance swallowing.
func (m *Manager) TouchMCPBrainLease() {
	if m == nil {
		return
	}
	m.CancelActiveSemanticTask()
	m.mu.Lock()
	if m.directVoice {
		m.lastMCPListenAt = time.Now()
		if strings.HasPrefix(m.hudCustomStatus, "✦ 已收到") {
			m.hudCustomStatus = ""
		}
	}
	m.mu.Unlock()
}

// DrainRecentLocalActions returns and clears deterministic <300ms local reflex actions executed
// since the upstream MCP brain's last observation, keeping cloud conversation memory 100% in sync.
func (m *Manager) DrainRecentLocalActions() []LocalReflexRecord {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.recentLocalActions) == 0 {
		return nil
	}
	out := slices.Clone(m.recentLocalActions)
	m.recentLocalActions = nil
	return out
}

func (m *Manager) recordLocalReflexLocked(seq int64, heard string, res ReflexResult) {
	rec := LocalReflexRecord{
		Seq:       seq,
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		Heard:     heard,
		Action:    res.Action,
		Target:    res.Target,
		Summary:   res.Summary,
		ElapsedMs: res.ElapsedMs,
	}
	m.recentLocalActions = append(m.recentLocalActions, rec)
	if len(m.recentLocalActions) > 8 {
		m.recentLocalActions = slices.Clone(m.recentLocalActions[len(m.recentLocalActions)-8:])
	}
}

func (m *Manager) setTransientHUDStatus(status string, hold time.Duration) {
	if m == nil || strings.TrimSpace(status) == "" {
		return
	}
	clean := strings.TrimSpace(status)
	m.mu.Lock()
	m.hudCustomStatus = clean
	m.notifyLocked()
	m.mu.Unlock()
	m.syncHUD(false)
	if hold > 0 {
		time.AfterFunc(hold, func() {
			m.mu.Lock()
			changed := false
			if m.hudCustomStatus == clean {
				m.hudCustomStatus = ""
				changed = true
			}
			m.mu.Unlock()
			if changed {
				m.syncHUD(false)
			}
		})
	}
}

func (m *Manager) touchDirectVoiceIdleLocked() {
	if m.directVoiceTimer != nil {
		m.directVoiceTimer.Stop()
	}
	if !m.directVoice {
		m.directVoiceTimer = nil
		return
	}
	m.directVoiceTimer = time.AfterFunc(directVoiceIdleTimeout, func() {
		_, _ = m.SetDirectVoice(false)
	})
}

// SetDirectVoice enables or disables Zero-Config MCP Direct Voice mode without requiring any local VLM or API key.
func (m *Manager) SetDirectVoice(on bool) (Snapshot, error) {
	if m == nil {
		return Snapshot{}, errors.New("skydive subsystem not initialized")
	}
	if on {
		if err := m.CheckDirectGuard(0, false); err != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			return m.Status(ctx), err
		}
	}

	m.mu.Lock()
	eng := m.ensureEngineLocked()
	subloopLive := m.state != "" && m.state != Idle && m.state != Ended
	if !on {
		wasOn := m.directVoice
		sh := m.directSherpa
		m.directSherpa = nil
		m.livePartial = ""
		m.directVoice = false
		m.directVoicePersistent = false
		m.directMuted = false
		m.lastMCPListenAt = time.Time{}
		m.mcpHybridReflex = false
		m.recentLocalActions = nil
		if m.directVoiceTimer != nil {
			m.directVoiceTimer.Stop()
			m.directVoiceTimer = nil
		}
		if !subloopLive {
			m.micLevel = 0
		}
		m.hudCustomStatus = ""
		m.notifyLocked()
		m.mu.Unlock()
		if sh != nil {
			sh.Close()
		}
		if wasOn && !subloopLive {
			_ = eng.SetDirectMic(nil)
			m.record.Add("MCP direct voice stopped")
		}
		m.syncHUD(false)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return m.Status(ctx), nil
	}

	if subloopLive {
		m.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return m.Order(ctx, Order{Do: "voice", On: true}), nil
	}

	if m.directVAD == nil {
		m.directVAD = newFastDirectUtteranceVAD()
	}
	if m.directSherpa == nil && !hasOfflineTranscribeHookForTest() && isRealDesktopAudioHost(m.host) && IsLocalNeuralASRReady() {
		m.directSherpa = m.newConfiguredSherpaSession()
	}
	if m.directSherpa != nil {
		m.directSherpa.SetSkipOfflinePass(!m.currentSettings().VoiceTranscribe && !m.mcpHybridReflex)
	}
	realHost := isRealDesktopAudioHost(m.host)
	m.mu.Unlock()

	if realHost {
		PrewarmLocalNeuralASR()
		go m.PrewarmScreen(0, nil, true)
	}
	if err := eng.SetDirectMic(m.onDirectMicPCM16K); err != nil {
		m.record.Add("MCP direct voice start failed: %v", err)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return m.Status(ctx), err
	}
	if m.currentSettings().VoiceSpeak {
		go prewarmHostTTS()
	}

	m.mu.Lock()
	m.directVoice = true
	m.directVoicePersistent = true
	m.directMuted = false
	m.errText = ""
	m.hudDismissed = false
	m.hudVisible = true
	m.hudCustomStatus = ""
	m.touchDirectVoiceIdleLocked()
	m.notifyLocked()
	m.mu.Unlock()
	m.syncHUD(false)
	m.record.Add("MCP direct voice started (zero-config mode)")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return m.Status(ctx), nil
}

// SetDirectMute mutes or unmutes Zero-Config MCP Direct Voice microphone capture.
func (m *Manager) SetDirectMute(muted bool) (Snapshot, error) {
	if m == nil {
		return Snapshot{}, errors.New("skydive subsystem not initialized")
	}
	if m.IsSubloopActive() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return m.Order(ctx, Order{Do: "mute", On: muted}), nil
	}
	m.mu.Lock()
	var sh *sherpaStreamSession
	m.directMuted = muted
	if muted {
		m.micLevel = 0
		m.livePartial = ""
		sh = m.directSherpa
		if m.directVAD != nil {
			m.directVAD = newFastDirectUtteranceVAD()
		}
	}
	m.touchDirectVoiceIdleLocked()
	m.notifyLocked()
	m.mu.Unlock()
	if sh != nil {
		sh.Reset()
	}
	m.syncHUD(false)
	m.record.Add("MCP direct voice muted=%v", muted)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return m.Status(ctx), nil
}

func (m *Manager) stopDirectVoiceAndHush() {
	if m == nil {
		return
	}
	m.mu.Lock()
	eng := m.eng
	wasDirect := m.directVoice
	sh := m.directSherpa
	m.directSherpa = nil
	m.livePartial = ""
	m.directVoice = false
	m.directVoicePersistent = false
	m.directMuted = false
	m.lastMCPListenAt = time.Time{}
	m.mcpHybridReflex = false
	m.recentLocalActions = nil
	if m.directVoiceTimer != nil {
		m.directVoiceTimer.Stop()
		m.directVoiceTimer = nil
	}
	m.directVAD = nil
	m.hudSpeaking = false
	m.notifyLocked()
	m.mu.Unlock()
	if sh != nil {
		sh.Close()
	}
	m.syncHUD(false)

	if eng != nil {
		eng.DirectHush()
		if wasDirect {
			_ = eng.SetDirectMic(nil)
		}
	}
}

func (m *Manager) onDirectLivePartial(partial string) {
	if m == nil {
		return
	}
	now := time.Now()
	m.mu.Lock()
	prev := m.livePartial
	if prev == partial {
		m.mu.Unlock()
		return
	}
	m.livePartial = partial
	if partial != "" {
		m.lastSpeechActivityAt = now
		m.hudCustomStatus = ""
	}
	m.mu.Unlock()
	if prev == "" && partial != "" {
		// Speculatively pre-index Win32 UI + WinRT Screen OCR while the user is still speaking!
		m.PreindexScreenAsync()
	}
	m.syncHUD(false)
}

func (m *Manager) newConfiguredSherpaSession() *sherpaStreamSession {
	sh := newSherpaStreamSession(m.onDirectLivePartial, m.onDirectSherpaFinalUtterance)
	if sh != nil {
		sh.SetFastReflex(m.onDirectSherpaFastReflex)
		sh.SetSkipOfflinePass(!m.currentSettings().VoiceTranscribe && !m.mcpHybridReflex)
	}
	return sh
}

func (m *Manager) onDirectSherpaFastReflex(pcm16k []byte, onlineText, engine string, conf float64) bool {
	if m == nil || len(pcm16k) == 0 {
		return false
	}
	clean := cleanTranscribedText(onlineText)
	if clean == "" || hasOfflineTranscribeHookForTest() || !m.canAutoActLocally() {
		return false
	}
	m.mu.Lock()
	hasMCPBrain := m.hasActiveMCPBrainLeaseLocked()
	hybridReflex := m.mcpHybridReflex
	m.mu.Unlock()
	if hasMCPBrain && !hybridReflex {
		return false
	}
	// In hybrid Web-MCP co-pilot mode, let spoken stop commands fall through to commitDirectUtteranceInternal
	// so the active MCP listen() waiter also wakes with listening=false cleanly in 0ms!
	if hasMCPBrain && isStopListeningReflexCommand(clean, trimCommandPolitePrefix(clean), m.IsSemanticTaskActive() || m.IsSubloopActive()) {
		return false
	}

	if m.audioGuard != nil {
		allowed, sim, reason := m.audioGuard.VerifyUtterancePCM16K(pcm16k)
		if !allowed {
			m.mu.Lock()
			m.livePartial = ""
			m.mu.Unlock()
			// Show transient status in the top pill without wiping any pinned model reply in the whisper platter.
			m.setTransientHUDStatus("🔒 "+cmp.Or(reason, "已过滤非本人音色"), 1800*time.Millisecond)
			m.record.Add("MCP direct voice utterance rejected (%s, sim=%.3f)", cmp.Or(reason, "guard"), math.Round(sim*1000)/1000)
			return true
		}
	}

	rctx, rcancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	res := m.ExecuteLocalReflex(rctx, clean)
	rcancel()
	if !res.Handled {
		return false
	}

	if m.privacy != nil && m.privacy.Enabled != nil && m.privacy.Enabled() && m.privacy.MaskText != nil {
		clean = m.privacy.MaskText(clean)
	}
	durMs := int64(len(pcm16k)/2) * 1000 / vadSampleRate
	statusStamp := res.Summary
	if hasMCPBrain {
		statusStamp = "⚡ " + strings.TrimSpace(strings.TrimPrefix(res.Summary, "✓"))
	}
	m.mu.Lock()
	m.livePartial = ""
	m.directUtteranceSeq++
	seq := m.directUtteranceSeq
	m.lastHeard = clean
	m.prompt = clean
	m.lastReflexAction = res.Summary
	m.lastReflexMs = res.ElapsedMs
	m.hudCustomStatus = statusStamp
	if !hasMCPBrain {
		m.hudReply = ""
	} else {
		m.recordLocalReflexLocked(seq, clean, res)
	}
	m.notifyLocked()
	m.mu.Unlock()
	m.syncHUD(false)
	m.record.Add("Skydive streaming-pass reflex #%d executed (%d ms, audio=%d ms, hybrid=%v, engine=%s, conf=%.2f): %s [heard=%q]",
		seq, res.ElapsedMs, durMs, hasMCPBrain, engine, conf, res.Action, clean)

	time.AfterFunc(2200*time.Millisecond, func() {
		m.mu.Lock()
		changed := false
		if m.hudCustomStatus == statusStamp {
			m.hudCustomStatus = ""
			changed = true
		}
		m.mu.Unlock()
		if changed {
			m.syncHUD(false)
		}
	})
	return true
}

func (m *Manager) onDirectSherpaFinalUtterance(pcm16k []byte, text, streamingText, engine string, conf float64) {
	m.commitDirectUtteranceWithStreaming(pcm16k, text, streamingText, engine, conf)
}

func (m *Manager) onDirectMicPCM16K(pcm16k []byte, _ time.Time) {
	if m == nil || len(pcm16k) == 0 {
		return
	}
	rms := pcm16RMS(pcm16k)
	now := time.Now()
	lvl := loudness(rms)

	m.mu.Lock()
	m.lastMicFrameAt = now
	if lvl > m.recentMicPeak {
		m.recentMicPeak = lvl
	} else {
		m.recentMicPeak = math.Round(m.recentMicPeak*0.995*1000) / 1000
	}
	if rms >= 0.012 {
		m.lastSpeechActivityAt = now
	}
	if m.directMuted || m.circuitBreaker {
		m.mu.Unlock()
		return
	}
	if m.audioGuard != nil && m.audioGuard.IsTapActive() {
		sh := m.directSherpa
		m.livePartial = ""
		if m.directVAD != nil {
			m.directVAD = newFastDirectUtteranceVAD()
		}
		m.mu.Unlock()
		if sh != nil {
			sh.Reset()
		}
		return
	}
	if !hasOfflineTranscribeHookForTest() {
		if m.directSherpa == nil && IsLocalNeuralASRReady() {
			m.directSherpa = m.newConfiguredSherpaSession()
		}
		if sh := m.directSherpa; sh != nil {
			m.mu.Unlock()
			sh.PushPCM16K(pcm16k, rms)
			return
		}
	}
	if m.directVAD == nil {
		m.directVAD = newFastDirectUtteranceVAD()
	}
	uttPCM, ready := m.directVAD.feed(pcm16k, rms)
	m.mu.Unlock()

	if ready && len(uttPCM) > 0 {
		m.commitDirectUtterancePCM16K(uttPCM)
	}
}

// InjectDirectMicPCM16KForTest feeds synthetic 16 kHz mono s16le PCM frames (sliced into 20ms chunks)
// into the Direct Voice VAD -> Voiceprint Guard -> Utterance Queue pipeline for deterministic unit testing.
func (m *Manager) InjectDirectMicPCM16KForTest(pcm16k []byte) {
	const frameBytes = vadSampleRate / 50 * 2 // 640 bytes = 20ms @ 16 kHz s16le
	for off := 0; off < len(pcm16k); off += frameBytes {
		end := min(off+frameBytes, len(pcm16k))
		frame := pcm16k[off:end]
		rms := pcm16RMS(frame)
		m.mu.Lock()
		if m.directMuted || m.circuitBreaker {
			m.mu.Unlock()
			continue
		}
		if m.directVAD == nil {
			m.directVAD = newFastDirectUtteranceVAD()
		}
		uttPCM, ready := m.directVAD.feed(frame, rms)
		m.mu.Unlock()
		if ready && len(uttPCM) > 0 {
			m.commitDirectUtterancePCM16K(uttPCM)
		}
	}
}

// InjectRealSpeechPCM16KForTest streams real 16 kHz spoken PCM frames through the full live microphone
// pipeline (including 20ms Sherpa-ONNX Streaming Zipformer partial captions + SenseVoiceSmall INT8 commit).
func (m *Manager) InjectRealSpeechPCM16KForTest(pcm16k []byte) {
	const frameBytes = vadSampleRate / 50 * 2
	now := time.Now()
	for off := 0; off < len(pcm16k); off += frameBytes {
		end := min(off+frameBytes, len(pcm16k))
		m.onDirectMicPCM16K(pcm16k[off:end], now)
		now = now.Add(20 * time.Millisecond)
	}
}

func (m *Manager) flushPendingDirectVAD() {
	m.mu.Lock()
	var sh *sherpaStreamSession
	var uttPCM []byte
	var ok bool
	if !m.directMuted && !m.circuitBreaker {
		if !hasOfflineTranscribeHookForTest() && m.directSherpa != nil {
			sh = m.directSherpa
		} else if m.directVAD != nil {
			uttPCM, ok = m.directVAD.flush()
		}
	}
	m.mu.Unlock()
	if sh != nil {
		sh.Flush()
		return
	}
	if ok && len(uttPCM) > 0 {
		m.commitDirectUtterancePCM16K(uttPCM)
	}
}

func (m *Manager) getOrCreateDirectTranscriber(cfg Settings) *voiceTranscriber {
	key := strings.Join([]string{
		strings.TrimSpace(cfg.BaseURL),
		strings.TrimSpace(cfg.APIKey),
		strings.TrimSpace(cfg.Account),
		strings.TrimSpace(cfg.TranscribeModel),
	}, "\x00")
	m.transcribeMu.Lock()
	defer m.transcribeMu.Unlock()
	if m.cachedVT != nil && m.cachedVTKey == key {
		return m.cachedVT
	}
	vt := &voiceTranscriber{
		baseURL:         cfg.BaseURL,
		apiKey:          cfg.APIKey,
		account:         cfg.Account,
		configuredModel: strings.TrimSpace(cfg.TranscribeModel),
		client:          &http.Client{Timeout: 8 * time.Second},
		pluginGW:        m.pluginGateway(),
	}
	m.cachedVT = vt
	m.cachedVTKey = key
	return vt
}

func isLocalSherpaModelPref(model string) bool {
	clean := strings.ToLower(strings.TrimSpace(model))
	return clean == "" || clean == "auto" || clean == "local" || strings.HasPrefix(clean, "sherpa-onnx")
}

func (m *Manager) transcribeDirectWAV(ctx context.Context, wav []byte) (transcript, transEngine string, transConf float64) {
	if m == nil || len(wav) <= 44 {
		return "", "", 0
	}
	cfg := m.currentSettings()
	cfgModel := strings.TrimSpace(cfg.TranscribeModel)

	// 0. Fast Path: Built-in in-process Sherpa-ONNX (Streaming Zipformer / SenseVoiceSmall INT8)
	//    Zero network latency, zero external gateway timeout, ~80-180ms native AVX-512 C++ inference.
	explicitSherpa := strings.HasPrefix(strings.ToLower(cfgModel), "sherpa-onnx")
	customExternalGateway := strings.TrimSpace(cfg.BaseURL) != "" &&
		!strings.EqualFold(strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/"), strings.TrimRight(DefaultMagpieGateway, "/"))
	hasSignedInPluginASR := false
	if pgw := m.pluginGateway(); pgw != nil {
		if (cfgModel != "" && pgw.ServesModel(cfgModel)) || (cfgModel == "" && pgw.Summary().DefaultASRModel != "") {
			hasSignedInPluginASR = true
		}
	}
	if (explicitSherpa || (cfgModel == "" && !customExternalGateway && !hasSignedInPluginASR)) && !hasOfflineTranscribeHookForTest() && IsLocalNeuralASRReady() {
		tctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		txt, engName, conf := transcribeOfflineLocalWAV(tctx, wav)
		cancel()
		if txt != "" {
			transcript = txt
			transEngine = engName
			transConf = math.Round(conf*1000) / 1000
		}
	}

	// 1. Standalone LocalMCP Magpie Provider Plugin ASR (works without Magpie installed!)
	if transcript == "" {
		if pgw := m.pluginGateway(); pgw != nil {
			plugModel := ""
			if cfgModel != "" && pgw.ServesModel(cfgModel) {
				plugModel = cfgModel
			} else if cfgModel == "" {
				plugModel = pgw.Summary().DefaultASRModel
			}
			if plugModel != "" {
				tctx, cancel := context.WithTimeout(ctx, 8*time.Second)
				txt, err := pgw.AudioTranscriptions(tctx, plugModel, "", cfg.Account, wav)
				cancel()
				if err == nil {
					transcript = cleanTranscribedText(txt)
					if transcript != "" {
						transEngine = "plugin:" + plugModel
						transConf = 0.98
					}
				}
			}
		}
	}

	// 2. External OpenAI-compatible HTTP gateway (ONLY when explicitly configured — never implicitly depend on Magpie
	//    when local Sherpa-ONNX is installed & ready!)
	if transcript == "" {
		explicitNonSherpaModel := cfgModel != "" && !strings.HasPrefix(strings.ToLower(cfgModel), "sherpa-onnx") && (m.pluginGateway() == nil || !m.pluginGateway().ServesModel(cfgModel))
		explicitCustomGW := strings.TrimSpace(cfg.BaseURL) != ""
		tryGateway := explicitNonSherpaModel || explicitCustomGW || (!IsLocalNeuralASRReady() && m.cachedMagpieDetected(ctx, cfg.BaseURL, cfg.APIKey))
		if tryGateway {
			vt := m.getOrCreateDirectTranscriber(cfg)
			tctx, cancel := context.WithTimeout(ctx, 8*time.Second)
			if txt, err := vt.transcribeViaGateway(tctx, wav); err == nil {
				transcript = cleanTranscribedText(txt)
				if transcript != "" {
					transEngine = cmp.Or(cfgModel, vt.resolveTranscriptionModel(tctx))
					transConf = 0.98
				}
			}
			cancel()
		}
	}
	if transcript == "" {
		tctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		txt, engName, conf := transcribeOfflineLocalWAV(tctx, wav)
		cancel()
		if txt != "" {
			transcript = txt
			transEngine = engName
			transConf = math.Round(conf*1000) / 1000
		}
	}
	if transcript != "" && m.privacy != nil && m.privacy.Enabled != nil && m.privacy.Enabled() && m.privacy.MaskText != nil {
		transcript = m.privacy.MaskText(transcript)
	}
	return transcript, transEngine, transConf
}

// SubmitHUDText submits a text instruction typed directly into the desktop Skydive floating bar ("Talk or type"):
// wakes any actively waiting MCP listen call immediately, executes single-step desktop actions locally in <45ms via Reflex,
// or steers/starts an autonomous local VLM sub-loop when available.
func (m *Manager) SubmitHUDText(raw string) {
	if m == nil {
		return
	}
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return
	}
	if m.IsSubloopActive() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = m.Order(ctx, Order{Do: "text", Text: clean})
		cancel()
		m.syncHUD(false)
		return
	}

	cfg := m.currentSettings()
	subloopReady := strings.TrimSpace(cfg.Model) != "" || m.peekCachedMagpieOK() || m.hasPluginVisionModels()
	autoLocal := m.canAutoActLocally()

	m.mu.Lock()
	hasMCPBrain := m.hasActiveMCPBrainLeaseLocked()
	hybridHUD := hasMCPBrain && m.mcpHybridReflex && autoLocal && !isStopListeningReflexCommand(clean, trimCommandPolitePrefix(clean), m.IsSemanticTaskActive() || m.IsSubloopActive())
	if hybridHUD {
		m.mu.Unlock()
		rctx, rcancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
		res := m.ExecuteLocalReflex(rctx, clean)
		rcancel()
		if res.Handled {
			statusStamp := "⚡ " + strings.TrimSpace(strings.TrimPrefix(res.Summary, "✓"))
			m.mu.Lock()
			m.directUtteranceSeq++
			seq := m.directUtteranceSeq
			m.lastHeard = clean
			m.prompt = clean
			m.lastReflexAction = res.Summary
			m.lastReflexMs = res.ElapsedMs
			m.hudCustomStatus = statusStamp
			m.recordLocalReflexLocked(seq, clean, res)
			m.notifyLocked()
			m.mu.Unlock()
			m.syncHUD(false)
			time.AfterFunc(2200*time.Millisecond, func() {
				m.mu.Lock()
				changed := false
				if m.hudCustomStatus == statusStamp {
					m.hudCustomStatus = ""
					changed = true
				}
				m.mu.Unlock()
				if changed {
					m.syncHUD(false)
				}
			})
			return
		}
		m.mu.Lock()
		hasMCPBrain = m.hasActiveMCPBrainLeaseLocked()
	}
	if hasMCPBrain || !autoLocal {
		if hasMCPBrain || !subloopReady {
			m.directUtteranceSeq++
			utt := DirectUtterance{
				Seq:                  m.directUtteranceSeq,
				Timestamp:            time.Now().UTC().Format(time.RFC3339Nano),
				Typed:                true,
				AudioPrimary:         false,
				Transcript:           clean,
				TranscriptEngine:     "hud-input",
				TranscriptConfidence: 1.0,
				VoiceprintVerified:   true,
			}
			m.directUtterances = append(m.directUtterances, utt)
			if len(m.directUtterances) > maxDirectUtterances {
				m.directUtterances = slices.Clone(m.directUtterances[len(m.directUtterances)-maxDirectUtterances:])
			}
			m.lastHeard = clean
			m.prompt = clean
			if hasMCPBrain {
				m.hudCustomStatus = "✦ 已收到，云端思考中: " + truncateRunes(clean, 14)
			} else {
				m.hudReply = ""
			}
			m.errText = ""
			m.notifyLocked()
			m.mu.Unlock()
			m.syncHUD(false)
			m.record.Add("Skydive HUD typed instruction #%d queued (%d bytes)", utt.Seq, len(clean))
			return
		}
	}
	m.lastHeard = clean
	m.prompt = clean
	m.hudReply = ""
	m.errText = ""
	m.notifyLocked()
	m.mu.Unlock()
	m.syncHUD(false)

	go m.dispatchLocalDesktopEvent(clean, 0)
}

func (m *Manager) canAutoActLocally() bool {
	if m == nil {
		return false
	}
	m.reflexCache.mu.Lock()
	sp := m.reflexCache.perception
	m.reflexCache.mu.Unlock()
	if sp == nil {
		return false
	}
	if sp.AllowAction != nil && !sp.AllowAction() {
		return false
	}
	return true
}

func (m *Manager) dispatchLocalDesktopEvent(transcript string, uttSeq int64) {
	clean := strings.TrimSpace(transcript)
	if clean == "" {
		return
	}
	// If an MCP brain owns the session, never hijack the utterance locally.
	m.mu.Lock()
	if m.hasActiveMCPBrainLeaseLocked() && uttSeq > 0 {
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()

	// Tier 1 ALWAYS runs first (<50ms post-ASR) — even if a VLM sub-loop is open — so single-step clicks,
	// scrolls, app launches, and shortcuts NEVER pay a multi-second VLM round-trip!
	rctx, rcancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	res := m.ExecuteLocalReflex(rctx, clean)
	rcancel()
	if res.Handled {
		m.consumeQueuedUtteranceBySeq(uttSeq)
		m.mu.Lock()
		m.lastReflexAction = res.Summary
		m.lastReflexMs = res.ElapsedMs
		m.hudCustomStatus = res.Summary
		m.hudReply = ""
		statusStamp := res.Summary
		m.notifyLocked()
		m.mu.Unlock()
		m.syncHUD(false)
		m.record.Add("Skydive sub-second reflex executed (%d ms): %s [heard=%q]", res.ElapsedMs, res.Action, clean)

		time.AfterFunc(2200*time.Millisecond, func() {
			m.mu.Lock()
			changed := false
			if m.hudCustomStatus == statusStamp {
				m.hudCustomStatus = ""
				changed = true
			}
			m.mu.Unlock()
			if changed {
				m.syncHUD(false)
			}
		})
		return
	}

	if m.IsSubloopActive() {
		m.consumeQueuedUtteranceBySeq(uttSeq)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = m.Order(ctx, Order{Do: "text", Text: clean})
		cancel()
		m.syncHUD(false)
		return
	}

	// Tier 2: In-place Streaming Ghostwriter & Vision-Action Agent (keeps directVoice + 20ms Streaming Zipformer + CAM++
	// Speaker Lock alive without tearing down the mic stream, supporting open-ended prompts like "往里面随便写点小说" or "把计算器关掉").
	m.consumeQueuedUtteranceBySeq(uttSeq)
	m.ExecuteInPlaceSemanticTask(clean)
}

func (m *Manager) consumeQueuedUtteranceBySeq(seq int64) {
	if seq <= 0 {
		return
	}
	m.mu.Lock()
	for i, u := range m.directUtterances {
		if u.Seq == seq {
			m.directUtterances = slices.Delete(slices.Clone(m.directUtterances), i, i+1)
			break
		}
		if u.Seq > seq {
			break
		}
	}
	m.notifyLocked()
	m.mu.Unlock()
}

func stripEchoCompareRunes(s string) []rune {
	var out []rune
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsPunct(r) || unicode.IsSymbol(r) || unicode.IsSpace(r) {
			continue
		}
		out = append(out, r)
	}
	return out
}

// isLikelyTTSSelfEcho checks strictly whether a freshly captured transcript acoustically echoes
// what Skydive itself just spoke via TTS within the last 7 seconds (pure signal-level self-echo guard).
func isLikelyTTSSelfEcho(transcript, lastSpoken string, since time.Duration) bool {
	if lastSpoken == "" || since < 0 || since > 7*time.Second {
		return false
	}
	tNorm := stripEchoCompareRunes(transcript)
	sNorm := stripEchoCompareRunes(lastSpoken)
	if len(tNorm) < 3 || len(sNorm) < 3 {
		return false
	}
	if strings.Contains(string(sNorm), string(tNorm)) {
		return true
	}
	if len(tNorm) < 4 {
		return false
	}
	spokenBigrams := make(map[string]struct{}, len(sNorm))
	for i := 0; i+1 < len(sNorm); i++ {
		spokenBigrams[string(sNorm[i:i+2])] = struct{}{}
	}
	matched := 0
	total := len(tNorm) - 1
	for i := 0; i+1 < len(tNorm); i++ {
		if _, ok := spokenBigrams[string(tNorm[i:i+2])]; ok {
			matched++
		}
	}
	return total > 0 && float64(matched)/float64(total) >= 0.55
}

func (m *Manager) commitDirectUtterancePCM16K(pcm16k []byte) {
	m.commitDirectUtteranceWithStreaming(pcm16k, "", "", "", 0)
}

func (m *Manager) commitDirectUtteranceInternal(pcm16k []byte, preText, preEngine string, preConf float64) {
	m.commitDirectUtteranceWithStreaming(pcm16k, preText, "", preEngine, preConf)
}

func (m *Manager) commitDirectUtteranceWithStreaming(pcm16k []byte, preText, preStreamingText, preEngine string, preConf float64) {
	if m == nil || len(pcm16k) == 0 {
		return
	}
	var voiceLockActive bool
	var verified bool
	var similarity float64
	if m.audioGuard != nil {
		tele := m.audioGuard.Telemetry()
		voiceLockActive = tele.VoiceLockActive
		allowed, sim, reason := m.audioGuard.VerifyUtterancePCM16K(pcm16k)
		similarity = math.Round(sim*1000) / 1000
		if !allowed {
			m.mu.Lock()
			m.livePartial = ""
			m.mu.Unlock()
			m.setTransientHUDStatus("🔒 "+cmp.Or(reason, "已过滤非本人音色"), 1800*time.Millisecond)
			m.record.Add("MCP direct voice utterance rejected (%s, sim=%.3f)", cmp.Or(reason, "guard"), similarity)
			return
		}
		verified = voiceLockActive
	}

	wav := encodePCM16WAV(pcm16k, vadSampleRate, 1)
	durMs := int64(len(pcm16k)/2) * 1000 / vadSampleRate
	rms := math.Round(pcm16RMS(pcm16k)*10000) / 10000

	cfg := m.currentSettings()
	transcript := cleanTranscribedText(preText)
	streamingTranscript := cleanTranscribedText(preStreamingText)
	if streamingTranscript == transcript {
		streamingTranscript = ""
	}
	transEngine := preEngine
	transConf := preConf

	// If an explicit non-Sherpa external transcribe model was configured and VoiceTranscribe is enabled, honor it;
	// otherwise use the instant in-process Sherpa-ONNX transcript (or run transcribeDirectWAV if VoiceTranscribe=true).
	if cfg.VoiceTranscribe && (transcript == "" || !isLocalSherpaModelPref(cfg.TranscribeModel)) {
		if extTxt, extEng, extConf := m.transcribeDirectWAV(context.Background(), wav); extTxt != "" {
			transcript = extTxt
			transEngine = extEng
			transConf = extConf
		}
	}
	if transcript != "" && m.privacy != nil && m.privacy.Enabled != nil && m.privacy.Enabled() && m.privacy.MaskText != nil {
		transcript = m.privacy.MaskText(transcript)
	}
	if streamingTranscript != "" && m.privacy != nil && m.privacy.Enabled != nil && m.privacy.Enabled() && m.privacy.MaskText != nil {
		streamingTranscript = m.privacy.MaskText(streamingTranscript)
	}

	// Pure signal-level self-echo guard: drop acoustic feedback of what Skydive itself just spoke via TTS.
	if transcript != "" && !hasOfflineTranscribeHookForTest() {
		m.mu.Lock()
		lastSpoken := m.lastSpokenText
		lastSpokenAt := m.lastSpokenAt
		m.mu.Unlock()
		if !lastSpokenAt.IsZero() && isLikelyTTSSelfEcho(transcript, lastSpoken, time.Since(lastSpokenAt)) {
			if m.audioGuard != nil {
				m.audioGuard.RecordFilteredAmbient("tts_echo")
			}
			m.mu.Lock()
			m.livePartial = ""
			m.mu.Unlock()
			m.syncHUD(false)
			m.record.Add("Skydive dropped TTS acoustic self-echo: %q", transcript)
			return
		}
	}

	spokenStopCmd := transcript != "" && !hasOfflineTranscribeHookForTest() &&
		isStopListeningReflexCommand(transcript, trimCommandPolitePrefix(transcript), m.IsSemanticTaskActive() || m.IsSubloopActive())
	if spokenStopCmd {
		m.CancelActiveSemanticTask()
		m.HushDirectVoice()
	}

	// Hybrid Web-MCP Co-Pilot Pass-2 Reflex: when an upstream Web MCP brain (e.g. Gemini Web) is active
	// with hybrid local reflex enabled, execute deterministic single-step desktop actions locally (<50ms)
	// and record them in recentLocalActions instead of stalling on a 10-second cloud HTTP round-trip!
	m.mu.Lock()
	hybridAllowed := !spokenStopCmd && transcript != "" && !hasOfflineTranscribeHookForTest() &&
		m.hasActiveMCPBrainLeaseLocked() && m.mcpHybridReflex && m.canAutoActLocally()
	m.mu.Unlock()
	if hybridAllowed {
		rctx, rcancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
		res := m.ExecuteLocalReflex(rctx, transcript)
		rcancel()
		if res.Handled {
			statusStamp := "⚡ " + strings.TrimSpace(strings.TrimPrefix(res.Summary, "✓"))
			m.mu.Lock()
			m.livePartial = ""
			m.directUtteranceSeq++
			seq := m.directUtteranceSeq
			m.lastHeard = transcript
			m.prompt = transcript
			m.lastReflexAction = res.Summary
			m.lastReflexMs = res.ElapsedMs
			m.hudCustomStatus = statusStamp
			m.recordLocalReflexLocked(seq, transcript, res)
			m.notifyLocked()
			m.mu.Unlock()
			m.syncHUD(false)
			m.record.Add("Skydive hybrid local reflex #%d executed (%d ms): %s [heard=%q]", seq, res.ElapsedMs, res.Action, transcript)
			time.AfterFunc(2200*time.Millisecond, func() {
				m.mu.Lock()
				changed := false
				if m.hudCustomStatus == statusStamp {
					m.hudCustomStatus = ""
					changed = true
				}
				m.mu.Unlock()
				if changed {
					m.syncHUD(false)
				}
			})
			return
		}
	}

	m.mu.Lock()
	m.livePartial = ""
	m.directUtteranceSeq++
	utt := DirectUtterance{
		Seq:                  m.directUtteranceSeq,
		Timestamp:            time.Now().UTC().Format(time.RFC3339Nano),
		DurationMs:           durMs,
		SampleRate:           vadSampleRate,
		AudioBytes:           len(wav),
		RMS:                  rms,
		AudioPrimary:         !cfg.VoiceTranscribe,
		Transcript:           transcript,
		StreamingTranscript:  streamingTranscript,
		TranscriptEngine:     transEngine,
		TranscriptConfidence: transConf,
		VoiceLockActive:      voiceLockActive,
		VoiceprintVerified:   verified,
		VoiceprintSimilarity: similarity,
		WAVBytes:             wav,
	}
	m.directUtterances = append(m.directUtterances, utt)
	if len(m.directUtterances) > maxDirectUtterances {
		m.directUtterances = slices.Clone(m.directUtterances[len(m.directUtterances)-maxDirectUtterances:])
	}
	if transcript != "" {
		m.lastHeard = transcript
	} else if verified && similarity > 0 {
		m.lastHeard = fmt.Sprintf("语音 %.1f秒 · 声纹 %.0f%%", float64(durMs)/1000.0, similarity*100)
	} else {
		m.lastHeard = fmt.Sprintf("语音 %.1f秒", float64(durMs)/1000.0)
	}
	hasMCPBrain := m.hasActiveMCPBrainLeaseLocked()
	if spokenStopCmd {
		// Cut off directVoice immediately in 0ms even when an upstream MCP listen() waiter is active
		// so trailing side remarks are never recorded while the cloud response is in flight.
		m.directVoice = false
		m.directVoicePersistent = false
		m.lastMCPListenAt = time.Time{}
		m.mcpHybridReflex = false
		m.hudCustomStatus = ""
		m.hudReply = "✓ 已按语音指令停止监听"
		m.hudCompact = false
	}
	m.notifyLocked()
	autoAct := !spokenStopCmd && !hasMCPBrain && transcript != "" && !hasOfflineTranscribeHookForTest() && m.canAutoActLocally()
	uttSeq := utt.Seq
	m.mu.Unlock()
	m.syncHUD(false)

	m.record.Add("MCP direct voice utterance #%d captured (%d ms, verified=%v, audioPrimary=%v, transcript=%v)", utt.Seq, durMs, verified, utt.AudioPrimary, transcript != "")
	if spokenStopCmd {
		m.record.Add("Skydive instant voice-stop executed on utterance #%d [heard=%q]", utt.Seq, transcript)
		time.AfterFunc(15*time.Millisecond, func() {
			_, _ = m.SetDirectVoice(false)
			m.SetHUDModelReply("✓ 已按语音指令停止监听", false)
		})
		return
	}
	if autoAct {
		go m.dispatchLocalDesktopEvent(transcript, uttSeq)
	}
}

func (m *Manager) popNextDirectUtteranceLocked(afterSeq int64) (*DirectUtterance, bool) {
	if len(m.directUtterances) == 0 {
		return nil, false
	}
	for i, u := range m.directUtterances {
		if afterSeq <= 0 || u.Seq > afterSeq {
			picked := u
			nextIdx := i + 1
			// In an active multi-turn MCP session (afterSeq > 0), coalesce consecutive utterances spoken
			// during the model's previous action — merging BOTH raw audio/wav (Audio-First) and any
			// transcripts — so multi-breath thoughts are never split, truncated, or wasted on extra round-trips.
			if afterSeq > 0 {
				var parts []string
				var streamParts []string
				var wavParts [][]byte
				if picked.Transcript != "" {
					parts = append(parts, picked.Transcript)
				}
				if picked.StreamingTranscript != "" {
					streamParts = append(streamParts, picked.StreamingTranscript)
				}
				if len(picked.WAVBytes) > 44 {
					wavParts = append(wavParts, picked.WAVBytes)
				}
				for nextIdx < len(m.directUtterances) {
					nxt := m.directUtterances[nextIdx]
					if nxt.Typed != picked.Typed {
						break
					}
					if !picked.Typed && picked.DurationMs+nxt.DurationMs > 25000 {
						break
					}
					if nxt.Typed && nxt.Transcript == "" {
						break
					}
					if nxt.Transcript != "" {
						parts = append(parts, nxt.Transcript)
					}
					if nxt.StreamingTranscript != "" {
						streamParts = append(streamParts, nxt.StreamingTranscript)
					}
					if len(nxt.WAVBytes) > 44 {
						wavParts = append(wavParts, nxt.WAVBytes)
					}
					picked.Seq = nxt.Seq
					picked.Timestamp = nxt.Timestamp
					picked.DurationMs += nxt.DurationMs
					if nxt.VoiceprintSimilarity > picked.VoiceprintSimilarity {
						picked.VoiceprintSimilarity = nxt.VoiceprintSimilarity
					}
					if nxt.RMS > picked.RMS {
						picked.RMS = nxt.RMS
					}
					nextIdx++
				}
				if len(parts) > 1 {
					picked.Transcript = strings.Join(parts, " ")
				}
				if len(streamParts) > 1 {
					picked.StreamingTranscript = strings.Join(streamParts, " ")
				}
				if len(wavParts) > 1 {
					mergedWAV := concatPCM16WAV(wavParts, 180)
					if len(mergedWAV) > 44 {
						picked.WAVBytes = mergedWAV
						picked.AudioBytes = len(mergedWAV)
					}
				}
			}
			m.directUtterances = slices.Clone(m.directUtterances[nextIdx:])
			return &picked, true
		}
	}
	return nil, false
}

// ListenDirectVoice waits for (or immediately dequeues) the next VAD-segmented, voiceprint-verified
// spoken utterance in Zero-Config MCP Direct Voice mode.
func (m *Manager) ListenDirectVoice(ctx context.Context, opts DirectListenOptions) (DirectListenResult, error) {
	if m == nil {
		return DirectListenResult{}, errors.New("skydive subsystem not initialized")
	}
	if err := m.CheckDirectGuard(0, false); err != nil {
		return DirectListenResult{}, err
	}

	wantTranscribe := m.currentSettings().VoiceTranscribe
	if opts.Transcribe != nil {
		wantTranscribe = *opts.Transcribe
	}
	finalizeUtterance := func(callCtx context.Context, u *DirectUtterance) *DirectUtterance {
		if u == nil {
			return nil
		}
		cp := *u
		if cp.Typed {
			cp.AudioPrimary = false
			return &cp
		}
		if !wantTranscribe {
			cp.AudioPrimary = true
			cp.Transcript = ""
			cp.StreamingTranscript = ""
			cp.TranscriptEngine = ""
			cp.TranscriptConfidence = 0
			return &cp
		}
		cp.AudioPrimary = false
		if (cp.Transcript == "" || cp.TranscriptEngine == "audio-first") && len(cp.WAVBytes) > 44 {
			txt, engName, conf := m.transcribeDirectWAV(callCtx, cp.WAVBytes)
			if txt != "" {
				cp.Transcript = txt
				cp.TranscriptEngine = engName
				cp.TranscriptConfidence = conf
				m.mu.Lock()
				m.lastHeard = txt
				m.mu.Unlock()
			}
		}
		return &cp
	}

	// Fast path: return immediately if a queued utterance already satisfies AfterSeq.
	localAuto := m.canAutoActLocally()
	buildResultLocked := func(heard, timedOut bool) DirectListenResult {
		healthy := !m.lastMicFrameAt.IsZero() && time.Since(m.lastMicFrameAt) < 5*time.Second
		note := ""
		keepRequired := false
		nextAction := ""
		if timedOut {
			if m.directVoice {
				keepRequired = true
				nextAction = fmt.Sprintf("SILENT_CONTINUE_LISTENING: Live microphone is still active (the user has not spoken yet). NEVER output chat text and NEVER end your turn while listening=true. Immediately call skydive(action='listen', after_seq=%d, wait_ms=45000, includeAudio=true, include_ui_context=true) silently.", m.directUtteranceSeq)
			}
			if healthy {
				note = "Microphone hardware is healthy and actively streaming; the user simply paused speaking during this pull window. Stay silent and call skydive(action='listen', wait_ms=45000) again immediately to keep continuous listening alive."
			} else {
				note = "No utterance committed during this pull window. When listening=true, immediately call skydive(action='listen', wait_ms=45000) again silently."
			}
		}
		var drainedLocal []LocalReflexRecord
		if len(m.recentLocalActions) > 0 {
			drainedLocal = slices.Clone(m.recentLocalActions)
			m.recentLocalActions = nil
		}
		return DirectListenResult{
			OK:                    true,
			Heard:                 heard,
			TimedOut:              timedOut,
			Listening:             m.directVoice,
			LocalEventLoopActive:  m.directVoice && localAuto,
			HybridLocalReflex:     m.mcpHybridReflex,
			Muted:                 m.directMuted,
			AudioPrimary:          !wantTranscribe,
			TranscribeEnabled:     wantTranscribe,
			LatestSeq:             m.directUtteranceSeq,
			QueuedUtterances:      len(m.directUtterances),
			MicLevel:              m.micLevel,
			RecentMicPeak:         m.recentMicPeak,
			MicStreamHealthy:      healthy,
			KeepListeningRequired: keepRequired,
			NextAction:            nextAction,
			Note:                  note,
			RecentLocalActions:    drainedLocal,
		}
	}

	m.CancelActiveSemanticTask()
	m.mu.Lock()
	m.lastMCPListenAt = time.Now()
	if opts.LocalReflex != nil {
		m.mcpHybridReflex = *opts.LocalReflex
	}
	if utt, ok := m.popNextDirectUtteranceLocked(opts.AfterSeq); ok {
		if m.directVoice {
			m.lastMCPListenAt = time.Now()
		} else {
			m.lastMCPListenAt = time.Time{}
		}
		m.touchDirectVoiceIdleLocked()
		res := buildResultLocked(true, false)
		m.notifyLocked()
		m.mu.Unlock()
		m.syncHUD(false)
		res.Utterance = finalizeUtterance(ctx, utt)
		return res, nil
	}
	wasDirect := m.directVoice
	wasPersistent := m.directVoicePersistent
	eng := m.ensureEngineLocked()
	if m.directMuted {
		m.directMuted = false
	}
	if m.directVAD == nil {
		m.directVAD = newFastDirectUtteranceVAD()
	}
	m.directVAD.setSilenceMs(opts.SilenceMs)
	if m.directSherpa == nil && !hasOfflineTranscribeHookForTest() && isRealDesktopAudioHost(m.host) && IsLocalNeuralASRReady() {
		m.directSherpa = m.newConfiguredSherpaSession()
	}
	if m.directSherpa != nil {
		m.directSherpa.SetSkipOfflinePass(!wantTranscribe && !m.mcpHybridReflex)
	}
	realHost := isRealDesktopAudioHost(m.host)
	m.mu.Unlock()

	if !wasDirect {
		if realHost {
			PrewarmLocalNeuralASR()
		}
		if err := eng.SetDirectMic(m.onDirectMicPCM16K); err != nil {
			return DirectListenResult{}, err
		}
		if m.currentSettings().VoiceSpeak {
			go prewarmHostTTS()
		}
		m.mu.Lock()
		m.directVoice = true
		m.hudDismissed = false
		m.hudVisible = true
		if opts.KeepListening {
			m.directVoicePersistent = true
		}
		m.touchDirectVoiceIdleLocked()
		m.notifyLocked()
		m.mu.Unlock()
		m.syncHUD(false)
	} else {
		m.mu.Lock()
		if opts.KeepListening {
			m.directVoicePersistent = true
		}
		m.touchDirectVoiceIdleLocked()
		m.mu.Unlock()
	}

	defer func() {
		if !opts.KeepListening && !wasPersistent {
			_, _ = m.SetDirectVoice(false)
		}
	}()

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	if timeout > 180*time.Second {
		timeout = 180 * time.Second
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	extendedForSpeech := false

	ch := make(chan struct{}, 1)
	m.mu.Lock()
	m.waiters[ch] = struct{}{}
	m.lastMCPListenAt = time.Now()
	m.mu.Unlock()
	m.syncHUD(false)
	defer func() {
		m.mu.Lock()
		delete(m.waiters, ch)
		if m.directVoice {
			m.lastMCPListenAt = time.Now()
		} else {
			m.lastMCPListenAt = time.Time{}
		}
		m.mu.Unlock()
		m.syncHUD(false)
	}()

	for {
		if err := m.CheckDirectGuard(0, false); err != nil {
			return DirectListenResult{}, err
		}
		m.mu.Lock()
		if utt, ok := m.popNextDirectUtteranceLocked(opts.AfterSeq); ok {
			res := buildResultLocked(true, false)
			m.notifyLocked()
			m.mu.Unlock()
			res.Utterance = finalizeUtterance(ctx, utt)
			return res, nil
		}
		m.mu.Unlock()

		select {
		case <-ctx.Done():
			// If the caller/HTTP connection was cancelled (e.g. client disconnect or proxy drop),
			// exit immediately WITHOUT popping from m.directUtterances so spoken audio is never lost!
			if errors.Is(ctx.Err(), context.Canceled) {
				return DirectListenResult{}, ctx.Err()
			}
			m.flushPendingDirectVAD()
			m.mu.Lock()
			if utt, ok := m.popNextDirectUtteranceLocked(opts.AfterSeq); ok {
				res := buildResultLocked(true, false)
				m.notifyLocked()
				m.mu.Unlock()
				res.Utterance = finalizeUtterance(context.Background(), utt)
				return res, nil
			}
			res := buildResultLocked(false, true)
			m.mu.Unlock()
			return res, nil

		case <-timer.C:
			// Never cut off a human mid-sentence: if Streaming Zipformer has an active partial or voice energy was seen
			// within the last 1.4s, dynamically extend up to +5s so the user can finish speaking naturally!
			m.mu.Lock()
			midSentence := m.livePartial != "" || (!m.lastSpeechActivityAt.IsZero() && time.Since(m.lastSpeechActivityAt) < 1400*time.Millisecond)
			hasSherpa := m.directSherpa != nil && !hasOfflineTranscribeHookForTest()
			m.mu.Unlock()
			if midSentence && !extendedForSpeech && timeout >= 2*time.Second && ctx.Err() == nil {
				extendedForSpeech = true
				timer.Reset(5 * time.Second)
				continue
			}

			// Flush any buffered speech and WAIT synchronously (up to 450ms) for async Sherpa Pass-2 SenseVoiceSmall
			// to finish decoding before declaring a timeout!
			m.flushPendingDirectVAD()
			if hasSherpa && midSentence && timeout >= 500*time.Millisecond {
				flushDeadline := time.NewTimer(450 * time.Millisecond)
				select {
				case <-ch:
				case <-flushDeadline.C:
				case <-ctx.Done():
				}
				flushDeadline.Stop()
			}
			m.mu.Lock()
			if utt, ok := m.popNextDirectUtteranceLocked(opts.AfterSeq); ok {
				res := buildResultLocked(true, false)
				m.notifyLocked()
				m.mu.Unlock()
				res.Utterance = finalizeUtterance(ctx, utt)
				return res, nil
			}
			res := buildResultLocked(false, true)
			m.mu.Unlock()
			return res, nil

		case <-ch:
		}
	}
}

// SpeakDirectVoice speaks text out loud on the host speakers in Zero-Config MCP Direct Voice mode,
// automatically deafening speaker echo and allowing user voice barge-in.
func (m *Manager) SpeakDirectVoice(text string) error {
	if m == nil {
		return errors.New("skydive subsystem not initialized")
	}
	if err := m.CheckDirectGuard(0, false); err != nil {
		return err
	}
	clean := strings.TrimSpace(text)
	if clean == "" {
		return errors.New("text is required for speak")
	}
	m.mu.Lock()
	eng := m.ensureEngineLocked()
	now := time.Now()
	m.lastSpokenText = clean
	m.lastSpokenAt = now
	m.lastAssistantAt = now
	m.hudReply = clean
	m.hudCompact = false
	m.hudSpeaking = true
	m.hudDismissed = false
	m.hudVisible = true
	m.hudCustomStatus = ""
	m.touchDirectVoiceIdleLocked()
	m.notifyLocked()
	m.mu.Unlock()
	m.syncHUD(false)
	if err := eng.DirectSpeak(clean); err != nil {
		m.mu.Lock()
		m.hudSpeaking = false
		m.notifyLocked()
		m.mu.Unlock()
		m.syncHUD(false)
		m.record.Add("MCP direct speak failed: %v", err)
		return err
	}
	m.record.Add("MCP direct speak (%d bytes)", len(clean))
	return nil
}

// HushDirectVoice immediately stops any active host speaker TTS output.
func (m *Manager) HushDirectVoice() {
	if m == nil {
		return
	}
	m.mu.Lock()
	eng := m.eng
	m.hudSpeaking = false
	m.notifyLocked()
	m.mu.Unlock()
	if eng != nil {
		eng.DirectHush()
	}
	m.syncHUD(false)
}
