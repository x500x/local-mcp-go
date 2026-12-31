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
	"unicode/utf16"
	"unsafe"
)

var (
	pPostMessageW          = wUser32.NewProc("PostMessageW")
	pSetWindowPos          = wUser32.NewProc("SetWindowPos")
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
	pCreateFontW           = wGdi32.NewProc("CreateFontW")
	pSetBkMode             = wGdi32.NewProc("SetBkMode")
	pSetTextColor          = wGdi32.NewProc("SetTextColor")
)

const (
	wmDestroy       = 0x0002
	wmSetCursor     = 0x0020
	wmMouseActivate = 0x0021
	wmTimer         = 0x0113
	wmLButtonDblClk = 0x0203
	wmMouseLeave    = 0x02A3
	wmHotKey        = 0x0312
	wmHUDRefresh    = 0x8000 + 77
	wmHUDShutdown   = 0x8000 + 78

	csDblClks    = 0x0008
	maNoActivate = 3
	idcArrow     = 32512
	idcHand      = 32649

	spiGetWorkArea = 0x0030

	hudAnimTimerID  = 1
	hudAnimInterval = 33 // ~30 FPS organic voice waveform animation while active

	hudHotKeyID = 0x534B // "SK"
	modAlt      = 0x0001
	modShift    = 0x0004
	modNoRepeat = 0x4000
	vkKeyS      = 0x53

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
	MicBtn     image.Rectangle
	HushBtn    image.Rectangle
	CloseBtn   image.Rectangle
	CompactBtn image.Rectangle
	AutoBtn    image.Rectangle
}

func (l hudHitLayout) isButtonZone(z int) bool {
	return z == hudZoneMicBtn || z == hudZoneHushBtn || z == hudZoneCloseBtn || z == hudZoneCompactBtn || z == hudZoneAutoBtn
}

func (l hudHitLayout) hitZone(x, y int) int {
	pt := image.Pt(x, y)
	if !l.CloseBtn.Empty() && pt.In(l.CloseBtn) {
		return hudZoneCloseBtn
	}
	if !l.CompactBtn.Empty() && pt.In(l.CompactBtn) {
		return hudZoneCompactBtn
	}
	if !l.MicBtn.Empty() && pt.In(l.MicBtn) {
		return hudZoneMicBtn
	}
	if !l.HushBtn.Empty() && pt.In(l.HushBtn) {
		return hudZoneHushBtn
	}
	if !l.AutoBtn.Empty() && pt.In(l.AutoBtn) {
		return hudZoneAutoBtn
	}
	if x >= 0 && x < l.Width && y >= 0 && y < l.Height {
		return hudZoneDrag
	}
	return hudZoneNone
}

type winHUDController struct {
	mu      sync.Mutex
	state   HUDState
	onAct   func(HUDAction)
	started bool
	hwnd    uintptr
	tid     uint32
	done    chan struct{}

	// Owned exclusively by the dedicated Win32 HUD thread:
	layout        hudHitLayout
	posX          int32
	posY          int32
	anchorCenterX int32
	anchorBottom  int32
	positioned    bool
	userMoved     bool
	hoverZone     int
	pressedZone   int
	dragging      bool
	dragMoved     bool
	dragStartX    int32
	dragStartY    int32
	dragOffX      int32
	dragOffY      int32
	trackingLeave bool
	timerRunning  bool
	hotkeyBound   bool
	animPhase     float64
	smoothEnergy  float64
}

var (
	globalWinHUD                winHUDController
	hudClassOnce                sync.Once
	hudClassAtom                uint16
	hudClassName                = utf16.Encode([]rune("LocalMCPSkydiveFloatingHUD\x00"))
	hudWindowTitle              = utf16.Encode([]rune("LocalMCP Skydive Companion\x00"))
	hudFontFamily               = utf16.Encode([]rune("Microsoft YaHei UI\x00"))
	hudForceNativeWindowForTest atomic.Bool

	hudScreenVisible atomic.Bool
	hudIsDragging    atomic.Bool
	hudScreenLeft    atomic.Int32
	hudScreenTop     atomic.Int32
	hudScreenRight   atomic.Int32
	hudScreenBottom  atomic.Int32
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

func hostInitHUD(onAct func(HUDAction)) {
	if isHeadlessGoTest() {
		return
	}
	globalWinHUD.ensureStarted(onAct)
}

func hostUpdateHUD(st HUDState, onAct func(HUDAction)) {
	if isHeadlessGoTest() {
		return
	}
	globalWinHUD.update(st, onAct)
}

func hostCloseHUD() {
	globalWinHUD.shutdown()
}

func (c *winHUDController) ensureStarted(onAct func(HUDAction)) uintptr {
	c.mu.Lock()
	if onAct != nil {
		c.onAct = onAct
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

func (c *winHUDController) update(st HUDState, onAct func(HUDAction)) {
	c.mu.Lock()
	c.state = st
	if onAct != nil {
		c.onAct = onAct
	}
	hwnd := c.hwnd
	started := c.started
	if !st.Visible && !started {
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()

	if !started {
		hwnd = c.ensureStarted(onAct)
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
	if started && hwnd != 0 {
		_, _, _ = pPostMessageW.Call(hwnd, wmHUDShutdown, 0, 0)
		if done != nil {
			<-done
		}
	}
}

func (c *winHUDController) syncAnimTimer(hwnd uintptr, st HUDState) {
	want := st.Visible && (st.Recording || st.Speaking || st.Working)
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

	// Attach to the active interactive input desktop if spawned from a background worker desktop.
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
		if ok, _, _ := pRegisterHotKey.Call(hwnd, hudHotKeyID, modAlt|modShift|modNoRepeat, vkKeyS); ok != 0 {
			c.hotkeyBound = true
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
	if c.hotkeyBound && pUnregisterHotKey.Find() == nil {
		_, _, _ = pUnregisterHotKey.Call(hwnd, hudHotKeyID)
		c.hotkeyBound = false
	}
	hudScreenVisible.Store(false)
	hudIsDragging.Store(false)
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

func (c *winHUDController) wndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmMouseActivate:
		return maNoActivate

	case wmSetCursor:
		if uint16(lParam&0xFFFF) == 1 {
			curID := uintptr(idcArrow)
			if c.layout.isButtonZone(c.hoverZone) {
				curID = idcHand
			}
			hCur, _, _ := pLoadCursorW.Call(0, curID)
			if hCur != 0 {
				_, _, _ = pSetCursor.Call(hCur)
			}
			return 1
		}

	case wmHotKey:
		if wParam == hudHotKeyID {
			c.mu.Lock()
			cb := c.onAct
			c.mu.Unlock()
			if cb != nil {
				go cb(HUDActionHotkeyToggle)
			}
			return 0
		}

	case wmTimer:
		if wParam == hudAnimTimerID {
			c.animPhase += 0.24
			if c.animPhase > math.Pi*200 {
				c.animPhase -= math.Pi * 200
			}
			c.repaintOnThread(hwnd)
			return 0
		}

	case wmHUDRefresh:
		c.repaintOnThread(hwnd)
		return 0

	case wmHUDShutdown:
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
				c.anchorBottom = c.posY + int32(c.layout.Height)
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
		if !c.layout.isButtonZone(z) {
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
		if c.layout.isButtonZone(z) {
			c.pressedZone = z
			_, _, _ = pSetCapture.Call(hwnd)
			c.repaintOnThread(hwnd)
			return 0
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
			c.mu.Lock()
			cb := c.onAct
			// Apply instant (<1ms) optimistic Win32 UI transitions BEFORE spawning background Manager callback
			// so Close, Collapse, Hush, and Mic Toggle never feel laggy or lock-bound.
			switch pressed {
			case hudZoneCloseBtn:
				c.state.Visible = false
			case hudZoneCompactBtn:
				c.state.Compact = !c.state.Compact
			case hudZoneHushBtn:
				c.state.Speaking = false
				c.state.SpeakLevel = 0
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
				case hudZoneCloseBtn:
					go cb(HUDActionClose)
				case hudZoneCompactBtn:
					go cb(HUDActionToggleCompact)
				case hudZoneAutoBtn:
					go cb(HUDActionToggleAutonomous)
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

	// Smooth voice energy envelope so waveform bars glide organically at 30 FPS rather than snapping harshly.
	targetEnergy := 0.0
	switch {
	case st.Speaking:
		targetEnergy = max(0.32, st.SpeakLevel)
	case st.Recording:
		targetEnergy = max(0.08, min(1.0, math.Sqrt(max(0.0, st.MicLevel)*4.4)))
	case st.Working:
		targetEnergy = 0.25
	}
	if targetEnergy >= c.smoothEnergy {
		c.smoothEnergy = c.smoothEnergy*0.42 + targetEnergy*0.58 // fast attack
	} else {
		c.smoothEnergy = c.smoothEnergy*0.78 + targetEnergy*0.22 // smooth decay
	}

	dpi := systemHUDDPI()
	bgra, w, h, layout := renderHUDSurfaceInternalBGRA(st, dpi, c.hoverZone, c.pressedZone, c.animPhase, c.smoothEnergy)
	if len(bgra) == 0 || w <= 0 || h <= 0 {
		return
	}
	c.layout = layout

	work := queryPrimaryWorkArea()
	margin := int32(math.Round(18.0 * float64(dpi) / 96.0))
	if !c.positioned {
		// Default placement: bottom-center above the Windows taskbar (like ChatGPT's Desktop Companion Bar),
		// avoiding Windows 11 bottom-right notification toasts and Quick Settings flyouts.
		c.anchorCenterX = (work.Left + work.Right) / 2
		c.anchorBottom = work.Bottom - margin
		c.positioned = true
	} else if !c.userMoved {
		c.anchorCenterX = (work.Left + work.Right) / 2
		c.anchorBottom = work.Bottom - margin
	}
	c.posX = c.anchorCenterX - int32(w)/2
	c.posY = c.anchorBottom - int32(h)
	// Clamp cleanly inside visible work area so expanding replies or multi-DPI switches never clip off-screen.
	if c.posX+int32(w) > work.Right-8 {
		c.posX = work.Right - int32(w) - 8
	}
	if c.posX < work.Left+8 {
		c.posX = work.Left + 8
	}
	if c.posY+int32(h) > work.Bottom-6 {
		c.posY = work.Bottom - int32(h) - 6
	}
	if c.posY < work.Top+8 {
		c.posY = work.Top + 8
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
	bi.BmiHeader.BiHeight = -int32(h) // top-down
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
	_, _, _ = pShowWindow.Call(hwnd, swShowNoActiv)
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

// RenderHUDSurfaceBGRA renders the anti-aliased dark-glass Skydive floating companion surface (premultiplied 32-bit BGRA)
// in either Compact Capsule Pill mode (st.Compact=true) or Expanded Companion Card mode (st.Compact=false).
func RenderHUDSurfaceBGRA(st HUDState, dpi int, hoverZone, pressedZone int) ([]byte, int, int, hudHitLayout) {
	energy := 0.0
	switch {
	case st.Speaking:
		energy = max(0.45, st.SpeakLevel)
	case st.Recording:
		energy = max(0.12, min(1.0, math.Sqrt(max(0.0, st.MicLevel)*4.2)))
	case st.Working:
		energy = 0.25
	}
	return renderHUDSurfaceInternalBGRA(st, dpi, hoverZone, pressedZone, 0.85, energy)
}

func renderHUDSurfaceInternalBGRA(st HUDState, dpi int, hoverZone, pressedZone int, phase, energy float64) ([]byte, int, int, hudHitLayout) {
	if dpi < 72 {
		dpi = 96
	}
	sc := func(px float64) int {
		return max(1, int(math.Round(px*float64(dpi)/96.0)))
	}

	memDC, _, _ := pCreateCompatibleDC.Call(0)
	if memDC == 0 {
		return nil, 0, 0, hudHitLayout{}
	}
	defer pDeleteDC.Call(memDC)

	fontTitle, _, _ := pCreateFontW.Call(uintptr(int32(-sc(13))), 0, 0, 0, 600, 0, 0, 0, 1, 0, 0, 4, 0, uintptr(unsafe.Pointer(&hudFontFamily[0])))
	if fontTitle != 0 {
		defer pDeleteObject.Call(fontTitle)
	}
	fontBtn, _, _ := pCreateFontW.Call(uintptr(int32(-sc(11.8))), 0, 0, 0, 600, 0, 0, 0, 1, 0, 0, 4, 0, uintptr(unsafe.Pointer(&hudFontFamily[0])))
	if fontBtn != 0 {
		defer pDeleteObject.Call(fontBtn)
	}
	fontBadge, _, _ := pCreateFontW.Call(uintptr(int32(-sc(10.8))), 0, 0, 0, 600, 0, 0, 0, 1, 0, 0, 4, 0, uintptr(unsafe.Pointer(&hudFontFamily[0])))
	if fontBadge != 0 {
		defer pDeleteObject.Call(fontBadge)
	}
	fontSub, _, _ := pCreateFontW.Call(uintptr(int32(-sc(11.5))), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 4, 0, uintptr(unsafe.Pointer(&hudFontFamily[0])))
	if fontSub != 0 {
		defer pDeleteObject.Call(fontSub)
	}
	fontBody, _, _ := pCreateFontW.Call(uintptr(int32(-sc(13.5))), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 4, 0, uintptr(unsafe.Pointer(&hudFontFamily[0])))
	if fontBody != 0 {
		defer pDeleteObject.Call(fontBody)
	}
	fontIcon, _, _ := pCreateFontW.Call(uintptr(int32(-sc(15))), 0, 0, 0, 600, 0, 0, 0, 1, 0, 0, 4, 0, uintptr(unsafe.Pointer(&hudFontFamily[0])))
	if fontIcon != 0 {
		defer pDeleteObject.Call(fontIcon)
	}

	type textCmd struct {
		font  uintptr
		text  string
		rect  image.Rectangle
		flags uint32
		col   color.NRGBA
	}

	// State accent colors (Emerald = listening, Cyan = speaking, Violet = autonomous full-duplex, Slate = idle)
	bgCol := color.NRGBA{R: 11, G: 17, B: 32, A: 245} // deep obsidian glass #0b1120
	borderCol := color.NRGBA{R: 71, G: 85, B: 105, A: 195}
	orbCol := color.NRGBA{R: 100, G: 116, B: 139, A: 255}
	haloCol := color.NRGBA{}
	waveCol := color.NRGBA{R: 100, G: 116, B: 139, A: 195}

	switch {
	case st.Speaking:
		borderCol = color.NRGBA{R: 56, G: 189, B: 248, A: 225}
		orbCol = color.NRGBA{R: 56, G: 189, B: 248, A: 255}
		haloCol = color.NRGBA{R: 56, G: 189, B: 248, A: 84}
		waveCol = color.NRGBA{R: 125, G: 211, B: 252, A: 245}
	case st.SubloopLive && st.Recording:
		borderCol = color.NRGBA{R: 168, G: 85, B: 247, A: 225}
		orbCol = color.NRGBA{R: 192, G: 132, B: 252, A: 255}
		haloCol = color.NRGBA{R: 168, G: 85, B: 247, A: 84}
		waveCol = color.NRGBA{R: 216, G: 180, B: 254, A: 245}
	case st.Recording:
		borderCol = color.NRGBA{R: 16, G: 185, B: 129, A: 220}
		orbCol = color.NRGBA{R: 16, G: 185, B: 129, A: 255}
		haloCol = color.NRGBA{R: 16, G: 185, B: 129, A: 82}
		waveCol = color.NRGBA{R: 52, G: 211, B: 153, A: 245}
	case st.VoiceActive && st.Muted:
		borderCol = color.NRGBA{R: 245, G: 158, B: 11, A: 205}
		orbCol = color.NRGBA{R: 245, G: 158, B: 11, A: 255}
		waveCol = color.NRGBA{R: 251, G: 191, B: 36, A: 210}
	case st.Working:
		borderCol = color.NRGBA{R: 129, G: 140, B: 248, A: 215}
		orbCol = color.NRGBA{R: 129, G: 140, B: 248, A: 255}
		haloCol = color.NRGBA{R: 129, G: 140, B: 248, A: 72}
		waveCol = color.NRGBA{R: 165, G: 180, B: 252, A: 235}
	}

	paintOrbAndWave := func(bgra []byte, w, h, startX, centerY int) int {
		dotR := float64(sc(4.8))
		dotCX := float64(startX) + dotR + float64(sc(2))
		dotCY := float64(centerY)
		if haloCol.A > 0 {
			pulseR := dotR + float64(sc(3.2)) + float64(sc(2.2))*0.5*(1+math.Sin(phase*1.3))
			hudFillCircleBGRA(bgra, w, h, dotCX, dotCY, pulseR, haloCol)
		}
		hudFillCircleBGRA(bgra, w, h, dotCX, dotCY, dotR, orbCol)
		curX := int(math.Round(dotCX+dotR)) + sc(8)

		if st.Recording || st.Speaking || st.Working {
			// 7-bar symmetric rounded voice capsule visualizer
			const numBars = 7
			barW := max(2, sc(2.6))
			barGap := max(2, sc(2.2))
			maxBarH := sc(18)
			minBarH := sc(4)
			env := [numBars]float64{0.36, 0.64, 0.88, 1.0, 0.88, 0.64, 0.36}
			freqs := [numBars]float64{1.15, 1.55, 1.95, 2.30, 1.85, 1.45, 1.10}
			for b := 0; b < numBars; b++ {
				osc := 0.5 + 0.5*math.Sin(phase*freqs[b]+float64(b)*0.72)
				amp := energy * env[b] * (0.48 + 0.52*osc)
				bh := max(minBarH, min(maxBarH, int(math.Round(float64(minBarH)+float64(maxBarH-minBarH)*amp))))
				bx := curX + b*(barW+barGap)
				by := centerY - bh/2
				col := waveCol
				if energy < 0.11 && !st.Speaking {
					col = color.NRGBA{R: 71, G: 85, B: 105, A: 195}
				}
				hudFillRoundedRectBGRA(bgra, w, h, image.Rect(bx, by, bx+barW, by+bh), float64(barW)*0.5, col, color.NRGBA{}, 0)
			}
			curX += numBars*(barW+barGap) + sc(6)
		}
		return curX
	}

	compositeTextCommands := func(bgra []byte, w, h int, cmds []textCmd) {
		var maskBI wBitmapInfo
		maskBI.BmiHeader.BiSize = uint32(unsafe.Sizeof(maskBI.BmiHeader))
		maskBI.BmiHeader.BiWidth = int32(w)
		maskBI.BmiHeader.BiHeight = -int32(h)
		maskBI.BmiHeader.BiPlanes = 1
		maskBI.BmiHeader.BiBitCount = 32
		var maskBits unsafe.Pointer
		maskDIB, _, _ := pCreateDIBSection.Call(memDC, uintptr(unsafe.Pointer(&maskBI)), 0, uintptr(unsafe.Pointer(&maskBits)), 0, 0)
		if maskDIB == 0 || maskBits == nil {
			return
		}
		defer pDeleteObject.Call(maskDIB)
		oldBmp, _, _ := pSelectObject.Call(memDC, maskDIB)
		defer pSelectObject.Call(memDC, oldBmp)

		_, _, _ = pSetBkMode.Call(memDC, 1)             // TRANSPARENT
		_, _, _ = pSetTextColor.Call(memDC, 0x00FFFFFF) // White on black -> luminance == glyph coverage
		maskSlice := unsafe.Slice((*byte)(maskBits), w*h*4)

		for _, tc := range cmds {
			if tc.font == 0 || tc.text == "" || tc.rect.Empty() {
				continue
			}
			rc := tc.rect.Intersect(image.Rect(0, 0, w, h))
			if rc.Empty() {
				continue
			}
			for y := rc.Min.Y; y < rc.Max.Y; y++ {
				clear(maskSlice[(y*w+rc.Min.X)*4 : (y*w+rc.Max.X)*4])
			}
			oldF, _, _ := pSelectObject.Call(memDC, tc.font)
			u16 := utf16.Encode([]rune(tc.text + "\x00"))
			wrc := wRect{Left: int32(rc.Min.X), Top: int32(rc.Min.Y), Right: int32(rc.Max.X), Bottom: int32(rc.Max.Y)}
			_, _, _ = pDrawTextW.Call(memDC, uintptr(unsafe.Pointer(&u16[0])), ^uintptr(0), uintptr(unsafe.Pointer(&wrc)), uintptr(tc.flags))
			_, _, _ = pSelectObject.Call(memDC, oldF)

			for y := rc.Min.Y; y < rc.Max.Y; y++ {
				base := y * w * 4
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

	// ============================================================================
	// MODE A: COMPACT CAPSULE PILL (Sleek ChatGPT-style bottom-center voice pill)
	// ============================================================================
	if st.Compact {
		pillW := sc(412)
		pillH := sc(48)
		padX := sc(14)
		bgra := make([]byte, pillW*pillH*4)

		hudFillRoundedRectBGRA(bgra, pillW, pillH, image.Rect(0, 0, pillW, pillH), float64(pillH)*0.5, bgCol, borderCol, float64(sc(1.3)))

		btnSz := sc(26)
		btnY := (pillH - btnSz) / 2
		closeX := pillW - padX - btnSz
		closeRect := image.Rect(closeX, btnY, closeX+btnSz, btnY+btnSz)

		compX := closeX - sc(5) - btnSz
		compRect := image.Rect(compX, btnY, compX+btnSz, btnY+btnSz)

		micW := sc(84)
		micH := sc(28)
		micY := (pillH - micH) / 2
		micX := compX - sc(6) - micW
		micRect := image.Rect(micX, micY, micX+micW, micY+micH)

		var hushRect image.Rectangle
		leftLimitX := micX - sc(8)
		if st.Speaking {
			hushW := sc(52)
			hushX := micX - sc(5) - hushW
			hushRect = image.Rect(hushX, micY, hushX+hushW, micY+micH)
			leftLimitX = hushX - sc(8)
		}

		layout := hudHitLayout{
			Width:      pillW,
			Height:     pillH,
			MicBtn:     micRect,
			HushBtn:    hushRect,
			CloseBtn:   closeRect,
			CompactBtn: compRect,
		}

		// Paint pill buttons
		closeBg := color.NRGBA{R: 30, G: 41, B: 59, A: 185}
		if hoverZone == hudZoneCloseBtn {
			closeBg = color.NRGBA{R: 239, G: 68, B: 68, A: 230}
		}
		hudFillRoundedRectBGRA(bgra, pillW, pillH, closeRect, float64(btnSz)*0.5, closeBg, color.NRGBA{}, 0)

		compBg := color.NRGBA{R: 30, G: 41, B: 59, A: 185}
		if hoverZone == hudZoneCompactBtn {
			compBg = color.NRGBA{R: 51, G: 65, B: 85, A: 235}
		}
		hudFillRoundedRectBGRA(bgra, pillW, pillH, compRect, float64(btnSz)*0.5, compBg, color.NRGBA{}, 0)

		if !hushRect.Empty() {
			hushBg := color.NRGBA{R: 14, G: 116, B: 144, A: 230}
			if hoverZone == hudZoneHushBtn {
				hushBg = color.NRGBA{R: 8, G: 145, B: 178, A: 248}
			}
			hudFillRoundedRectBGRA(bgra, pillW, pillH, hushRect, float64(micH)*0.5, hushBg, color.NRGBA{R: 56, G: 189, B: 248, A: 185}, float64(sc(1)))
		}

		micLabel := "开启录音"
		micBg := color.NRGBA{R: 37, G: 99, B: 235, A: 230}
		micBorder := color.NRGBA{R: 96, G: 165, B: 250, A: 195}
		if st.Recording {
			micLabel = "● 录音中"
			micBg = color.NRGBA{R: 22, G: 163, B: 74, A: 235}
			micBorder = color.NRGBA{R: 74, G: 222, B: 128, A: 205}
			if hoverZone == hudZoneMicBtn {
				micBg = color.NRGBA{R: 34, G: 197, B: 94, A: 248}
			}
		} else if hoverZone == hudZoneMicBtn {
			micBg = color.NRGBA{R: 59, G: 130, B: 246, A: 248}
		}
		hudFillRoundedRectBGRA(bgra, pillW, pillH, micRect, float64(micH)*0.5, micBg, micBorder, float64(sc(1)))

		textStartX := paintOrbAndWave(bgra, pillW, pillH, padX, pillH/2)
		pillText := cmp.Or(strings.TrimSpace(st.StatusLabel), "Skydive")
		if rep := strings.TrimSpace(st.ModelReply); rep != "" && st.Speaking {
			pillText = rep
		}

		var cmds []textCmd
		if textStartX < leftLimitX {
			cmds = append(cmds, textCmd{
				font:  fontTitle,
				text:  pillText,
				rect:  image.Rect(textStartX, 0, leftLimitX, pillH),
				flags: dtLeft | dtVCenter | dtSingleLine | dtEndEllipsis | dtNoPrefix,
				col:   color.NRGBA{R: 241, G: 245, B: 249, A: 255},
			})
		}
		if !hushRect.Empty() {
			cmds = append(cmds, textCmd{
				font:  fontBtn,
				text:  "打断",
				rect:  hushRect,
				flags: dtCenter | dtVCenter | dtSingleLine | dtNoPrefix,
				col:   color.NRGBA{R: 240, G: 249, B: 255, A: 255},
			})
		}
		cmds = append(cmds,
			textCmd{
				font:  fontBtn,
				text:  micLabel,
				rect:  micRect,
				flags: dtCenter | dtVCenter | dtSingleLine | dtNoPrefix,
				col:   color.NRGBA{R: 255, G: 255, B: 255, A: 255},
			},
			textCmd{
				font:  fontBtn,
				text:  "▲",
				rect:  compRect,
				flags: dtCenter | dtVCenter | dtSingleLine | dtNoPrefix,
				col:   color.NRGBA{R: 203, G: 213, B: 225, A: 245},
			},
			textCmd{
				font:  fontIcon,
				text:  "×",
				rect:  image.Rect(closeRect.Min.X, closeRect.Min.Y-sc(1), closeRect.Max.X, closeRect.Max.Y-sc(1)),
				flags: dtCenter | dtVCenter | dtSingleLine | dtNoPrefix,
				col:   color.NRGBA{R: 226, G: 232, B: 240, A: 245},
			},
		)
		compositeTextCommands(bgra, pillW, pillH, cmds)
		return bgra, pillW, pillH, layout
	}

	// ============================================================================
	// MODE B: EXPANDED COMPANION CARD (492px @ 96 DPI — zero header truncation)
	// ============================================================================
	cardW := sc(492)
	padX := sc(14)
	topH := sc(46)
	radius := float64(sc(14))

	replyText := strings.TrimSpace(st.ModelReply)
	isPlaceholder := false
	if replyText == "" {
		isPlaceholder = true
		switch {
		case st.SubloopLive && st.Recording:
			replyText = "全双工实时会话已开启 — 直接开口说话，边听边看屏幕即时闭环执行。"
		case st.Recording && st.MCPListening:
			replyText = "MCP 实时监听已就绪 — 请直接说出指令，说完即刻连同当前桌面画面回传模型。"
		case st.Recording:
			replyText = "麦克风已就绪（声纹防串音已启用）— 请在对话端发起语音指令，双击空白处可收起为胶囊。"
		default:
			replyText = "点击右上角「开启录音」（或按快捷键 Alt+Shift+S）即可开启桌面实时语音。"
		}
	}
	if runes := []rune(replyText); len(runes) > 380 {
		replyText = string(runes[:377]) + "..."
	}

	heardLine := normalizeHeardDisplayLine(st.LastHeardSummary, st.VoiceSimilarity)

	textAvailW := cardW - padX*2
	replyUTF16 := utf16.Encode([]rune(replyText + "\x00"))
	calcRc := wRect{Left: 0, Top: 0, Right: int32(textAvailW), Bottom: int32(sc(420))}
	if fontBody != 0 {
		oldF, _, _ := pSelectObject.Call(memDC, fontBody)
		_, _, _ = pDrawTextW.Call(memDC, uintptr(unsafe.Pointer(&replyUTF16[0])), ^uintptr(0), uintptr(unsafe.Pointer(&calcRc)), dtWordBreak|dtEditControl|dtNoPrefix|dtCalcRect)
		_, _, _ = pSelectObject.Call(memDC, oldF)
	}
	replyH := int(calcRc.Bottom - calcRc.Top)
	minReplyH := sc(38)
	maxReplyH := sc(184)
	replyH = max(minReplyH, min(maxReplyH, replyH+sc(4)))

	heardBlockH := 0
	if heardLine != "" {
		heardBlockH = sc(24)
	}
	cardH := topH + sc(1) + heardBlockH + sc(10) + replyH + sc(12)
	bgra := make([]byte, cardW*cardH*4)

	// 1. Paint obsidian glass card + crisp state-tinted border + subtle top specular inner highlight
	hudFillRoundedRectBGRA(bgra, cardW, cardH, image.Rect(0, 0, cardW, cardH), radius, bgCol, borderCol, float64(sc(1.25)))
	hudBlendRectBGRA(bgra, cardW, cardH, image.Rect(padX, topH, cardW-padX, topH+max(1, sc(1))), color.NRGBA{R: 51, G: 65, B: 85, A: 145})

	// 2. Right-side header controls (right-to-left: [×] Close, [▼] Collapse, [🎙/●] Mic Pill, optional [打断] or [⚡ 实时])
	iconSz := sc(26)
	iconY := (topH - iconSz) / 2
	closeX := cardW - padX - iconSz
	closeRect := image.Rect(closeX, iconY, closeX+iconSz, iconY+iconSz)

	compX := closeX - sc(5) - iconSz
	compRect := image.Rect(compX, iconY, compX+iconSz, iconY+iconSz)

	micBtnW := sc(96)
	micBtnH := sc(28)
	micBtnY := (topH - micBtnH) / 2
	micBtnX := compX - sc(6) - micBtnW
	micRect := image.Rect(micBtnX, micBtnY, micBtnX+micBtnW, micBtnY+micBtnH)

	var hushRect, autoRect image.Rectangle
	leftLimitX := micBtnX - sc(8)
	if st.Speaking {
		hushW := sc(62)
		hushX := micBtnX - sc(6) - hushW
		hushRect = image.Rect(hushX, micBtnY, hushX+hushW, micBtnY+micBtnH)
		leftLimitX = hushX - sc(8)
	} else if st.SubloopReady {
		autoW := sc(66)
		autoX := micBtnX - sc(6) - autoW
		autoRect = image.Rect(autoX, micBtnY, autoX+autoW, micBtnY+micBtnH)
		leftLimitX = autoX - sc(8)
	}

	layout := hudHitLayout{
		Width:      cardW,
		Height:     cardH,
		MicBtn:     micRect,
		HushBtn:    hushRect,
		CloseBtn:   closeRect,
		CompactBtn: compRect,
		AutoBtn:    autoRect,
	}

	// Paint Close [×] & Collapse [▼] buttons
	closeBg := color.NRGBA{R: 30, G: 41, B: 59, A: 185}
	if hoverZone == hudZoneCloseBtn {
		closeBg = color.NRGBA{R: 239, G: 68, B: 68, A: 228}
	}
	hudFillRoundedRectBGRA(bgra, cardW, cardH, closeRect, float64(sc(7)), closeBg, color.NRGBA{}, 0)

	compBg := color.NRGBA{R: 30, G: 41, B: 59, A: 185}
	if hoverZone == hudZoneCompactBtn {
		compBg = color.NRGBA{R: 51, G: 65, B: 85, A: 235}
	}
	hudFillRoundedRectBGRA(bgra, cardW, cardH, compRect, float64(sc(7)), compBg, color.NRGBA{}, 0)

	// Paint optional Hush [打断] button
	if !hushRect.Empty() {
		hushBg := color.NRGBA{R: 14, G: 116, B: 144, A: 228}
		if hoverZone == hudZoneHushBtn {
			hushBg = color.NRGBA{R: 8, G: 145, B: 178, A: 248}
		}
		hudFillRoundedRectBGRA(bgra, cardW, cardH, hushRect, float64(micBtnH)*0.5, hushBg, color.NRGBA{R: 56, G: 189, B: 248, A: 185}, float64(sc(1)))
	}

	// Paint optional Autonomous Full-Duplex [⚡ 实时] toggle button when configured/detected
	if !autoRect.Empty() {
		autoBg := color.NRGBA{R: 51, G: 65, B: 85, A: 205}
		autoBorder := color.NRGBA{R: 148, G: 163, B: 184, A: 165}
		if st.SubloopLive {
			autoBg = color.NRGBA{R: 126, G: 34, B: 206, A: 235}
			autoBorder = color.NRGBA{R: 216, G: 180, B: 254, A: 210}
			if hoverZone == hudZoneAutoBtn {
				autoBg = color.NRGBA{R: 147, G: 51, B: 234, A: 248}
			}
		} else if hoverZone == hudZoneAutoBtn {
			autoBg = color.NRGBA{R: 71, G: 85, B: 105, A: 235}
		}
		hudFillRoundedRectBGRA(bgra, cardW, cardH, autoRect, float64(micBtnH)*0.5, autoBg, autoBorder, float64(sc(1)))
	}

	// Paint Recording Toggle Pill ([● 结束录音] vs [开启录音])
	var micBg, micBorder color.NRGBA
	micLabel := "开启录音"
	if st.Recording {
		micLabel = "● 结束录音"
		micBg = color.NRGBA{R: 22, G: 163, B: 74, A: 235}
		micBorder = color.NRGBA{R: 74, G: 222, B: 128, A: 205}
		if pressedZone == hudZoneMicBtn {
			micBg = color.NRGBA{R: 21, G: 128, B: 61, A: 250}
		} else if hoverZone == hudZoneMicBtn {
			micBg = color.NRGBA{R: 34, G: 197, B: 94, A: 246}
		}
	} else {
		micBg = color.NRGBA{R: 37, G: 99, B: 235, A: 228}
		micBorder = color.NRGBA{R: 96, G: 165, B: 250, A: 195}
		if pressedZone == hudZoneMicBtn {
			micBg = color.NRGBA{R: 29, G: 78, B: 216, A: 250}
		} else if hoverZone == hudZoneMicBtn {
			micBg = color.NRGBA{R: 59, G: 130, B: 246, A: 246}
		}
	}
	hudFillRoundedRectBGRA(bgra, cardW, cardH, micRect, float64(micBtnH)*0.5, micBg, micBorder, float64(sc(1)))

	// 3. Left Header: Animated Glowing Orb + 7-Bar Waveform + Crisp Status + Voiceprint Badge
	statusStartX := paintOrbAndWave(bgra, cardW, cardH, padX, topH/2)
	headerStatus := cmp.Or(strings.TrimSpace(st.StatusLabel), "Skydive")

	var badgeRect image.Rectangle
	if st.VoiceLockActive && (st.Recording || st.Speaking) {
		badgeW := sc(48)
		badgeH := sc(19)
		if statusStartX+sc(96)+badgeW < leftLimitX {
			badgeX := leftLimitX - badgeW
			badgeY := (topH - badgeH) / 2
			badgeRect = image.Rect(badgeX, badgeY, badgeX+badgeW, badgeY+badgeH)
			hudFillRoundedRectBGRA(bgra, cardW, cardH, badgeRect, float64(badgeH)*0.5,
				color.NRGBA{R: 6, G: 78, B: 59, A: 220},
				color.NRGBA{R: 52, G: 211, B: 153, A: 175},
				float64(sc(1)))
			leftLimitX = badgeX - sc(6)
		}
	}

	var cmds []textCmd
	if statusStartX < leftLimitX {
		cmds = append(cmds, textCmd{
			font:  fontTitle,
			text:  headerStatus,
			rect:  image.Rect(statusStartX, 0, leftLimitX, topH),
			flags: dtLeft | dtVCenter | dtSingleLine | dtEndEllipsis | dtNoPrefix,
			col:   color.NRGBA{R: 241, G: 245, B: 249, A: 255},
		})
	}
	if !badgeRect.Empty() {
		cmds = append(cmds, textCmd{
			font:  fontBadge,
			text:  "声纹锁",
			rect:  badgeRect,
			flags: dtCenter | dtVCenter | dtSingleLine | dtNoPrefix,
			col:   color.NRGBA{R: 167, G: 243, B: 208, A: 255},
		})
	}
	if !hushRect.Empty() {
		cmds = append(cmds, textCmd{
			font:  fontBtn,
			text:  "⏹ 打断",
			rect:  hushRect,
			flags: dtCenter | dtVCenter | dtSingleLine | dtNoPrefix,
			col:   color.NRGBA{R: 240, G: 249, B: 255, A: 255},
		})
	}
	if !autoRect.Empty() {
		autoLbl := "⚡ 实时"
		if st.SubloopLive {
			autoLbl = "⚡ 实时中"
		}
		cmds = append(cmds, textCmd{
			font:  fontBtn,
			text:  autoLbl,
			rect:  autoRect,
			flags: dtCenter | dtVCenter | dtSingleLine | dtNoPrefix,
			col:   color.NRGBA{R: 248, G: 250, B: 252, A: 255},
		})
	}
	cmds = append(cmds,
		textCmd{
			font:  fontBtn,
			text:  micLabel,
			rect:  micRect,
			flags: dtCenter | dtVCenter | dtSingleLine | dtNoPrefix,
			col:   color.NRGBA{R: 255, G: 255, B: 255, A: 255},
		},
		textCmd{
			font:  fontBtn,
			text:  "▼",
			rect:  compRect,
			flags: dtCenter | dtVCenter | dtSingleLine | dtNoPrefix,
			col:   color.NRGBA{R: 203, G: 213, B: 225, A: 245},
		},
		textCmd{
			font:  fontIcon,
			text:  "×",
			rect:  image.Rect(closeRect.Min.X, closeRect.Min.Y-sc(1), closeRect.Max.X, closeRect.Max.Y-sc(1)),
			flags: dtCenter | dtVCenter | dtSingleLine | dtNoPrefix,
			col:   color.NRGBA{R: 226, G: 232, B: 240, A: 245},
		},
	)

	curY := topH + sc(1) + sc(8)
	if heardLine != "" {
		pillRc := image.Rect(padX, curY, cardW-padX, curY+sc(20))
		hudFillRoundedRectBGRA(bgra, cardW, cardH, pillRc, float64(sc(6)),
			color.NRGBA{R: 30, G: 41, B: 59, A: 210},
			color.NRGBA{}, 0)
		cmds = append(cmds, textCmd{
			font:  fontSub,
			text:  "你 · " + heardLine,
			rect:  image.Rect(padX+sc(8), curY, cardW-padX-sc(8), curY+sc(20)),
			flags: dtLeft | dtVCenter | dtSingleLine | dtEndEllipsis | dtNoPrefix,
			col:   color.NRGBA{R: 186, G: 230, B: 253, A: 245},
		})
		curY += heardBlockH
	}

	replyCol := color.NRGBA{R: 248, G: 250, B: 252, A: 255}
	if isPlaceholder {
		replyCol = color.NRGBA{R: 148, G: 163, B: 184, A: 230}
	}
	cmds = append(cmds, textCmd{
		font:  fontBody,
		text:  replyText,
		rect:  image.Rect(padX, curY, cardW-padX, curY+replyH),
		flags: dtLeft | dtWordBreak | dtEditControl | dtEndEllipsis | dtNoPrefix,
		col:   replyCol,
	})

	compositeTextCommands(bgra, cardW, cardH, cmds)
	return bgra, cardW, cardH, layout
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
				ringCov := max(0.0, outerCov-innerCov)
				if ringCov > 0 {
					ba := uint8(math.Round(float64(border.A) * ringCov))
					hudPremulOverPixel(bgra, i, border.R, border.G, border.B, ba)
				}
			}
		}
	}
}
