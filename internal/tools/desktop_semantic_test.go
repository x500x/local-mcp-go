package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/x500x/local-mcp-go/internal/core"
	"github.com/x500x/local-mcp-go/internal/skydive"
)

func TestCompactDesktopViewDiffAndSemanticElementActions(t *testing.T) {
	resetDesktopDiffStateForTest()

	snap1 := &FastUIASnapshot{
		OK:        true,
		Engine:    "win-uia-fast-daemon",
		HWND:      4242,
		Process:   "msedge.exe",
		Title:     "GitHub - Microsoft Edge",
		ElapsedMs: 31,
		Focused: &FastUIAElement{
			ID:       "e2",
			Role:     "edit",
			Name:     "搜索",
			Value:    "local-mcp",
			ValueLen: 9,
			States:   []string{"focused"},
			ClickX:   420,
			ClickY:   95,
		},
		Elements: []FastUIAElement{
			{ID: "e1", Role: "button", Name: "刷新", ClickX: 88, ClickY: 52, Patterns: []string{"invoke"}},
			{ID: "e2", Role: "edit", Name: "搜索", Value: "local-mcp", ValueLen: 9, States: []string{"focused"}, ClickX: 420, ClickY: 95, Patterns: []string{"value"}},
			{ID: "e3", Role: "button", Name: "发送", ClickX: 820, ClickY: 610, Patterns: []string{"invoke"}},
		},
	}

	ocr1 := []ScreenTextItem{
		{Text: "发送", ClickX: 822, ClickY: 612},           // duplicate of e3
		{Text: "502 Bad Gateway", ClickX: 600, ClickY: 420}, // unique active-window error text
	}
	recent := []skydive.LocalReflexRecord{
		{Seq: 4, Heard: "打开浏览器", Action: "open_target", Summary: "✓ 已打开: 浏览器 (18ms)", ElapsedMs: 18},
	}

	v1 := buildCompactDesktopView(nil, snap1, ocr1, recent)
	if v1 == nil || len(v1.Elements) != 3 {
		t.Fatalf("expected 3 compact UIA elements, got %+v", v1)
	}
	if !strings.Contains(v1.Elements[1], "e2|edit|搜索|420,95|focused|val=local-mcp") {
		t.Fatalf("unexpected compact element formatting: %q", v1.Elements[1])
	}
	if len(v1.ExtraOCR) != 1 || !strings.Contains(v1.ExtraOCR[0], "502 Bad Gateway @600,420") {
		t.Fatalf("expected deduplicated extraOCR containing only non-UIA text, got %+v", v1.ExtraOCR)
	}
	if len(v1.RecentLocalActions) != 1 || v1.RecentLocalActions[0].Action != "open_target" {
		t.Fatalf("expected recentLocalActions preserved in desktopView, got %+v", v1.RecentLocalActions)
	}

	// Second snapshot with value change + newly appeared dialog button "确认" MUST emit semantic diff!
	snap2 := *snap1
	snap2.Focused = &FastUIAElement{ID: "e2", Role: "edit", Name: "搜索", Value: "skydive fast uia", ValueLen: 16, States: []string{"focused"}}
	snap2.Elements = append(append([]FastUIAElement{}, snap1.Elements...),
		FastUIAElement{ID: "e4", Role: "button", Name: "确认", ClickX: 900, ClickY: 500, Patterns: []string{"invoke"}},
	)
	v2 := buildCompactDesktopView(nil, &snap2, nil, nil)
	if v2 == nil || v2.Diff == nil || !v2.Diff.ValueChanged || len(v2.Diff.AddedElements) != 1 || !strings.Contains(v2.Diff.AddedElements[0], "确认") {
		t.Fatalf("expected semantic diff with ValueChanged=true and AddedElements=['e4:确认'], got %+v", v2)
	}

	// Verify semantic click_element and fill_element execute cleanly via FastUIA hooks with verified=true
	var gotAct FastUIAActRequest
	SetFastUIAHooksForTest(
		func(_ context.Context, _ int64, _ int) *FastUIASnapshot { return snap1 },
		func(_ context.Context, req FastUIAActRequest) *FastUIAActResult {
			gotAct = req
			if req.Action == "invoke" {
				return &FastUIAActResult{OK: true, Action: "invoke", ID: req.ID, Role: "button", Name: "发送", Method: "uia_invoke", Verified: true, ClickX: 820, ClickY: 610}
			}
			return &FastUIAActResult{OK: true, Action: "set_value", ID: req.ID, Role: "edit", Name: "搜索", Method: "uia_value", Verified: true, ActualValuePreview: req.Value, ActualValueLen: len(req.Value)}
		},
	)
	defer SetFastUIAHooksForTest(nil, nil)

	tmp := t.TempDir()
	cfg := core.NewRuntimeConfigWithOverrides(tmp, map[string]string{
		"LOCAL_CONTROL_ROOTS": tmp,
		"ALLOW_GUI":           "1",
		"ALLOW_SCREENSHOT":    "1",
	})
	noopLegacy := func(_ string, _ map[string]any) core.ToolResult {
		return core.JSONResult(map[string]any{"ok": true})
	}
	noopPin := func(m map[string]any) map[string]any { return m }

	clickRes := executeSemanticClickElement(cfg, nil, noopLegacy, noopPin, map[string]any{"element_id": "e3"})
	if clickRes.IsError {
		t.Fatalf("executeSemanticClickElement error: %+v", clickRes)
	}
	var clickOut map[string]any
	if err := json.Unmarshal([]byte(clickRes.Content[0].Text), &clickOut); err != nil {
		t.Fatalf("unmarshal click_element result: %v", err)
	}
	if clickOut["ok"] != true || clickOut["verified"] != true || clickOut["method"] != "uia_invoke" || gotAct.ID != "e3" {
		t.Fatalf("unexpected click_element output: %+v (req=%+v)", clickOut, gotAct)
	}

	fillRes := executeSemanticFillElement(cfg, noopLegacy, noopPin, map[string]any{
		"element_id":  "e2",
		"text":        "Skydive Web MCP",
		"clear":       true,
		"press_enter": true,
	})
	if fillRes.IsError {
		t.Fatalf("executeSemanticFillElement error: %+v", fillRes)
	}
	var fillOut map[string]any
	if err := json.Unmarshal([]byte(fillRes.Content[0].Text), &fillOut); err != nil {
		t.Fatalf("unmarshal fill_element result: %v", err)
	}
	if fillOut["ok"] != true || fillOut["verified"] != true || fillOut["method"] != "uia_value" || fillOut["actualValuePreview"] != "Skydive Web MCP" {
		t.Fatalf("unexpected fill_element output: %+v", fillOut)
	}
}

func TestBuildErgonomicInkCommandsAndHandsPolicy(t *testing.T) {
	// Text-only ink without w/h must default to computer.label (not platter which requires w/h).
	cmds, err := buildErgonomicInkCommands(map[string]any{
		"x":    100,
		"y":    200,
		"text": "点击这里",
	})
	if err != nil || len(cmds) != 1 {
		t.Fatalf("expected 1 label command, got len=%d err=%v", len(cmds), err)
	}
	var labelObj map[string]any
	if err := json.Unmarshal(cmds[0], &labelObj); err != nil {
		t.Fatalf("unmarshal label cmd: %v", err)
	}
	if labelObj["type"] != "computer.label" || labelObj["text"] != "点击这里" {
		t.Fatalf("unexpected label command: %+v", labelObj)
	}

	// Rect with w/h + text must default to computer.rect and preserve text + x1/y1/x2/y2.
	rectCmds, err := buildErgonomicInkCommands(map[string]any{
		"x": 140, "y": 110, "w": 520, "h": 220, "text": "高亮区域",
	})
	if err != nil || len(rectCmds) != 1 {
		t.Fatalf("expected 1 rect command, got len=%d err=%v", len(rectCmds), err)
	}
	var rectObj map[string]any
	if err := json.Unmarshal(rectCmds[0], &rectObj); err != nil {
		t.Fatalf("unmarshal rect cmd: %v", err)
	}
	if rectObj["type"] != "computer.rect" || rectObj["text"] != "高亮区域" || rectObj["x2"] != float64(660) || rectObj["y2"] != float64(330) {
		t.Fatalf("unexpected rect command: %+v", rectObj)
	}

	// Keyboard/window semantic actions must not be blocked by mouse micro-nudges (OnKeys only).
	for _, act := range []string{"fill_element", "focus_window", "close_window"} {
		if got := computerHandsForAction(act); got != skydive.OnKeys {
			t.Errorf("computerHandsForAction(%q) = %v, want OnKeys", act, got)
		}
	}
	if got := computerHandsForAction("click_element"); got != (skydive.OnMouse | skydive.OnKeys) {
		t.Errorf("computerHandsForAction(click_element) = %v, want OnMouse|OnKeys", got)
	}
}
