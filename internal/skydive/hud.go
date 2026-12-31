package skydive

import (
	"context"
	"strings"
	"time"
)

// HUDAction identifies an interactive button click inside the desktop Skydive floating HUD window.
type HUDAction int

const (
	HUDActionToggleRecording HUDAction = iota + 1
	HUDActionHush
	HUDActionClose
)

// HUDState describes the current observable state of the desktop Skydive floating HUD overlay.
type HUDState struct {
	Enabled          bool    `json:"enabled"`
	Visible          bool    `json:"visible"`
	Recording        bool    `json:"recording"`
	VoiceActive      bool    `json:"voiceActive"`
	Muted            bool    `json:"muted"`
	Speaking         bool    `json:"speaking"`
	Working          bool    `json:"working"`
	MicLevel         float64 `json:"micLevel"`
	StatusLabel      string  `json:"statusLabel"`
	ModelReply       string  `json:"modelReply,omitempty"`
	LastHeardSummary string  `json:"lastHeard,omitempty"`
	VoiceLockActive  bool    `json:"voiceLockActive"`
	UpdatedAt        string  `json:"updatedAt,omitempty"`
}

// HUDUpdate specifies fields to update on the Skydive floating HUD window.
type HUDUpdate struct {
	Visible         *bool
	Reply           *string
	Status          *string
	ToggleRecording bool
}

func (m *Manager) computeHUDStateLocked(cfg Settings) HUDState {
	subloopLive := m.state != "" && m.state != Idle && m.state != Ended
	voiceActive := (subloopLive && m.voice) || (!subloopLive && m.directVoice)
	muted := (subloopLive && m.muted) || (!subloopLive && m.directMuted)
	recording := voiceActive && !muted
	speaking := m.hudSpeaking && (m.eng == nil || m.eng.IsSpeakingAloud())
	if m.hudSpeaking && !speaking {
		m.hudSpeaking = false
	}
	working := subloopLive && (m.state == Connecting || m.state == Working || m.state == Reviewing)

	autoActive := voiceActive || speaking || subloopLive
	visible := cfg.HUD && !m.circuitBreaker && (m.hudVisible || (!m.hudDismissed && autoActive))

	status := strings.TrimSpace(m.hudCustomStatus)
	if status == "" {
		switch {
		case m.circuitBreaker:
			status = "紧急熔断已开启"
		case speaking:
			status = "模型播报中"
		case subloopLive && m.state == Reviewing:
			status = "等待确认敏感操作"
		case subloopLive && m.state == Yielding:
			status = "礼让人工键鼠操作"
		case recording:
			status = "录音中 · 正在聆听"
		case voiceActive && muted:
			status = "麦克风已静音"
		case working:
			status = "正在执行桌面操作"
		default:
			status = "录音已关闭"
		}
	}

	var lockActive bool
	if m.audioGuard != nil {
		lockActive = m.audioGuard.Telemetry().VoiceLockActive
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
		Recording:        recording,
		VoiceActive:      voiceActive,
		Muted:            muted,
		Speaking:         speaking,
		Working:          working,
		MicLevel:         lvl,
		StatusLabel:      status,
		ModelReply:       m.hudReply,
		LastHeardSummary: m.lastHeard,
		VoiceLockActive:  lockActive,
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
		if !st.Visible || now.Sub(m.hudLastLevelPush) < 75*time.Millisecond {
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
// unhides the floating HUD window if SKYDIVE_HUD is enabled.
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

// SetHUD updates the floating HUD visibility, model reply text, custom status subtitle, or toggles recording.
func (m *Manager) SetHUD(upd HUDUpdate) (Snapshot, error) {
	if m == nil {
		return Snapshot{}, nil
	}
	if upd.Reply != nil || upd.Status != nil || upd.Visible != nil {
		m.mu.Lock()
		if upd.Reply != nil {
			m.hudReply = strings.TrimSpace(*upd.Reply)
		}
		if upd.Status != nil {
			m.hudCustomStatus = strings.TrimSpace(*upd.Status)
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
		m.notifyLocked()
		m.mu.Unlock()
	}
	m.syncHUD(false)
	return snap, err
}

// HandleHUDAction processes interactive button clicks from the native desktop floating HUD window.
func (m *Manager) HandleHUDAction(act HUDAction) {
	if m == nil {
		return
	}
	switch act {
	case HUDActionToggleRecording:
		_, _ = m.ToggleHUDRecording()
	case HUDActionHush:
		m.HushDirectVoice()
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
