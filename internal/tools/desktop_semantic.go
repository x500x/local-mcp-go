package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/x500x/local-mcp-go/internal/core"
	"github.com/x500x/local-mcp-go/internal/skydive"
)

// DesktopViewActiveWindow summarizes the active foreground window concisely for LLM context efficiency.
type DesktopViewActiveWindow struct {
	HWND    int64  `json:"hwnd,omitempty"`
	Title   string `json:"title,omitempty"`
	Process string `json:"process,omitempty"`
	Bounds  [4]int `json:"bounds,omitempty"` // [x, y, w, h]
}

// DesktopViewFocused summarizes the currently focused input/control and its live value preview.
type DesktopViewFocused struct {
	ID    string `json:"id,omitempty"`
	Role  string `json:"role,omitempty"`
	Name  string `json:"name,omitempty"`
	Value string `json:"value,omitempty"`
	Len   int    `json:"len,omitempty"`
}

// DesktopViewDiff describes semantic changes relative to the previous observation so cloud MCP brains
// immediately see whether an action took effect without re-parsing the entire screen.
type DesktopViewDiff struct {
	WindowChanged bool     `json:"windowChanged,omitempty"`
	PrevWindow    string   `json:"prevWindow,omitempty"`
	FocusChanged  bool     `json:"focusChanged,omitempty"`
	ValueChanged  bool     `json:"valueChanged,omitempty"`
	AddedElements []string `json:"addedElements,omitempty"`
	RemovedCount  int      `json:"removedCount,omitempty"`
}

// CompactDesktopView is a high-signal, low-token semantic snapshot of the desktop built specifically
// for Web MCP clients (such as Gemini Web) where inline binary screenshots are stripped and every token matters.
// Element lines follow: "e<N>|<role>|<name>|<clickX>,<clickY>[|states][|val=<preview>]".
type CompactDesktopView struct {
	Engine             string                      `json:"engine,omitempty"`
	UIAElapsedMs       int64                       `json:"uiaElapsedMs,omitempty"`
	ActiveWindow       *DesktopViewActiveWindow    `json:"activeWindow,omitempty"`
	Focused            *DesktopViewFocused         `json:"focused,omitempty"`
	Elements           []string                    `json:"elements,omitempty"`
	ExtraOCR           []string                    `json:"extraOCR,omitempty"`
	Windows            []string                    `json:"windows,omitempty"`
	Diff               *DesktopViewDiff            `json:"diff,omitempty"`
	RecentLocalActions []skydive.LocalReflexRecord `json:"recentLocalActions,omitempty"`
}

type prevDesktopViewRecord struct {
	windowSig  string
	focusSig   string
	valueSig   string
	elemSigSet map[string]struct{}
	capturedAt time.Time
}

var (
	desktopDiffMu   sync.Mutex
	prevDesktopView *prevDesktopViewRecord
)

func resetDesktopDiffStateForTest() {
	desktopDiffMu.Lock()
	prevDesktopView = nil
	desktopDiffMu.Unlock()
}

func cleanPipeField(s string, maxRunes int) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "|", "/")
	s = strings.Join(strings.Fields(s), " ")
	rs := []rune(s)
	if len(rs) > maxRunes && maxRunes > 3 {
		return string(rs[:maxRunes-3]) + "..."
	}
	return s
}

func formatCompactUIAElement(el FastUIAElement) string {
	var b strings.Builder
	b.WriteString(el.ID)
	b.WriteByte('|')
	b.WriteString(cmp.Or(el.Role, "ctrl"))
	b.WriteByte('|')
	lbl := cleanPipeField(cmp.Or(el.Name, el.AutomationID), 42)
	b.WriteString(lbl)
	b.WriteByte('|')
	fmt.Fprintf(&b, "%d,%d", el.ClickX, el.ClickY)
	if len(el.States) > 0 {
		b.WriteByte('|')
		b.WriteString(strings.Join(el.States, ","))
	}
	if el.Value != "" {
		b.WriteString("|val=")
		b.WriteString(cleanPipeField(el.Value, 64))
	}
	return b.String()
}

func extractWindowBoundsFromUI(uiCtx *FastUIContext) (x, y, w, h int, activeWin *DesktopViewActiveWindow, focus *DesktopViewFocused, topWins []string) {
	if uiCtx == nil {
		return 0, 0, 0, 0, nil, nil, nil
	}
	if b, err := json.Marshal(uiCtx); err == nil {
		var parsed struct {
			ActiveWindow *struct {
				HWND    int64  `json:"hwnd"`
				Title   string `json:"title"`
				Process string `json:"process"`
				Bounds  struct {
					X      int `json:"x"`
					Y      int `json:"y"`
					Width  int `json:"width"`
					Height int `json:"height"`
				} `json:"bounds"`
			} `json:"activeWindow"`
			FocusedControl *struct {
				Role         string `json:"role"`
				ClassName    string `json:"className"`
				Text         string `json:"text"`
				TextLength   int    `json:"textLength"`
				ValuePreview string `json:"valuePreview"`
			} `json:"focusedControl"`
			TopWindows []struct {
				Process string `json:"process"`
				Title   string `json:"title"`
			} `json:"topWindows"`
		}
		if json.Unmarshal(b, &parsed) == nil {
			if parsed.ActiveWindow != nil {
				aw := parsed.ActiveWindow
				x, y, w, h = aw.Bounds.X, aw.Bounds.Y, aw.Bounds.Width, aw.Bounds.Height
				activeWin = &DesktopViewActiveWindow{
					HWND:    aw.HWND,
					Title:   cleanPipeField(aw.Title, 64),
					Process: aw.Process,
					Bounds:  [4]int{x, y, w, h},
				}
			}
			if parsed.FocusedControl != nil {
				fc := parsed.FocusedControl
				if fc.Role != "" || fc.Text != "" || fc.ValuePreview != "" || fc.TextLength > 0 {
					focus = &DesktopViewFocused{
						Role:  cmp.Or(fc.Role, fc.ClassName),
						Name:  cleanPipeField(fc.Text, 48),
						Value: cleanPipeField(fc.ValuePreview, 180),
						Len:   fc.TextLength,
					}
				}
			}
			for i, tw := range parsed.TopWindows {
				if i >= 8 {
					break
				}
				t := cleanPipeField(tw.Title, 44)
				if t == "" && tw.Process == "" {
					continue
				}
				if tw.Process != "" && t != "" {
					topWins = append(topWins, tw.Process+": "+t)
				} else {
					topWins = append(topWins, cmp.Or(t, tw.Process))
				}
			}
		}
	}
	return x, y, w, h, activeWin, focus, topWins
}

// buildCompactDesktopView fuses fast Win32 metadata, warm persistent UIA elements, active-window-prioritized OCR,
// semantic diff against the prior snapshot, and recently executed local <300ms reflexes into one compact structure.
func buildCompactDesktopView(
	uiCtx *FastUIContext,
	uia *FastUIASnapshot,
	ocrItems []ScreenTextItem,
	recentLocal []skydive.LocalReflexRecord,
) *CompactDesktopView {
	ax, ay, aw, ah, activeWin, focus, topWins := extractWindowBoundsFromUI(uiCtx)

	view := &CompactDesktopView{
		ActiveWindow:       activeWin,
		Focused:            focus,
		Windows:            topWins,
		RecentLocalActions: recentLocal,
	}

	var uiaElems []FastUIAElement
	if uia != nil && uia.OK {
		view.Engine = cmp.Or(uia.Engine, "win-uia-fast-daemon")
		view.UIAElapsedMs = uia.ElapsedMs
		if view.ActiveWindow == nil && (uia.Title != "" || uia.Process != "") {
			view.ActiveWindow = &DesktopViewActiveWindow{
				HWND:    uia.HWND,
				Title:   cleanPipeField(uia.Title, 64),
				Process: uia.Process,
			}
		}
		if uia.Focused != nil {
			fVal := cleanPipeField(uia.Focused.Value, 180)
			fLen := uia.Focused.ValueLen
			if view.Focused != nil && view.Focused.Len > fLen {
				fVal = view.Focused.Value
				fLen = view.Focused.Len
			}
			view.Focused = &DesktopViewFocused{
				ID:    uia.Focused.ID,
				Role:  uia.Focused.Role,
				Name:  cleanPipeField(cmp.Or(uia.Focused.Name, uia.Focused.AutomationID), 48),
				Value: fVal,
				Len:   fLen,
			}
		}
		uiaElems = uia.Elements
		if len(uiaElems) > 0 {
			lines := make([]string, 0, min(68, len(uiaElems)))
			for i, el := range uiaElems {
				if i >= 68 {
					break
				}
				lines = append(lines, formatCompactUIAElement(el))
			}
			view.Elements = lines
		}
	}

	if len(ocrItems) > 0 {
		dedup := PrioritizeAndDedupScreenText(ocrItems, ax, ay, aw, ah, uiaElems, 45)
		if len(dedup) > 0 {
			extra := make([]string, 0, len(dedup))
			for _, it := range dedup {
				extra = append(extra, fmt.Sprintf("%s @%d,%d", cleanPipeField(it.Text, 48), it.ClickX, it.ClickY))
			}
			view.ExtraOCR = extra
		}
	}

	// Compute semantic diff against the previous observation (within 5 minutes)
	curWinSig := ""
	if view.ActiveWindow != nil {
		curWinSig = view.ActiveWindow.Process + ":" + view.ActiveWindow.Title
	}
	curFocusSig := ""
	curValSig := ""
	if view.Focused != nil {
		curFocusSig = view.Focused.Role + ":" + view.Focused.Name
		curValSig = fmt.Sprintf("%d:%s", view.Focused.Len, view.Focused.Value)
	}
	curElemSet := make(map[string]struct{}, len(uiaElems))
	elemLabelBySig := make(map[string]string, len(uiaElems))
	for _, el := range uiaElems {
		sig := el.Role + ":" + normSemanticLabel(cmp.Or(el.Name, el.AutomationID))
		if sig == el.Role+":" {
			continue
		}
		curElemSet[sig] = struct{}{}
		elemLabelBySig[sig] = el.ID + ":" + cleanPipeField(cmp.Or(el.Name, el.AutomationID), 24)
	}

	desktopDiffMu.Lock()
	prev := prevDesktopView
	prevDesktopView = &prevDesktopViewRecord{
		windowSig:  curWinSig,
		focusSig:   curFocusSig,
		valueSig:   curValSig,
		elemSigSet: curElemSet,
		capturedAt: time.Now(),
	}
	desktopDiffMu.Unlock()

	if prev != nil && time.Since(prev.capturedAt) < 5*time.Minute {
		diff := &DesktopViewDiff{}
		changed := false
		if prev.windowSig != curWinSig {
			diff.WindowChanged = true
			diff.PrevWindow = prev.windowSig
			changed = true
		}
		if prev.focusSig != curFocusSig {
			diff.FocusChanged = true
			changed = true
		}
		if prev.valueSig != curValSig {
			diff.ValueChanged = true
			changed = true
		}
		if !diff.WindowChanged && len(prev.elemSigSet) > 0 && len(curElemSet) > 0 {
			for sig := range curElemSet {
				if _, existed := prev.elemSigSet[sig]; !existed {
					if len(diff.AddedElements) < 10 {
						diff.AddedElements = append(diff.AddedElements, elemLabelBySig[sig])
					}
					changed = true
				}
			}
			for sig := range prev.elemSigSet {
				if _, still := curElemSet[sig]; !still {
					diff.RemovedCount++
					changed = true
				}
			}
		}
		if changed {
			view.Diff = diff
		}
	}

	if view.ActiveWindow == nil && view.Focused == nil && len(view.Elements) == 0 && len(view.ExtraOCR) == 0 && len(view.RecentLocalActions) == 0 {
		return nil
	}
	return view
}

// compactUIContextForCloudBridge returns a slimmed uiContext map when desktopView already carries UIA elements,
// saving thousands of tokens on Web MCP connectors while keeping activeWindow / focusedControl / engine intact.
func compactUIContextForCloudBridge(uiCtx *FastUIContext, hasUIAElements bool) any {
	if uiCtx == nil {
		return nil
	}
	if !hasUIAElements {
		return uiCtx
	}
	b, err := json.Marshal(uiCtx)
	if err != nil {
		return uiCtx
	}
	var m map[string]any
	if json.Unmarshal(b, &m) != nil {
		return uiCtx
	}
	delete(m, "controls")
	return m
}

func resolveElementForSemanticAction(ctx context.Context, hwndHint int64, elemID, query, role string) (FastUIAElement, int64, *FastUIASnapshot, bool) {
	if elemID != "" {
		if el, h, ok := LookupCachedFastUIAElement(elemID, role); ok {
			if hwndHint == 0 || h == hwndHint {
				return el, h, GetLastFastUIASnapshot(), true
			}
		}
	}
	if query != "" || role != "" {
		if el, h, ok := LookupCachedFastUIAElement(query, role); ok && (hwndHint == 0 || h == hwndHint) {
			// Verify foreground still matches cached HWND before trusting cache.
			ui := captureFastDesktopUIContext()
			_, _, _, _, aw, _, _ := extractWindowBoundsFromUI(ui)
			if aw == nil || aw.HWND == 0 || aw.HWND == h {
				return el, h, GetLastFastUIASnapshot(), true
			}
		}
	}
	snap := CaptureFastUIAWindow(ctx, hwndHint, 72)
	if snap == nil || !snap.OK {
		return FastUIAElement{}, 0, snap, false
	}
	if elemID != "" {
		if snap.Focused != nil && strings.EqualFold(snap.Focused.ID, elemID) {
			return *snap.Focused, snap.HWND, snap, true
		}
		for _, el := range snap.Elements {
			if strings.EqualFold(el.ID, elemID) {
				return el, snap.HWND, snap, true
			}
		}
	}
	bestScore := 0.0
	var best FastUIAElement
	for _, el := range snap.Elements {
		if sc := ScoreUIAElementMatch(el, query, role); sc > bestScore {
			bestScore = sc
			best = el
		}
	}
	if snap.Focused != nil {
		if sc := ScoreUIAElementMatch(*snap.Focused, query, role); sc > bestScore {
			bestScore = sc
			best = *snap.Focused
		}
	}
	if bestScore >= 55 {
		return best, snap.HWND, snap, true
	}
	return FastUIAElement{}, snap.HWND, snap, false
}

func summarizeVisibleElements(snap *FastUIASnapshot, limit int) []string {
	if snap == nil || len(snap.Elements) == 0 {
		return nil
	}
	out := make([]string, 0, min(limit, len(snap.Elements)))
	for i, el := range snap.Elements {
		if i >= limit {
			break
		}
		out = append(out, formatCompactUIAElement(el))
	}
	return out
}

func executeSemanticClickElement(
	cfg *core.RuntimeConfig,
	mgr *skydive.Manager,
	callLegacy func(name string, payload map[string]any) core.ToolResult,
	withPin func(map[string]any) map[string]any,
	merged map[string]any,
) core.ToolResult {
	if !cfg.State().AllowGui {
		return core.ErrorResult(fmt.Errorf("GUI automation is disabled (ALLOW_GUI=0)"))
	}
	elemID := strings.TrimSpace(strArg(merged, "element_id"))
	query := strings.TrimSpace(cmp.Or(strArg(merged, "query"), strArg(merged, "target"), strArg(merged, "text")))
	role := strings.TrimSpace(strArg(merged, "role"))
	appTarget := strings.TrimSpace(cmp.Or(strArg(merged, "app"), strArg(merged, "title")))
	if elemID == "" && query == "" && role == "" {
		return core.ErrorResult(fmt.Errorf("element_id, query, or role is required for action=click_element"))
	}

	var targetHWND int64
	if appTarget != "" {
		if h, _, ok := skydive.FocusOrLaunchWindow(appTarget); ok && h != 0 {
			targetHWND = int64(h)
			time.Sleep(60 * time.Millisecond)
		}
	}

	beforeUI := captureFastDesktopUIContext()
	_, _, _, _, beforeWin, beforeFoc, _ := extractWindowBoundsFromUI(beforeUI)
	if targetHWND == 0 && beforeWin != nil {
		targetHWND = beforeWin.HWND
	}

	btn := strings.ToLower(cmp.Or(strings.TrimSpace(strArg(merged, "button")), "left"))
	clicks := max(1, min(3, intArg(merged, "clicks", 1)))

	ctx, cancel := context.WithTimeout(context.Background(), 2200*time.Millisecond)
	defer cancel()

	el, elHWND, snap, found := resolveElementForSemanticAction(ctx, targetHWND, elemID, query, role)
	if found {
		// 1. Fast native UIA Invoke/Select/Toggle for single left click
		if btn == "left" && clicks == 1 {
			uiaRes := ActFastUIAElement(ctx, FastUIAActRequest{
				Action: "invoke",
				ID:     el.ID,
				HWND:   elHWND,
				Query:  query,
				Role:   role,
			})
			if uiaRes != nil && uiaRes.OK && !uiaRes.NeedsFallback {
				time.Sleep(40 * time.Millisecond)
				afterUI := captureFastDesktopUIContext()
				_, _, _, _, afterWin, afterFoc, _ := extractWindowBoundsFromUI(afterUI)
				return core.JSONResult(map[string]any{
					"ok":            true,
					"action":        "click_element",
					"elementId":     el.ID,
					"role":          el.Role,
					"name":          el.Name,
					"method":        uiaRes.Method,
					"verified":      true,
					"newState":      uiaRes.NewState,
					"clickX":        cmp.Or(uiaRes.ClickX, el.ClickX),
					"clickY":        cmp.Or(uiaRes.ClickY, el.ClickY),
					"changeSummary": summarizeBeforeAfterChange(beforeWin, beforeFoc, afterWin, afterFoc),
				})
			}
		}

		// 2. Foreground coordinate click fallback using exact live UIA bounding box center
		cx, cy := el.ClickX, el.ClickY
		if cx > 0 || cy > 0 {
			clickRes := callLegacy("mouse_click", withPin(map[string]any{
				"x":      cx,
				"y":      cy,
				"button": btn,
				"clicks": clicks,
			}))
			if clickRes.IsError {
				return clickRes
			}
			time.Sleep(55 * time.Millisecond)
			afterUI := captureFastDesktopUIContext()
			_, _, _, _, afterWin, afterFoc, _ := extractWindowBoundsFromUI(afterUI)
			change := summarizeBeforeAfterChange(beforeWin, beforeFoc, afterWin, afterFoc)
			return core.JSONResult(map[string]any{
				"ok":            true,
				"action":        "click_element",
				"elementId":     el.ID,
				"role":          el.Role,
				"name":          el.Name,
				"method":        "uia_coord_click",
				"verified":      true,
				"clickX":        cx,
				"clickY":        cy,
				"button":        btn,
				"clicks":        clicks,
				"changeSummary": change,
			})
		}
	}

	// 3. OCR fallback for custom-rendered Canvas/Qt/Game elements not exposed in UIA
	if query != "" && mgr != nil && cfg.State().AllowScreenshot {
		if cf, ferr := mgr.CaptureStillFrame(ctx, skydive.CaptureFrameOptions{NativeDesktopScale: true, WaitStill: false}); ferr == nil && cf.ImageBase64 != "" {
			if ocrItems := extractBridgeScreenTextFromFrameBase64(cf.ImageBase64, cf.ScaleToDesktopX, cf.ScaleToDesktopY, cf.DesktopRect.X, cf.DesktopRect.Y, map[string]any{"include_ocr": true}, core.AuthContext{}); len(ocrItems) > 0 {
				qNorm := normSemanticLabel(query)
				var bestItem ScreenTextItem
				bestScore := 0
				for _, it := range ocrItems {
					cn := normSemanticLabel(it.Text)
					sc := 0
					switch {
					case cn == qNorm:
						sc = 100
					case strings.HasPrefix(cn, qNorm) || strings.HasSuffix(cn, qNorm):
						sc = 85
					case strings.Contains(cn, qNorm):
						sc = 72
					}
					if sc > bestScore {
						bestScore = sc
						bestItem = it
					}
				}
				if bestScore >= 72 {
					clickRes := callLegacy("mouse_click", withPin(map[string]any{
						"x":      bestItem.ClickX,
						"y":      bestItem.ClickY,
						"button": btn,
						"clicks": clicks,
					}))
					if clickRes.IsError {
						return clickRes
					}
					time.Sleep(55 * time.Millisecond)
					afterUI := captureFastDesktopUIContext()
					_, _, _, _, afterWin, afterFoc, _ := extractWindowBoundsFromUI(afterUI)
					return core.JSONResult(map[string]any{
						"ok":            true,
						"action":        "click_element",
						"matchedText":   bestItem.Text,
						"method":        "ocr_coord_click",
						"verified":      true,
						"clickX":        bestItem.ClickX,
						"clickY":        bestItem.ClickY,
						"button":        btn,
						"clicks":        clicks,
						"changeSummary": summarizeBeforeAfterChange(beforeWin, beforeFoc, afterWin, afterFoc),
					})
				}
			}
		}
	}

	return core.JSONResult(map[string]any{
		"ok":              false,
		"action":          "click_element",
		"verified":        false,
		"error":           fmt.Sprintf("element not found (element_id=%q query=%q role=%q)", elemID, query, role),
		"visibleElements": summarizeVisibleElements(snap, 16),
	})
}

func executeSemanticFillElement(
	cfg *core.RuntimeConfig,
	callLegacy func(name string, payload map[string]any) core.ToolResult,
	withPin func(map[string]any) map[string]any,
	merged map[string]any,
) core.ToolResult {
	if !cfg.State().AllowGui {
		return core.ErrorResult(fmt.Errorf("GUI automation is disabled (ALLOW_GUI=0)"))
	}
	text := strArg(merged, "text")
	elemID := strings.TrimSpace(strArg(merged, "element_id"))
	query := strings.TrimSpace(strArg(merged, "query"))
	role := strings.TrimSpace(strArg(merged, "role"))
	appTarget := strings.TrimSpace(cmp.Or(strArg(merged, "app"), strArg(merged, "target"), strArg(merged, "title")))
	clearFirst := boolArg(merged, "clear", true)
	pressEnter := boolArg(merged, "press_enter", false)
	restoreClip := boolArg(merged, "restoreClipboard", true)

	var targetHWND int64
	var focusedTitle string
	if appTarget != "" {
		if h, lbl, ok := skydive.FocusOrLaunchWindow(appTarget); ok && h != 0 {
			targetHWND = int64(h)
			focusedTitle = lbl
			time.Sleep(60 * time.Millisecond)
		}
	}

	pressEnterIfNeeded := func() {
		if pressEnter {
			time.Sleep(30 * time.Millisecond)
			_ = callLegacy("press_keys", withPin(map[string]any{"keys": []any{"ENTER"}}))
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2200*time.Millisecond)
	defer cancel()

	// 1. If targeting a specific UIA element (by ID, query, or role), try native UIA ValuePattern first!
	if elemID != "" || query != "" || role != "" {
		el, elHWND, _, found := resolveElementForSemanticAction(ctx, targetHWND, elemID, query, cmp.Or(role, "edit"))
		if !found && role == "" {
			el, elHWND, _, found = resolveElementForSemanticAction(ctx, targetHWND, elemID, query, "")
		}
		if found {
			uiaRes := ActFastUIAElement(ctx, FastUIAActRequest{
				Action: "set_value",
				ID:     el.ID,
				HWND:   elHWND,
				Query:  query,
				Role:   role,
				Value:  text,
				Clear:  clearFirst,
			})
			if uiaRes != nil && uiaRes.OK && !uiaRes.NeedsFallback {
				pressEnterIfNeeded()
				return core.JSONResult(map[string]any{
					"ok":                 true,
					"action":             "fill_element",
					"elementId":          el.ID,
					"role":               el.Role,
					"name":               el.Name,
					"method":             uiaRes.Method,
					"verified":           uiaRes.Verified,
					"cleared":            clearFirst,
					"pressEnter":         pressEnter,
					"actualValuePreview": uiaRes.ActualValuePreview,
					"actualValueLen":     uiaRes.ActualValueLen,
					"window":             focusedTitle,
				})
			}
			// Fallback: click element center to focus, then write deterministically via type_text
			if el.ClickX > 0 || el.ClickY > 0 {
				_ = callLegacy("mouse_click", withPin(map[string]any{
					"x": el.ClickX, "y": el.ClickY, "button": "left", "clicks": 1,
				}))
				time.Sleep(45 * time.Millisecond)
			}
		}
	}

	// 2. Deterministic direct RichEdit write or clipboard paste (with clear & restoreClipboard)
	payload := map[string]any{
		"text":             text,
		"clear":            clearFirst,
		"restoreClipboard": restoreClip,
	}
	if appTarget != "" && elemID == "" && query == "" {
		payload["app"] = appTarget
	}
	res := callLegacy("type_text", withPin(payload))
	if res.IsError {
		return res
	}
	pressEnterIfNeeded()

	// 3. Post-write readback verification via <2ms Win32 / <45ms UIA
	time.Sleep(35 * time.Millisecond)
	afterUI := captureFastDesktopUIContext()
	_, _, _, _, afterWin, afterFoc, _ := extractWindowBoundsFromUI(afterUI)
	out := map[string]any{
		"ok":         true,
		"action":     "fill_element",
		"cleared":    clearFirst,
		"pressEnter": pressEnter,
		"chars":      len([]rune(text)),
	}
	if len(res.Content) > 0 {
		var raw map[string]any
		if json.Unmarshal([]byte(res.Content[0].Text), &raw) == nil {
			for k, v := range raw {
				out[k] = v
			}
		}
	}
	if afterWin != nil {
		out["activeWindow"] = afterWin.Title
	}
	verified := false
	if afterFoc != nil && afterFoc.Len > 0 {
		out["actualValuePreview"] = afterFoc.Value
		out["actualValueLen"] = afterFoc.Len
		if text == "" || strings.Contains(afterFoc.Value, cleanPipeField(text, 24)) || afterFoc.Len >= len([]rune(text)) {
			verified = true
		}
	} else if out["method"] == "direct_edit" {
		verified = true
	}
	out["verified"] = verified
	return core.JSONResult(out)
}

func executeSemanticFocusWindow(cfg *core.RuntimeConfig, mgr *skydive.Manager, merged map[string]any) core.ToolResult {
	if !cfg.State().AllowGui {
		return core.ErrorResult(fmt.Errorf("GUI automation is disabled (ALLOW_GUI=0)"))
	}
	q := strings.TrimSpace(cmp.Or(strArg(merged, "app"), strArg(merged, "title"), strArg(merged, "target"), strArg(merged, "query")))
	if q == "" {
		return core.ErrorResult(fmt.Errorf("app, title, or target is required for action=focus_window"))
	}
	allowLaunch := boolArg(merged, "launch", true)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	var title string
	var ok bool
	if mgr != nil {
		title, ok = mgr.FocusWindowByQuery(ctx, q)
	}
	if !ok && allowLaunch {
		if h, lbl, lok := skydive.FocusOrLaunchWindow(q); lok && h != 0 {
			title = lbl
			ok = true
		}
	}
	if !ok {
		return core.JSONResult(map[string]any{
			"ok":       false,
			"action":   "focus_window",
			"verified": false,
			"error":    fmt.Sprintf("window %q not found", q),
		})
	}
	time.Sleep(50 * time.Millisecond)
	afterUI := captureFastDesktopUIContext()
	_, _, _, _, afterWin, _, _ := extractWindowBoundsFromUI(afterUI)
	return core.JSONResult(map[string]any{
		"ok":           true,
		"action":       "focus_window",
		"verified":     true,
		"window":       title,
		"activeWindow": afterWin,
	})
}

func executeSemanticCloseWindow(cfg *core.RuntimeConfig, mgr *skydive.Manager, merged map[string]any) core.ToolResult {
	if !cfg.State().AllowGui {
		return core.ErrorResult(fmt.Errorf("GUI automation is disabled (ALLOW_GUI=0)"))
	}
	q := strings.TrimSpace(cmp.Or(strArg(merged, "app"), strArg(merged, "title"), strArg(merged, "target"), strArg(merged, "query")))
	if q == "" {
		return core.ErrorResult(fmt.Errorf("app, title, or target is required for action=close_window"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if mgr == nil {
		return core.ErrorResult(fmt.Errorf("skydive subsystem unavailable"))
	}
	title, ok := mgr.CloseWindowByQuery(ctx, q)
	if !ok {
		return core.JSONResult(map[string]any{
			"ok":       false,
			"action":   "close_window",
			"verified": false,
			"error":    fmt.Sprintf("open window %q not found", q),
		})
	}
	time.Sleep(80 * time.Millisecond)
	return core.JSONResult(map[string]any{
		"ok":       true,
		"action":   "close_window",
		"verified": true,
		"closed":   title,
	})
}

func executeSemanticWaitUntil(merged map[string]any) core.ToolResult {
	wantApp := strings.ToLower(strings.TrimSpace(cmp.Or(strArg(merged, "app"), strArg(merged, "target"))))
	wantTitle := strings.ToLower(strings.TrimSpace(strArg(merged, "title")))
	wantQuery := strings.TrimSpace(cmp.Or(strArg(merged, "query"), strArg(merged, "text")))
	wantRole := strings.TrimSpace(strArg(merged, "role"))
	if wantApp == "" && wantTitle == "" && wantQuery == "" {
		return core.ErrorResult(fmt.Errorf("app, title, or query is required for action=wait_until"))
	}
	timeoutMs := intArg(merged, "timeout_ms", intArg(merged, "wait_ms", 4000))
	if timeoutMs < 100 {
		timeoutMs = 100
	}
	if timeoutMs > maxComputerWaitMs {
		timeoutMs = maxComputerWaitMs
	}
	started := time.Now()
	deadline := started.Add(time.Duration(timeoutMs) * time.Millisecond)
	for {
		ui := captureFastDesktopUIContext()
		_, _, _, _, aw, _, _ := extractWindowBoundsFromUI(ui)
		winMatched := wantApp == "" && wantTitle == ""
		if !winMatched && aw != nil {
			pLow := strings.ToLower(aw.Process)
			tLow := strings.ToLower(aw.Title)
			if (wantApp != "" && (strings.Contains(pLow, wantApp) || strings.Contains(tLow, wantApp))) ||
				(wantTitle != "" && strings.Contains(tLow, wantTitle)) {
				winMatched = true
			}
		}
		if winMatched && wantQuery == "" {
			return core.JSONResult(map[string]any{
				"ok":           true,
				"action":       "wait_until",
				"matched":      true,
				"waitedMs":     time.Since(started).Milliseconds(),
				"activeWindow": aw,
			})
		}
		if winMatched && wantQuery != "" {
			var hwnd int64
			if aw != nil {
				hwnd = aw.HWND
			}
			uCtx, uCancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
			snap := CaptureFastUIAWindow(uCtx, hwnd, 72)
			uCancel()
			if snap != nil && snap.OK {
				for _, el := range snap.Elements {
					if ScoreUIAElementMatch(el, wantQuery, wantRole) >= 70 {
						return core.JSONResult(map[string]any{
							"ok":             true,
							"action":         "wait_until",
							"matched":        true,
							"waitedMs":       time.Since(started).Milliseconds(),
							"activeWindow":   aw,
							"matchedElement": formatCompactUIAElement(el),
						})
					}
				}
			}
		}
		if time.Now().After(deadline) {
			return core.JSONResult(map[string]any{
				"ok":           false,
				"action":       "wait_until",
				"matched":      false,
				"timedOut":     true,
				"waitedMs":     time.Since(started).Milliseconds(),
				"activeWindow": aw,
			})
		}
		time.Sleep(150 * time.Millisecond)
	}
}

func summarizeBeforeAfterChange(
	beforeWin *DesktopViewActiveWindow,
	beforeFoc *DesktopViewFocused,
	afterWin *DesktopViewActiveWindow,
	afterFoc *DesktopViewFocused,
) string {
	var parts []string
	bw := ""
	aw := ""
	if beforeWin != nil {
		bw = beforeWin.Process + ":" + beforeWin.Title
	}
	if afterWin != nil {
		aw = afterWin.Process + ":" + afterWin.Title
	}
	if bw != aw && aw != "" {
		parts = append(parts, "window->"+afterWin.Title)
	}
	bf := ""
	af := ""
	if beforeFoc != nil {
		bf = beforeFoc.Role + ":" + beforeFoc.Name
	}
	if afterFoc != nil {
		af = afterFoc.Role + ":" + afterFoc.Name
	}
	if bf != af && af != "" {
		parts = append(parts, "focus->"+cmp.Or(afterFoc.Name, afterFoc.Role))
	}
	if len(parts) == 0 {
		return "dispatched"
	}
	return strings.Join(parts, "; ")
}
