//go:build windows

package skydive

import (
	"cmp"
	"flag"
	"image"
	"image/color"
	"math"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"unicode"
	"unicode/utf16"
	"unsafe"
)

var (
	pPostMessageW          = wUser32.NewProc("PostMessageW")
	pSetWindowPos          = wUser32.NewProc("SetWindowPos")
	pSetWindowLongPtrW     = wUser32.NewProc("SetWindowLongPtrW")
	pGetWindowLongPtrW     = wUser32.NewProc("GetWindowLongPtrW")
	pSetForegroundWindow   = wUser32.NewProc("SetForegroundWindow")
	pSetFocus              = wUser32.NewProc("SetFocus")
	pSetCapture            = wUser32.NewProc("SetCapture")
	pReleaseCapture        = wUser32.NewProc("ReleaseCapture")
	pLoadCursorW           = wUser32.NewProc("LoadCursorW")
	pSetCursor             = wUser32.NewProc("SetCursor")
	pDrawTextW             = wUser32.NewProc("DrawTextW")
	pTrackMouseEvent       = wUser32.NewProc("TrackMouseEvent")
	pGetDpiForSystem       = wUser32.NewProc("GetDpiForSystem")
	pSystemParametersInfoW = wUser32.NewProc("SystemParametersInfoW")
	pSetTimer              = wUser32.NewProc("SetTimer")
	pKillTimer             = wUser32.NewProc("KillTimer")
	pRegisterHotKey        = wUser32.NewProc("RegisterHotKey")
	pUnregisterHotKey      = wUser32.NewProc("UnregisterHotKey")
	pOpenClipboard         = wUser32.NewProc("OpenClipboard")
	pCloseClipboard        = wUser32.NewProc("CloseClipboard")
	pGetClipboardData      = wUser32.NewProc("GetClipboardData")
	pGlobalLock            = sdKernel32.NewProc("GlobalLock")
	pGlobalUnlock          = sdKernel32.NewProc("GlobalUnlock")
	pGlobalSize            = sdKernel32.NewProc("GlobalSize")
	pRtlMoveMemory         = sdKernel32.NewProc("RtlMoveMemory")
	pCreateFontW           = wGdi32.NewProc("CreateFontW")
	pSetBkMode             = wGdi32.NewProc("SetBkMode")
	pSetTextColor          = wGdi32.NewProc("SetTextColor")
)

const (
	wmDestroy       = 0x0002
	wmKillFocus     = 0x0008
	wmSetCursor     = 0x0020
	wmMouseActivate = 0x0021
	wmChar          = 0x0102
	wmTimer         = 0x0113
	wmLButtonDblClk = 0x0203
	wmMouseLeave    = 0x02A3
	wmHotKey        = 0x0312
	wmHUDRefresh    = 0x8000 + 77
	wmHUDShutdown   = 0x8000 + 78

	csDblClks    = 0x0008
	maActivate   = 1
	maNoActivate = 3
	idcArrow     = 32512
	idcIBeam     = 32513
	idcHand      = 32649

	cfUnicodeText = 13

	spiGetWorkArea = 0x0030

	hudAnimTimerID  = 1
	hudAnimInterval = 33 // ~30 FPS organic voice waveform, pinwheel, and caret blink

	// OpenAI Skydive official Windows default shortcut: Ctrl+Shift+Space (plus Alt+Shift+S fallback)
	hudHotKeyPrimaryID = 0x5344 // "SD" -> Ctrl+Shift+Space
	hudHotKeyLegacyID  = 0x534B // "SK" -> Alt+Shift+S
	modAlt             = 0x0001
	modControl         = 0x0002
	modShift           = 0x0004
	modNoRepeat        = 0x4000
	vkBack             = 0x08
	vkReturn           = 0x0D
	vkEscape           = 0x1B
	vkSpace            = 0x20
	vkKeyA             = 0x41
	vkKeyD             = 0x44
	vkKeyS             = 0x53
	vkKeyV             = 0x56

	swpNoSize     = 0x0001
	swpNoActivate = 0x0010
	hwndTopMost   = ^uintptr(0) // -1

	wdaExcludeFromCapture = 0x00000011

	dtLeft        = 0x00000000
	dtCenter      = 0x00000001
	dtVCenter     = 0x00000004
	dtWordBreak   = 0x00000010
	dtSingleLine  = 0x00000020
	dtCalcRect    = 0x00000400
	dtNoPrefix    = 0x00000800
	dtEditControl = 0x00002000
	dtEndEllipsis = 0x00008000

	hudZoneNone       = 0
	hudZoneDrag       = 1
	hudZoneMicBtn     = 2
	hudZoneHushBtn    = 3
	hudZoneCloseBtn   = 4
	hudZoneCompactBtn = 5
	hudZoneAutoBtn    = 6
	hudZoneInput      = 7
	hudZoneStopBtn    = 8
	hudZoneSendBtn    = 9
	hudZoneApproveBtn = 10
	hudZoneRejectBtn  = 11
	hudZoneWhisper    = 12
)

type wTrackMouseEvent struct {
	CbSize      uint32
	DwFlags     uint32
	HwndTrack   uintptr
	DwHoverTime uint32
}

type hudHitLayout struct {
	Width      int
	Height     int
	PillHeight int
	WhisperTop int
	InputBox   image.Rectangle
	MicBtn     image.Rectangle
	StopBtn    image.Rectangle
	HushBtn    image.Rectangle
	SendBtn    image.Rectangle
	CloseBtn   image.Rectangle
	CompactBtn image.Rectangle
	AutoBtn    image.Rectangle
	ApproveBtn image.Rectangle
	RejectBtn  image.Rectangle
}

func (l hudHitLayout) isButtonZone(z int) bool {
	switch z {
	case hudZoneMicBtn, hudZoneHushBtn, hudZoneStopBtn, hudZoneSendBtn,
		hudZoneCloseBtn, hudZoneCompactBtn, hudZoneAutoBtn, hudZoneApproveBtn, hudZoneRejectBtn:
		return true
	default:
		return false
	}
}

func (l hudHitLayout) hitZone(x, y int) int {
	if x < 0 || x >= l.Width || y < 0 || y >= l.Height {
		return hudZoneNone
	}
	// Transparent 8px gap between top-center capsule pill and detached whisper platter
	if l.PillHeight > 0 && y >= l.PillHeight && (l.WhisperTop <= 0 || y < l.WhisperTop) {
		return hudZoneNone
	}
	pt := image.Pt(x, y)
	if !l.CloseBtn.Empty() && pt.In(l.CloseBtn) {
		return hudZoneCloseBtn
	}
	if !l.SendBtn.Empty() && pt.In(l.SendBtn) {
		return hudZoneSendBtn
	}
	if !l.HushBtn.Empty() && pt.In(l.HushBtn) {
		return hudZoneHushBtn
	}
	if !l.StopBtn.Empty() && pt.In(l.StopBtn) {
		return hudZoneStopBtn
	}
	if !l.MicBtn.Empty() && pt.In(l.MicBtn) {
		return hudZoneMicBtn
	}
	if !l.ApproveBtn.Empty() && pt.In(l.ApproveBtn) {
		return hudZoneApproveBtn
	}
	if !l.RejectBtn.Empty() && pt.In(l.RejectBtn) {
		return hudZoneRejectBtn
	}
	if !l.CompactBtn.Empty() && pt.In(l.CompactBtn) {
		return hudZoneCompactBtn
	}
	if !l.AutoBtn.Empty() && pt.In(l.AutoBtn) {
		return hudZoneAutoBtn
	}
	if !l.InputBox.Empty() && pt.In(l.InputBox) {
		return hudZoneInput
	}
	if l.WhisperTop > 0 && y >= l.WhisperTop {
		return hudZoneWhisper
	}
	return hudZoneDrag
}

type winHUDController struct {
	mu      sync.Mutex
	state   HUDState
	onAct   func(HUDAction)
	onText  func(string)
	started bool
	hwnd    uintptr
	tid     uint32
	done    chan struct{}

	// Owned exclusively by the dedicated Win32 HUD thread:
	layout         hudHitLayout
	posX           int32
	posY           int32
	anchorCenterX  int32
	anchorTop      int32
	positioned     bool
	userMoved      bool
	hoverZone      int
	pressedZone    int
	dragging       bool
	dragMoved      bool
	dragStartX     int32
	dragStartY     int32
	dragOffX       int32
	dragOffY       int32
	trackingLeave  bool
	timerRunning   bool
	hotkeyPrimary  bool
	hotkeyLegacy   bool
	typingFocus    bool
	typedDraft     string
	pendingUTF16Hi rune
	animPhase      float64
	smoothEnergy   float64
}

var (
	globalWinHUD                winHUDController
	hudClassOnce                sync.Once
	hudClassAtom                uint16
	hudClassName                = utf16.Encode([]rune("LocalMCPSkydiveFloatingHUD\x00"))
	hudWindowTitle              = utf16.Encode([]rune("Skydive\x00"))
	hudFontFamily               = utf16.Encode([]rune("Microsoft YaHei UI\x00"))
	hudForceNativeWindowForTest atomic.Bool

	hudScreenVisible       atomic.Bool
	hudIsDragging          atomic.Bool
	hudTypingFocusedAtomic atomic.Bool
	hudScreenLeft          atomic.Int32
	hudScreenTop           atomic.Int32
	hudScreenRight         atomic.Int32
	hudScreenBottom        atomic.Int32
)

func isPointOnHUDWindow(x, y int32) bool {
	if hudIsDragging.Load() {
		return true
	}
	if !hudScreenVisible.Load() {
		return false
	}
	return x >= hudScreenLeft.Load() && x < hudScreenRight.Load() &&
		y >= hudScreenTop.Load() && y < hudScreenBottom.Load()
}

func isHUDTypingFocused() bool {
	return hudTypingFocusedAtomic.Load()
}

func isHeadlessGoTest() bool {
	return flag.Lookup("test.v") != nil && !hudForceNativeWindowForTest.Load()
}

func systemHUDDPI() int {
	ensureWinDPIAware()
	if pGetDpiForSystem.Find() == nil {
		if r, _, _ := pGetDpiForSystem.Call(); r >= 72 && r <= 384 {
			return int(r)
		}
	}
	return 96
}

// queryPrimaryWorkArea inspects the primary monitor's exact taskbar-safe work area via SPI_GETWORKAREA.
func queryPrimaryWorkArea() wRect {
	ensureWinDPIAware()
	if pSystemParametersInfoW.Find() == nil {
		var rc wRect
		if ok, _, _ := pSystemParametersInfoW.Call(spiGetWorkArea, 0, uintptr(unsafe.Pointer(&rc)), 0); ok != 0 {
			if rc.Right-rc.Left >= 320 && rc.Bottom-rc.Top >= 240 {
				return rc
			}
		}
	}
	cx, _, _ := pGetSystemMetrics.Call(smCxScreen)
	cy, _, _ := pGetSystemMetrics.Call(smCyScreen)
	w := int32(cx)
	h := int32(cy)
	if w <= 0 {
		w = 1920
	}
	if h <= 0 {
		h = 1080
	}
	return wRect{Left: 0, Top: 0, Right: w, Bottom: max(240, h-56)}
}

func ensureHUDWindowClass() bool {
	hudClassOnce.Do(func() {
		mod, _, _ := pGetModuleHandleW.Call(0)
		wndProc := syscall.NewCallback(func(hwnd, msg, wParam, lParam uintptr) uintptr {
			return globalWinHUD.wndProc(hwnd, uint32(msg), wParam, lParam)
		})
		wc := wWndClassEx{
			CbSize:        uint32(unsafe.Sizeof(wWndClassEx{})),
			Style:         csDblClks,
			LpfnWndProc:   wndProc,
			HInstance:     mod,
			LpszClassName: &hudClassName[0],
		}
		atom, _, _ := pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
		hudClassAtom = uint16(atom)
	})
	return hudClassAtom != 0
}

func hostInitHUD(onAct func(HUDAction), onText func(string)) {
	if isHeadlessGoTest() {
		return
	}
	globalWinHUD.ensureStarted(onAct, onText)
}

func hostUpdateHUD(st HUDState, onAct func(HUDAction), onText func(string)) {
	if isHeadlessGoTest() {
		return
	}
	globalWinHUD.update(st, onAct, onText)
}

func hostCloseHUD() {
	globalWinHUD.shutdown()
}

func (c *winHUDController) ensureStarted(onAct func(HUDAction), onText func(string)) uintptr {
	c.mu.Lock()
	if onAct != nil {
		c.onAct = onAct
	}
	if onText != nil {
		c.onText = onText
	}
	if c.started {
		hwnd := c.hwnd
		c.mu.Unlock()
		return hwnd
	}
	if !ensureHUDWindowClass() {
		c.mu.Unlock()
		return 0
	}
	c.started = true
	done := make(chan struct{})
	c.done = done
	ready := make(chan uintptr, 1)
	go c.runLoop(ready, done)
	c.mu.Unlock()
	return <-ready
}

func (c *winHUDController) update(st HUDState, onAct func(HUDAction), onText func(string)) {
	c.mu.Lock()
	c.state = st
	if onAct != nil {
		c.onAct = onAct
	}
	if onText != nil {
		c.onText = onText
	}
	hwnd := c.hwnd
	started := c.started
	if !st.Visible && !started {
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()

	if !started {
		hwnd = c.ensureStarted(onAct, onText)
	}
	if hwnd != 0 {
		_, _, _ = pPostMessageW.Call(hwnd, wmHUDRefresh, 0, 0)
	}
}

func (c *winHUDController) shutdown() {
	c.mu.Lock()
	hwnd := c.hwnd
	done := c.done
	started := c.started
	c.state.Visible = false
	c.mu.Unlock()

	hudScreenVisible.Store(false)
	hudIsDragging.Store(false)
	hudTypingFocusedAtomic.Store(false)
	if started && hwnd != 0 {
		_, _, _ = pPostMessageW.Call(hwnd, wmHUDShutdown, 0, 0)
		if done != nil {
			<-done
		}
	}
}

func (c *winHUDController) setTypingFocusOnThread(hwnd uintptr, focused bool) {
	if c.typingFocus == focused {
		return
	}
	c.typingFocus = focused
	c.pendingUTF16Hi = 0
	hudTypingFocusedAtomic.Store(focused)

	// GWL_EXSTYLE = -20 => ^uintptr(19)
	const gwlExStyleIdx = ^uintptr(19)
	if pGetWindowLongPtrW.Find() == nil && pSetWindowLongPtrW.Find() == nil {
		ex, _, _ := pGetWindowLongPtrW.Call(hwnd, gwlExStyleIdx)
		if focused {
			ex &^= uintptr(wsExNoActivate)
			_, _, _ = pSetWindowLongPtrW.Call(hwnd, gwlExStyleIdx, ex)
			_, _, _ = pSetForegroundWindow.Call(hwnd)
			_, _, _ = pSetFocus.Call(hwnd)
		} else {
			ex |= uintptr(wsExNoActivate)
			_, _, _ = pSetWindowLongPtrW.Call(hwnd, gwlExStyleIdx, ex)
		}
	}
}

func readClipboardUnicodeText(hwnd uintptr) string {
	if pOpenClipboard.Find() != nil || pGetClipboardData.Find() != nil || pGlobalLock.Find() != nil {
		return ""
	}
	ok, _, _ := pOpenClipboard.Call(hwnd)
	if ok == 0 {
		return ""
	}
	defer pCloseClipboard.Call()
	hMem, _, _ := pGetClipboardData.Call(cfUnicodeText)
	if hMem == 0 {
		return ""
	}
	ptr, _, _ := pGlobalLock.Call(hMem)
	if ptr == 0 {
		return ""
	}
	defer pGlobalUnlock.Call(hMem)

	byteLen, _, _ := pGlobalSize.Call(hMem)
	if byteLen < 2 || pRtlMoveMemory.Find() != nil {
		return ""
	}
	var u16 [512]uint16
	maxBytes := uintptr(len(u16) * 2)
	if byteLen > maxBytes {
		byteLen = maxBytes
	}
	_, _, _ = pRtlMoveMemory.Call(uintptr(unsafe.Pointer(&u16[0])), ptr, byteLen)
	limit := int(byteLen / 2)
	n := 0
	for n < limit && u16[n] != 0 {
		n++
	}
	s := string(utf16.Decode(u16[:n]))
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return strings.TrimSpace(s)
}

func (c *winHUDController) submitDraftOnThread(hwnd uintptr) {
	txt := strings.TrimSpace(c.typedDraft)
	c.typedDraft = ""
	c.setTypingFocusOnThread(hwnd, false)
	c.repaintOnThread(hwnd)
	if txt == "" {
		return
	}
	c.mu.Lock()
	cbText := c.onText
	c.mu.Unlock()
	if cbText != nil {
		go cbText(txt)
	}
}

func (c *winHUDController) syncAnimTimer(hwnd uintptr, st HUDState) {
	want := st.Visible && (st.Recording || st.Speaking || st.Working || c.typingFocus)
	if want && !c.timerRunning {
		if pSetTimer.Find() == nil {
			if r, _, _ := pSetTimer.Call(hwnd, hudAnimTimerID, hudAnimInterval, 0); r != 0 {
				c.timerRunning = true
			}
		}
	} else if !want && c.timerRunning {
		if pKillTimer.Find() == nil {
			_, _, _ = pKillTimer.Call(hwnd, hudAnimTimerID)
		}
		c.timerRunning = false
	}
}

func (c *winHUDController) runLoop(ready chan<- uintptr, done chan struct{}) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(done)

	if inDesk, _, _ := pOpenInputDesktop.Call(0, 0, 0x10000000); inDesk != 0 {
		_, _, _ = pSetThreadDesktop.Call(inDesk)
		defer pCloseDesktop.Call(inDesk)
	}

	mod, _, _ := pGetModuleHandleW.Call(0)
	exStyle := uintptr(wsExLayered | wsExTopMost | wsExToolWindow | wsExNoActivate)
	hwnd, _, _ := pCreateWindowExW.Call(
		exStyle,
		uintptr(unsafe.Pointer(&hudClassName[0])),
		uintptr(unsafe.Pointer(&hudWindowTitle[0])),
		wsPopup,
		0, 0, 1, 1,
		0, 0, mod, 0,
	)
	tid, _, _ := pGetCurrentThreadId.Call()
	c.mu.Lock()
	c.hwnd = hwnd
	c.tid = uint32(tid)
	if hwnd == 0 {
		c.started = false
	}
	c.mu.Unlock()
	ready <- hwnd
	if hwnd == 0 {
		return
	}

	if pSetWindowDisplayAffinity.Find() == nil {
		_, _, _ = pSetWindowDisplayAffinity.Call(hwnd, wdaExcludeFromCapture)
	}
	if pRegisterHotKey.Find() == nil {
		// Primary: Ctrl+Shift+Space (OpenAI Skydive official Windows shortcut)
		if ok, _, _ := pRegisterHotKey.Call(hwnd, hudHotKeyPrimaryID, modControl|modShift|modNoRepeat, vkSpace); ok != 0 {
			c.hotkeyPrimary = true
		}
		// Secondary fallback: Alt+Shift+S
		if ok, _, _ := pRegisterHotKey.Call(hwnd, hudHotKeyLegacyID, modAlt|modShift|modNoRepeat, vkKeyS); ok != 0 {
			c.hotkeyLegacy = true
		}
	}

	var msg wMsg
	for {
		r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		_, _, _ = pTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		_, _, _ = pDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}

	if c.timerRunning && pKillTimer.Find() == nil {
		_, _, _ = pKillTimer.Call(hwnd, hudAnimTimerID)
		c.timerRunning = false
	}
	if pUnregisterHotKey.Find() == nil {
		if c.hotkeyPrimary {
			_, _, _ = pUnregisterHotKey.Call(hwnd, hudHotKeyPrimaryID)
			c.hotkeyPrimary = false
		}
		if c.hotkeyLegacy {
			_, _, _ = pUnregisterHotKey.Call(hwnd, hudHotKeyLegacyID)
			c.hotkeyLegacy = false
		}
	}
	hudScreenVisible.Store(false)
	hudIsDragging.Store(false)
	hudTypingFocusedAtomic.Store(false)
	_, _, _ = pDestroyWindow.Call(hwnd)
	c.mu.Lock()
	c.hwnd = 0
	c.tid = 0
	c.started = false
	c.mu.Unlock()
}

func unpackClientXY(lParam uintptr) (int, int) {
	x := int(int16(uint16(lParam & 0xFFFF)))
	y := int(int16(uint16((lParam >> 16) & 0xFFFF)))
	return x, y
}

func (c *winHUDController) updateAtomicBounds(visible bool, x, y int32, w, h int) {
	if !visible || w <= 0 || h <= 0 {
		hudScreenVisible.Store(false)
		return
	}
	hudScreenLeft.Store(x)
	hudScreenTop.Store(y)
	hudScreenRight.Store(x + int32(w))
	hudScreenBottom.Store(y + int32(h))
	hudScreenVisible.Store(true)
}

func isCtrlHeld() bool {
	st, _, _ := pGetAsyncKeyState.Call(0x11) // VK_CONTROL
	return int16(st) < 0
}

func (c *winHUDController) wndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmMouseActivate:
		if c.hoverZone == hudZoneInput || c.typingFocus {
			return maActivate
		}
		return maNoActivate

	case wmKillFocus:
		if c.typingFocus {
			c.setTypingFocusOnThread(hwnd, false)
			c.repaintOnThread(hwnd)
		}
		return 0

	case wmSetCursor:
		if uint16(lParam&0xFFFF) == 1 {
			curID := uintptr(idcArrow)
			if c.layout.isButtonZone(c.hoverZone) {
				curID = idcHand
			} else if c.hoverZone == hudZoneInput {
				curID = idcIBeam
			}
			hCur, _, _ := pLoadCursorW.Call(0, curID)
			if hCur != 0 {
				_, _, _ = pSetCursor.Call(hCur)
			}
			return 1
		}

	case wmHotKey:
		if wParam == hudHotKeyPrimaryID || wParam == hudHotKeyLegacyID {
			c.mu.Lock()
			cb := c.onAct
			c.mu.Unlock()
			if cb != nil {
				go cb(HUDActionHotkeyToggle)
			}
			return 0
		}

	case wmKeyDown:
		if !c.typingFocus {
			return 0
		}
		ctrl := isCtrlHeld()
		switch wParam {
		case vkReturn:
			c.submitDraftOnThread(hwnd)
			return 0
		case vkEscape:
			if c.typedDraft != "" {
				c.typedDraft = ""
			} else {
				c.setTypingFocusOnThread(hwnd, false)
			}
			c.repaintOnThread(hwnd)
			return 0
		case vkBack:
			if c.typedDraft != "" {
				runes := []rune(c.typedDraft)
				if ctrl {
					c.typedDraft = ""
				} else {
					c.typedDraft = string(runes[:len(runes)-1])
				}
				c.repaintOnThread(hwnd)
			}
			return 0
		case vkKeyV:
			if ctrl {
				if clip := readClipboardUnicodeText(hwnd); clip != "" {
					combined := []rune(c.typedDraft + clip)
					if len(combined) > 240 {
						combined = combined[:240]
					}
					c.typedDraft = string(combined)
					c.repaintOnThread(hwnd)
				}
				return 0
			}
		case vkKeyD:
			// OpenAI Skydive shortcut: Ctrl+D flips between typing and voice mode
			if ctrl {
				c.setTypingFocusOnThread(hwnd, false)
				c.mu.Lock()
				cb := c.onAct
				c.state.Recording = !c.state.Recording
				c.mu.Unlock()
				c.repaintOnThread(hwnd)
				if cb != nil {
					go cb(HUDActionToggleRecording)
				}
				return 0
			}
		case vkKeyA:
			if ctrl {
				return 0
			}
		}
		return 0

	case wmChar:
		if !c.typingFocus || isCtrlHeld() {
			return 0
		}
		ch := rune(wParam)
		if ch >= 0xD800 && ch <= 0xDBFF {
			c.pendingUTF16Hi = ch
			return 0
		}
		if ch >= 0xDC00 && ch <= 0xDFFF {
			if c.pendingUTF16Hi != 0 {
				ch = utf16.DecodeRune(c.pendingUTF16Hi, ch)
				c.pendingUTF16Hi = 0
			} else {
				return 0
			}
		} else {
			c.pendingUTF16Hi = 0
		}
		if ch < 32 || ch == 127 || !unicode.IsPrint(ch) {
			return 0
		}
		runes := []rune(c.typedDraft)
		if len(runes) < 240 {
			c.typedDraft += string(ch)
			c.repaintOnThread(hwnd)
		}
		return 0

	case wmTimer:
		if wParam == hudAnimTimerID {
			c.animPhase += 0.22
			if c.animPhase > math.Pi*200 {
				c.animPhase -= math.Pi * 200
			}
			c.repaintOnThread(hwnd)
			return 0
		}

	case wmHUDRefresh:
		c.mu.Lock()
		vis := c.state.Visible
		c.mu.Unlock()
		if !vis && c.typingFocus {
			c.setTypingFocusOnThread(hwnd, false)
		}
		c.repaintOnThread(hwnd)
		return 0

	case wmHUDShutdown:
		c.setTypingFocusOnThread(hwnd, false)
		c.syncAnimTimer(hwnd, HUDState{})
		_, _, _ = pShowWindow.Call(hwnd, swHide)
		_, _, _ = pPostThreadMessageW.Call(uintptr(c.tid), wmQuit, 0, 0)
		return 0

	case wmMouseMove:
		if c.dragging {
			var pt wPoint
			_, _, _ = pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
			if math.Abs(float64(pt.X-c.dragStartX)) >= 3 || math.Abs(float64(pt.Y-c.dragStartY)) >= 3 {
				c.dragMoved = true
			}
			if c.dragMoved {
				c.posX = pt.X - c.dragOffX
				c.posY = pt.Y - c.dragOffY
				c.anchorCenterX = c.posX + int32(c.layout.Width)/2
				c.anchorTop = c.posY
				c.userMoved = true
				_, _, _ = pSetWindowPos.Call(hwnd, hwndTopMost, uintptr(c.posX), uintptr(c.posY), 0, 0, swpNoSize|swpNoActivate)
				c.updateAtomicBounds(true, c.posX, c.posY, c.layout.Width, c.layout.Height)
			}
			return 0
		}
		if !c.trackingLeave && pTrackMouseEvent.Find() == nil {
			tme := wTrackMouseEvent{
				CbSize:    uint32(unsafe.Sizeof(wTrackMouseEvent{})),
				DwFlags:   0x00000002, // TME_LEAVE
				HwndTrack: hwnd,
			}
			_, _, _ = pTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
			c.trackingLeave = true
		}
		cx, cy := unpackClientXY(lParam)
		z := c.layout.hitZone(cx, cy)
		if z != c.hoverZone {
			c.hoverZone = z
			c.repaintOnThread(hwnd)
		}
		return 0

	case wmMouseLeave:
		c.trackingLeave = false
		if c.hoverZone != hudZoneNone {
			c.hoverZone = hudZoneNone
			c.repaintOnThread(hwnd)
		}
		return 0

	case wmLButtonDblClk:
		cx, cy := unpackClientXY(lParam)
		z := c.layout.hitZone(cx, cy)
		if z == hudZoneWhisper || (!c.layout.isButtonZone(z) && z != hudZoneInput) {
			c.mu.Lock()
			c.state.Compact = !c.state.Compact
			cb := c.onAct
			c.mu.Unlock()
			c.repaintOnThread(hwnd)
			if cb != nil {
				go cb(HUDActionToggleCompact)
			}
			return 0
		}

	case wmLButtonDn:
		cx, cy := unpackClientXY(lParam)
		z := c.layout.hitZone(cx, cy)
		if z == hudZoneNone {
			return 0
		}
		if z == hudZoneInput {
			c.setTypingFocusOnThread(hwnd, true)
			c.repaintOnThread(hwnd)
			return 0
		}
		if c.layout.isButtonZone(z) {
			c.pressedZone = z
			_, _, _ = pSetCapture.Call(hwnd)
			c.repaintOnThread(hwnd)
			return 0
		}
		if c.typingFocus {
			c.setTypingFocusOnThread(hwnd, false)
		}
		var pt wPoint
		_, _, _ = pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
		c.dragging = true
		c.dragMoved = false
		c.dragStartX = pt.X
		c.dragStartY = pt.Y
		hudIsDragging.Store(true)
		c.pressedZone = hudZoneNone
		c.dragOffX = pt.X - c.posX
		c.dragOffY = pt.Y - c.posY
		_, _, _ = pSetCapture.Call(hwnd)
		return 0

	case wmLButtonUp:
		_, _, _ = pReleaseCapture.Call()
		if c.dragging {
			c.dragging = false
			hudIsDragging.Store(false)
			return 0
		}
		pressed := c.pressedZone
		c.pressedZone = hudZoneNone
		cx, cy := unpackClientXY(lParam)
		z := c.layout.hitZone(cx, cy)
		c.hoverZone = z
		if pressed != hudZoneNone && z == pressed {
			if pressed == hudZoneSendBtn {
				c.submitDraftOnThread(hwnd)
				return 0
			}
			if c.typingFocus && pressed != hudZoneCompactBtn {
				c.setTypingFocusOnThread(hwnd, false)
			}
			c.mu.Lock()
			cb := c.onAct
			switch pressed {
			case hudZoneCloseBtn:
				c.state.Visible = false
			case hudZoneCompactBtn:
				c.state.Compact = !c.state.Compact
			case hudZoneHushBtn:
				c.state.Speaking = false
				c.state.SpeakLevel = 0
			case hudZoneStopBtn:
				c.state.Working = false
				c.state.Speaking = false
			case hudZoneMicBtn:
				c.state.Recording = !c.state.Recording
			}
			c.mu.Unlock()
			c.repaintOnThread(hwnd)
			if cb != nil {
				switch pressed {
				case hudZoneMicBtn:
					go cb(HUDActionToggleRecording)
				case hudZoneHushBtn:
					go cb(HUDActionHush)
				case hudZoneStopBtn:
					go cb(HUDActionStop)
				case hudZoneCloseBtn:
					go cb(HUDActionClose)
				case hudZoneCompactBtn:
					go cb(HUDActionToggleCompact)
				case hudZoneAutoBtn:
					go cb(HUDActionToggleAutonomous)
				case hudZoneApproveBtn:
					go cb(HUDActionApprove)
				case hudZoneRejectBtn:
					go cb(HUDActionReject)
				}
			}
			return 0
		}
		c.repaintOnThread(hwnd)
		return 0
	}

	r, _, _ := pDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}

func (c *winHUDController) repaintOnThread(hwnd uintptr) {
	c.mu.Lock()
	st := c.state
	c.mu.Unlock()

	c.syncAnimTimer(hwnd, st)
	if !st.Visible {
		c.updateAtomicBounds(false, 0, 0, 0, 0)
		_, _, _ = pShowWindow.Call(hwnd, swHide)
		return
	}

	targetEnergy := 0.0
	switch {
	case st.Speaking:
		targetEnergy = max(0.32, st.SpeakLevel)
	case st.Recording:
		targetEnergy = max(0.06, min(1.0, math.Sqrt(max(0.0, st.MicLevel)*4.4)))
	case st.Working:
		targetEnergy = 0.22
	}
	if targetEnergy >= c.smoothEnergy {
		c.smoothEnergy = c.smoothEnergy*0.40 + targetEnergy*0.60
	} else {
		c.smoothEnergy = c.smoothEnergy*0.78 + targetEnergy*0.22
	}

	dpi := systemHUDDPI()
	bgra, w, h, layout := renderHUDSurfaceInternalBGRA(st, dpi, c.hoverZone, c.pressedZone, c.animPhase, c.smoothEnergy, c.typingFocus, c.typedDraft)
	if len(bgra) == 0 || w <= 0 || h <= 0 {
		return
	}
	c.layout = layout

	work := queryPrimaryWorkArea()
	topMargin := int32(math.Round(14.0 * float64(dpi) / 96.0))
	if !c.positioned {
		// Authentic OpenAI ChatGPT Skydive placement: top-center of the primary work area.
		// Anchoring by top Y ensures detached whisper platters drop cleanly below without jumping the pill upward.
		c.anchorCenterX = (work.Left + work.Right) / 2
		c.anchorTop = work.Top + topMargin
		c.positioned = true
	} else if !c.userMoved {
		c.anchorCenterX = (work.Left + work.Right) / 2
		c.anchorTop = work.Top + topMargin
	}
	c.posX = c.anchorCenterX - int32(w)/2
	c.posY = c.anchorTop
	if c.posX+int32(w) > work.Right-8 {
		c.posX = work.Right - int32(w) - 8
	}
	if c.posX < work.Left+8 {
		c.posX = work.Left + 8
	}
	if c.posY+int32(h) > work.Bottom-6 {
		c.posY = max(work.Top+6, work.Bottom-int32(h)-6)
	}
	if c.posY < work.Top+6 {
		c.posY = work.Top + 6
	}

	screenDC, _, _ := pGetDC.Call(0)
	if screenDC == 0 {
		return
	}
	defer pReleaseDC.Call(0, screenDC)
	memDC, _, _ := pCreateCompatibleDC.Call(screenDC)
	if memDC == 0 {
		return
	}
	defer pDeleteDC.Call(memDC)

	var bi wBitmapInfo
	bi.BmiHeader.BiSize = uint32(unsafe.Sizeof(bi.BmiHeader))
	bi.BmiHeader.BiWidth = int32(w)
	bi.BmiHeader.BiHeight = -int32(h)
	bi.BmiHeader.BiPlanes = 1
	bi.BmiHeader.BiBitCount = 32
	var bits unsafe.Pointer
	dib, _, _ := pCreateDIBSection.Call(memDC, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if dib == 0 || bits == nil {
		return
	}
	defer pDeleteObject.Call(dib)

	dstSlice := unsafe.Slice((*byte)(bits), w*h*4)
	copy(dstSlice, bgra)

	old, _, _ := pSelectObject.Call(memDC, dib)
	defer pSelectObject.Call(memDC, old)

	dstPt := wPoint{X: c.posX, Y: c.posY}
	sz := wSize{CX: int32(w), CY: int32(h)}
	srcPt := wPoint{X: 0, Y: 0}
	blend := wBlendFunc{BlendOp: acSrcOver, SourceConstantAlpha: 255, AlphaFormat: acSrcAlpha}
	_, _, _ = pUpdateLayeredWindow.Call(
		hwnd,
		screenDC,
		uintptr(unsafe.Pointer(&dstPt)),
		uintptr(unsafe.Pointer(&sz)),
		memDC,
		uintptr(unsafe.Pointer(&srcPt)),
		0,
		uintptr(unsafe.Pointer(&blend)),
		ulwAlpha,
	)
	showCmd := uintptr(swShowNoActiv)
	if c.typingFocus {
		showCmd = 5 // SW_SHOW
	}
	_, _, _ = pShowWindow.Call(hwnd, showCmd)
	c.updateAtomicBounds(true, c.posX, c.posY, w, h)
}

func normalizeHeardDisplayLine(raw string, voiceSim float64) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if inner, ok := strings.CutPrefix(s, "[voice "); ok {
		inner = strings.TrimSuffix(inner, "]")
		inner = strings.TrimSuffix(inner, "s")
		if inner != "" {
			s = "语音 " + inner + "秒"
		}
	}
	if voiceSim > 0 && !strings.Contains(s, "声纹") {
		s += " · 声纹 " + itoaPercent(voiceSim)
	}
	if runes := []rune(s); len(runes) > 58 {
		s = string(runes[:55]) + "..."
	}
	return s
}

func isRealSpokenTranscript(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" || strings.HasPrefix(s, "[voice ") || strings.HasPrefix(s, "语音 ") {
		return false
	}
	return true
}

func itoaPercent(sim float64) string {
	pct := int(math.Round(max(0, min(1, sim)) * 100))
	if pct >= 100 {
		return "100%"
	}
	if pct >= 10 {
		return string([]byte{'0' + byte(pct/10), '0' + byte(pct%10), '%'})
	}
	return string([]byte{'0' + byte(pct), '%'})
}

// RenderHUDSurfaceBGRA renders the OpenAI Skydive-style top-center Liquid-Glass floating capsule bar
// (and optional detached whisper platter below when ModelReply or Reviewing is active).
func RenderHUDSurfaceBGRA(st HUDState, dpi int, hoverZone, pressedZone int) ([]byte, int, int, hudHitLayout) {
	return RenderHUDComposerSurfaceBGRA(st, dpi, hoverZone, pressedZone, false, "")
}

// RenderHUDComposerSurfaceBGRA renders the Skydive floating capsule bar with explicit composer focus and typed draft state.
func RenderHUDComposerSurfaceBGRA(st HUDState, dpi int, hoverZone, pressedZone int, typingFocus bool, typedDraft string) ([]byte, int, int, hudHitLayout) {
	energy := 0.0
	switch {
	case st.Speaking:
		energy = max(0.45, st.SpeakLevel)
	case st.Recording:
		energy = max(0.14, min(1.0, math.Sqrt(max(0.0, st.MicLevel)*4.2)))
	case st.Working:
		energy = 0.22
	}
	return renderHUDSurfaceInternalBGRA(st, dpi, hoverZone, pressedZone, 0.85, energy, typingFocus, typedDraft)
}

func renderHUDSurfaceInternalBGRA(
	st HUDState,
	dpi int,
	hoverZone, pressedZone int,
	phase, energy float64,
	typingFocus bool,
	typedDraft string,
) ([]byte, int, int, hudHitLayout) {
	if dpi < 72 {
		dpi = 96
	}
	sc := func(px float64) int {
		return max(1, int(math.Round(px*float64(dpi)/96.0)))
	}
	scf := func(px float64) float64 {
		return px * float64(dpi) / 96.0
	}

	memDC, _, _ := pCreateCompatibleDC.Call(0)
	if memDC == 0 {
		return nil, 0, 0, hudHitLayout{}
	}
	defer pDeleteDC.Call(memDC)

	fontInput, _, _ := pCreateFontW.Call(uintptr(int32(-sc(13.2))), 0, 0, 0, 500, 0, 0, 0, 1, 0, 0, 4, 0, uintptr(unsafe.Pointer(&hudFontFamily[0])))
	if fontInput != 0 {
		defer pDeleteObject.Call(fontInput)
	}
	fontBtn, _, _ := pCreateFontW.Call(uintptr(int32(-sc(11.8))), 0, 0, 0, 600, 0, 0, 0, 1, 0, 0, 4, 0, uintptr(unsafe.Pointer(&hudFontFamily[0])))
	if fontBtn != 0 {
		defer pDeleteObject.Call(fontBtn)
	}
	fontBody, _, _ := pCreateFontW.Call(uintptr(int32(-sc(13.0))), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 4, 0, uintptr(unsafe.Pointer(&hudFontFamily[0])))
	if fontBody != 0 {
		defer pDeleteObject.Call(fontBody)
	}

	type textCmd struct {
		font  uintptr
		text  string
		rect  image.Rectangle
		flags uint32
		col   color.NRGBA
	}

	// =========================================================================
	// Authentic ChatGPT / OpenAI Skydive Neutral Dark Liquid-Glass Palette
	// =========================================================================
	pillW := sc(436)
	pillH := sc(46)
	pillR := float64(pillH) * 0.5

	bgGlass := color.NRGBA{R: 24, G: 24, B: 27, A: 242} // #18181b translucent charcoal obsidian
	rimCol := color.NRGBA{R: 255, G: 255, B: 255, A: 40}
	switch {
	case st.Reviewing:
		rimCol = color.NRGBA{R: 251, G: 191, B: 36, A: 175}
	case typingFocus:
		rimCol = color.NRGBA{R: 255, G: 255, B: 255, A: 96}
	case st.Recording || st.Working || st.Speaking:
		rimCol = color.NRGBA{R: 255, G: 255, B: 255, A: 72}
	}

	// Check whether a detached floating whisper platter should appear 8px below the top capsule pill.
	// Unlike a bloated always-open companion card, the whisper platter ONLY renders when there is an
	// actual visual reply/error/review prompt and st.Compact is false.
	whisperText := strings.TrimSpace(st.ModelReply)
	if whisperText == "" && st.Reviewing {
		whisperText = cmp.Or(strings.TrimSpace(st.ActionLabel), "确认执行此桌面操作？")
	}
	showWhisper := !st.Compact && (whisperText != "" || st.Reviewing)

	gapH := 0
	whisperH := 0
	whisperPadX := sc(14)
	whisperPadY := sc(10)
	reviewRowH := 0
	if showWhisper {
		if runes := []rune(whisperText); len(runes) > 360 {
			whisperText = string(runes[:357]) + "..."
		}
		availW := pillW - whisperPadX*2 - sc(22)
		u16 := utf16.Encode([]rune(whisperText + "\x00"))
		calcRc := wRect{Left: 0, Top: 0, Right: int32(availW), Bottom: int32(sc(380))}
		if fontBody != 0 {
			oldF, _, _ := pSelectObject.Call(memDC, fontBody)
			_, _, _ = pDrawTextW.Call(memDC, uintptr(unsafe.Pointer(&u16[0])), ^uintptr(0), uintptr(unsafe.Pointer(&calcRc)), dtWordBreak|dtEditControl|dtNoPrefix|dtCalcRect)
			_, _, _ = pSelectObject.Call(memDC, oldF)
		}
		txtH := max(sc(20), min(sc(168), int(calcRc.Bottom-calcRc.Top)+sc(2)))
		if st.Reviewing {
			reviewRowH = sc(32)
		}
		gapH = sc(8)
		whisperH = whisperPadY*2 + txtH + reviewRowH
	}

	totalH := pillH + gapH + whisperH
	bgra := make([]byte, pillW*totalH*4)

	// 1. Paint Top-Center Liquid-Glass Capsule Pill + top specular highlight
	hudFillRoundedRectBGRA(bgra, pillW, totalH, image.Rect(0, 0, pillW, pillH), pillR, bgGlass, rimCol, scf(1.15))
	specInset := sc(20)
	hudBlendRectBGRA(bgra, pillW, totalH, image.Rect(specInset, sc(1), pillW-specInset, sc(2)), color.NRGBA{R: 255, G: 255, B: 255, A: 20})

	// 2. Left: Crisp Anti-Aliased Vector Skydive 6-Petal Aperture Emblem
	logoCX := scf(24)
	logoCY := float64(pillH) * 0.5
	logoRot := 0.25
	if st.Working {
		logoRot = phase * 0.42
	} else if st.Recording {
		logoRot = 0.25 + 0.08*math.Sin(phase*0.9)
	}
	logoCol := color.NRGBA{R: 244, G: 244, B: 245, A: 248}
	if !st.Recording && !st.Working && !typingFocus {
		logoCol = color.NRGBA{R: 212, G: 212, B: 216, A: 225}
	}
	hudPaintSkydiveEmblemBGRA(bgra, pillW, totalH, logoCX, logoCY, scf(8.2), logoRot, logoCol)

	// 3. Right Circular Controls inside Capsule (right-to-left: [×], optional [↑ Send] or [■ Stop], [Mic])
	closeSz := sc(26)
	closeX := pillW - sc(9) - closeSz
	closeY := (pillH - closeSz) / 2
	closeRect := image.Rect(closeX, closeY, closeX+closeSz, closeY+closeSz)

	rightCursor := closeX - sc(5)
	btnSz := sc(30)
	btnY := (pillH - btnSz) / 2

	var sendRect, stopRect, hushRect image.Rectangle
	cleanDraft := strings.TrimSpace(typedDraft)
	if cleanDraft != "" {
		sx := rightCursor - btnSz
		sendRect = image.Rect(sx, btnY, sx+btnSz, btnY+btnSz)
		rightCursor = sx - sc(5)
	} else if st.Speaking {
		hx := rightCursor - btnSz
		hushRect = image.Rect(hx, btnY, hx+btnSz, btnY+btnSz)
		stopRect = hushRect
		rightCursor = hx - sc(5)
	} else if st.Working || st.SubloopLive {
		stx := rightCursor - btnSz
		stopRect = image.Rect(stx, btnY, stx+btnSz, btnY+btnSz)
		rightCursor = stx - sc(5)
	}

	micX := rightCursor - btnSz
	micRect := image.Rect(micX, btnY, micX+btnSz, btnY+btnSz)
	rightCursor = micX - sc(8)

	inputLeft := sc(42)
	inputRect := image.Rect(inputLeft, sc(7), max(inputLeft+sc(40), rightCursor), pillH-sc(7))

	// Paint [×] Minimize button
	if hoverZone == hudZoneCloseBtn || pressedZone == hudZoneCloseBtn {
		ca := uint8(30)
		if pressedZone == hudZoneCloseBtn {
			ca = 48
		}
		hudFillCircleBGRA(bgra, pillW, totalH, float64(closeX+closeSz/2), float64(closeY+closeSz/2), float64(closeSz)*0.5, color.NRGBA{R: 255, G: 255, B: 255, A: ca})
	}
	xCol := color.NRGBA{R: 161, G: 161, B: 170, A: 230}
	if hoverZone == hudZoneCloseBtn {
		xCol = color.NRGBA{R: 250, G: 250, B: 250, A: 255}
	}
	hudPaintCloseGlyphBGRA(bgra, pillW, totalH, float64(closeX)+float64(closeSz)*0.5, float64(closeY)+float64(closeSz)*0.5, scf(4.2), scf(1.55), xCol)

	// Paint optional [↑ Send] button
	if !sendRect.Empty() {
		scx := float64(sendRect.Min.X) + float64(btnSz)*0.5
		scy := float64(sendRect.Min.Y) + float64(btnSz)*0.5
		sFill := color.NRGBA{R: 244, G: 244, B: 245, A: 255}
		if hoverZone == hudZoneSendBtn {
			sFill = color.NRGBA{R: 255, G: 255, B: 255, A: 255}
		}
		hudFillCircleBGRA(bgra, pillW, totalH, scx, scy, float64(btnSz)*0.5, sFill)
		hudPaintUpArrowGlyphBGRA(bgra, pillW, totalH, scx, scy, scf(5.2), scf(1.85), color.NRGBA{R: 24, G: 24, B: 27, A: 255})
	}

	// Paint optional [■ Stop] button (OpenAI Skydive Stop button)
	if !stopRect.Empty() {
		stcx := float64(stopRect.Min.X) + float64(btnSz)*0.5
		stcy := float64(stopRect.Min.Y) + float64(btnSz)*0.5
		isHov := hoverZone == hudZoneStopBtn || hoverZone == hudZoneHushBtn
		stBg := color.NRGBA{R: 239, G: 68, B: 68, A: 48}
		stSq := color.NRGBA{R: 252, G: 165, B: 165, A: 255}
		if isHov {
			stBg = color.NRGBA{R: 239, G: 68, B: 68, A: 230}
			stSq = color.NRGBA{R: 255, G: 255, B: 255, A: 255}
		}
		hudFillRoundedRectBGRA(bgra, pillW, totalH, stopRect, float64(btnSz)*0.5, stBg, color.NRGBA{R: 248, G: 113, B: 113, A: 135}, scf(1.0))
		halfSq := sc(4.4)
		sqRc := image.Rect(int(math.Round(stcx))-halfSq, int(math.Round(stcy))-halfSq, int(math.Round(stcx))+halfSq, int(math.Round(stcy))+halfSq)
		hudFillRoundedRectBGRA(bgra, pillW, totalH, sqRc, scf(1.8), stSq, color.NRGBA{}, 0)
	}

	// Paint [Mic] Toggle Button (high-contrast white pill when Listening, translucent dark glass when idle)
	mcx := float64(micRect.Min.X) + float64(btnSz)*0.5
	mcy := float64(micRect.Min.Y) + float64(btnSz)*0.5
	if st.Recording {
		pulseR := float64(btnSz)*0.5 + scf(2.2)*energy + scf(1.2)*0.5*(1+math.Sin(phase*1.4))
		hudFillCircleBGRA(bgra, pillW, totalH, mcx, mcy, pulseR, color.NRGBA{R: 255, G: 255, B: 255, A: 28})
		mFill := color.NRGBA{R: 244, G: 244, B: 245, A: 255}
		if hoverZone == hudZoneMicBtn {
			mFill = color.NRGBA{R: 255, G: 255, B: 255, A: 255}
		}
		hudFillCircleBGRA(bgra, pillW, totalH, mcx, mcy, float64(btnSz)*0.5, mFill)
		hudPaintMicGlyphBGRA(bgra, pillW, totalH, mcx, mcy, scf(1.0), false, color.NRGBA{R: 24, G: 24, B: 27, A: 255})
	} else {
		mBg := color.NRGBA{R: 255, G: 255, B: 255, A: 20}
		if hoverZone == hudZoneMicBtn {
			mBg = color.NRGBA{R: 255, G: 255, B: 255, A: 40}
		}
		hudFillCircleBGRA(bgra, pillW, totalH, mcx, mcy, float64(btnSz)*0.5, mBg)
		mIconCol := color.NRGBA{R: 228, G: 228, B: 231, A: 245}
		mutedSlash := st.VoiceActive && st.Muted
		if mutedSlash {
			mIconCol = color.NRGBA{R: 251, G: 191, B: 36, A: 245}
		}
		hudPaintMicGlyphBGRA(bgra, pillW, totalH, mcx, mcy, scf(1.0), mutedSlash, mIconCol)
	}

	var cmds []textCmd

	// 4. Center Content: Interactive "Talk or type" Composer vs Live 9-Bar Voice Waveform ("Listening")
	switch {
	case typingFocus || typedDraft != "":
		hudFillRoundedRectBGRA(bgra, pillW, totalH, inputRect, float64(inputRect.Dy())*0.5,
			color.NRGBA{R: 255, G: 255, B: 255, A: 14},
			color.NRGBA{R: 255, G: 255, B: 255, A: 26},
			scf(1.0))
		textPadL := inputRect.Min.X + sc(10)
		textPadR := inputRect.Max.X - sc(10)
		dispDraft := typedDraft
		if runes := []rune(dispDraft); len(runes) > 34 {
			dispDraft = "…" + string(runes[len(runes)-33:])
		}
		if dispDraft == "" {
			cmds = append(cmds, textCmd{
				font:  fontInput,
				text:  "Talk or type…",
				rect:  image.Rect(textPadL, 0, textPadR, pillH),
				flags: dtLeft | dtVCenter | dtSingleLine | dtEndEllipsis | dtNoPrefix,
				col:   color.NRGBA{R: 113, G: 113, B: 122, A: 235},
			})
			if typingFocus && math.Sin(phase*1.45) >= -0.2 {
				caretH := sc(15)
				caretY := (pillH - caretH) / 2
				hudBlendRectBGRA(bgra, pillW, totalH, image.Rect(textPadL, caretY, textPadL+max(1, sc(1.5)), caretY+caretH), color.NRGBA{R: 250, G: 250, B: 250, A: 235})
			}
		} else {
			cmds = append(cmds, textCmd{
				font:  fontInput,
				text:  dispDraft,
				rect:  image.Rect(textPadL, 0, textPadR, pillH),
				flags: dtLeft | dtVCenter | dtSingleLine | dtNoPrefix,
				col:   color.NRGBA{R: 250, G: 250, B: 250, A: 255},
			})
			if typingFocus && fontInput != 0 && math.Sin(phase*1.45) >= -0.2 {
				u16 := utf16.Encode([]rune(dispDraft + "\x00"))
				mrc := wRect{Left: 0, Top: 0, Right: int32(textPadR - textPadL), Bottom: int32(pillH)}
				oldF, _, _ := pSelectObject.Call(memDC, fontInput)
				_, _, _ = pDrawTextW.Call(memDC, uintptr(unsafe.Pointer(&u16[0])), ^uintptr(0), uintptr(unsafe.Pointer(&mrc)), dtLeft|dtSingleLine|dtNoPrefix|dtCalcRect)
				_, _, _ = pSelectObject.Call(memDC, oldF)
				cx := min(textPadR-sc(2), textPadL+int(mrc.Right-mrc.Left)+sc(1))
				caretH := sc(15)
				caretY := (pillH - caretH) / 2
				hudBlendRectBGRA(bgra, pillW, totalH, image.Rect(cx, caretY, cx+max(1, sc(1.5)), caretY+caretH), color.NRGBA{R: 250, G: 250, B: 250, A: 240})
			}
		}

	case st.Recording || st.Speaking:
		// 9-bar clean white symmetric voice waveform (authentic ChatGPT Voice / Skydive Listening bar)
		const numBars = 9
		barW := max(2, sc(2.5))
		barGap := max(2, sc(2.4))
		maxBarH := sc(19)
		minBarH := sc(3.5)
		wx := inputRect.Min.X + sc(4)
		cy := pillH / 2
		env := [numBars]float64{0.28, 0.50, 0.74, 0.92, 1.0, 0.92, 0.74, 0.50, 0.28}
		freqs := [numBars]float64{1.10, 1.42, 1.78, 2.15, 2.40, 2.05, 1.70, 1.38, 1.08}
		for b := 0; b < numBars; b++ {
			osc := 0.5 + 0.5*math.Sin(phase*freqs[b]+float64(b)*0.68)
			amp := energy * env[b] * (0.45 + 0.55*osc)
			bh := max(minBarH, min(maxBarH, int(math.Round(float64(minBarH)+float64(maxBarH-minBarH)*amp))))
			bx := wx + b*(barW+barGap)
			by := cy - bh/2
			bCol := color.NRGBA{R: 250, G: 250, B: 250, A: 245}
			if energy < 0.09 && !st.Speaking {
				bCol = color.NRGBA{R: 113, G: 113, B: 122, A: 205}
			}
			hudFillRoundedRectBGRA(bgra, pillW, totalH, image.Rect(bx, by, bx+barW, by+bh), float64(barW)*0.5, bCol, color.NRGBA{}, 0)
		}
		labelX := wx + numBars*(barW+barGap) + sc(8)
		liveText := "Listening"
		textCol := color.NRGBA{R: 228, G: 228, B: 231, A: 245}
		switch {
		case strings.TrimSpace(st.LivePartial) != "":
			liveText = strings.TrimSpace(st.LivePartial)
			if runes := []rune(liveText); len(runes) > 20 {
				liveText = "…" + string(runes[len(runes)-19:])
			}
			textCol = color.NRGBA{R: 255, G: 255, B: 255, A: 255}
		case st.Working && strings.TrimSpace(st.ActionLabel) != "":
			liveText = strings.TrimSpace(st.ActionLabel)
			textCol = color.NRGBA{R: 250, G: 250, B: 250, A: 255}
		case isRealSpokenTranscript(st.LastHeardSummary):
			liveText = strings.TrimSpace(st.LastHeardSummary)
			textCol = color.NRGBA{R: 212, G: 212, B: 216, A: 240}
		case strings.TrimSpace(st.StatusLabel) != "" && st.StatusLabel != "Talk or type":
			liveText = strings.TrimSpace(st.StatusLabel)
		}
		if labelX < inputRect.Max.X-sc(4) {
			cmds = append(cmds, textCmd{
				font:  fontInput,
				text:  liveText,
				rect:  image.Rect(labelX, 0, inputRect.Max.X, pillH),
				flags: dtLeft | dtVCenter | dtSingleLine | dtEndEllipsis | dtNoPrefix,
				col:   textCol,
			})
		}

	default:
		placeholder := "Control computer · Talk or type"
		pCol := color.NRGBA{R: 161, G: 161, B: 170, A: 232}
		if st.Working {
			placeholder = cmp.Or(strings.TrimSpace(st.ActionLabel), strings.TrimSpace(st.StatusLabel), "Working…")
			pCol = color.NRGBA{R: 244, G: 244, B: 245, A: 250}
		} else if st.VoiceActive && st.Muted {
			placeholder = "Mic muted · Click to type"
			pCol = color.NRGBA{R: 251, G: 191, B: 36, A: 230}
		} else if hoverZone == hudZoneInput {
			pCol = color.NRGBA{R: 212, G: 212, B: 216, A: 248}
		}
		cmds = append(cmds, textCmd{
			font:  fontInput,
			text:  placeholder,
			rect:  image.Rect(inputRect.Min.X+sc(4), 0, inputRect.Max.X, pillH),
			flags: dtLeft | dtVCenter | dtSingleLine | dtEndEllipsis | dtNoPrefix,
			col:   pCol,
		})
	}

	// 5. Optional Detached Floating Whisper Platter (8px transparent gap below top capsule)
	var compRect, approveRect, rejectRect image.Rectangle
	whisperTop := 0
	if showWhisper {
		whisperTop = pillH + gapH
		wRectBox := image.Rect(0, whisperTop, pillW, totalH)
		hudFillRoundedRectBGRA(bgra, pillW, totalH, wRectBox, scf(14), bgGlass, color.NRGBA{R: 255, G: 255, B: 255, A: 36}, scf(1.0))

		// Subtle top-right collapse button [×/▲] on the whisper platter so user can dismiss the note independently
		cSz := sc(20)
		cx := pillW - sc(10) - cSz
		cy := whisperTop + sc(8)
		compRect = image.Rect(cx, cy, cx+cSz, cy+cSz)
		if hoverZone == hudZoneCompactBtn {
			hudFillCircleBGRA(bgra, pillW, totalH, float64(cx+cSz/2), float64(cy+cSz/2), float64(cSz)*0.5, color.NRGBA{R: 255, G: 255, B: 255, A: 28})
		}
		hudPaintCloseGlyphBGRA(bgra, pillW, totalH, float64(cx)+float64(cSz)*0.5, float64(cy)+float64(cSz)*0.5, scf(3.2), scf(1.35), color.NRGBA{R: 161, G: 161, B: 170, A: 215})

		txtBottom := totalH - whisperPadY - reviewRowH
		cmds = append(cmds, textCmd{
			font:  fontBody,
			text:  whisperText,
			rect:  image.Rect(whisperPadX, whisperTop+whisperPadY, cx-sc(6), txtBottom),
			flags: dtLeft | dtWordBreak | dtEditControl | dtEndEllipsis | dtNoPrefix,
			col:   color.NRGBA{R: 244, G: 244, B: 245, A: 252},
		})

		if st.Reviewing {
			rbH := sc(24)
			rbY := totalH - whisperPadY - rbH
			rejW := sc(64)
			appW := sc(68)
			appX := pillW - whisperPadX - appW
			rejX := appX - sc(6) - rejW
			approveRect = image.Rect(appX, rbY, appX+appW, rbY+rbH)
			rejectRect = image.Rect(rejX, rbY, rejX+rejW, rbY+rbH)

			rejBg := color.NRGBA{R: 255, G: 255, B: 255, A: 22}
			if hoverZone == hudZoneRejectBtn {
				rejBg = color.NRGBA{R: 239, G: 68, B: 68, A: 195}
			}
			hudFillRoundedRectBGRA(bgra, pillW, totalH, rejectRect, float64(rbH)*0.5, rejBg, color.NRGBA{R: 255, G: 255, B: 255, A: 42}, scf(1.0))

			appBg := color.NRGBA{R: 244, G: 244, B: 245, A: 245}
			if hoverZone == hudZoneApproveBtn {
				appBg = color.NRGBA{R: 255, G: 255, B: 255, A: 255}
			}
			hudFillRoundedRectBGRA(bgra, pillW, totalH, approveRect, float64(rbH)*0.5, appBg, color.NRGBA{}, 0)

			cmds = append(cmds,
				textCmd{
					font:  fontBtn,
					text:  "取消",
					rect:  rejectRect,
					flags: dtCenter | dtVCenter | dtSingleLine | dtNoPrefix,
					col:   color.NRGBA{R: 244, G: 244, B: 245, A: 255},
				},
				textCmd{
					font:  fontBtn,
					text:  "允许",
					rect:  approveRect,
					flags: dtCenter | dtVCenter | dtSingleLine | dtNoPrefix,
					col:   color.NRGBA{R: 24, G: 24, B: 27, A: 255},
				},
			)
		}
	}

	layout := hudHitLayout{
		Width:      pillW,
		Height:     totalH,
		PillHeight: pillH,
		WhisperTop: whisperTop,
		InputBox:   inputRect,
		MicBtn:     micRect,
		StopBtn:    stopRect,
		HushBtn:    hushRect,
		SendBtn:    sendRect,
		CloseBtn:   closeRect,
		CompactBtn: compRect,
		ApproveBtn: approveRect,
		RejectBtn:  rejectRect,
	}

	// Composite GDI ClearType-free luminance glyph coverage onto premultiplied BGRA surface
	if len(cmds) > 0 {
		var maskBI wBitmapInfo
		maskBI.BmiHeader.BiSize = uint32(unsafe.Sizeof(maskBI.BmiHeader))
		maskBI.BmiHeader.BiWidth = int32(pillW)
		maskBI.BmiHeader.BiHeight = -int32(totalH)
		maskBI.BmiHeader.BiPlanes = 1
		maskBI.BmiHeader.BiBitCount = 32
		var maskBits unsafe.Pointer
		maskDIB, _, _ := pCreateDIBSection.Call(memDC, uintptr(unsafe.Pointer(&maskBI)), 0, uintptr(unsafe.Pointer(&maskBits)), 0, 0)
		if maskDIB != 0 && maskBits != nil {
			defer pDeleteObject.Call(maskDIB)
			oldBmp, _, _ := pSelectObject.Call(memDC, maskDIB)
			defer pSelectObject.Call(memDC, oldBmp)

			_, _, _ = pSetBkMode.Call(memDC, 1)
			_, _, _ = pSetTextColor.Call(memDC, 0x00FFFFFF)
			maskSlice := unsafe.Slice((*byte)(maskBits), pillW*totalH*4)

			for _, tc := range cmds {
				if tc.font == 0 || tc.text == "" || tc.rect.Empty() {
					continue
				}
				rc := tc.rect.Intersect(image.Rect(0, 0, pillW, totalH))
				if rc.Empty() {
					continue
				}
				for y := rc.Min.Y; y < rc.Max.Y; y++ {
					clear(maskSlice[(y*pillW+rc.Min.X)*4 : (y*pillW+rc.Max.X)*4])
				}
				oldF, _, _ := pSelectObject.Call(memDC, tc.font)
				u16 := utf16.Encode([]rune(tc.text + "\x00"))
				wrc := wRect{Left: int32(rc.Min.X), Top: int32(rc.Min.Y), Right: int32(rc.Max.X), Bottom: int32(rc.Max.Y)}
				_, _, _ = pDrawTextW.Call(memDC, uintptr(unsafe.Pointer(&u16[0])), ^uintptr(0), uintptr(unsafe.Pointer(&wrc)), uintptr(tc.flags))
				_, _, _ = pSelectObject.Call(memDC, oldF)

				for y := rc.Min.Y; y < rc.Max.Y; y++ {
					base := y * pillW * 4
					for x := rc.Min.X; x < rc.Max.X; x++ {
						i := base + x*4
						cov := max(maskSlice[i], maskSlice[i+1], maskSlice[i+2])
						if cov == 0 {
							continue
						}
						sa := (uint32(cov)*uint32(tc.col.A) + 127) / 255
						if sa == 0 {
							continue
						}
						hudPremulOverPixel(bgra, i, tc.col.R, tc.col.G, tc.col.B, uint8(sa))
					}
				}
			}
		}
	}

	return bgra, pillW, totalH, layout
}

// ============================================================================
// Sub-Pixel Anti-Aliased SDF Vector Primitives & Skydive Iconography
// ============================================================================

func hudPaintSkydiveEmblemBGRA(bgra []byte, w, h int, cx, cy, r, rot float64, c color.NRGBA) {
	// 6-petal OpenAI / Skydive pinwheel-flower aperture mark
	const petals = 6
	orbit := r * 0.54
	petalLen := r * 0.44
	stroke := max(1.35, r*0.24)
	for k := 0; k < petals; k++ {
		ang := rot + float64(k)*(2*math.Pi/petals)
		px := cx + math.Cos(ang)*orbit
		py := cy + math.Sin(ang)*orbit
		tang := ang + math.Pi*0.36
		dx := math.Cos(tang) * petalLen
		dy := math.Sin(tang) * petalLen
		hudDrawSegmentBGRA(bgra, w, h, px-dx*0.35, py-dy*0.35, px+dx*0.75, py+dy*0.75, stroke, c)
	}
}

func hudPaintMicGlyphBGRA(bgra []byte, w, h int, cx, cy, scale float64, muted bool, c color.NRGBA) {
	// Rounded microphone head capsule
	hw := 2.3 * scale
	topY := cy - 6.2*scale
	botY := cy + 1.2*scale
	hudDrawSegmentBGRA(bgra, w, h, cx, topY+hw, cx, botY-hw, hw*2.0, c)

	// U-shaped cradle arc (bottom semicircle from angle 0 to pi)
	arcCY := cy - 0.5*scale
	arcR := 4.7 * scale
	stroke := max(1.3, 1.5*scale)
	hudDrawBottomArcBGRA(bgra, w, h, cx, arcCY, arcR, stroke, c)

	// Stem and base foot
	stemTop := arcCY + arcR
	stemBot := cy + 6.4*scale
	hudDrawSegmentBGRA(bgra, w, h, cx, stemTop, cx, stemBot, stroke, c)
	hudDrawSegmentBGRA(bgra, w, h, cx-2.6*scale, stemBot, cx+2.6*scale, stemBot, stroke, c)

	if muted {
		hudDrawSegmentBGRA(bgra, w, h, cx-5.8*scale, cy-5.8*scale, cx+5.8*scale, cy+5.8*scale, max(1.4, 1.65*scale), c)
	}
}

func hudPaintCloseGlyphBGRA(bgra []byte, w, h int, cx, cy, arm, stroke float64, c color.NRGBA) {
	hudDrawSegmentBGRA(bgra, w, h, cx-arm, cy-arm, cx+arm, cy+arm, stroke, c)
	hudDrawSegmentBGRA(bgra, w, h, cx+arm, cy-arm, cx-arm, cy+arm, stroke, c)
}

func hudPaintUpArrowGlyphBGRA(bgra []byte, w, h int, cx, cy, span, stroke float64, c color.NRGBA) {
	topY := cy - span
	botY := cy + span
	wing := span * 0.78
	hudDrawSegmentBGRA(bgra, w, h, cx, botY, cx, topY+stroke*0.2, stroke, c)
	hudDrawSegmentBGRA(bgra, w, h, cx-wing, topY+wing, cx, topY, stroke, c)
	hudDrawSegmentBGRA(bgra, w, h, cx+wing, topY+wing, cx, topY, stroke, c)
}

func hudDrawSegmentBGRA(bgra []byte, w, h int, x0, y0, x1, y1, thickness float64, c color.NRGBA) {
	if thickness <= 0 || c.A == 0 {
		return
	}
	rad := thickness * 0.5
	pad := rad + 1.2
	minX := max(0, int(math.Floor(min(x0, x1)-pad)))
	maxX := min(w, int(math.Ceil(max(x0, x1)+pad)))
	minY := max(0, int(math.Floor(min(y0, y1)-pad)))
	maxY := min(h, int(math.Ceil(max(y0, y1)+pad)))

	vx := x1 - x0
	vy := y1 - y0
	lenSq := vx*vx + vy*vy

	for y := minY; y < maxY; y++ {
		py := float64(y) + 0.5
		base := y * w * 4
		for x := minX; x < maxX; x++ {
			px := float64(x) + 0.5
			t := 0.0
			if lenSq > 1e-6 {
				t = max(0.0, min(1.0, ((px-x0)*vx+(py-y0)*vy)/lenSq))
			}
			projX := x0 + t*vx
			projY := y0 + t*vy
			dist := math.Hypot(px-projX, py-projY)
			cov := max(0.0, min(1.0, rad+0.5-dist))
			if cov <= 0 {
				continue
			}
			sa := uint8(math.Round(float64(c.A) * cov))
			hudPremulOverPixel(bgra, base+x*4, c.R, c.G, c.B, sa)
		}
	}
}

func hudDrawBottomArcBGRA(bgra []byte, w, h int, cx, cy, r, thickness float64, c color.NRGBA) {
	if r <= 0 || thickness <= 0 || c.A == 0 {
		return
	}
	halfT := thickness * 0.5
	pad := r + halfT + 1.2
	minX := max(0, int(math.Floor(cx-pad)))
	maxX := min(w, int(math.Ceil(cx+pad)))
	minY := max(0, int(math.Floor(cy-halfT-1.2)))
	maxY := min(h, int(math.Ceil(cy+pad)))

	for y := minY; y < maxY; y++ {
		py := float64(y) + 0.5
		dy := py - cy
		base := y * w * 4
		for x := minX; x < maxX; x++ {
			px := float64(x) + 0.5
			dx := px - cx
			var dist float64
			if dy >= 0 {
				dist = math.Abs(math.Hypot(dx, dy) - r)
			} else {
				// Round caps at left/right endpoints (cx-r, cy) and (cx+r, cy)
				dLeft := math.Hypot(dx+r, dy)
				dRight := math.Hypot(dx-r, dy)
				dist = min(dLeft, dRight)
			}
			cov := max(0.0, min(1.0, halfT+0.5-dist))
			if cov <= 0 {
				continue
			}
			sa := uint8(math.Round(float64(c.A) * cov))
			hudPremulOverPixel(bgra, base+x*4, c.R, c.G, c.B, sa)
		}
	}
}

func hudPremulOverPixel(bgra []byte, i int, sr, sg, sb, sa uint8) {
	if sa == 0 || i+3 >= len(bgra) {
		return
	}
	if sa == 255 {
		bgra[i+0] = sb
		bgra[i+1] = sg
		bgra[i+2] = sr
		bgra[i+3] = 255
		return
	}
	a := uint32(sa)
	inv := 255 - a
	psr := (uint32(sr)*a + 127) / 255
	psg := (uint32(sg)*a + 127) / 255
	psb := (uint32(sb)*a + 127) / 255

	bgra[i+0] = uint8(min(255, psb+(uint32(bgra[i+0])*inv+127)/255))
	bgra[i+1] = uint8(min(255, psg+(uint32(bgra[i+1])*inv+127)/255))
	bgra[i+2] = uint8(min(255, psr+(uint32(bgra[i+2])*inv+127)/255))
	bgra[i+3] = uint8(min(255, a+(uint32(bgra[i+3])*inv+127)/255))
}

func hudBlendRectBGRA(bgra []byte, w, h int, r image.Rectangle, c color.NRGBA) {
	r = r.Intersect(image.Rect(0, 0, w, h))
	if r.Empty() || c.A == 0 {
		return
	}
	for y := r.Min.Y; y < r.Max.Y; y++ {
		base := y * w * 4
		for x := r.Min.X; x < r.Max.X; x++ {
			hudPremulOverPixel(bgra, base+x*4, c.R, c.G, c.B, c.A)
		}
	}
}

func hudFillCircleBGRA(bgra []byte, w, h int, cx, cy, radius float64, c color.NRGBA) {
	if radius <= 0 || c.A == 0 {
		return
	}
	x0 := max(0, int(math.Floor(cx-radius-1)))
	x1 := min(w, int(math.Ceil(cx+radius+1)))
	y0 := max(0, int(math.Floor(cy-radius-1)))
	y1 := min(h, int(math.Ceil(cy+radius+1)))
	for y := y0; y < y1; y++ {
		dy := (float64(y) + 0.5) - cy
		base := y * w * 4
		for x := x0; x < x1; x++ {
			dx := (float64(x) + 0.5) - cx
			dist := math.Hypot(dx, dy)
			cov := max(0.0, min(1.0, radius+0.5-dist))
			if cov <= 0 {
				continue
			}
			sa := uint8(math.Round(float64(c.A) * cov))
			hudPremulOverPixel(bgra, base+x*4, c.R, c.G, c.B, sa)
		}
	}
}

func hudRoundedSDF(px, py, x0, y0, x1, y1, r float64) float64 {
	cx := (x0 + x1) * 0.5
	cy := (y0 + y1) * 0.5
	hx := (x1-x0)*0.5 - r
	hy := (y1-y0)*0.5 - r
	dx := math.Abs(px-cx) - hx
	dy := math.Abs(py-cy) - hy
	outDist := math.Hypot(max(dx, 0), max(dy, 0))
	inDist := min(max(dx, dy), 0)
	return outDist + inDist - r
}

func hudFillRoundedRectBGRA(bgra []byte, w, h int, rect image.Rectangle, radius float64, fill, border color.NRGBA, borderW float64) {
	rc := rect.Intersect(image.Rect(0, 0, w, h))
	if rc.Empty() {
		return
	}
	fx0, fy0 := float64(rect.Min.X), float64(rect.Min.Y)
	fx1, fy1 := float64(rect.Max.X), float64(rect.Max.Y)
	maxR := min(fx1-fx0, fy1-fy0) * 0.5
	r := min(radius, maxR)

	for y := rc.Min.Y; y < rc.Max.Y; y++ {
		py := float64(y) + 0.5
		base := y * w * 4
		for x := rc.Min.X; x < rc.Max.X; x++ {
			px := float64(x) + 0.5
			d := hudRoundedSDF(px, py, fx0, fy0, fx1, fy1, r)
			outerCov := max(0.0, min(1.0, 0.5-d))
			if outerCov <= 0 {
				continue
			}
			i := base + x*4
			if fill.A > 0 {
				sa := uint8(math.Round(float64(fill.A) * outerCov))
				hudPremulOverPixel(bgra, i, fill.R, fill.G, fill.B, sa)
			}
			if border.A > 0 && borderW > 0 {
				innerCov := max(0.0, min(1.0, 0.5-(d+borderW)))
				rimCov := max(0.0, outerCov-innerCov)
				if rimCov > 0 {
					sa := uint8(math.Round(float64(border.A) * rimCov))
					hudPremulOverPixel(bgra, i, border.R, border.G, border.B, sa)
				}
			}
		}
	}
}
