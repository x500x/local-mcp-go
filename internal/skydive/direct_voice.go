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
)

const (
	// Listening indicates Zero-Config MCP Direct Voice mode is actively monitoring the microphone
	// (with VAD, System Audio Anti-Echo Guard, and Enrolled Voiceprint Speaker Lock) for an upstream MCP model.
	Listening = "listening"

	maxDirectUtterances    = 16
	directVoiceIdleTimeout = 15 * time.Minute

	// MCPDirectModeHint guides upstream MCP models to act silently and instantaneously like OpenAI ChatGPT Skydive
	// (no unsolicited TTS voice readout, single-roundtrip action + vision + follow-up listen).
	MCPDirectModeHint = "Zero-config silent Skydive mode ready (authentic OpenAI Skydive behavior — NO voice TTS playback): NEVER call speak or read chatty replies out loud. Call skydive(action='listen') or computer(action='listen') to receive the user's spoken or typed command (with speech transcript + 1:1 desktop vision + UI/OCR coordinates), then execute silent desktop actions immediately via computer(action='batch', steps=[...], hud_text='short status', capture_after=true, listen_next_ms=12000) or draw visual callouts on screen via computer(action='ink')."
)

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
}

// DirectListenResult summarizes the outcome of ListenDirectVoice.
type DirectListenResult struct {
	OK                bool             `json:"ok"`
	Heard             bool             `json:"heard"`
	TimedOut          bool             `json:"timedOut,omitempty"`
	Listening         bool             `json:"listening"`
	Muted             bool             `json:"muted,omitempty"`
	AudioPrimary      bool             `json:"audioPrimary"`
	TranscribeEnabled bool             `json:"transcribeEnabled"`
	LatestSeq         int64            `json:"latestUtteranceSeq"`
	QueuedUtterances  int              `json:"queuedUtterances"`
	MicLevel          float64          `json:"micLevel"`
	Utterance         *DirectUtterance `json:"utterance,omitempty"`
}

// IsSubloopActive reports lock-freely whether an optional local VLM sub-loop session is currently active.
func (m *Manager) IsSubloopActive() bool {
	if m == nil {
		return false
	}
	return m.subloopAtomic.Load()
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
	if m.directSherpa == nil && !hasOfflineTranscribeHookForTest() && IsLocalNeuralASRReady() {
		m.directSherpa = newSherpaStreamSession(m.onDirectLivePartial, m.onDirectSherpaFinalUtterance)
	}
	m.mu.Unlock()

	PrewarmLocalNeuralASR()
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
	m.mu.Lock()
	if m.livePartial == partial {
		m.mu.Unlock()
		return
	}
	m.livePartial = partial
	m.mu.Unlock()
	m.syncHUD(false)
}

func (m *Manager) onDirectSherpaFinalUtterance(pcm16k []byte, text, engine string, conf float64) {
	m.commitDirectUtteranceInternal(pcm16k, text, engine, conf)
}

func (m *Manager) onDirectMicPCM16K(pcm16k []byte, _ time.Time) {
	if m == nil || len(pcm16k) == 0 {
		return
	}
	rms := pcm16RMS(pcm16k)

	m.mu.Lock()
	if m.directMuted || m.circuitBreaker {
		m.mu.Unlock()
		return
	}
	if !hasOfflineTranscribeHookForTest() {
		if m.directSherpa == nil && IsLocalNeuralASRReady() {
			m.directSherpa = newSherpaStreamSession(m.onDirectLivePartial, m.onDirectSherpaFinalUtterance)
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

	// 2. External OpenAI-compatible HTTP gateway (custom SKYDIVE_BASE_URL or external Magpie if running)
	if transcript == "" {
		tryGateway := (cfgModel != "" && !strings.HasPrefix(strings.ToLower(cfgModel), "sherpa-onnx") && (m.pluginGateway() == nil || !m.pluginGateway().ServesModel(cfgModel))) ||
			(strings.TrimSpace(cfg.BaseURL) != "" && strings.TrimSpace(cfg.APIKey) != "") ||
			m.cachedMagpieDetected(ctx, cfg.BaseURL, cfg.APIKey)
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
// routes to an active autonomous sub-loop if running, wakes any connected MCP listen session immediately,
// or starts an autonomous local vision session when Magpie / SKYDIVE_MODEL is available.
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

	m.mu.Lock()
	mcpActive := len(m.waiters) > 0 || m.directVoice || (!m.lastMCPListenAt.IsZero() && time.Since(m.lastMCPListenAt) < 30*time.Second)
	if mcpActive || !subloopReady {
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
		m.hudReply = ""
		m.errText = ""
		m.notifyLocked()
		m.mu.Unlock()
		m.syncHUD(false)
		m.record.Add("Skydive HUD typed instruction #%d queued (%d bytes)", utt.Seq, len(clean))
		return
	}
	m.lastHeard = clean
	m.prompt = clean
	m.hudReply = ""
	m.errText = ""
	m.notifyLocked()
	m.mu.Unlock()
	m.syncHUD(false)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := m.Start(ctx, StartRequest{Prompt: clean}); err != nil {
			m.SetHUDModelReply("无法启动任务："+err.Error(), true)
		}
	}()
}

func (m *Manager) commitDirectUtterancePCM16K(pcm16k []byte) {
	m.commitDirectUtteranceInternal(pcm16k, "", "", 0)
}

func (m *Manager) commitDirectUtteranceInternal(pcm16k []byte, preText, preEngine string, preConf float64) {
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
			m.syncHUD(false)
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
	m.notifyLocked()
	m.mu.Unlock()
	m.syncHUD(false)

	m.record.Add("MCP direct voice utterance #%d captured (%d ms, verified=%v, audioPrimary=%v, transcript=%v)", utt.Seq, durMs, verified, utt.AudioPrimary, transcript != "")
}

func (m *Manager) popNextDirectUtteranceLocked(afterSeq int64) (*DirectUtterance, bool) {
	if len(m.directUtterances) == 0 {
		return nil, false
	}
	for i, u := range m.directUtterances {
		if afterSeq <= 0 || u.Seq > afterSeq {
			picked := u
			// Consume up through picked index so sequential listen() calls without after_seq advance naturally.
			m.directUtterances = slices.Clone(m.directUtterances[i+1:])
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
			cp.TranscriptEngine = ""
			cp.TranscriptConfidence = 0
			return &cp
		}
		cp.AudioPrimary = false
		if cp.Transcript == "" && len(cp.WAVBytes) > 44 {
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
	m.mu.Lock()
	m.lastMCPListenAt = time.Now()
	if utt, ok := m.popNextDirectUtteranceLocked(opts.AfterSeq); ok {
		m.touchDirectVoiceIdleLocked()
		res := DirectListenResult{
			OK:                true,
			Heard:             true,
			Listening:         m.directVoice,
			Muted:             m.directMuted,
			AudioPrimary:      !wantTranscribe,
			TranscribeEnabled: wantTranscribe,
			LatestSeq:         m.directUtteranceSeq,
			QueuedUtterances:  len(m.directUtterances),
			MicLevel:          m.micLevel,
		}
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
	if m.directSherpa == nil && !hasOfflineTranscribeHookForTest() && IsLocalNeuralASRReady() {
		m.directSherpa = newSherpaStreamSession(m.onDirectLivePartial, m.onDirectSherpaFinalUtterance)
	}
	m.mu.Unlock()

	if !wasDirect {
		PrewarmLocalNeuralASR()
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
		timeout = 12 * time.Second
	}
	if timeout > 25*time.Second {
		timeout = 25 * time.Second
	}
	lctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	ch := make(chan struct{}, 1)
	m.mu.Lock()
	m.waiters[ch] = struct{}{}
	m.lastMCPListenAt = time.Now()
	m.mu.Unlock()
	m.syncHUD(false)
	defer func() {
		m.mu.Lock()
		delete(m.waiters, ch)
		m.mu.Unlock()
		m.syncHUD(false)
	}()

	for {
		if err := m.CheckDirectGuard(0, false); err != nil {
			return DirectListenResult{}, err
		}
		m.mu.Lock()
		if utt, ok := m.popNextDirectUtteranceLocked(opts.AfterSeq); ok {
			res := DirectListenResult{
				OK:                true,
				Heard:             true,
				Listening:         m.directVoice,
				Muted:             m.directMuted,
				AudioPrimary:      !wantTranscribe,
				TranscribeEnabled: wantTranscribe,
				LatestSeq:         m.directUtteranceSeq,
				QueuedUtterances:  len(m.directUtterances),
				MicLevel:          m.micLevel,
			}
			m.notifyLocked()
			m.mu.Unlock()
			res.Utterance = finalizeUtterance(ctx, utt)
			return res, nil
		}
		m.mu.Unlock()

		select {
		case <-lctx.Done():
			// If the user was mid-sentence right as the listen window ended, commit the buffered voiced audio.
			m.flushPendingDirectVAD()
			m.mu.Lock()
			if utt, ok := m.popNextDirectUtteranceLocked(opts.AfterSeq); ok {
				res := DirectListenResult{
					OK:                true,
					Heard:             true,
					Listening:         m.directVoice,
					Muted:             m.directMuted,
					AudioPrimary:      !wantTranscribe,
					TranscribeEnabled: wantTranscribe,
					LatestSeq:         m.directUtteranceSeq,
					QueuedUtterances:  len(m.directUtterances),
					MicLevel:          m.micLevel,
				}
				m.notifyLocked()
				m.mu.Unlock()
				res.Utterance = finalizeUtterance(ctx, utt)
				return res, nil
			}
			res := DirectListenResult{
				OK:                true,
				Heard:             false,
				TimedOut:          true,
				Listening:         m.directVoice,
				Muted:             m.directMuted,
				AudioPrimary:      !wantTranscribe,
				TranscribeEnabled: wantTranscribe,
				LatestSeq:         m.directUtteranceSeq,
				QueuedUtterances:  len(m.directUtterances),
				MicLevel:          m.micLevel,
			}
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
