//go:build windows

package skydive

import (
	"strings"
	"testing"
)

func TestRenderHUDSurfaceBGRAAndHitTesting(t *testing.T) {
	shortState := HUDState{
		Enabled:         true,
		Visible:         true,
		Recording:       true,
		VoiceActive:     true,
		Speaking:        true,
		MicLevel:        0.42,
		StatusLabel:     "模型播报中",
		ModelReply:      "好的，正在帮你打开设置。",
		VoiceLockActive: true,
	}
	bgraShort, wShort, hShort, layoutShort := RenderHUDSurfaceBGRA(shortState, 96, hudZoneMicBtn, hudZoneNone)
	if len(bgraShort) != wShort*hShort*4 || wShort < 400 || hShort < 95 {
		t.Fatalf("unexpected short HUD surface dimensions: %dx%d (bytes=%d)", wShort, hShort, len(bgraShort))
	}

	// Outer corner (0,0) must be transparent outside the 14px rounded corner radius.
	if bgraShort[3] != 0 {
		t.Fatalf("expected outer top-left corner pixel (0,0) alpha=0 for rounded card, got A=%d", bgraShort[3])
	}

	// Hit-testing must resolve Mic toggle button, Hush button (when Speaking=true), Close button, and Drag area.
	micMid := layoutShort.MicBtn.Min.Add(layoutShort.MicBtn.Max).Div(2)
	if got := layoutShort.hitZone(micMid.X, micMid.Y); got != hudZoneMicBtn {
		t.Fatalf("expected MicBtn center (%d,%d) -> hudZoneMicBtn, got %d", micMid.X, micMid.Y, got)
	}
	hushMid := layoutShort.HushBtn.Min.Add(layoutShort.HushBtn.Max).Div(2)
	if got := layoutShort.hitZone(hushMid.X, hushMid.Y); got != hudZoneHushBtn {
		t.Fatalf("expected HushBtn center (%d,%d) -> hudZoneHushBtn, got %d", hushMid.X, hushMid.Y, got)
	}
	closeMid := layoutShort.CloseBtn.Min.Add(layoutShort.CloseBtn.Max).Div(2)
	if got := layoutShort.hitZone(closeMid.X, closeMid.Y); got != hudZoneCloseBtn {
		t.Fatalf("expected CloseBtn center (%d,%d) -> hudZoneCloseBtn, got %d", closeMid.X, closeMid.Y, got)
	}
	if got := layoutShort.hitZone(24, hShort-18); got != hudZoneDrag {
		t.Fatalf("expected body point -> hudZoneDrag, got %d", got)
	}

	// Verify white text glyph pixels were composited onto the dark card body without leaving alpha=0 holes.
	brightTextPixels := 0
	for y := 48; y < hShort-8; y++ {
		for x := 14; x < wShort-14; x++ {
			i := (y*wShort + x) * 4
			b, g, r, a := bgraShort[i], bgraShort[i+1], bgraShort[i+2], bgraShort[i+3]
			if a < 220 {
				t.Fatalf("detected alpha hole inside card body at (%d,%d): A=%d", x, y, a)
			}
			if r > 160 && g > 160 && b > 160 {
				brightTextPixels++
			}
		}
	}
	if brightTextPixels < 30 {
		t.Fatalf("expected GDI Microsoft YaHei UI CJK text pixels in reply body, got only %d bright pixels", brightTextPixels)
	}

	// Multi-line reply at 150% DPI (144) must expand card width & height proportionally and hide HushBtn when Speaking=false.
	longState := HUDState{
		Enabled:          true,
		Visible:          true,
		Recording:        false,
		StatusLabel:      "录音已关闭",
		LastHeardSummary: "[voice 2.4s]",
		ModelReply:       strings.Repeat("已为您完成本机配置文件检查与编译构建，所有测试均已通过。点击右上角按钮可随时重新开启语音对话。", 3),
	}
	_, wLong, hLong, layoutLong := RenderHUDSurfaceBGRA(longState, 144, hudZoneNone, hudZoneNone)
	if wLong <= wShort || hLong <= hShort+60 {
		t.Fatalf("expected 144-DPI multi-line HUD (%dx%d) to expand over 96-DPI single-line (%dx%d)", wLong, hLong, wShort, hShort)
	}
	if !layoutLong.HushBtn.Empty() {
		t.Fatalf("expected HushBtn to be hidden when Speaking=false")
	}

	// Verify atomic HUD screen bounds exemption helper for low-level mouse takeover hook.
	globalWinHUD.updateAtomicBounds(true, 1200, 820, 436, 140)
	defer globalWinHUD.updateAtomicBounds(false, 0, 0, 0, 0)
	if !isPointOnHUDWindow(1350, 880) {
		t.Fatalf("expected point inside HUD screen bounds to be exempted from mouse takeover")
	}
	if isPointOnHUDWindow(500, 500) {
		t.Fatalf("expected point outside HUD screen bounds not to match")
	}

	// Verify Compact Capsule Pill Mode (st.Compact=true) and Autonomous Mode button hit-testing + heard display normalization.
	if gotHeard := normalizeHeardDisplayLine("[voice 1.3s]", 0.892); gotHeard != "语音 1.3秒 · 声纹 89%" {
		t.Fatalf("expected normalized Chinese heard summary '语音 1.3秒 · 声纹 89%%', got %q", gotHeard)
	}
	pillState := HUDState{
		Enabled:     true,
		Visible:     true,
		Compact:     true,
		Recording:   true,
		VoiceActive: true,
		Speaking:    true,
		SpeakLevel:  0.65,
		StatusLabel: "正在语音播报",
		ModelReply:  "正在打开任务管理器",
	}
	bgraPill, wPill, hPill, layoutPill := RenderHUDSurfaceBGRA(pillState, 96, hudZoneCompactBtn, hudZoneNone)
	if len(bgraPill) != wPill*hPill*4 || hPill != 48 || wPill < 380 {
		t.Fatalf("unexpected compact capsule pill dimensions: %dx%d", wPill, hPill)
	}
	if bgraPill[3] != 0 {
		t.Fatalf("expected capsule pill corner (0,0) alpha=0, got %d", bgraPill[3])
	}
	compMid := layoutPill.CompactBtn.Min.Add(layoutPill.CompactBtn.Max).Div(2)
	if got := layoutPill.hitZone(compMid.X, compMid.Y); got != hudZoneCompactBtn {
		t.Fatalf("expected CompactBtn center -> hudZoneCompactBtn, got %d", got)
	}

	autoCardState := HUDState{
		Enabled:      true,
		Visible:      true,
		Recording:    true,
		SubloopReady: true,
		SubloopLive:  true,
		StatusLabel:  "实时全双工对话中",
	}
	_, _, _, layoutAuto := RenderHUDSurfaceBGRA(autoCardState, 96, hudZoneAutoBtn, hudZoneNone)
	if layoutAuto.AutoBtn.Empty() {
		t.Fatalf("expected AutoBtn ([⚡ 实时中]) to be rendered when SubloopReady=true and Speaking=false")
	}
	autoMid := layoutAuto.AutoBtn.Min.Add(layoutAuto.AutoBtn.Max).Div(2)
	if got := layoutAuto.hitZone(autoMid.X, autoMid.Y); got != hudZoneAutoBtn {
		t.Fatalf("expected AutoBtn center -> hudZoneAutoBtn, got %d", got)
	}
}
