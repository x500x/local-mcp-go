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

	// MCPDirectModeHint clarifies to upstream MCP models that zero local VLM/API-key configuration is needed.
	MCPDirectModeHint = "Zero-config MCP direct mode ready: upstream MCP model drives live voice (voice/listen/speak/hush with local voiceprint lock & anti-echo guard) and desktop vision/control (screenshot/wait_still/click/type/ink/exec) directly without configuring any local VLM model or API key."
)

// DirectUtterance represents one VAD-segmented, anti-echo-filtered, voiceprint-verified spoken utterance
// captured for an upstream MCP model in Zero-Config MCP Direct Voice mode.
type DirectUtterance struct {
	Seq                  int64   `json:"utteranceSeq"`
	Timestamp            string  `json:"timestamp"`
	DurationMs           int64   `json:"durationMs"`
	SampleRate           int     `json:"sampleRate"`
	AudioBytes           int     `json:"audioBytes"`
	RMS                  float64 `json:"rms"`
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
}

// DirectListenResult summarizes the outcome of ListenDirectVoice.
type DirectListenResult struct {
	OK               bool             `json:"ok"`
	Heard            bool             `json:"heard"`
	TimedOut         bool             `json:"timedOut,omitempty"`
	Listening        bool             `json:"listening"`
	Muted            bool             `json:"muted,omitempty"`
	LatestSeq        int64            `json:"latestUtteranceSeq"`
	QueuedUtterances int              `json:"queuedUtterances"`
	MicLevel         float64          `json:"micLevel"`
	Utterance        *DirectUtterance `json:"utterance,omitempty"`
}

// IsSubloopActive reports whether an optional local VLM sub-loop session is currently active.
func (m *Manager) IsSubloopActive() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	st := m.state
	m.mu.Unlock()
	return st != "" && st != Idle && st != Ended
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
		m.notifyLocked()
		m.mu.Unlock()
		if wasOn && !subloopLive {
			_ = eng.SetDirectMic(nil)
			m.record.Add("MCP direct voice stopped")
		}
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
		m.directVAD = newUtteranceVAD()
	}
	m.mu.Unlock()

	if err := eng.SetDirectMic(m.onDirectMicPCM16K); err != nil {
		m.record.Add("MCP direct voice start failed: %v", err)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return m.Status(ctx), err
	}

	m.mu.Lock()
	m.directVoice = true
	m.directVoicePersistent = true
	m.directMuted = false
	m.errText = ""
	m.touchDirectVoiceIdleLocked()
	m.notifyLocked()
	m.mu.Unlock()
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
	m.directMuted = muted
	if muted {
		m.micLevel = 0
		if m.directVAD != nil {
			m.directVAD = newUtteranceVAD()
		}
	}
	m.touchDirectVoiceIdleLocked()
	m.notifyLocked()
	m.mu.Unlock()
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
	m.directVoice = false
	m.directVoicePersistent = false
	m.directMuted = false
	if m.directVoiceTimer != nil {
		m.directVoiceTimer.Stop()
		m.directVoiceTimer = nil
	}
	m.directVAD = nil
	m.notifyLocked()
	m.mu.Unlock()

	if eng != nil {
		eng.DirectHush()
		if wasDirect {
			_ = eng.SetDirectMic(nil)
		}
	}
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
	if m.directVAD == nil {
		m.directVAD = newUtteranceVAD()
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
	now := time.Now()
	for off := 0; off < len(pcm16k); off += frameBytes {
		end := min(off+frameBytes, len(pcm16k))
		m.onDirectMicPCM16K(pcm16k[off:end], now)
		now = now.Add(20 * time.Millisecond)
	}
}

func (m *Manager) flushPendingDirectVAD() {
	m.mu.Lock()
	var uttPCM []byte
	var ok bool
	if m.directVAD != nil && !m.directMuted && !m.circuitBreaker {
		uttPCM, ok = m.directVAD.flush()
	}
	m.mu.Unlock()
	if ok && len(uttPCM) > 0 {
		m.commitDirectUtterancePCM16K(uttPCM)
	}
}

func (m *Manager) commitDirectUtterancePCM16K(pcm16k []byte) {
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
			m.record.Add("MCP direct voice utterance rejected (%s, sim=%.3f)", cmp.Or(reason, "guard"), similarity)
			return
		}
		verified = voiceLockActive
	}

	wav := encodePCM16WAV(pcm16k, vadSampleRate, 1)
	durMs := int64(len(pcm16k)/2) * 1000 / vadSampleRate
	rms := math.Round(pcm16RMS(pcm16k)*10000) / 10000

	// 1. Optional configured OpenAI-compatible ASR if explicitly configured, else zero-config local offline recognizer.
	var transcript, transEngine string
	var transConf float64
	cfg := m.currentSettings()
	if strings.TrimSpace(cfg.TranscribeModel) != "" {
		vt := &voiceTranscriber{
			baseURL:         cfg.BaseURL,
			apiKey:          cfg.APIKey,
			account:         cfg.Account,
			configuredModel: strings.TrimSpace(cfg.TranscribeModel),
			client:          &http.Client{Timeout: 8 * time.Second},
		}
		tctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		if txt, err := vt.transcribeWAV(tctx, wav); err == nil {
			transcript = cleanTranscribedText(txt)
			if transcript != "" {
				transEngine = strings.TrimSpace(cfg.TranscribeModel)
			}
		}
		cancel()
	}
	if transcript == "" {
		tctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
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

	m.mu.Lock()
	m.directUtteranceSeq++
	utt := DirectUtterance{
		Seq:                  m.directUtteranceSeq,
		Timestamp:            time.Now().UTC().Format(time.RFC3339Nano),
		DurationMs:           durMs,
		SampleRate:           vadSampleRate,
		AudioBytes:           len(wav),
		RMS:                  rms,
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
	} else {
		m.lastHeard = fmt.Sprintf("[voice %.1fs]", float64(durMs)/1000.0)
	}
	m.notifyLocked()
	m.mu.Unlock()

	m.record.Add("MCP direct voice utterance #%d captured (%d ms, verified=%v, transcript=%v)", utt.Seq, durMs, verified, transcript != "")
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

	// Fast path: return immediately if a queued utterance already satisfies AfterSeq.
	m.mu.Lock()
	if utt, ok := m.popNextDirectUtteranceLocked(opts.AfterSeq); ok {
		m.touchDirectVoiceIdleLocked()
		res := DirectListenResult{
			OK:               true,
			Heard:            true,
			Listening:        m.directVoice,
			Muted:            m.directMuted,
			LatestSeq:        m.directUtteranceSeq,
			QueuedUtterances: len(m.directUtterances),
			MicLevel:         m.micLevel,
			Utterance:        utt,
		}
		m.notifyLocked()
		m.mu.Unlock()
		return res, nil
	}
	wasDirect := m.directVoice
	wasPersistent := m.directVoicePersistent
	eng := m.ensureEngineLocked()
	if m.directMuted {
		m.directMuted = false
	}
	if m.directVAD == nil {
		m.directVAD = newUtteranceVAD()
	}
	m.mu.Unlock()

	if !wasDirect {
		if err := eng.SetDirectMic(m.onDirectMicPCM16K); err != nil {
			return DirectListenResult{}, err
		}
		m.mu.Lock()
		m.directVoice = true
		if opts.KeepListening {
			m.directVoicePersistent = true
		}
		m.touchDirectVoiceIdleLocked()
		m.notifyLocked()
		m.mu.Unlock()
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
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.waiters, ch)
		m.mu.Unlock()
	}()

	for {
		if err := m.CheckDirectGuard(0, false); err != nil {
			return DirectListenResult{}, err
		}
		m.mu.Lock()
		if utt, ok := m.popNextDirectUtteranceLocked(opts.AfterSeq); ok {
			res := DirectListenResult{
				OK:               true,
				Heard:            true,
				Listening:        m.directVoice,
				Muted:            m.directMuted,
				LatestSeq:        m.directUtteranceSeq,
				QueuedUtterances: len(m.directUtterances),
				MicLevel:         m.micLevel,
				Utterance:        utt,
			}
			m.notifyLocked()
			m.mu.Unlock()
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
					OK:               true,
					Heard:            true,
					Listening:        m.directVoice,
					Muted:            m.directMuted,
					LatestSeq:        m.directUtteranceSeq,
					QueuedUtterances: len(m.directUtterances),
					MicLevel:         m.micLevel,
					Utterance:        utt,
				}
				m.notifyLocked()
				m.mu.Unlock()
				return res, nil
			}
			res := DirectListenResult{
				OK:               true,
				Heard:            false,
				TimedOut:         true,
				Listening:        m.directVoice,
				Muted:            m.directMuted,
				LatestSeq:        m.directUtteranceSeq,
				QueuedUtterances: len(m.directUtterances),
				MicLevel:         m.micLevel,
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
	m.touchDirectVoiceIdleLocked()
	m.mu.Unlock()
	if err := eng.DirectSpeak(clean); err != nil {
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
	m.mu.Unlock()
	if eng != nil {
		eng.DirectHush()
	}
}
