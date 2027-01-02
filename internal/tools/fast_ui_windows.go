//go:build windows

package tools

import (
	"context"
	"encoding/base64"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/x500x/local-mcp-go/internal/core"
	"github.com/x500x/local-mcp-go/internal/skydive"
)

var (
	fastDwmapi                     = syscall.NewLazyDLL("dwmapi.dll")
	procDwmGetWindowAttribute      = fastDwmapi.NewProc("DwmGetWindowAttribute")
	procGetForegroundWindow        = user32.NewProc("GetForegroundWindow")
	procGetSystemMetrics           = user32.NewProc("GetSystemMetrics")
	procGetGUIThreadInfo           = user32.NewProc("GetGUIThreadInfo")
	procInternalGetWindowText      = user32.NewProc("InternalGetWindowText")
	procSendMessageTimeoutW        = user32.NewProc("SendMessageTimeoutW")
	procGetClassNameW              = user32.NewProc("GetClassNameW")
	procGetWindowRect              = user32.NewProc("GetWindowRect")
	procGetWindowLongPtrW          = user32.NewProc("GetWindowLongPtrW")
	procIsWindowVisible            = user32.NewProc("IsWindowVisible")
	procIsWindowEnabled            = user32.NewProc("IsWindowEnabled")
	procIsIconic                   = user32.NewProc("IsIconic")
	procWindowFromPoint            = user32.NewProc("WindowFromPoint")
	procGetWindowThreadProcessId   = user32.NewProc("GetWindowThreadProcessId")
	procEnumWindows                = user32.NewProc("EnumWindows")
	procEnumChildWindows           = user32.NewProc("EnumChildWindows")
	procOpenProcess                = winKernel32.NewProc("OpenProcess")
	procQueryFullProcessImageNameW = winKernel32.NewProc("QueryFullProcessImageNameW")
	procCloseHandle                = winKernel32.NewProc("CloseHandle")
)

const (
	processQueryLimitedInformation = 0x1000
	dwmwaCloaked                   = 14
	gwlExStyle                     = -20
	wsExTransparentClickThrough    = 0x00000020
	wmGetTextMsg                   = 0x000D
	wmGetTextLengthMsg             = 0x000E
	smtoBlockAbortIfHung           = 0x0003
)

type fastWinRect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

type fastGUIThreadInfo struct {
	CbSize        uint32
	Flags         uint32
	HwndActive    uintptr
	HwndFocus     uintptr
	HwndCapture   uintptr
	HwndMenuOwner uintptr
	HwndMoveSize  uintptr
	HwndCaret     uintptr
	RcCaret       fastWinRect
}

// FastUIBounds represents desktop pixel coordinates and center click target.
type FastUIBounds struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
	ClickX int `json:"clickX"`
	ClickY int `json:"clickY"`
}

// FastUIWindow summarizes a top-level desktop window without spawning PowerShell or cross-process WM_GETTEXT.
type FastUIWindow struct {
	HWND      int64        `json:"hwnd"`
	PID       uint32       `json:"pid"`
	Process   string       `json:"process,omitempty"`
	Title     string       `json:"title,omitempty"`
	ClassName string       `json:"className,omitempty"`
	Bounds    FastUIBounds `json:"bounds"`
}

// FastUIControl summarizes an interactive or labeled child/focused/hovered control inside the foreground window.
type FastUIControl struct {
	HWND         int64        `json:"hwnd"`
	Role         string       `json:"role,omitempty"`
	ClassName    string       `json:"className"`
	Text         string       `json:"text,omitempty"`
	TextLength   int          `json:"textLength,omitempty"`
	ValuePreview string       `json:"valuePreview,omitempty"`
	Enabled      bool         `json:"enabled"`
	Bounds       FastUIBounds `json:"bounds"`
}

// FastUIContext provides a sub-5ms zero-PowerShell snapshot of the active Windows desktop state
// (cursor, text caret, foreground window, focused/hovered controls, interactive controls, and Z-order windows)
// pre-bundled alongside Skydive voice/screenshot responses to eliminate separate ui_tree round-trips.
type FastUIContext struct {
	Engine         string          `json:"engine"`
	ElapsedUs      int64           `json:"elapsedUs"`
	Cursor         [2]int          `json:"cursor"`
	Caret          *FastUIBounds   `json:"caret,omitempty"`
	ActiveWindow   *FastUIWindow   `json:"activeWindow,omitempty"`
	FocusedControl *FastUIControl  `json:"focusedControl,omitempty"`
	HoveredControl *FastUIControl  `json:"hoveredControl,omitempty"`
	Controls       []FastUIControl `json:"controls,omitempty"`
	TopWindows     []FastUIWindow  `json:"topWindows,omitempty"`
}

func fastWindowTextSafe(hwnd uintptr) string {
	if hwnd == 0 || procInternalGetWindowText.Find() != nil {
		return ""
	}
	var buf [256]uint16
	n, _, _ := procInternalGetWindowText.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 || int(n) >= len(buf) {
		return ""
	}
	return strings.TrimSpace(string(utf16.Decode(buf[:n])))
}

// fastTextboxContentPreview reads the live document buffer of Win32/WinUI3 edit & RichEdit controls (e.g. Win11 Notepad RichEditD2DPT)
// using a bounded 12ms SMTO_ABORTIFHUNG timeout so hung windows can never stall UI context snapshots.
func fastTextboxContentPreview(hwnd uintptr) (int, string) {
	if hwnd == 0 || procSendMessageTimeoutW.Find() != nil {
		return 0, ""
	}
	var totalLen uintptr
	okLen, _, _ := procSendMessageTimeoutW.Call(
		hwnd,
		wmGetTextLengthMsg,
		0,
		0,
		smtoBlockAbortIfHung,
		12,
		uintptr(unsafe.Pointer(&totalLen)),
	)
	if okLen == 0 || int(totalLen) <= 0 {
		return 0, ""
	}
	var buf [384]uint16
	var copied uintptr
	okTxt, _, _ := procSendMessageTimeoutW.Call(
		hwnd,
		wmGetTextMsg,
		uintptr(len(buf)),
		uintptr(unsafe.Pointer(&buf[0])),
		smtoBlockAbortIfHung,
		12,
		uintptr(unsafe.Pointer(&copied)),
	)
	if okTxt == 0 || copied == 0 {
		return int(totalLen), ""
	}
	n := min(int(copied), len(buf)-1)
	for i := 0; i < n; i++ {
		if buf[i] == 0 {
			n = i
			break
		}
	}
	preview := strings.TrimSpace(string(utf16.Decode(buf[:n])))
	if runes := []rune(preview); len(runes) > 320 {
		preview = string(runes[:317]) + "..."
	}
	return int(totalLen), preview
}

func fastClassName(hwnd uintptr) string {
	if hwnd == 0 {
		return ""
	}
	var buf [128]uint16
	n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 || int(n) >= len(buf) {
		return ""
	}
	return strings.TrimSpace(string(utf16.Decode(buf[:n])))
}

func isWindowCloakedOrClickThrough(hwnd uintptr) bool {
	if procGetWindowLongPtrW.Find() == nil {
		// GWL_EXSTYLE = -20 => ^uintptr(19)
		exStyle, _, _ := procGetWindowLongPtrW.Call(hwnd, ^uintptr(19))
		if (exStyle & wsExTransparentClickThrough) != 0 {
			return true
		}
	}
	if procDwmGetWindowAttribute.Find() == nil {
		var cloaked uint32
		hr, _, _ := procDwmGetWindowAttribute.Call(hwnd, dwmwaCloaked, uintptr(unsafe.Pointer(&cloaked)), 4)
		if hr == 0 && cloaked != 0 {
			return true
		}
	}
	return false
}

func fastBoundsOf(r fastWinRect) (FastUIBounds, bool) {
	w := int(r.Right - r.Left)
	h := int(r.Bottom - r.Top)
	if w <= 1 || h <= 1 {
		return FastUIBounds{}, false
	}
	return FastUIBounds{
		X:      int(r.Left),
		Y:      int(r.Top),
		Width:  w,
		Height: h,
		ClickX: int(r.Left) + w/2,
		ClickY: int(r.Top) + h/2,
	}, true
}

func fastWindowRect(hwnd uintptr) (FastUIBounds, bool) {
	var r fastWinRect
	ret, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	if ret == 0 {
		return FastUIBounds{}, false
	}
	return fastBoundsOf(r)
}

func fastProcessName(pid uint32) string {
	if pid == 0 {
		return ""
	}
	h, _, _ := procOpenProcess.Call(processQueryLimitedInformation, 0, uintptr(pid))
	if h == 0 {
		return ""
	}
	defer procCloseHandle.Call(h)
	var buf [260]uint16
	sz := uint32(len(buf))
	ret, _, _ := procQueryFullProcessImageNameW.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&sz)))
	if ret == 0 || sz == 0 || int(sz) > len(buf) {
		return ""
	}
	full := string(utf16.Decode(buf[:sz]))
	return filepath.Base(full)
}

func inferWin32ControlRole(cls string) string {
	low := strings.ToLower(cls)
	switch {
	case strings.Contains(low, "button"):
		return "button"
	case strings.Contains(low, "edit") || strings.Contains(low, "scintilla"):
		return "textbox"
	case strings.Contains(low, "combobox"):
		return "combobox"
	case strings.Contains(low, "listbox") || strings.Contains(low, "listview"):
		return "list"
	case strings.Contains(low, "treeview"):
		return "tree"
	case strings.Contains(low, "tabcontrol"):
		return "tab"
	case strings.Contains(low, "toolbar"):
		return "toolbar"
	case strings.Contains(low, "chrome_renderwidgethosthwnd"):
		return "web_canvas"
	case strings.Contains(low, "static"):
		return "label"
	default:
		return ""
	}
}

func isIgnoredOverlayClass(cls string) bool {
	if cls == "IME" || cls == "MSCTFIME UI" || cls == "DummyDWMListenerWindow" {
		return true
	}
	return strings.HasPrefix(cls, "LocalMCPSkydive") ||
		strings.HasPrefix(cls, "Skydive") ||
		strings.HasPrefix(cls, "ShellHandwritingCanvas")
}

func isBoilerplateCompositionHost(cls, txt string) bool {
	switch cls {
	case "Windows.UI.Composition.DesktopWindowContentBridge",
		"Microsoft.UI.Content.DesktopChildSiteBridge":
		return txt == "" || txt == "DesktopWindowXamlSource"
	case "GlassWindow", "FilterControlGlassWindow":
		return txt == "" || txt == "Glass Window" || txt == "Filter Control Glass Window"
	}
	return false
}

func inspectSingleControl(hwnd uintptr) *FastUIControl {
	if hwnd == 0 {
		return nil
	}
	b, ok := fastWindowRect(hwnd)
	if !ok {
		return nil
	}
	cls := fastClassName(hwnd)
	if cls == "" || isIgnoredOverlayClass(cls) {
		return nil
	}
	txt := fastWindowTextSafe(hwnd)
	if isBoilerplateCompositionHost(cls, txt) {
		txt = ""
	}
	if len(txt) > 120 {
		txt = string([]rune(txt)[:80])
	}
	en, _, _ := procIsWindowEnabled.Call(hwnd)
	return &FastUIControl{
		HWND:      int64(hwnd),
		Role:      inferWin32ControlRole(cls),
		ClassName: cls,
		Text:      txt,
		Enabled:   en != 0,
		Bounds:    b,
	}
}

var (
	fastEnumMu      sync.Mutex
	fastChildAcc    []FastUIControl
	fastTopWinAcc   []FastUIWindow
	fastChildCBOnce = sync.OnceValue(func() uintptr {
		return syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
			if len(fastChildAcc) >= 64 {
				return 0
			}
			vis, _, _ := procIsWindowVisible.Call(hwnd)
			if vis == 0 {
				return 1
			}
			b, ok := fastWindowRect(hwnd)
			if !ok || b.Width < 6 || b.Height < 6 {
				return 1
			}
			cls := fastClassName(hwnd)
			if cls == "" || isIgnoredOverlayClass(cls) {
				return 1
			}
			txt := fastWindowTextSafe(hwnd)
			if isBoilerplateCompositionHost(cls, txt) {
				return 1
			}
			role := inferWin32ControlRole(cls)
			if txt == "" && role == "" {
				return 1
			}
			if len(txt) > 120 {
				txt = string([]rune(txt)[:80])
			}
			en, _, _ := procIsWindowEnabled.Call(hwnd)
			fastChildAcc = append(fastChildAcc, FastUIControl{
				HWND:      int64(hwnd),
				Role:      role,
				ClassName: cls,
				Text:      txt,
				Enabled:   en != 0,
				Bounds:    b,
			})
			return 1
		})
	})
	fastTopWinCBOnce = sync.OnceValue(func() uintptr {
		return syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
			if len(fastTopWinAcc) >= 10 {
				return 0
			}
			vis, _, _ := procIsWindowVisible.Call(hwnd)
			if vis == 0 {
				return 1
			}
			ico, _, _ := procIsIconic.Call(hwnd)
			if ico != 0 {
				return 1
			}
			cls := fastClassName(hwnd)
			if cls == "" || isIgnoredOverlayClass(cls) || cls == "Progman" || cls == "WorkerW" {
				return 1
			}
			if isWindowCloakedOrClickThrough(hwnd) {
				return 1
			}
			title := fastWindowTextSafe(hwnd)
			if title == "" && cls != "Shell_TrayWnd" {
				return 1
			}
			b, ok := fastWindowRect(hwnd)
			if !ok || b.Width < 40 || b.Height < 24 {
				return 1
			}
			var pid uint32
			_, _, _ = procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
			fastTopWinAcc = append(fastTopWinAcc, FastUIWindow{
				HWND:      int64(hwnd),
				PID:       pid,
				Process:   fastProcessName(pid),
				Title:     title,
				ClassName: cls,
				Bounds:    b,
			})
			return 1
		})
	})
)

func captureFastDesktopUIContext() *FastUIContext {
	started := time.Now()
	out := &FastUIContext{
		Engine: "win32-fast-uia-lite",
	}

	var pt winPoint
	if r, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt))); r != 0 {
		out.Cursor = [2]int{int(pt.X), int(pt.Y)}
		packedPt := uintptr(uint32(pt.X)) | (uintptr(uint32(pt.Y)) << 32)
		if hov, _, _ := procWindowFromPoint.Call(packedPt); hov != 0 {
			out.HoveredControl = inspectSingleControl(hov)
		}
	}

	fg, _, _ := procGetForegroundWindow.Call()
	if fg != 0 && !isIgnoredOverlayClass(fastClassName(fg)) {
		var pid uint32
		tid, _, _ := procGetWindowThreadProcessId.Call(fg, uintptr(unsafe.Pointer(&pid)))
		b, _ := fastWindowRect(fg)
		out.ActiveWindow = &FastUIWindow{
			HWND:      int64(fg),
			PID:       pid,
			Process:   fastProcessName(pid),
			Title:     fastWindowTextSafe(fg),
			ClassName: fastClassName(fg),
			Bounds:    b,
		}

		if tid != 0 {
			var gti fastGUIThreadInfo
			gti.CbSize = uint32(unsafe.Sizeof(gti))
			if r, _, _ := procGetGUIThreadInfo.Call(tid, uintptr(unsafe.Pointer(&gti))); r != 0 {
				if gti.HwndFocus != 0 {
					out.FocusedControl = inspectSingleControl(gti.HwndFocus)
					if out.FocusedControl != nil && out.FocusedControl.Role == "textbox" {
						out.FocusedControl.TextLength, out.FocusedControl.ValuePreview = fastTextboxContentPreview(gti.HwndFocus)
					}
				}
				if cb, ok := fastBoundsOf(gti.RcCaret); ok {
					out.Caret = &cb
				}
			}
		}

		fastEnumMu.Lock()
		fastChildAcc = fastChildAcc[:0]
		_, _, _ = procEnumChildWindows.Call(fg, fastChildCBOnce(), 0)
		if len(fastChildAcc) > 0 {
			out.Controls = make([]FastUIControl, len(fastChildAcc))
			copy(out.Controls, fastChildAcc)
		}
		fastEnumMu.Unlock()

		probedTextboxes := 0
		var primaryTextbox *FastUIControl
		for i := range out.Controls {
			if out.Controls[i].Role != "textbox" {
				continue
			}
			if out.FocusedControl != nil && out.Controls[i].HWND == out.FocusedControl.HWND {
				out.Controls[i].TextLength = out.FocusedControl.TextLength
				out.Controls[i].ValuePreview = out.FocusedControl.ValuePreview
			} else if probedTextboxes < 3 {
				out.Controls[i].TextLength, out.Controls[i].ValuePreview = fastTextboxContentPreview(uintptr(out.Controls[i].HWND))
				probedTextboxes++
			}
			if out.Controls[i].Enabled && (primaryTextbox == nil || out.Controls[i].Bounds.Width*out.Controls[i].Bounds.Height > primaryTextbox.Bounds.Width*primaryTextbox.Bounds.Height) {
				cCopy := out.Controls[i]
				primaryTextbox = &cCopy
			}
		}
		// When Win11 WinUI3/XAML Notepad temporarily leaves GetGUIThreadInfo.HwndFocus on DesktopChildSiteBridge or 0,
		// surface the primary RichEditD2DPT/Edit textbox as FocusedControl so textLength & valuePreview are never hidden.
		if primaryTextbox != nil && (out.FocusedControl == nil || (out.FocusedControl.Role == "" && out.FocusedControl.Text == "")) {
			out.FocusedControl = primaryTextbox
		}
	}

	fastEnumMu.Lock()
	fastTopWinAcc = fastTopWinAcc[:0]
	_, _, _ = procEnumWindows.Call(fastTopWinCBOnce(), 0)
	if len(fastTopWinAcc) > 0 {
		out.TopWindows = make([]FastUIWindow, len(fastTopWinAcc))
		copy(out.TopWindows, fastTopWinAcc)
	}
	fastEnumMu.Unlock()

	out.ElapsedUs = time.Since(started).Microseconds()
	return out
}

// BuildSkydiveScreenPerception bridges LocalMCP's sub-2ms Win32 UI inspector and ~38ms warm WinRT Screen OCR
// into Skydive's in-process sub-second local voice/typed reflex loop.
func BuildSkydiveScreenPerception(cfg *core.RuntimeConfig, mgr *skydive.Manager) *skydive.ScreenPerception {
	toReflexBounds := func(b FastUIBounds) skydive.ReflexBounds {
		return skydive.ReflexBounds{
			X:      b.X,
			Y:      b.Y,
			Width:  b.Width,
			Height: b.Height,
			ClickX: b.ClickX,
			ClickY: b.ClickY,
		}
	}
	toReflexWin := func(w FastUIWindow) skydive.ReflexWindow {
		return skydive.ReflexWindow{
			HWND:      w.HWND,
			PID:       w.PID,
			Process:   w.Process,
			Title:     w.Title,
			ClassName: w.ClassName,
			Bounds:    toReflexBounds(w.Bounds),
		}
	}
	toReflexCtrl := func(c FastUIControl) skydive.ReflexControl {
		return skydive.ReflexControl{
			HWND:         c.HWND,
			Role:         c.Role,
			ClassName:    c.ClassName,
			Text:         c.Text,
			TextLength:   c.TextLength,
			ValuePreview: c.ValuePreview,
			Enabled:      c.Enabled,
			Bounds:       toReflexBounds(c.Bounds),
		}
	}

	return &skydive.ScreenPerception{
		AllowAction: func() bool {
			return cfg != nil && cfg.State().AllowGui && androidBridgeURL() == ""
		},
		CaptureUI: func() (skydive.ReflexUISnapshot, error) {
			raw := captureFastDesktopUIContext()
			var snap skydive.ReflexUISnapshot
			w, _, _ := procGetSystemMetrics.Call(0)
			h, _, _ := procGetSystemMetrics.Call(1)
			snap.ScreenWidth = max(1, int(w))
			snap.ScreenHeight = max(1, int(h))
			if raw == nil {
				return snap, nil
			}
			snap.Cursor = raw.Cursor
			if raw.ActiveWindow != nil {
				aw := toReflexWin(*raw.ActiveWindow)
				snap.ActiveWindow = &aw
			}
			if raw.FocusedControl != nil {
				fc := toReflexCtrl(*raw.FocusedControl)
				snap.FocusedControl = &fc
			}
			if len(raw.Controls) > 0 {
				snap.Controls = make([]skydive.ReflexControl, len(raw.Controls))
				for i, c := range raw.Controls {
					snap.Controls[i] = toReflexCtrl(c)
				}
			}
			// Fuse warm persistent Windows UIA interactive controls (~25-55ms) so local <300ms Reflex
			// accurately sees Chrome/Edge/Electron/WinUI3/WeChat buttons & inputs instead of Win32 HWND blind spots.
			if raw.ActiveWindow != nil && raw.ActiveWindow.HWND != 0 {
				uCtx, uCancel := context.WithTimeout(context.Background(), 220*time.Millisecond)
				uia := CaptureFastUIAWindow(uCtx, raw.ActiveWindow.HWND, 64)
				uCancel()
				if uia != nil && uia.OK {
					if uia.Focused != nil && (snap.FocusedControl == nil || (snap.FocusedControl.TextLength == 0 && uia.Focused.ValueLen > 0)) {
						snap.FocusedControl = &skydive.ReflexControl{
							Role:         uia.Focused.Role,
							ClassName:    uia.Focused.ClassName,
							Text:         uia.Focused.Name,
							TextLength:   uia.Focused.ValueLen,
							ValuePreview: uia.Focused.Value,
							Enabled:      true,
							Bounds: skydive.ReflexBounds{
								X: uia.Focused.X, Y: uia.Focused.Y, Width: uia.Focused.Width, Height: uia.Focused.Height,
								ClickX: uia.Focused.ClickX, ClickY: uia.Focused.ClickY,
							},
						}
					}
					for _, el := range uia.Elements {
						disabled := false
						for _, st := range el.States {
							if st == "disabled" {
								disabled = true
								break
							}
						}
						snap.Controls = append(snap.Controls, skydive.ReflexControl{
							Role:         el.Role,
							ClassName:    el.ClassName,
							Text:         el.Name,
							TextLength:   el.ValueLen,
							ValuePreview: el.Value,
							Enabled:      !disabled,
							Bounds: skydive.ReflexBounds{
								X: el.X, Y: el.Y, Width: el.Width, Height: el.Height,
								ClickX: el.ClickX, ClickY: el.ClickY,
							},
						})
					}
				}
			}
			if len(raw.TopWindows) > 0 {
				snap.TopWindows = make([]skydive.ReflexWindow, len(raw.TopWindows))
				for i, win := range raw.TopWindows {
					snap.TopWindows[i] = toReflexWin(win)
				}
			}
			return snap, nil
		},
		CaptureOCR: func(ctx context.Context) ([]skydive.ReflexOCRItem, error) {
			if mgr == nil || cfg == nil || !cfg.State().AllowScreenshot {
				return nil, nil
			}
			cf, err := mgr.CaptureStillFrame(ctx, skydive.CaptureFrameOptions{
				NativeDesktopScale: true,
				WaitStill:          false,
			})
			if err != nil || cf.ImageBase64 == "" {
				return nil, err
			}
			imgBytes, err := base64.StdEncoding.DecodeString(cf.ImageBase64)
			if err != nil || len(imgBytes) == 0 {
				return nil, err
			}
			items := extractScreenTextItems(ctx, imgBytes, cf.ScaleToDesktopX, cf.ScaleToDesktopY, cf.DesktopRect.X, cf.DesktopRect.Y)
			if len(items) == 0 {
				return nil, nil
			}
			out := make([]skydive.ReflexOCRItem, len(items))
			for i, it := range items {
				out[i] = skydive.ReflexOCRItem{
					Text:   it.Text,
					ClickX: it.ClickX,
					ClickY: it.ClickY,
					X:      it.X,
					Y:      it.Y,
					Width:  it.Width,
					Height: it.Height,
				}
			}
			return out, nil
		},
	}
}
