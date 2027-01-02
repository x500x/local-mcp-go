package skydive

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/x500x/local-mcp-go/internal/skydive/turn"
)

const directTapIdleTimeout = 60 * time.Second

// DisplayView describes one display's desktop bounds and Skydive frame dimensions for MCP callers.
type DisplayView struct {
	ID           uint32 `json:"id"`
	Name         string `json:"name"`
	Main         bool   `json:"main"`
	Rect         Rect   `json:"rect"`
	FrameWidth   int    `json:"frameWidth"`
	FrameHeight  int    `json:"frameHeight"`
	ContentWidth int    `json:"contentWidth"`
	StripWidth   int    `json:"stripWidth"`
}

// ThumbView describes one monitor thumbnail inside Skydive's right-edge multi-display strip.
type ThumbView struct {
	ID uint32 `json:"id"`
	X  int    `json:"x"`
	Y  int    `json:"y"`
	W  int    `json:"w"`
	H  int    `json:"h"`
	On bool   `json:"on"`
}

// GrantsView summarizes OS desktop permission grants for the Skydive subsystem.
type GrantsView struct {
	ScreenRecording string `json:"screenRecording"`
	Accessibility   string `json:"accessibility"`
	Microphone      string `json:"microphone"`
}

// DisplaysTopology reports full multi-display geometry, right-edge strip layout, permissions, and safety guards.
type DisplaysTopology struct {
	Platform           string            `json:"platform"`
	Available          bool              `json:"available"`
	ActiveDisplay      uint32            `json:"activeDisplay"`
	Displays           []DisplayView     `json:"displays"`
	StripThumbs        []ThumbView       `json:"stripThumbs,omitempty"`
	DisplaysSummary    string            `json:"displaysSummary,omitempty"`
	Grants             GrantsView        `json:"grants"`
	MicHealth          MicHardwareHealth `json:"micHealth"`
	ShowsDrawings      bool              `json:"showsDrawings"`
	TapActive          bool              `json:"tapActive"`
	HumanYielding      bool              `json:"humanYielding"`
	CircuitBreaker     bool              `json:"circuitBreaker"`
	CircuitReason      string            `json:"circuitReason,omitempty"`
	McpDirectReady     bool              `json:"mcpDirectReady"`
	McpVoiceReady      bool              `json:"mcpVoiceReady"`
	DirectVoice        bool              `json:"directVoice"`
	QueuedUtterances   int               `json:"queuedUtterances,omitempty"`
	LatestUtteranceSeq int64             `json:"latestUtteranceSeq,omitempty"`
	ModeHint           string            `json:"modeHint,omitempty"`
	HUD                HUDState          `json:"hud"`
	SubloopState       string            `json:"subloopState"`
	SubloopReady       bool              `json:"subloopReady"`
}

// CaptureFrameOptions configures zero-VLM Skydive frame capture with stillness detection and multi-display strip.
type CaptureFrameOptions struct {
	DisplayID          uint32
	IncludeStrip       *bool
	NativeDesktopScale bool
	WaitStill          bool
	Quiet              time.Duration
	Timeout            time.Duration
}

// CapturedFrame holds a settled Skydive frame and its exact coordinate/strip mapping for upstream MCP models.
type CapturedFrame struct {
	Display         uint32      `json:"display"`
	DesktopRect     Rect        `json:"desktopRect"`
	FrameWidth      int         `json:"frameWidth"`
	FrameHeight     int         `json:"frameHeight"`
	ContentWidth    int         `json:"contentWidth"`
	StripWidth      int         `json:"stripWidth"`
	ScaleToDesktopX float64     `json:"scaleToDesktopX"`
	ScaleToDesktopY float64     `json:"scaleToDesktopY"`
	CoordSpace      string      `json:"coordSpace"`
	StripThumbs     []ThumbView `json:"stripThumbs,omitempty"`
	DisplaysSummary string      `json:"displaysSummary,omitempty"`
	WaitedStillMs   int64       `json:"waitedStillMs"`
	MimeType        string      `json:"mimeType"`
	ImageBase64     string      `json:"-"`
}

// InkResult summarizes transparent screen ink overlay drawing via Skydive.
type InkResult struct {
	OK            bool   `json:"ok"`
	Display       uint32 `json:"display"`
	FrameWidth    int    `json:"frameWidth"`
	FrameHeight   int    `json:"frameHeight"`
	DrawnCount    int    `json:"drawnCount"`
	ShowsDrawings bool   `json:"showsDrawings"`
}

func shotWithStripOption(ds []Display, want uint32, includeStrip *bool) (shot, bool) {
	sh, ok := shotOf(ds, want, 0)
	if !ok {
		return shot{}, false
	}
	if includeStrip != nil {
		if *includeStrip {
			sh.all = ds
			sh.frame = FrameBeside(sh.Rect)
		} else {
			sh.all = nil
			sh.frame = FrameFor(sh.Rect)
		}
	}
	return sh, true
}

func applyNativeDesktopScaleOption(sh shot, nativeScale bool) shot {
	if nativeScale && sh.frame.Side == 0 && sh.Rect.W > 0 && sh.Rect.W <= 2560 && sh.Rect.H > 0 && sh.Rect.H <= 1600 {
		sh.frame = Frame{
			W: int(sh.Rect.W + 0.5),
			H: int(sh.Rect.H + 0.5),
		}
	}
	return sh
}

// MapPointToDesktop converts a point (x, y) from Skydive frame coordinates ("frame") or 0..1000 normalized
// coordinates ("normalized_1000") onto global OS desktop pixel coordinates for direct SetCursorPos / click actions.
func (m *Manager) MapPointToDesktop(displayID uint32, includeStrip *bool, nativeScale bool, coordSpace string, x, y float64) (int, int, bool) {
	if m == nil {
		return int(x), int(y), false
	}
	m.mu.Lock()
	_ = m.ensureEngineLocked()
	host := m.host
	m.mu.Unlock()
	if host == nil {
		return int(x), int(y), false
	}
	ds := host.Displays()
	sh, ok := shotWithStripOption(ds, displayID, includeStrip)
	if !ok {
		return int(x), int(y), false
	}
	sh = applyNativeDesktopScaleOption(sh, nativeScale)
	cw := max(1, sh.frame.wide())
	ch := max(1, sh.frame.H)

	switch strings.ToLower(strings.TrimSpace(coordSpace)) {
	case "normalized_1000", "norm1000", "normalized":
		dx := sh.Rect.X + (x/1000.0)*sh.Rect.W
		dy := sh.Rect.Y + (y/1000.0)*sh.Rect.H
		return int(dx + 0.5), int(dy + 0.5), true
	case "frame", "image":
		dx := sh.Rect.X + (x/float64(cw))*sh.Rect.W
		dy := sh.Rect.Y + (y/float64(ch))*sh.Rect.H
		return int(dx + 0.5), int(dy + 0.5), true
	default:
		return int(x), int(y), false
	}
}

func thumbsToViews(ts []Thumb) []ThumbView {
	if len(ts) == 0 {
		return nil
	}
	out := make([]ThumbView, len(ts))
	for i, t := range ts {
		out[i] = ThumbView{
			ID: t.ID,
			X:  t.X,
			Y:  t.Y,
			W:  t.W,
			H:  t.H,
			On: t.On,
		}
	}
	return out
}

func (m *Manager) onDirectUserInput(u UserInput) {
	if m == nil {
		return
	}
	now := time.Now()
	var tripEmergency bool

	m.mu.Lock()
	if u.Kind == UserTyped {
		if u.Code == namedKeys["escape"] {
			if !m.directLastEsc.IsZero() && now.Sub(m.directLastEsc) < time.Second {
				m.directLastEsc = time.Time{}
				tripEmergency = true
			} else {
				m.directLastEsc = now
			}
		}
		if u.Code == namedKeys["period"] && (u.Mods == ModCmd|ModShift || u.Mods == ModControl|ModShift) {
			tripEmergency = true
		}
		m.directKeyed = now
	}
	if u.Kind == UserLetGo {
		m.directPressed = false
		m.directTaken = [2]hand{}
	} else {
		takes := u.Kind.takes()
		m.directPressed = m.directPressed || u.Kind == UserClicked
		for i := range m.directTaken {
			if takes&(1<<i) != 0 {
				m.directTaken[i].last = now
				if q := now.Add(u.Kind.quiet()); q.After(m.directTaken[i].quiet) {
					m.directTaken[i].quiet = q
				}
			}
		}
	}
	m.mu.Unlock()

	if tripEmergency {
		go m.SetCircuitBreaker(true, "emergency_hotkey")
	}
}

// RecordSimUserInput injects a simulated physical user input event for deterministic human-takeover & emergency-hotkey testing.
func (m *Manager) RecordSimUserInput(u UserInput) {
	m.onDirectUserInput(u)
}

func (m *Manager) directHumanYieldingLocked(need Hands, now time.Time) bool {
	if need == 0 {
		return false
	}
	if m.directPressed && need&OnMouse != 0 {
		for _, t := range m.directTaken {
			if now.Before(t.quiet) {
				return true
			}
		}
	}
	for i, t := range m.directTaken {
		if need&(1<<i) != 0 && now.Before(t.quiet) {
			return true
		}
	}
	if need&OnMouse != 0 && !m.directKeyed.IsZero() && now.Before(m.directKeyed.Add(keyedRest)) {
		return true
	}
	return false
}

// EnsureHumanTap lazily arms the OS low-level mouse/keyboard hook so direct `computer` calls yield to human takeover.
func (m *Manager) EnsureHumanTap() {
	if m == nil {
		return
	}
	m.mu.Lock()
	_ = m.ensureEngineLocked()
	host := m.host
	already := m.tapActive
	sessionLive := m.state != "" && m.state != Idle && m.state != Ended
	if m.tapIdleTimer != nil {
		m.tapIdleTimer.Reset(directTapIdleTimeout)
	}
	m.mu.Unlock()

	if already || sessionLive || host == nil {
		return
	}
	if err := host.StartTap(); err != nil {
		return
	}
	m.mu.Lock()
	m.tapActive = true
	if m.tapIdleTimer != nil {
		m.tapIdleTimer.Stop()
	}
	m.tapIdleTimer = time.AfterFunc(directTapIdleTimeout, func() {
		m.StopHumanTap()
	})
	m.mu.Unlock()
}

// StopHumanTap releases any direct-mode OS input tap when no sub-loop session owns it.
func (m *Manager) StopHumanTap() {
	if m == nil {
		return
	}
	m.mu.Lock()
	if m.tapIdleTimer != nil {
		m.tapIdleTimer.Stop()
		m.tapIdleTimer = nil
	}
	wasTap := m.tapActive
	m.tapActive = false
	sessionLive := m.state != "" && m.state != Idle && m.state != Ended
	host := m.host
	m.mu.Unlock()

	if wasTap && !sessionLive && host != nil {
		host.StopTap()
	}
}

// SetCircuitBreaker trips or clears the subsystem emergency circuit breaker.
// When tripped, any active sub-loop is halted immediately, held keys/buttons are released, and screen ink is cleared.
func (m *Manager) SetCircuitBreaker(tripped bool, reason string) Snapshot {
	if m == nil {
		return Snapshot{}
	}
	m.mu.Lock()
	eng := m.ensureEngineLocked()
	host := m.host
	m.circuitBreaker = tripped
	if tripped {
		m.circuitReason = cmp.Or(strings.TrimSpace(reason), "manual_circuit_breaker")
		m.circuitAt = time.Now()
		m.directInkShown = false
		m.hudVisible = false
		m.hudSpeaking = false
	} else {
		m.circuitReason = ""
		m.circuitAt = time.Time{}
		m.directTaken = [2]hand{}
		m.directPressed = false
		m.directKeyed = time.Time{}
	}
	m.notifyLocked()
	m.mu.Unlock()

	if tripped {
		m.record.Add("circuit breaker tripped (%s)", cmp.Or(strings.TrimSpace(reason), "manual"))
		m.stopDirectVoiceAndHush()
		if eng != nil {
			eng.Do(Order{Do: "end", Reason: "circuit_breaker"})
		}
		if host != nil {
			host.ClearDrawings()
			host.LetGo()
		}
	} else {
		m.record.Add("circuit breaker cleared")
	}
	m.syncHUD(false)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return m.Status(ctx)
}

// CheckDirectGuard verifies that the emergency circuit breaker is not tripped and (when yieldOnHuman is true)
// that the physical user is not actively operating the needed mouse/keyboard device.
func (m *Manager) CheckDirectGuard(need Hands, yieldOnHuman bool) error {
	if m == nil {
		return nil
	}
	if yieldOnHuman && need != 0 {
		m.EnsureHumanTap()
	}
	now := time.Now()
	m.mu.Lock()
	cb := m.circuitBreaker
	cbReason := m.circuitReason
	yielding := yieldOnHuman && need != 0 && (m.state == Yielding || m.directHumanYieldingLocked(need, now))
	m.mu.Unlock()

	if cb {
		why := cmp.Or(cbReason, "manual_circuit_breaker")
		return &CommandError{
			Code:    "circuit_breaker",
			Message: fmt.Sprintf("SKYDIVE_CIRCUIT_BREAKER: desktop subsystem halted (%s); clear circuit breaker in /admin -> Skydive 子系统", why),
		}
	}
	if yielding {
		return &CommandError{
			Code:    byUser,
			Message: "HUMAN_TAKEOVER_YIELD: user is actively using the mouse or keyboard; yielding desktop control",
		}
	}
	return nil
}

// SubsystemTopology returns multi-display geometry, Skydive frame/strip coordinates, OS grants, and safety state.
func (m *Manager) SubsystemTopology(ctx context.Context) DisplaysTopology {
	if m == nil {
		return DisplaysTopology{Platform: PlatformName()}
	}
	snap := m.Status(ctx)
	ds := snap.Displays
	if len(ds) == 0 {
		m.mu.Lock()
		host := m.host
		m.mu.Unlock()
		if host != nil {
			ds = host.Displays()
		}
	}
	sh, hasShot := shotOf(ds, snap.Settings.Display, 0)
	views := make([]DisplayView, 0, len(ds))
	for _, d := range ds {
		f := FrameFor(d.Rect)
		if len(ds) > 1 {
			f = FrameBeside(d.Rect)
		}
		views = append(views, DisplayView{
			ID:           d.ID,
			Name:         d.Name,
			Main:         d.Main,
			Rect:         d.Rect,
			FrameWidth:   f.W,
			FrameHeight:  f.H,
			ContentWidth: f.wide(),
			StripWidth:   f.Side,
		})
	}
	var thumbs []ThumbView
	var summary string
	var activeID uint32
	if hasShot {
		activeID = sh.ID
		thumbs = thumbsToViews(sh.thumbs(sh.frame))
		if len(sh.all) > 1 {
			summary = strings.TrimSpace(sh.list())
		}
	}
	grants := GrantsView{ScreenRecording: "not_asked", Accessibility: "not_asked", Microphone: "not_asked"}
	if len(snap.Grants) >= 3 {
		grants = GrantsView{
			ScreenRecording: snap.Grants[0],
			Accessibility:   snap.Grants[1],
			Microphone:      snap.Grants[2],
		}
	}
	return DisplaysTopology{
		Platform:           snap.Platform,
		Available:          snap.Available,
		ActiveDisplay:      activeID,
		Displays:           views,
		StripThumbs:        thumbs,
		DisplaysSummary:    summary,
		Grants:             grants,
		MicHealth:          snap.MicHealth,
		ShowsDrawings:      snap.ShowsDrawings,
		TapActive:          snap.TapActive,
		HumanYielding:      snap.HumanYielding,
		CircuitBreaker:     snap.CircuitBreaker,
		CircuitReason:      snap.CircuitReason,
		McpDirectReady:     snap.McpDirectReady,
		McpVoiceReady:      snap.McpVoiceReady,
		DirectVoice:        snap.DirectVoice,
		QueuedUtterances:   snap.QueuedUtterances,
		LatestUtteranceSeq: snap.LatestUtteranceSeq,
		ModeHint:           snap.ModeHint,
		HUD:                snap.HUD,
		SubloopState:       snap.State,
		SubloopReady:       snap.MagpieDetected || strings.TrimSpace(snap.Settings.Model) != "",
	}
}

// CaptureStillFrame captures a Skydive desktop frame with optional visual stillness waiting and right-edge multi-display strip.
func (m *Manager) CaptureStillFrame(ctx context.Context, opts CaptureFrameOptions) (CapturedFrame, error) {
	if m == nil {
		return CapturedFrame{}, errors.New("skydive subsystem not initialized")
	}
	m.EnsureHumanTap()

	m.directMu.Lock()
	defer m.directMu.Unlock()

	m.mu.Lock()
	_ = m.ensureEngineLocked()
	host := m.host
	sessionLive := m.state != "" && m.state != Idle && m.state != Ended
	m.mu.Unlock()
	if host == nil {
		return CapturedFrame{}, errors.New("skydive host unavailable")
	}

	ds := host.Displays()
	sh, ok := shotWithStripOption(ds, opts.DisplayID, opts.IncludeStrip)
	if !ok {
		return CapturedFrame{}, errors.New("no display detected")
	}
	if !sessionLive {
		sh = applyNativeDesktopScaleOption(sh, opts.NativeDesktopScale)
	}
	thumbs := sh.thumbs(sh.frame)
	if !sessionLive {
		if err := m.ensureWarmScreenDirectLocked(host, sh, thumbs); err != nil {
			return CapturedFrame{}, err
		}
	}

	quiet := opts.Quiet
	timeout := opts.Timeout
	if !opts.WaitStill {
		quiet = 0
		timeout = 0
	} else {
		if quiet <= 0 {
			quiet = 80 * time.Millisecond
		}
		if timeout <= 0 {
			timeout = 900 * time.Millisecond
		}
	}
	started := time.Now()
	jpg, _, err := host.Still(ctx, quiet, timeout)
	if err != nil {
		return CapturedFrame{}, err
	}
	if len(jpg) == 0 {
		return CapturedFrame{}, errors.New("empty frame returned from display capture")
	}
	if m.privacy != nil && m.privacy.Enabled != nil && m.privacy.Enabled() && m.privacy.MaskJPEG != nil {
		jpg = m.privacy.MaskJPEG(jpg)
	}
	var summary string
	if len(sh.all) > 1 {
		summary = strings.TrimSpace(sh.list())
	}
	cw := max(1, sh.frame.wide())
	ch := max(1, sh.frame.H)
	scaleX := sh.Rect.W / float64(cw)
	scaleY := sh.Rect.H / float64(ch)
	coordSpace := "skydive_frame"
	if sh.frame.Side == 0 && sh.Rect.X == 0 && sh.Rect.Y == 0 && int(sh.Rect.W+0.5) == cw && int(sh.Rect.H+0.5) == ch {
		coordSpace = "desktop_1to1"
		scaleX = 1.0
		scaleY = 1.0
	}
	return CapturedFrame{
		Display:         sh.ID,
		DesktopRect:     sh.Rect,
		FrameWidth:      sh.frame.W,
		FrameHeight:     sh.frame.H,
		ContentWidth:    cw,
		StripWidth:      sh.frame.Side,
		ScaleToDesktopX: float64(int(scaleX*10000+0.5)) / 10000,
		ScaleToDesktopY: float64(int(scaleY*10000+0.5)) / 10000,
		CoordSpace:      coordSpace,
		StripThumbs:     thumbsToViews(thumbs),
		DisplaysSummary: summary,
		WaitedStillMs:   time.Since(started).Milliseconds(),
		MimeType:        turn.StillType,
		ImageBase64:     base64.StdEncoding.EncodeToString(jpg),
	}, nil
}

// PrewarmScreen starts or refreshes the idle-expiring 25 FPS warm desktop capture tap in the background
// so an upcoming listen/compound frame capture completes in ~15ms with zero cold-start wait.
func (m *Manager) PrewarmScreen(displayID uint32, includeStrip *bool, nativeDesktopScale bool) {
	if m == nil {
		return
	}
	m.directMu.Lock()
	defer m.directMu.Unlock()

	m.mu.Lock()
	_ = m.ensureEngineLocked()
	host := m.host
	sessionLive := m.state != "" && m.state != Idle && m.state != Ended
	m.mu.Unlock()
	if host == nil || sessionLive {
		return
	}
	ds := host.Displays()
	sh, ok := shotWithStripOption(ds, displayID, includeStrip)
	if !ok {
		return
	}
	sh = applyNativeDesktopScaleOption(sh, nativeDesktopScale)
	_ = m.ensureWarmScreenDirectLocked(host, sh, sh.thumbs(sh.frame))
}

// DrawInk renders 1..32 transparent click-through screen annotation commands onto the target display
// using 1:1 native desktop coordinates (matching screenshot & uiContext).
func (m *Manager) DrawInk(ctx context.Context, rawCommands []json.RawMessage, displayID uint32) (InkResult, error) {
	return m.DrawInkInCoordSpace(ctx, rawCommands, displayID, "desktop")
}

// DrawInkInCoordSpace renders 1..32 transparent click-through screen annotation commands onto the target display
// in the requested coordinate space ("desktop" 1:1 pixels, "frame" scaled Skydive frame, or "normalized_1000").
func (m *Manager) DrawInkInCoordSpace(ctx context.Context, rawCommands []json.RawMessage, displayID uint32, coordSpace string) (InkResult, error) {
	if m == nil {
		return InkResult{}, errors.New("skydive subsystem not initialized")
	}
	if len(rawCommands) == 0 {
		return InkResult{}, errors.New("at least one drawing command is required")
	}
	if err := m.CheckDirectGuard(0, false); err != nil {
		return InkResult{}, err
	}
	_ = ctx

	m.mu.Lock()
	_ = m.ensureEngineLocked()
	host := m.host
	m.mu.Unlock()
	if host == nil {
		return InkResult{}, errors.New("skydive host unavailable")
	}

	ds := host.Displays()
	sh, ok := shotOf(ds, displayID, 0)
	if !ok {
		return InkResult{}, errors.New("no display detected")
	}
	cs := strings.ToLower(strings.TrimSpace(coordSpace))
	drawFrame := sh.frame
	switch cs {
	case "frame", "image":
		// Keep scaled Skydive frame coordinates (e.g. 1280x720)
	case "normalized_1000", "norm1000", "normalized":
		drawFrame = Frame{W: 1000, H: 1000, Display: sh.Rect}
	default:
		// Default "desktop": 1:1 display pixel coordinates matching native screenshot & uiContext
		drawFrame = Frame{
			W:       max(1, int(sh.Rect.W+0.5)),
			H:       max(1, int(sh.Rect.H+0.5)),
			Display: sh.Rect,
		}
	}

	drawnCount := 0
	cleared := false
	for i, raw := range rawCommands {
		norm := normalizeCommandType(raw)
		cmd, err := ParseCommand(norm)
		if err != nil {
			return InkResult{}, fmt.Errorf("ink command[%d]: %w", i, err)
		}
		if cmd.Kind() == "annotations.clear" || cmd.Kind() == "clear" {
			host.ClearDrawings()
			cleared = true
			drawnCount = 0
			continue
		}
		if !IsDrawing(cmd) {
			return InkResult{}, fmt.Errorf("ink command[%d]: %q is not a drawing command", i, cmd.Type)
		}
		if err := host.Draw(cmd, drawFrame); err != nil {
			return InkResult{}, fmt.Errorf("ink command[%d]: %w", i, err)
		}
		drawnCount++
	}

	m.mu.Lock()
	if cleared && drawnCount == 0 {
		m.directInkShown = false
	} else if drawnCount > 0 {
		m.directInkShown = true
	}
	shows := m.shows || m.directInkShown
	m.notifyLocked()
	m.mu.Unlock()

	return InkResult{
		OK:            true,
		Display:       sh.ID,
		FrameWidth:    drawFrame.W,
		FrameHeight:   drawFrame.H,
		DrawnCount:    drawnCount,
		ShowsDrawings: shows,
	}, nil
}

// ClearInk removes all transparent screen overlay annotations immediately.
func (m *Manager) ClearInk() Snapshot {
	if m == nil {
		return Snapshot{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return m.Order(ctx, Order{Do: "clear"})
}
