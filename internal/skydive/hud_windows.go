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
	pPostMessageW      = wUser32.NewProc("PostMessageW")
	pSetWindowPos      = wUser32.NewProc("SetWindowPos")
	pSetCapture        = wUser32.NewProc("SetCapture")
	pReleaseCapture    = wUser32.NewProc("ReleaseCapture")
	pLoadCursorW       = wUser32.NewProc("LoadCursorW")
	pSetCursor         = wUser32.NewProc("SetCursor")
	pDrawTextW         = wUser32.NewProc("DrawTextW")
	pTrackMouseEvent   = wUser32.NewProc("TrackMouseEvent")
	pGetDpiForSystem   = wUser32.NewProc("GetDpiForSystem")
	pCreateFontW       = wGdi32.NewProc("CreateFontW")
	pSetBkMode         = wGdi32.NewProc("SetBkMode")
	pSetTextColor      = wGdi32.NewProc("SetTextColor")
)

const (
	wmDestroy       = 0x0002
	wmSetCursor     = 0x0020
	wmMouseActivate = 0x0021
	wmMouseLeave    = 0x02A3
	wmHUDRefresh    = 0x8000 + 77
	wmHUDShutdown   = 0x8000 + 78

	maNoActivate = 3
	idcArrow     = 32512
	idcHand      = 32649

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

	hudZoneNone     = 0
	hudZoneDrag     = 1
	hudZoneMicBtn   = 2
	hudZoneHushBtn  = 3
	hudZoneCloseBtn = 4
)

type wTrackMouseEvent struct {
	CbSize      uint32
	DwFlags     uint32
	HwndTrack   uintptr
	DwHoverTime uint32
}

type hudHitLayout struct {
	Width    int
	Height   int
	MicBtn   image.Rectangle
	HushBtn  image.Rectangle
	CloseBtn image.Rectangle
}

func (l hudHitLayout) hitZone(x, y int) int {
	pt := image.Pt(x, y)
	if !l.CloseBtn.Empty() && pt.In(l.CloseBtn) {
		return hudZoneCloseBtn
	}
	if !l.MicBtn.Empty() && pt.In(l.MicBtn) {
		return hudZoneMicBtn
	}
	if !l.HushBtn.Empty() && pt.In(l.HushBtn) {
		return hudZoneHushBtn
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
	anchorBottom  int32
	positioned    bool
	userMoved     bool
	hoverZone     int
	pressedZone   int
	dragging      bool
	dragOffX      int32
	dragOffY      int32
	trackingLeave bool
}

var (
	globalWinHUD                winHUDController
	hudClassOnce                sync.Once
	hudClassAtom                uint16
	hudClassName                = utf16.Encode([]rune("LocalMCPSkydiveFloatingHUD\x00"))
	hudWindowTitle              = utf16.Encode([]rune("LocalMCP Skydive HUD\x00"))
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

// queryPrimaryWorkArea inspects the primary monitor's taskbar-safe work area without allocating new callbacks.
func queryPrimaryWorkArea() wRect {
	ensureWinDPIAware()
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
	// Leave 56px bottom clearance for standard Windows 10/11 taskbar.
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
			LpfnWndProc:   wndProc,
			HInstance:     mod,
			LpszClassName: &hudClassName[0],
		}
		atom, _, _ := pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
		hudClassAtom = uint16(atom)
	})
	return hudClassAtom != 0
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
	if !started {
		if !ensureHUDWindowClass() {
			c.mu.Unlock()
			return
		}
		c.started = true
		done := make(chan struct{})
		c.done = done
		ready := make(chan uintptr, 1)
		go c.runLoop(ready, done)
		c.mu.Unlock()
		hwnd = <-ready
		if hwnd != 0 {
			_, _, _ = pPostMessageW.Call(hwnd, wmHUDRefresh, 0, 0)
		}
		return
	}
	c.mu.Unlock()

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

	var msg wMsg
	for {
		r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		_, _, _ = pTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		_, _, _ = pDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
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
			if c.hoverZone == hudZoneMicBtn || c.hoverZone == hudZoneHushBtn || c.hoverZone == hudZoneCloseBtn {
				curID = idcHand
			}
			hCur, _, _ := pLoadCursorW.Call(0, curID)
			if hCur != 0 {
				_, _, _ = pSetCursor.Call(hCur)
			}
			return 1
		}

	case wmHUDRefresh:
		c.repaintOnThread(hwnd)
		return 0

	case wmHUDShutdown:
		_, _, _ = pShowWindow.Call(hwnd, swHide)
		_, _, _ = pPostThreadMessageW.Call(uintptr(c.tid), wmQuit, 0, 0)
		return 0

	case wmMouseMove:
		if c.dragging {
			var pt wPoint
			_, _, _ = pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
			c.posX = pt.X - c.dragOffX
			c.posY = pt.Y - c.dragOffY
			c.userMoved = true
			_, _, _ = pSetWindowPos.Call(hwnd, hwndTopMost, uintptr(c.posX), uintptr(c.posY), 0, 0, swpNoSize|swpNoActivate)
			c.updateAtomicBounds(true, c.posX, c.posY, c.layout.Width, c.layout.Height)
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

	case wmLButtonDn:
		cx, cy := unpackClientXY(lParam)
		z := c.layout.hitZone(cx, cy)
		if z == hudZoneMicBtn || z == hudZoneHushBtn || z == hudZoneCloseBtn {
			c.pressedZone = z
			_, _, _ = pSetCapture.Call(hwnd)
			c.repaintOnThread(hwnd)
			return 0
		}
		var pt wPoint
		_, _, _ = pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
		c.dragging = true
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
		c.repaintOnThread(hwnd)
		if pressed != hudZoneNone && z == pressed {
			c.mu.Lock()
			cb := c.onAct
			c.mu.Unlock()
			if cb != nil {
				switch pressed {
				case hudZoneMicBtn:
					go cb(HUDActionToggleRecording)
				case hudZoneHushBtn:
					go cb(HUDActionHush)
				case hudZoneCloseBtn:
					go cb(HUDActionClose)
				}
			}
		}
		return 0
	}

	r, _, _ := pDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}

func (c *winHUDController) repaintOnThread(hwnd uintptr) {
	c.mu.Lock()
	st := c.state
	c.mu.Unlock()

	if !st.Visible {
		c.updateAtomicBounds(false, 0, 0, 0, 0)
		_, _, _ = pShowWindow.Call(hwnd, swHide)
		return
	}

	dpi := systemHUDDPI()
	bgra, w, h, layout := RenderHUDSurfaceBGRA(st, dpi, c.hoverZone, c.pressedZone)
	if len(bgra) == 0 || w <= 0 || h <= 0 {
		return
	}
	c.layout = layout

	work := queryPrimaryWorkArea()
	margin := int32(math.Round(22.0 * float64(dpi) / 96.0))
	if !c.positioned {
		c.posX = max(work.Left+margin, work.Right-int32(w)-margin)
		c.anchorBottom = work.Bottom - margin
		c.posY = max(work.Top+margin, c.anchorBottom-int32(h))
		c.positioned = true
	} else if !c.userMoved {
		c.posX = max(work.Left+margin, work.Right-int32(w)-margin)
		c.posY = max(work.Top+margin, c.anchorBottom-int32(h))
	} else {
		// Clamp bottom so expanding model replies never spill off-screen.
		if c.posY+int32(h) > work.Bottom+margin {
			c.posY = max(work.Top+8, work.Bottom-int32(h)-8)
		}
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

// RenderHUDSurfaceBGRA renders the anti-aliased dark-glass Skydive floating HUD card (premultiplied 32-bit BGRA)
// with native Win32 GDI "Microsoft YaHei UI" CJK typography, interactive recording toggle pill, live mic level meter,
// and auto-wrapped model reply area.
func RenderHUDSurfaceBGRA(st HUDState, dpi int, hoverZone, pressedZone int) ([]byte, int, int, hudHitLayout) {
	if dpi < 72 {
		dpi = 96
	}
	sc := func(px float64) int {
		return max(1, int(math.Round(px*float64(dpi)/96.0)))
	}

	cardW := sc(436)
	padX := sc(14)
	topH := sc(46)
	radius := float64(sc(14))

	replyText := strings.TrimSpace(st.ModelReply)
	isPlaceholder := false
	if replyText == "" {
		isPlaceholder = true
		if st.Recording {
			replyText = "正在聆听你的语音指令…（说完自动发送，点击右上角按钮可随时关闭录音）"
		} else {
			replyText = "等待模型回复…（点击右上角「开启录音」即可直接语音对话）"
		}
	}
	if runes := []rune(replyText); len(runes) > 360 {
		replyText = string(runes[:357]) + "..."
	}

	heardLine := strings.TrimSpace(st.LastHeardSummary)
	if runes := []rune(heardLine); len(runes) > 56 {
		heardLine = string(runes[:53]) + "..."
	}

	// Measure wrapped reply text height using temporary memory DC + Microsoft YaHei UI font.
	memDC, _, _ := pCreateCompatibleDC.Call(0)
	if memDC == 0 {
		return nil, 0, 0, hudHitLayout{}
	}
	defer pDeleteDC.Call(memDC)

	fontTitle, _, _ := pCreateFontW.Call(uintptr(int32(-sc(13))), 0, 0, 0, 600, 0, 0, 0, 1, 0, 0, 4, 0, uintptr(unsafe.Pointer(&hudFontFamily[0])))
	if fontTitle != 0 {
		defer pDeleteObject.Call(fontTitle)
	}
	fontBtn, _, _ := pCreateFontW.Call(uintptr(int32(-sc(12))), 0, 0, 0, 600, 0, 0, 0, 1, 0, 0, 4, 0, uintptr(unsafe.Pointer(&hudFontFamily[0])))
	if fontBtn != 0 {
		defer pDeleteObject.Call(fontBtn)
	}
	fontSub, _, _ := pCreateFontW.Call(uintptr(int32(-sc(11.5))), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 4, 0, uintptr(unsafe.Pointer(&hudFontFamily[0])))
	if fontSub != 0 {
		defer pDeleteObject.Call(fontSub)
	}
	fontBody, _, _ := pCreateFontW.Call(uintptr(int32(-sc(13.5))), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 4, 0, uintptr(unsafe.Pointer(&hudFontFamily[0])))
	if fontBody != 0 {
		defer pDeleteObject.Call(fontBody)
	}
	fontClose, _, _ := pCreateFontW.Call(uintptr(int32(-sc(16))), 0, 0, 0, 600, 0, 0, 0, 1, 0, 0, 4, 0, uintptr(unsafe.Pointer(&hudFontFamily[0])))
	if fontClose != 0 {
		defer pDeleteObject.Call(fontClose)
	}

	textAvailW := cardW - padX*2
	replyUTF16 := utf16.Encode([]rune(replyText + "\x00"))
	calcRc := wRect{Left: 0, Top: 0, Right: int32(textAvailW), Bottom: int32(sc(400))}
	if fontBody != 0 {
		oldF, _, _ := pSelectObject.Call(memDC, fontBody)
		_, _, _ = pDrawTextW.Call(memDC, uintptr(unsafe.Pointer(&replyUTF16[0])), ^uintptr(0), uintptr(unsafe.Pointer(&calcRc)), dtWordBreak|dtEditControl|dtNoPrefix|dtCalcRect)
		_, _, _ = pSelectObject.Call(memDC, oldF)
	}
	replyH := int(calcRc.Bottom - calcRc.Top)
	minReplyH := sc(38)
	maxReplyH := sc(176)
	replyH = max(minReplyH, min(maxReplyH, replyH+sc(4)))

	heardBlockH := 0
	if heardLine != "" {
		heardBlockH = sc(22)
	}
	cardH := topH + sc(1) + heardBlockH + sc(10) + replyH + sc(12)

	bgra := make([]byte, cardW*cardH*4)

	// 1. Paint anti-aliased dark frosted rounded card background + subtle 1px glass border.
	bgCol := color.NRGBA{R: 15, G: 23, B: 42, A: 240}      // #0f172a @ 94%
	borderCol := color.NRGBA{R: 71, G: 85, B: 105, A: 190} // #475569
	if st.Recording {
		borderCol = color.NRGBA{R: 34, G: 197, B: 94, A: 185} // emerald glow border while recording
	} else if st.Speaking {
		borderCol = color.NRGBA{R: 56, G: 189, B: 248, A: 190} // cyan glow border while speaking
	}
	hudFillRoundedRectBGRA(bgra, cardW, cardH, image.Rect(0, 0, cardW, cardH), radius, bgCol, borderCol, float64(sc(1.2)))

	// Subtle horizontal divider below header
	divY := topH
	hudBlendRectBGRA(bgra, cardW, cardH, image.Rect(padX, divY, cardW-padX, divY+max(1, sc(1))), color.NRGBA{R: 51, G: 65, B: 85, A: 150})

	// 2. Header button hit-test geometry (right-to-left: Close [×], Mic Toggle Pill, optional Hush Pill)
	closeSz := sc(26)
	closeY := (topH - closeSz) / 2
	closeX := cardW - padX - closeSz
	closeRect := image.Rect(closeX, closeY, closeX+closeSz, closeY+closeSz)

	micBtnW := sc(106)
	micBtnH := sc(28)
	micBtnY := (topH - micBtnH) / 2
	micBtnX := closeX - sc(8) - micBtnW
	micRect := image.Rect(micBtnX, micBtnY, micBtnX+micBtnW, micBtnY+micBtnH)

	var hushRect image.Rectangle
	leftLimitX := micBtnX - sc(10)
	if st.Speaking {
		hushW := sc(72)
		hushX := micBtnX - sc(6) - hushW
		hushRect = image.Rect(hushX, micBtnY, hushX+hushW, micBtnY+micBtnH)
		leftLimitX = hushX - sc(8)
	}

	layout := hudHitLayout{
		Width:    cardW,
		Height:   cardH,
		MicBtn:   micRect,
		HushBtn:  hushRect,
		CloseBtn: closeRect,
	}

	// Paint Close [×] button
	closeBg := color.NRGBA{R: 30, G: 41, B: 59, A: 180}
	if hoverZone == hudZoneCloseBtn {
		closeBg = color.NRGBA{R: 239, G: 68, B: 68, A: 220}
	}
	hudFillRoundedRectBGRA(bgra, cardW, cardH, closeRect, float64(sc(7)), closeBg, color.NRGBA{}, 0)

	// Paint optional Hush [停止播报] button
	if !hushRect.Empty() {
		hushBg := color.NRGBA{R: 14, G: 116, B: 144, A: 225}
		if hoverZone == hudZoneHushBtn {
			hushBg = color.NRGBA{R: 8, G: 145, B: 178, A: 245}
		}
		hudFillRoundedRectBGRA(bgra, cardW, cardH, hushRect, float64(sc(8)), hushBg, color.NRGBA{R: 56, G: 189, B: 248, A: 180}, float64(sc(1)))
	}

	// Paint Recording Toggle Pill button ([● 录音中 · 关] vs [○ 开启录音])
	var micBg, micBorder color.NRGBA
	micLabel := "○ 开启录音"
	if st.Recording {
		micLabel = "● 关闭录音"
		micBg = color.NRGBA{R: 22, G: 163, B: 74, A: 235} // #16a34a
		micBorder = color.NRGBA{R: 74, G: 222, B: 128, A: 200}
		if pressedZone == hudZoneMicBtn {
			micBg = color.NRGBA{R: 21, G: 128, B: 61, A: 250}
		} else if hoverZone == hudZoneMicBtn {
			micBg = color.NRGBA{R: 34, G: 197, B: 94, A: 245}
		}
	} else {
		micBg = color.NRGBA{R: 37, G: 99, B: 235, A: 225} // #2563eb vivid action blue so user spots "开启录音" immediately
		micBorder = color.NRGBA{R: 96, G: 165, B: 250, A: 190}
		if pressedZone == hudZoneMicBtn {
			micBg = color.NRGBA{R: 29, G: 78, B: 216, A: 250}
		} else if hoverZone == hudZoneMicBtn {
			micBg = color.NRGBA{R: 59, G: 130, B: 246, A: 245}
		}
	}
	hudFillRoundedRectBGRA(bgra, cardW, cardH, micRect, float64(sc(14)), micBg, micBorder, float64(sc(1)))

	// Paint Status Dot + Live 6-Bar Mic Level Meter on Left Side of Header
	dotR := float64(sc(5))
	dotCX := float64(padX) + dotR + float64(sc(2))
	dotCY := float64(topH) / 2.0
	dotCol := color.NRGBA{R: 100, G: 116, B: 139, A: 255} // gray off
	switch {
	case st.Speaking:
		dotCol = color.NRGBA{R: 56, G: 189, B: 248, A: 255} // cyan speaking
	case st.Recording:
		dotCol = color.NRGBA{R: 34, G: 197, B: 94, A: 255} // green recording
		// Soft outer halo
		hudFillCircleBGRA(bgra, cardW, cardH, dotCX, dotCY, dotR+float64(sc(3.5)), color.NRGBA{R: 34, G: 197, B: 94, A: 72})
	case st.VoiceActive && st.Muted:
		dotCol = color.NRGBA{R: 245, G: 158, B: 11, A: 255} // amber muted
	case st.Working:
		dotCol = color.NRGBA{R: 129, G: 140, B: 248, A: 255} // indigo working
	}
	hudFillCircleBGRA(bgra, cardW, cardH, dotCX, dotCY, dotR, dotCol)

	statusStartX := int(math.Round(dotCX+dotR)) + sc(9)
	if st.Recording {
		// Compact 5-bar live voice energy meter right before status text
		barW := max(2, sc(2.5))
		barGap := max(1, sc(2))
		maxBarH := sc(15)
		normLvl := min(1.0, math.Sqrt(max(0.0, st.MicLevel)*4.2))
		weights := [5]float64{0.45, 0.75, 1.0, 0.80, 0.50}
		for b := 0; b < 5; b++ {
			bx := statusStartX + b*(barW+barGap)
			activeH := max(sc(4), int(math.Round(float64(maxBarH)*max(0.22, normLvl*weights[b]))))
			by := (topH - activeH) / 2
			barCol := color.NRGBA{R: 52, G: 211, B: 153, A: 235}
			if normLvl < 0.08 {
				barCol = color.NRGBA{R: 71, G: 85, B: 105, A: 190}
			}
			hudBlendRectBGRA(bgra, cardW, cardH, image.Rect(bx, by, bx+barW, by+activeH), barCol)
		}
		statusStartX += 5*(barW+barGap) + sc(6)
	}

	// 3. Render all crisp anti-aliased text via a white-on-black GDI glyph coverage mask DIB!
	type textCmd struct {
		font  uintptr
		text  string
		rect  image.Rectangle
		flags uint32
		col   color.NRGBA
	}
	headerStatus := cmp.Or(strings.TrimSpace(st.StatusLabel), "Skydive")
	if st.VoiceLockActive && st.Recording {
		headerStatus += " · 声纹锁"
	}

	var cmds []textCmd
	if statusStartX < leftLimitX {
		cmds = append(cmds, textCmd{
			font:  fontTitle,
			text:  "Skydive · " + headerStatus,
			rect:  image.Rect(statusStartX, 0, leftLimitX, topH),
			flags: dtLeft | dtVCenter | dtSingleLine | dtEndEllipsis | dtNoPrefix,
			col:   color.NRGBA{R: 241, G: 245, B: 249, A: 255},
		})
	}
	if !hushRect.Empty() {
		cmds = append(cmds, textCmd{
			font:  fontBtn,
			text:  "停止播报",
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
			font:  fontClose,
			text:  "×",
			rect:  image.Rect(closeRect.Min.X, closeRect.Min.Y-sc(1), closeRect.Max.X, closeRect.Max.Y-sc(1)),
			flags: dtCenter | dtVCenter | dtSingleLine | dtNoPrefix,
			col:   color.NRGBA{R: 226, G: 232, B: 240, A: 245},
		},
	)

	curY := topH + sc(1) + sc(8)
	if heardLine != "" {
		cmds = append(cmds, textCmd{
			font:  fontSub,
			text:  "你: " + heardLine,
			rect:  image.Rect(padX, curY, cardW-padX, curY+sc(18)),
			flags: dtLeft | dtVCenter | dtSingleLine | dtEndEllipsis | dtNoPrefix,
			col:   color.NRGBA{R: 148, G: 163, B: 184, A: 240},
		})
		curY += heardBlockH
	}

	replyCol := color.NRGBA{R: 248, G: 250, B: 252, A: 255}
	if isPlaceholder {
		replyCol = color.NRGBA{R: 148, G: 163, B: 184, A: 225}
	}
	cmds = append(cmds, textCmd{
		font:  fontBody,
		text:  replyText,
		rect:  image.Rect(padX, curY, cardW-padX, curY+replyH),
		flags: dtLeft | dtWordBreak | dtEditControl | dtEndEllipsis | dtNoPrefix,
		col:   replyCol,
	})

	// Composite each text item via a single reusable black mask DIB so glyph alpha is 100% hole-free.
	var maskBI wBitmapInfo
	maskBI.BmiHeader.BiSize = uint32(unsafe.Sizeof(maskBI.BmiHeader))
	maskBI.BmiHeader.BiWidth = int32(cardW)
	maskBI.BmiHeader.BiHeight = -int32(cardH)
	maskBI.BmiHeader.BiPlanes = 1
	maskBI.BmiHeader.BiBitCount = 32
	var maskBits unsafe.Pointer
	maskDIB, _, _ := pCreateDIBSection.Call(memDC, uintptr(unsafe.Pointer(&maskBI)), 0, uintptr(unsafe.Pointer(&maskBits)), 0, 0)
	if maskDIB != 0 && maskBits != nil {
		defer pDeleteObject.Call(maskDIB)
		oldBmp, _, _ := pSelectObject.Call(memDC, maskDIB)
		defer pSelectObject.Call(memDC, oldBmp)

		_, _, _ = pSetBkMode.Call(memDC, 1)            // TRANSPARENT
		_, _, _ = pSetTextColor.Call(memDC, 0x00FFFFFF) // Pure white on black -> channel value == alpha coverage!
		maskSlice := unsafe.Slice((*byte)(maskBits), cardW*cardH*4)

		for _, tc := range cmds {
			if tc.font == 0 || tc.text == "" || tc.rect.Empty() {
				continue
			}
			rc := tc.rect.Intersect(image.Rect(0, 0, cardW, cardH))
			if rc.Empty() {
				continue
			}
			// Clear only the target bounding box in maskSlice
			for y := rc.Min.Y; y < rc.Max.Y; y++ {
				rowStart := (y*cardW + rc.Min.X) * 4
				rowEnd := (y*cardW + rc.Max.X) * 4
				clear(maskSlice[rowStart:rowEnd])
			}
			oldF, _, _ := pSelectObject.Call(memDC, tc.font)
			u16 := utf16.Encode([]rune(tc.text + "\x00"))
			wrc := wRect{Left: int32(rc.Min.X), Top: int32(rc.Min.Y), Right: int32(rc.Max.X), Bottom: int32(rc.Max.Y)}
			_, _, _ = pDrawTextW.Call(memDC, uintptr(unsafe.Pointer(&u16[0])), ^uintptr(0), uintptr(unsafe.Pointer(&wrc)), uintptr(tc.flags))
			_, _, _ = pSelectObject.Call(memDC, oldF)

			for y := rc.Min.Y; y < rc.Max.Y; y++ {
				base := y * cardW * 4
				for x := rc.Min.X; x < rc.Max.X; x++ {
					i := base + x*4
					// Max RGB luminance from GDI antialiased glyph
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
