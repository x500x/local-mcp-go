package skydive

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// HUDAction identifies an interactive button click or global shortcut inside the desktop Skydive floating HUD window.
type HUDAction int

const (
	HUDActionToggleRecording HUDAction = iota + 1
	HUDActionHush
	HUDActionClose
	HUDActionToggleCompact
	HUDActionToggleAutonomous
	HUDActionHotkeyToggle
)

// HUDState describes the current observable state of the desktop Skydive floating companion bar.
type HUDState struct {
	Enabled          bool    `json:"enabled"`
	Visible          bool    `json:"visible"`
	Compact          bool    `json:"compact"`
	Recording        bool    `json:"recording"`
	VoiceActive      bool    `json:"voiceActive"`
	Muted            bool    `json:"muted"`
	Speaking         bool    `json:"speaking"`
	Working          bool    `json:"working"`
	MCPListening     bool    `json:"mcpListening"`
	QueuedCount      int     `json:"queuedCount,omitempty"`
	SubloopLive      bool    `json:"subloopLive"`
	SubloopReady     bool    `json:"subloopReady"`
	MicLevel         float64 `json:"micLevel"`
	SpeakLevel       float64 `json:"speakLevel"`
	StatusLabel      string  `json:"statusLabel"`
	ModelReply       string  `json:"modelReply,omitempty"`
	LastHeardSummary string  `json:"lastHeard,omitempty"`
	VoiceLockActive  bool    `json:"voiceLockActive"`
	VoiceSimilarity  float64 `json:"voiceSimilarity,omitempty"`
	UpdatedAt        string  `json:"updatedAt,omitempty"`
}

// HUDUpdate specifies fields to update on the Skydive floating HUD window.
type HUDUpdate struct {
	Visible         *bool
	Compact         *bool
	Reply           *string
	Status          *string
	ToggleRecording bool
}

// InitDesktopHUD pre-initializes the native desktop companion HUD controller (hidden until summoned or active)
// so its global desktop shortcut (Alt+Shift+S) is responsive immediately after server startup.
func (m *Manager) InitDesktopHUD() {
	if m == nil {
		return
	}
	hostInitHUD(m.HandleHUDAction)
}

func (m *Manager) peekCachedMagpieOK() bool {
	return m != nil && m.magpieOKAtomic.Load()
}

// computeHUDStateLocked builds HUDState with m.mu held.
// CRITICAL LOCK INVARIANT: Never acquire e.mu, g.mu, magpieMu, or make blocking OS/COM calls inside this function!
func (m *Manager) computeHUDStateLocked(cfg Settings) HUDState {
	subloopLive := m.state != "" && m.state != Idle && m.state != Ended
	voiceActive := (subloopLive && m.voice) || (!subloopLive && m.directVoice)
	muted := (subloopLive && m.muted) || (!subloopLive && m.directMuted)
	recording := voiceActive && !muted

	// Lock-free atomic check against Engine (zero mutexes acquired — impossible to invert with e.mu).
	speaking := m.hudSpeaking && (m.eng == nil || m.eng.IsSpeakingAloud())
	if m.hudSpeaking && !speaking {
		m.hudSpeaking = false
	}
	speakLvl := 0.0
	if speaking && m.eng != nil {
		speakLvl = max(0.0, min(1.0, m.eng.SpeakingLevel()))
	}
	working := subloopLive && (m.state == Connecting || m.state == Working || m.state == Reviewing)

	mcpListening := !subloopLive && (len(m.waiters) > 0 || (!m.lastMCPListenAt.IsZero() && time.Since(m.lastMCPListenAt) < 15*time.Second))
	queued := len(m.directUtterances)
	subloopReady := subloopLive || strings.TrimSpace(cfg.Model) != "" || m.peekCachedMagpieOK()

	autoActive := voiceActive || speaking || subloopLive
	visible := cfg.HUD && !m.circuitBreaker && (m.hudVisible || (!m.hudDismissed && autoActive))

	status := strings.TrimSpace(m.hudCustomStatus)
	if status == "" {
		switch {
		case m.circuitBreaker:
			status = "紧急熔断已开启"
		case speaking:
			status = "正在语音播报"
		case subloopLive && m.state == Reviewing:
			status = "等待确认敏感操作"
		case subloopLive && m.state == Yielding:
			status = "礼让人工键鼠"
		case subloopLive && recording:
			status = "实时全双工对话中"
		case subloopLive && working:
			status = "实时执行桌面操作"
		case recording && mcpListening:
			status = "录音中 · MCP 实时聆听"
		case recording && queued > 0:
			status = fmt.Sprintf("录音中 · 已录 %d 条待取", queued)
		case recording:
			status = "录音中 · 待命聆听"
		case voiceActive && muted:
			status = "麦克风已静音"
		case working:
			status = "正在执行桌面操作"
		default:
			status = "录音已关闭"
		}
	}

	// Lock-free atomic reads from AudioGuard (zero mutexes, zero COM calls).
	var lockActive bool
	var voiceSim float64
	if m.audioGuard != nil {
		lockActive = m.audioGuard.IsVoiceLockActive()
		voiceSim = m.audioGuard.LastSimilarity()
	}

	lvl := 0.0
	if recording {
		lvl = max(0.0, min(1.0, m.micLevel))
	}
	updated := ""
	if !m.hudUpdatedAt.IsZero() {
		updated = m.hudUpdatedAt.UTC().Format(time.RFC3339)
	}
	return HUDState{
		Enabled:          cfg.HUD,
		Visible:          visible,
		Compact:          m.hudCompact,
		Recording:        recording,
		VoiceActive:      voiceActive,
		Muted:            muted,
		Speaking:         speaking,
		Working:          working,
		MCPListening:     mcpListening,
		QueuedCount:      queued,
		SubloopLive:      subloopLive,
		SubloopReady:     subloopReady,
		MicLevel:         lvl,
		SpeakLevel:       speakLvl,
		StatusLabel:      status,
		ModelReply:       m.hudReply,
		LastHeardSummary: m.lastHeard,
		VoiceLockActive:  lockActive,
		VoiceSimilarity:  voiceSim,
		UpdatedAt:        updated,
	}
}

// HUDStatus returns the current desktop floating HUD state snapshot.
func (m *Manager) HUDStatus() HUDState {
	if m == nil {
		return HUDState{}
	}
	cfg := m.currentSettings()
	m.mu.Lock()
	st := m.computeHUDStateLocked(cfg)
	m.mu.Unlock()
	return st
}

func (m *Manager) syncHUD(levelOnly bool) {
	if m == nil {
		return
	}
	cfg := m.currentSettings()
	now := time.Now()

	m.mu.Lock()
	st := m.computeHUDStateLocked(cfg)
	if levelOnly {
		if !st.Visible || now.Sub(m.hudLastLevelPush) < 40*time.Millisecond {
			m.mu.Unlock()
			return
		}
		m.hudLastLevelPush = now
	} else {
		m.hudUpdatedAt = now
		st.UpdatedAt = now.UTC().Format(time.RFC3339)
	}
	m.mu.Unlock()

	hostUpdateHUD(st, m.HandleHUDAction)
}

// SetHUDModelReply updates the model reply text shown in the floating HUD window and (when autoShow is true)
// unhides and expands the floating companion card if SKYDIVE_HUD is enabled.
func (m *Manager) SetHUDModelReply(reply string, autoShow bool) {
	if m == nil {
		return
	}
	clean := strings.TrimSpace(reply)
	if clean == "" && !autoShow {
		return
	}
	m.mu.Lock()
	if clean != "" {
		m.hudReply = clean
		m.hudCompact = false
	}
	m.hudCustomStatus = ""
	if autoShow {
		m.hudDismissed = false
		m.hudVisible = true
	}
	m.hudUpdatedAt = time.Now()
	m.notifyLocked()
	m.mu.Unlock()
	m.syncHUD(false)
}

// SetHUD updates the floating HUD visibility, compact/expanded mode, model reply text, custom status subtitle, or toggles recording.
func (m *Manager) SetHUD(upd HUDUpdate) (Snapshot, error) {
	if m == nil {
		return Snapshot{}, nil
	}
	if upd.Reply != nil || upd.Status != nil || upd.Visible != nil || upd.Compact != nil {
		m.mu.Lock()
		if upd.Reply != nil {
			m.hudReply = strings.TrimSpace(*upd.Reply)
			if m.hudReply != "" && upd.Compact == nil {
				m.hudCompact = false
			}
		}
		if upd.Status != nil {
			m.hudCustomStatus = strings.TrimSpace(*upd.Status)
		}
		if upd.Compact != nil {
			m.hudCompact = *upd.Compact
		}
		if upd.Visible != nil {
			if *upd.Visible {
				m.hudVisible = true
				m.hudDismissed = false
			} else {
				m.hudVisible = false
				m.hudDismissed = true
			}
		} else if upd.Reply != nil && strings.TrimSpace(*upd.Reply) != "" {
			m.hudVisible = true
			m.hudDismissed = false
		}
		m.hudUpdatedAt = time.Now()
		m.notifyLocked()
		m.mu.Unlock()
		m.syncHUD(false)
	}
	if upd.ToggleRecording {
		return m.ToggleHUDRecording()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return m.Status(ctx), nil
}

// ToggleHUDVisibility shows or hides the desktop Skydive floating companion bar (e.g. from the System Tray menu).
func (m *Manager) ToggleHUDVisibility() Snapshot {
	if m == nil {
		return Snapshot{}
	}
	cur := m.HUDStatus()
	next := !cur.Visible
	snap, _ := m.SetHUD(HUDUpdate{Visible: &next})
	return snap
}

// ToggleHUDRecording toggles Skydive microphone recording on or off while keeping the floating HUD visible
// so the user can turn recording on/off repeatedly right from the desktop floating window.
func (m *Manager) ToggleHUDRecording() (Snapshot, error) {
	if m == nil {
		return Snapshot{}, nil
	}
	m.mu.Lock()
	m.hudDismissed = false
	m.hudVisible = true
	m.hudCustomStatus = ""
	subloopLive := m.state != "" && m.state != Idle && m.state != Ended
	subVoice := m.voice
	subMuted := m.muted
	dirVoice := m.directVoice
	dirMuted := m.directMuted
	m.mu.Unlock()

	if subloopLive {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		var snap Snapshot
		if subVoice && !subMuted {
			snap = m.Order(ctx, Order{Do: "voice", On: false})
		} else {
			snap = m.Order(ctx, Order{Do: "voice", On: true})
			if subMuted {
				snap = m.Order(ctx, Order{Do: "mute", On: false})
			}
		}
		m.syncHUD(false)
		return snap, nil
	}

	if dirVoice && !dirMuted {
		snap, err := m.SetDirectVoice(false)
		m.syncHUD(false)
		return snap, err
	}
	if dirVoice && dirMuted {
		snap, err := m.SetDirectMute(false)
		m.syncHUD(false)
		return snap, err
	}
	snap, err := m.SetDirectVoice(true)
	if err != nil {
		m.mu.Lock()
		m.hudReply = "无法开启录音：" + err.Error()
		m.hudCompact = false
		m.notifyLocked()
		m.mu.Unlock()
	}
	m.syncHUD(false)
	return snap, err
}

// ToggleHUDAutonomousMode starts or stops an autonomous full-duplex Live/Magpie desktop session directly from the HUD.
func (m *Manager) ToggleHUDAutonomousMode() {
	if m == nil {
		return
	}
	if m.IsSubloopActive() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = m.Order(ctx, Order{Do: "end", Reason: "hud_stop"})
		cancel()
		m.syncHUD(false)
		return
	}
	voiceOn := true
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := m.Start(ctx, StartRequest{
		Voice:      &voiceOn,
		NewSession: true,
	})
	if err != nil {
		m.mu.Lock()
		m.hudReply = "实时直连未就绪：" + err.Error()
		m.hudCompact = false
		m.hudVisible = true
		m.hudDismissed = false
		m.notifyLocked()
		m.mu.Unlock()
		m.syncHUD(false)
	}
}

// HandleHUDAction processes interactive button clicks and global hotkeys from the native desktop floating HUD window.
func (m *Manager) HandleHUDAction(act HUDAction) {
	if m == nil {
		return
	}
	switch act {
	case HUDActionToggleRecording:
		_, _ = m.ToggleHUDRecording()
	case HUDActionHush:
		m.HushDirectVoice()
	case HUDActionToggleCompact:
		m.mu.Lock()
		m.hudCompact = !m.hudCompact
		m.hudUpdatedAt = time.Now()
		m.notifyLocked()
		m.mu.Unlock()
		m.syncHUD(false)
	case HUDActionToggleAutonomous:
		m.ToggleHUDAutonomousMode()
	case HUDActionHotkeyToggle:
		st := m.HUDStatus()
		if !st.Visible {
			vis := true
			_, _ = m.SetHUD(HUDUpdate{Visible: &vis})
			if !st.Recording {
				_, _ = m.ToggleHUDRecording()
			}
		} else {
			_, _ = m.ToggleHUDRecording()
		}
	case HUDActionClose:
		m.mu.Lock()
		m.hudVisible = false
		m.hudDismissed = true
		m.notifyLocked()
		m.mu.Unlock()
		m.syncHUD(false)
	}
}

func (m *Manager) onEngineSpeechState(speaking bool, text string) {
	if m == nil {
		return
	}
	clean := strings.TrimSpace(text)
	m.mu.Lock()
	m.hudSpeaking = speaking
	if clean != "" {
		m.hudReply = clean
		m.hudCompact = false
	}
	if speaking {
		m.hudCustomStatus = ""
		m.hudDismissed = false
		m.hudVisible = true
	}
	m.notifyLocked()
	m.mu.Unlock()
	m.syncHUD(false)
}
