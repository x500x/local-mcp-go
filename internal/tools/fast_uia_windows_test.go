//go:build windows

package tools

import (
	"context"
	"testing"
	"time"
)

func TestFastUIADaemonLiveScanAndDedup(t *testing.T) {
	defer CloseFastUIA()

	// 1. Verify PrioritizeAndDedupScreenText keeps active-window phrases first and removes UIA duplicates.
	uia := []FastUIAElement{
		{ID: "e1", Role: "button", Name: "发送", ClickX: 800, ClickY: 600},
		{ID: "e2", Role: "edit", Name: "搜索", ClickX: 300, ClickY: 80},
	}
	ocr := []ScreenTextItem{
		{Text: "桌面背景图标", ClickX: 40, ClickY: 40},
		{Text: "发送", ClickX: 805, ClickY: 602}, // duplicate of e1
		{Text: "正文报错行123", ClickX: 500, ClickY: 350},
		{Text: "正文按钮补充", ClickX: 520, ClickY: 420},
	}
	got := PrioritizeAndDedupScreenText(ocr, 200, 50, 900, 700, uia, 3)
	if len(got) != 3 {
		t.Fatalf("expected 3 prioritized OCR items (1 dup removed), got %d: %+v", len(got), got)
	}
	if got[0].Text != "正文报错行123" || got[1].Text != "正文按钮补充" || got[2].Text != "桌面背景图标" {
		t.Fatalf("expected active-window OCR items first before background item, got %+v", got)
	}

	// 2. Verify live persistent C# UIA daemon boots cleanly and runs fast warm scans on the active Windows desktop.
	ctx1, cancel1 := context.WithTimeout(context.Background(), 9*time.Second)
	snap1 := CaptureFastUIAWindow(ctx1, 0, 60)
	cancel1()
	if snap1 == nil || !snap1.OK {
		t.Fatalf("cold CaptureFastUIAWindow failed: %+v", snap1)
	}
	t.Logf("Cold FastUIA scan: hwnd=%d process=%q title=%q elements=%d visited=%d elapsed=%dms",
		snap1.HWND, snap1.Process, snap1.Title, len(snap1.Elements), snap1.VisitedNodes, snap1.ElapsedMs)

	tWarm := time.Now()
	ctx2, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
	snap2 := CaptureFastUIAWindow(ctx2, snap1.HWND, 60)
	cancel2()
	warmWallMs := time.Since(tWarm).Milliseconds()
	if snap2 == nil || !snap2.OK {
		t.Fatalf("warm CaptureFastUIAWindow failed: %+v", snap2)
	}
	t.Logf("Warm FastUIA scan: wallMs=%d workerElapsedMs=%d elements=%d visited=%d focused=%v",
		warmWallMs, snap2.ElapsedMs, len(snap2.Elements), snap2.VisitedNodes, snap2.Focused != nil)
	if warmWallMs > 600 {
		t.Fatalf("expected warm FastUIA wall time <= 600ms, got %dms", warmWallMs)
	}

	if len(snap2.Elements) > 0 {
		el, hwnd, ok := LookupCachedFastUIAElement(snap2.Elements[0].ID, "")
		if !ok || hwnd != snap2.HWND || el.ID != snap2.Elements[0].ID {
			t.Fatalf("LookupCachedFastUIAElement(%q) failed: ok=%v hwnd=%d el=%+v", snap2.Elements[0].ID, ok, hwnd, el)
		}
	}
}
