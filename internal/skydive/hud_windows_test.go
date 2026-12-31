//go:build windows

package skydive

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestRenderHUDSurfaceBGRAAndHitTesting(t *testing.T) {
	// 1. Pure Idle Top-Center Liquid-Glass Capsule Pill (436x46 @ 96 DPI, zero bloated card body when ModelReply=="")
	idleState := HUDState{
		Enabled:     true,
		Visible:     true,
		Recording:   false,
		StatusLabel: "Talk or type",
	}
	bgraIdle, wIdle, hIdle, layoutIdle := RenderHUDSurfaceBGRA(idleState, 96, hudZoneInput, hudZoneNone)
	if len(bgraIdle) != wIdle*hIdle*4 || wIdle != 436 || hIdle != 46 {
		t.Fatalf("expected sleek 436x46 top-center capsule pill when idle, got %dx%d (bytes=%d)", wIdle, hIdle, len(bgraIdle))
	}
	// Outer stadium corner (0,0) must be transparent.
	if bgraIdle[3] != 0 {
		t.Fatalf("expected outer top-left corner pixel (0,0) alpha=0 for capsule pill, got A=%d", bgraIdle[3])
	}
	// Vector Skydive 6-petal emblem around x=14..34, y=13..33 must render bright anti-aliased pixels.
	emblemBright := 0
	for y := 13; y < 33; y++ {
		for x := 14; x < 34; x++ {
			i := (y*wIdle + x) * 4
			if bgraIdle[i] > 170 && bgraIdle[i+1] > 170 && bgraIdle[i+2] > 170 {
				emblemBright++
			}
		}
	}
	if emblemBright < 18 {
		t.Fatalf("expected vector Skydive 6-petal emblem bright pixels on left of capsule, got %d", emblemBright)
	}

	inputMid := layoutIdle.InputBox.Min.Add(layoutIdle.InputBox.Max).Div(2)
	if got := layoutIdle.hitZone(inputMid.X, inputMid.Y); got != hudZoneInput {
		t.Fatalf("expected InputBox center (%d,%d) -> hudZoneInput, got %d", inputMid.X, inputMid.Y, got)
	}
	micMid := layoutIdle.MicBtn.Min.Add(layoutIdle.MicBtn.Max).Div(2)
	if got := layoutIdle.hitZone(micMid.X, micMid.Y); got != hudZoneMicBtn {
		t.Fatalf("expected MicBtn center (%d,%d) -> hudZoneMicBtn, got %d", micMid.X, micMid.Y, got)
	}
	closeMid := layoutIdle.CloseBtn.Min.Add(layoutIdle.CloseBtn.Max).Div(2)
	if got := layoutIdle.hitZone(closeMid.X, closeMid.Y); got != hudZoneCloseBtn {
		t.Fatalf("expected CloseBtn center (%d,%d) -> hudZoneCloseBtn, got %d", closeMid.X, closeMid.Y, got)
	}
	if !layoutIdle.StopBtn.Empty() || !layoutIdle.SendBtn.Empty() {
		t.Fatalf("expected StopBtn & SendBtn to be hidden when idle with empty draft")
	}

	// 2. Interactive "Talk or type" Composer Mode with CJK Draft -> renders Send [↑] button & blinking caret
	_, _, hDraft, layoutDraft := RenderHUDComposerSurfaceBGRA(idleState, 96, hudZoneSendBtn, hudZoneNone, true, "整理下载目录里的发票")
	if hDraft != 46 || layoutDraft.SendBtn.Empty() {
		t.Fatalf("expected 46px capsule with SendBtn visible when typedDraft is non-empty, h=%d send=%v", hDraft, layoutDraft.SendBtn)
	}
	sendMid := layoutDraft.SendBtn.Min.Add(layoutDraft.SendBtn.Max).Div(2)
	if got := layoutDraft.hitZone(sendMid.X, sendMid.Y); got != hudZoneSendBtn {
		t.Fatalf("expected SendBtn center -> hudZoneSendBtn, got %d", sendMid.X)
	}

	// 3. Active Voice Listening + Working Mode -> renders 9-bar waveform + Stop [■] button
	workState := HUDState{
		Enabled:     true,
		Visible:     true,
		Recording:   true,
		VoiceActive: true,
		Working:     true,
		MicLevel:    0.45,
		StatusLabel: "Listening",
		ActionLabel: "Opening Task Manager…",
	}
	_, _, hWork, layoutWork := RenderHUDSurfaceBGRA(workState, 96, hudZoneStopBtn, hudZoneNone)
	if hWork != 46 || layoutWork.StopBtn.Empty() {
		t.Fatalf("expected 46px capsule with StopBtn visible when Working=true, h=%d stop=%v", hWork, layoutWork.StopBtn)
	}
	stopMid := layoutWork.StopBtn.Min.Add(layoutWork.StopBtn.Max).Div(2)
	if got := layoutWork.hitZone(stopMid.X, stopMid.Y); got != hudZoneStopBtn {
		t.Fatalf("expected StopBtn center -> hudZoneStopBtn, got %d", got)
	}

	// 4. Detached Floating Whisper Platter (8px transparent gap below 46px capsule when ModelReply != "")
	whisperState := HUDState{
		Enabled:     true,
		Visible:     true,
		Recording:   true,
		VoiceActive: true,
		Reviewing:   true,
		MicLevel:    0.35,
		ModelReply:  "即将删除 3 个临时压缩包，请确认是否继续。",
	}
	bgraW, wW, hW, layoutW := RenderHUDSurfaceBGRA(whisperState, 96, hudZoneNone, hudZoneNone)
	if hW <= 46+8+36 || layoutW.WhisperTop != 54 {
		t.Fatalf("expected detached whisper platter at y=54 (46px pill + 8px gap), got h=%d whisperTop=%d", hW, layoutW.WhisperTop)
	}
	// Verify the 8px gap at y=49 is 100% transparent (alpha == 0) and hit-tests to hudZoneNone!
	gapMidIdx := (49*wW + wW/2) * 4
	if bgraW[gapMidIdx+3] != 0 {
		t.Fatalf("expected 100%% transparent gap (alpha=0) between capsule and whisper platter at y=49, got A=%d", bgraW[gapMidIdx+3])
	}
	if got := layoutW.hitZone(wW/2, 49); got != hudZoneNone {
		t.Fatalf("expected transparent gap hitZone -> hudZoneNone, got %d", got)
	}
	if layoutW.ApproveBtn.Empty() || layoutW.RejectBtn.Empty() || layoutW.CompactBtn.Empty() {
		t.Fatalf("expected ApproveBtn, RejectBtn, and CompactBtn on Reviewing whisper platter")
	}

	// Multi-line whisper platter at 150% DPI (144) must scale cleanly; Compact=true hides whisper platter back to pure pill.
	longWhisper := HUDState{
		Enabled:    true,
		Visible:    true,
		ModelReply: strings.Repeat("已完成任务整理并归档到桌面文件夹。", 4),
	}
	_, w144, h144, _ := RenderHUDSurfaceBGRA(longWhisper, 144, hudZoneNone, hudZoneNone)
	if w144 <= wW || h144 <= hW {
		t.Fatalf("expected 144-DPI whisper surface (%dx%d) to scale over 96-DPI (%dx%d)", w144, h144, wW, hW)
	}
	longWhisper.Compact = true
	_, _, hCollapsed, _ := RenderHUDSurfaceBGRA(longWhisper, 96, hudZoneNone, hudZoneNone)
	if hCollapsed != 46 {
		t.Fatalf("expected Compact=true to hide detached whisper platter back to 46px capsule, got h=%d", hCollapsed)
	}

	// 5. Verify HUD-typed instruction routing into ListenDirectVoice + low-level hook exemption helpers.
	if gotHeard := normalizeHeardDisplayLine("[voice 1.3s]", 0.892); gotHeard != "语音 1.3秒 · 声纹 89%" {
		t.Fatalf("expected normalized heard summary '语音 1.3秒 · 声纹 89%%', got %q", gotHeard)
	}
	mgr := NewManager(t.TempDir(), func() Settings {
		return Settings{BaseURL: "http://127.0.0.1:39991", HUD: false}
	}, nil)
	defer mgr.Close()
	mgr.SubmitHUDText("帮我把当前窗口截图保存到桌面")
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	lres, err := mgr.ListenDirectVoice(ctx, DirectListenOptions{Timeout: 100 * time.Millisecond})
	if err != nil || !lres.Heard || lres.Utterance == nil || !lres.Utterance.Typed || lres.Utterance.Transcript != "帮我把当前窗口截图保存到桌面" {
		t.Fatalf("expected typed HUD instruction to be delivered via ListenDirectVoice, got res=%+v err=%v", lres, err)
	}

	globalWinHUD.updateAtomicBounds(true, 742, 14, 436, 46)
	defer globalWinHUD.updateAtomicBounds(false, 0, 0, 0, 0)
	if !isPointOnHUDWindow(960, 32) {
		t.Fatalf("expected point inside top-center HUD capsule bounds to be exempted from mouse takeover")
	}
	if isPointOnHUDWindow(500, 500) {
		t.Fatalf("expected point outside HUD bounds not to match")
	}
}
