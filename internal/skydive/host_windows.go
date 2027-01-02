//go:build windows

package skydive

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"math"
	"os/exec"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

const skydiveWinMagic uintptr = 0x534B5944 // "SKYD"

var (
	wUser32 = syscall.NewLazyDLL("user32.dll")
	wGdi32  = syscall.NewLazyDLL("gdi32.dll")

	pSetProcessDpiAwarenessContext = wUser32.NewProc("SetProcessDpiAwarenessContext")
	pEnumDisplayMonitors           = wUser32.NewProc("EnumDisplayMonitors")
	pGetMonitorInfoW               = wUser32.NewProc("GetMonitorInfoW")
	pGetSystemMetrics              = wUser32.NewProc("GetSystemMetrics")
	pGetCursorPos                  = wUser32.NewProc("GetCursorPos")
	pSetCursorPos                  = wUser32.NewProc("SetCursorPos")
	pSendInput                     = wUser32.NewProc("SendInput")
	pVkKeyScanW                    = wUser32.NewProc("VkKeyScanW")
	pMapVirtualKeyW                = wUser32.NewProc("MapVirtualKeyW")
	pGetAsyncKeyState              = wUser32.NewProc("GetAsyncKeyState")
	pWindowFromPoint               = wUser32.NewProc("WindowFromPoint")
	pGetAncestor                   = wUser32.NewProc("GetAncestor")
	pGetWindowRect                 = wUser32.NewProc("GetWindowRect")
	pIsWindowVisible               = wUser32.NewProc("IsWindowVisible")
	pGetDC                         = wUser32.NewProc("GetDC")
	pReleaseDC                     = wUser32.NewProc("ReleaseDC")
	pOpenInputDesktop              = wUser32.NewProc("OpenInputDesktop")
	pGetThreadDesktop              = wUser32.NewProc("GetThreadDesktop")
	pSetThreadDesktop              = wUser32.NewProc("SetThreadDesktop")
	pCloseDesktop                  = wUser32.NewProc("CloseDesktop")
	pSetWindowsHookExW             = wUser32.NewProc("SetWindowsHookExW")
	pUnhookWindowsHookEx           = wUser32.NewProc("UnhookWindowsHookEx")
	pCallNextHookEx                = wUser32.NewProc("CallNextHookEx")
	pGetMessageW                   = wUser32.NewProc("GetMessageW")
	pTranslateMessage              = wUser32.NewProc("TranslateMessage")
	pDispatchMessageW              = wUser32.NewProc("DispatchMessageW")
	pPostThreadMessageW            = wUser32.NewProc("PostThreadMessageW")
	pRegisterClassExW              = wUser32.NewProc("RegisterClassExW")
	pCreateWindowExW               = wUser32.NewProc("CreateWindowExW")
	pDestroyWindow                 = wUser32.NewProc("DestroyWindow")
	pShowWindow                    = wUser32.NewProc("ShowWindow")
	pUpdateLayeredWindow           = wUser32.NewProc("UpdateLayeredWindow")
	pSetWindowDisplayAffinity      = wUser32.NewProc("SetWindowDisplayAffinity")
	pDefWindowProcW                = wUser32.NewProc("DefWindowProcW")
	pGetCurrentThreadId            = sdKernel32.NewProc("GetCurrentThreadId")
	pGetModuleHandleW              = sdKernel32.NewProc("GetModuleHandleW")

	pCreateCompatibleDC     = wGdi32.NewProc("CreateCompatibleDC")
	pDeleteDC               = wGdi32.NewProc("DeleteDC")
	pCreateCompatibleBitmap = wGdi32.NewProc("CreateCompatibleBitmap")
	pCreateDIBSection       = wGdi32.NewProc("CreateDIBSection")
	pSelectObject           = wGdi32.NewProc("SelectObject")
	pDeleteObject           = wGdi32.NewProc("DeleteObject")
	pBitBlt                 = wGdi32.NewProc("BitBlt")
	pGetDIBits              = wGdi32.NewProc("GetDIBits")
)

const (
	smCxScreen        = 0
	smCyScreen        = 1
	smXVirtualScreen  = 76
	smYVirtualScreen  = 77
	smCxVirtualScreen = 78
	smCyVirtualScreen = 79

	srccopy    = 0x00CC0020
	captureBlt = 0x40000000

	inputMouse    = 0
	inputKeyboard = 1

	mousefMove        = 0x0001
	mousefLeftDown    = 0x0002
	mousefLeftUp      = 0x0004
	mousefRightDown   = 0x0008
	mousefRightUp     = 0x0010
	mousefMiddleDown  = 0x0020
	mousefMiddleUp    = 0x0040
	mousefWheel       = 0x0800
	mousefHWheel      = 0x1000
	mousefVirtualDesk = 0x4000
	mousefAbsolute    = 0x8000

	keyfExtendedKey = 0x0001
	keyfKeyUp       = 0x0002
	keyfUnicode     = 0x0004

	whKeyboardLL = 13
	whMouseLL    = 14
	wmQuit       = 0x0012
	wmKeyDown    = 0x0100
	wmSysKeyDown = 0x0104
	wmMouseMove  = 0x0200
	wmLButtonDn  = 0x0201
	wmLButtonUp  = 0x0202
	wmRButtonDn  = 0x0204
	wmRButtonUp  = 0x0205
	wmMButtonDn  = 0x0207
	wmMButtonUp  = 0x0208
	wmMouseWheel = 0x020A
	wmMouseHWhel = 0x020E

	llkhfInjected = 0x00000010
	llmhfInjected = 0x00000001
	gaRoot        = 2

	wsPopup         = 0x80000000
	wsExTopMost     = 0x00000008
	wsExTransparent = 0x00000020
	wsExToolWindow  = 0x00000080
	wsExLayered     = 0x00080000
	wsExNoActivate  = 0x08000000
	swShowNoActiv   = 4
	swHide          = 0
	ulwAlpha        = 0x00000002
	acSrcOver       = 0x00
	acSrcAlpha      = 0x01

	winVKCustomFlag uint16 = 0x0200
)

type wPoint struct{ X, Y int32 }
type wSize struct{ CX, CY int32 }
type wRect struct{ Left, Top, Right, Bottom int32 }

type wMonitorInfoEx struct {
	CbSize    uint32
	RcMonitor wRect
	RcWork    wRect
	DwFlags   uint32
	SzDevice  [32]uint16
}

type wBitmapInfoHeader struct {
	BiSize          uint32
	BiWidth         int32
	BiHeight        int32
	BiPlanes        uint16
	BiBitCount      uint16
	BiCompression   uint32
	BiSizeImage     uint32
	BiXPelsPerMeter int32
	BiYPelsPerMeter int32
	BiClrUsed       uint32
	BiClrImportant  uint32
}

type wBitmapInfo struct {
	BmiHeader wBitmapInfoHeader
	BmiColors [1]uint32
}

// 40-byte INPUT struct on amd64/arm64 Windows (type uint32 + 4-byte pad + 32-byte union).
type wMouseInput struct {
	Type        uint32
	_           uint32
	Dx          int32
	Dy          int32
	MouseData   uint32
	DwFlags     uint32
	Time        uint32
	_           uint32
	DwExtraInfo uintptr
}

type wKeybdInput struct {
	Type        uint32
	_           uint32
	WVk         uint16
	WScan       uint16
	DwFlags     uint32
	Time        uint32
	DwExtraInfo uintptr
	_           [8]byte
}

type wKbdLLHookStruct struct {
	VkCode      uint32
	ScanCode    uint32
	Flags       uint32
	Time        uint32
	DwExtraInfo uintptr
}

type wMsLLHookStruct struct {
	Pt          wPoint
	MouseData   uint32
	Flags       uint32
	Time        uint32
	DwExtraInfo uintptr
}

type wMsg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      wPoint
	Private uint32
}

type wWndClassEx struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

type wBlendFunc struct {
	BlendOp             byte
	BlendFlags          byte
	SourceConstantAlpha byte
	AlphaFormat         byte
}

var dpiOnce sync.Once

func ensureWinDPIAware() {
	dpiOnce.Do(func() {
		if pSetProcessDpiAwarenessContext.Find() == nil {
			// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = -4
			_, _, _ = pSetProcessDpiAwarenessContext.Call(^uintptr(3))
		}
	})
}

// Available reports whether this platform provides a native Skydive Host engine.
const Available = true

// PlatformName returns the human-readable OS name for Skydive prompts.
func PlatformName() string { return "Windows" }

type winHost struct {
	eng *Engine

	mu        sync.Mutex
	canvas    Canvas
	capturing bool
	capCancel context.CancelFunc
	capDone   chan struct{}
	activeD   Display
	activeF   Frame
	beside    []Thumb
	hiddenIDs []uint32
	thumbs    map[uint32]*image.RGBA
	lastImg   *image.RGBA
	lastAt    time.Time
	still     stillness
	wantKey   atomic.Bool
	bitrate   atomic.Int64

	cmdAsCtrl bool // true while ModCmd was translated to VK_LCONTROL

	tapMu   sync.Mutex
	tapTID  uint32
	tapDone chan struct{}

	ovMu   sync.Mutex
	ovTID  uint32
	ovHWND uintptr

	micMu     sync.Mutex
	micCancel context.CancelFunc
	micDone   chan struct{}
	micEvent  uintptr

	ttsMu     sync.Mutex
	ttsCancel context.CancelFunc
	ttsHWO    uintptr
	ttsEvent  uintptr
	ttsGen    uint64

	streamMu  sync.Mutex
	streamOut *winStreamPlayer
}

// NewHost creates the native pure-Go Windows Skydive Host bound to eng.
func NewHost(eng *Engine) Host {
	ensureWinDPIAware()
	return &winHost{
		eng:    eng,
		thumbs: make(map[uint32]*image.RGBA),
	}
}

func (h *winHost) Permission(p Permission, _ bool) Grant {
	return h.permissionWin(p)
}

var (
	enumDisplaysMu      sync.Mutex
	enumDisplaysScratch []Display
	enumDisplaysIdx     uint32
	enumDisplaysCBOnce  = sync.OnceValue(func() uintptr {
		return syscall.NewCallback(func(hMon uintptr, _ uintptr, _ uintptr, _ uintptr) uintptr {
			var mi wMonitorInfoEx
			mi.CbSize = uint32(unsafe.Sizeof(mi))
			ret, _, _ := pGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&mi)))
			if ret == 0 {
				return 1
			}
			w := float64(mi.RcMonitor.Right - mi.RcMonitor.Left)
			ht := float64(mi.RcMonitor.Bottom - mi.RcMonitor.Top)
			if w <= 0 || ht <= 0 {
				return 1
			}
			enumDisplaysIdx++
			name := syscall.UTF16ToString(mi.SzDevice[:])
			if name == "" {
				name = fmt.Sprintf("Display %d", enumDisplaysIdx)
			}
			id := uint32(hMon & 0x7fffffff)
			if id == 0 {
				id = enumDisplaysIdx
			}
			enumDisplaysScratch = append(enumDisplaysScratch, Display{
				ID:     id,
				Name:   name,
				Main:   (mi.DwFlags & 1) != 0,
				Rect:   Rect{X: float64(mi.RcMonitor.Left), Y: float64(mi.RcMonitor.Top), W: w, H: ht},
				Pixels: 1.0,
			})
			return 1
		})
	})
)

func (h *winHost) Displays() []Display {
	ensureWinDPIAware()
	cb := enumDisplaysCBOnce()
	enumDisplaysMu.Lock()
	enumDisplaysScratch = enumDisplaysScratch[:0]
	enumDisplaysIdx = 0
	_, _, _ = pEnumDisplayMonitors.Call(0, 0, cb, 0)
	list := slices.Clone(enumDisplaysScratch)
	enumDisplaysMu.Unlock()
	if len(list) == 0 {
		cx, _, _ := pGetSystemMetrics.Call(smCxScreen)
		cy, _, _ := pGetSystemMetrics.Call(smCyScreen)
		if cx <= 0 {
			cx = 1920
		}
		if cy <= 0 {
			cy = 1080
		}
		list = append(list, Display{
			ID:     1,
			Name:   "Primary Display",
			Main:   true,
			Rect:   Rect{X: 0, Y: 0, W: float64(cx), H: float64(cy)},
			Pixels: 1.0,
		})
	}
	slices.SortStableFunc(list, func(a, b Display) int {
		if a.Main != b.Main {
			if a.Main {
				return -1
			}
			return 1
		}
		if a.Y != b.Y {
			if a.Y < b.Y {
				return -1
			}
			return 1
		}
		if a.X < b.X {
			return -1
		}
		if a.X > b.X {
			return 1
		}
		return 0
	})
	return list
}

func captureRectRGBAOnCurrentThread(w, ht int, x0, y0 int32) (*image.RGBA, error) {
	screenDC, _, _ := pGetDC.Call(0)
	if screenDC == 0 {
		return nil, errors.New("GetDC(0) failed")
	}
	defer pReleaseDC.Call(0, screenDC)

	memDC, _, _ := pCreateCompatibleDC.Call(screenDC)
	if memDC == 0 {
		return nil, errors.New("CreateCompatibleDC failed")
	}
	defer pDeleteDC.Call(memDC)

	bmp, _, _ := pCreateCompatibleBitmap.Call(screenDC, uintptr(w), uintptr(ht))
	if bmp == 0 {
		return nil, errors.New("CreateCompatibleBitmap failed")
	}
	defer pDeleteObject.Call(bmp)

	old, _, _ := pSelectObject.Call(memDC, bmp)
	defer pSelectObject.Call(memDC, old)

	ok, _, _ := pBitBlt.Call(memDC, 0, 0, uintptr(w), uintptr(ht), screenDC, uintptr(x0), uintptr(y0), srccopy)
	if ok == 0 {
		return nil, errors.New("BitBlt failed (desktop may be locked or on UAC secure desktop)")
	}

	var bi wBitmapInfo
	bi.BmiHeader.BiSize = uint32(unsafe.Sizeof(bi.BmiHeader))
	bi.BmiHeader.BiWidth = int32(w)
	bi.BmiHeader.BiHeight = -int32(ht) // top-down
	bi.BmiHeader.BiPlanes = 1
	bi.BmiHeader.BiBitCount = 32
	bi.BmiHeader.BiCompression = 0

	img := image.NewRGBA(image.Rect(0, 0, w, ht))
	lines, _, _ := pGetDIBits.Call(
		memDC,
		bmp,
		0,
		uintptr(ht),
		uintptr(unsafe.Pointer(&img.Pix[0])),
		uintptr(unsafe.Pointer(&bi)),
		0,
	)
	if lines == 0 {
		return nil, errors.New("GetDIBits failed")
	}
	// Swap BGRA -> RGBA in place and force opaque alpha
	pix := img.Pix
	for i := 0; i+3 < len(pix); i += 4 {
		pix[i], pix[i+2] = pix[i+2], pix[i]
		pix[i+3] = 255
	}
	return img, nil
}

type inputDeskCaptureReq struct {
	w, ht  int
	x0, y0 int32
	reply  chan inputDeskCaptureResp
}

type inputDeskCaptureResp struct {
	img *image.RGBA
	err error
}

var (
	inputDeskWorkerOnce sync.Once
	inputDeskWorkerCh   chan inputDeskCaptureReq
	preferInputDeskHop  atomic.Bool
)

func captureViaInputDesktopWorker(w, ht int, x0, y0 int32) (*image.RGBA, error) {
	inputDeskWorkerOnce.Do(func() {
		inputDeskWorkerCh = make(chan inputDeskCaptureReq, 4)
		go func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()

			var attachedDesk uintptr
			attach := func() bool {
				if attachedDesk != 0 {
					return true
				}
				inDesk, _, _ := pOpenInputDesktop.Call(0, 0, 0x10000000)
				if inDesk == 0 {
					inDesk, _, _ = pOpenInputDesktop.Call(0, 0, 0x01FF)
				}
				if inDesk == 0 {
					return false
				}
				if ok, _, _ := pSetThreadDesktop.Call(inDesk); ok == 0 {
					pCloseDesktop.Call(inDesk)
					return false
				}
				attachedDesk = inDesk
				return true
			}

			for req := range inputDeskWorkerCh {
				if !attach() {
					req.reply <- inputDeskCaptureResp{err: errors.New("BitBlt failed and OpenInputDesktop unavailable")}
					continue
				}
				img, err := captureRectRGBAOnCurrentThread(req.w, req.ht, req.x0, req.y0)
				if err != nil {
					// Input desktop may have switched (e.g. lock/unlock); re-open once.
					pCloseDesktop.Call(attachedDesk)
					attachedDesk = 0
					if attach() {
						img, err = captureRectRGBAOnCurrentThread(req.w, req.ht, req.x0, req.y0)
					}
				}
				req.reply <- inputDeskCaptureResp{img: img, err: err}
			}
		}()
	})
	reply := make(chan inputDeskCaptureResp, 1)
	inputDeskWorkerCh <- inputDeskCaptureReq{w: w, ht: ht, x0: x0, y0: y0, reply: reply}
	res := <-reply
	return res.img, res.err
}

func captureRectRGBA(r Rect) (*image.RGBA, error) {
	w := int(math.Round(r.W))
	ht := int(math.Round(r.H))
	if w <= 0 || ht <= 0 {
		return nil, errors.New("empty display bounds")
	}
	x0 := int32(math.Round(r.X))
	y0 := int32(math.Round(r.Y))

	if !preferInputDeskHop.Load() {
		if img, err := captureRectRGBAOnCurrentThread(w, ht, x0, y0); err == nil {
			return img, nil
		}
	}
	img, err := captureViaInputDesktopWorker(w, ht, x0, y0)
	if err == nil {
		preferInputDeskHop.Store(true)
	}
	return img, err
}

func (h *winHost) StartScreen(d Display, f Frame, beside []Thumb, fps, bitrate int, hide []uint32) error {
	h.StopScreen()
	// Probe capture synchronously first so StartScreen fails immediately if desktop is inaccessible.
	raw, err := captureRectRGBA(d.Rect)
	if err != nil {
		return err
	}
	now := time.Now()

	h.mu.Lock()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	h.capturing = true
	h.capCancel = cancel
	h.capDone = done
	h.activeD = d
	h.activeF = f
	h.beside = slices.Clone(beside)
	h.hiddenIDs = slices.Clone(hide)
	h.still.forget()
	h.bitrate.Store(int64(bitrate))
	h.wantKey.Store(true)
	shapes := h.canvas.Shapes()
	thumbsCopy := make(map[uint32]*image.RGBA, len(h.thumbs))
	for k, v := range h.thumbs {
		thumbsCopy[k] = v
	}
	composed := ComposeFrameRGBA(raw, d, f, beside, thumbsCopy, shapes)
	h.lastImg = composed
	h.lastAt = now
	if composed != nil {
		h.still.frame(composed.Pix, composed.Stride, composed.Rect.Dx(), composed.Rect.Dy(), now)
	}
	h.mu.Unlock()

	if fps <= 0 {
		fps = 15
	}
	go h.captureLoop(ctx, done, fps, bitrate > 0)
	return nil
}

func (h *winHost) captureLoop(ctx context.Context, done chan struct{}, fps int, videoMode bool) {
	defer close(done)
	if !videoMode && h.eng != nil {
		// Stills mode: notify engine that initial picture is available.
		h.eng.Picture(nil, true, time.Now())
	}

	var encIn io.WriteCloser
	var encCmd *exec.Cmd
	stopEnc := func() {
		if encIn != nil {
			_ = encIn.Close()
			encIn = nil
		}
		if encCmd != nil && encCmd.Process != nil {
			_ = encCmd.Process.Kill()
			_ = encCmd.Wait()
			encCmd = nil
		}
	}
	defer stopEnc()

	interval := time.Second / time.Duration(max(fps, 1))
	if !videoMode {
		// 10 FPS (100ms) keeps warm frames fresh while cutting DWM BitBlt contention by 60% on 1080p/4K desktops.
		interval = 100 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var lastThumbsAt time.Time

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		h.mu.Lock()
		d, f, beside := h.activeD, h.activeF, slices.Clone(h.beside)
		shapes := h.canvas.Shapes()
		h.mu.Unlock()

		if len(beside) > 0 && time.Since(lastThumbsAt) >= time.Second {
			all := h.Displays()
			for _, disp := range all {
				if disp.ID == d.ID {
					continue
				}
				if img, err := captureRectRGBA(disp.Rect); err == nil {
					tImg := image.NewRGBA(image.Rect(0, 0, strip, strip))
					ScaleRGBAInto(tImg, tImg.Bounds(), img)
					h.mu.Lock()
					h.thumbs[disp.ID] = tImg
					h.mu.Unlock()
				}
			}
			lastThumbsAt = time.Now()
		}

		raw, err := captureRectRGBA(d.Rect)
		if err != nil {
			continue
		}
		at := time.Now()
		h.mu.Lock()
		thumbsCopy := make(map[uint32]*image.RGBA, len(h.thumbs))
		for k, v := range h.thumbs {
			thumbsCopy[k] = v
		}
		composed := ComposeFrameRGBA(raw, d, f, beside, thumbsCopy, shapes)
		h.lastImg = composed
		h.lastAt = at
		if composed != nil {
			h.still.frame(composed.Pix, composed.Stride, f.W, f.H, at)
		}
		h.mu.Unlock()

		if !videoMode || composed == nil || h.eng == nil || !h.eng.Watched() {
			continue
		}
		if encIn == nil {
			if ffmpegPath, err := exec.LookPath("ffmpeg"); err == nil {
				br := h.bitrate.Load()
				if br <= 0 {
					br = maxBitrate
				}
				cmd := exec.CommandContext(ctx, ffmpegPath,
					"-loglevel", "error",
					"-f", "rawvideo",
					"-pix_fmt", "rgba",
					"-s", fmt.Sprintf("%dx%d", f.W, f.H),
					"-r", fmt.Sprintf("%d", fps),
					"-i", "pipe:0",
					"-c:v", "libx264",
					"-preset", "ultrafast",
					"-tune", "zerolatency",
					"-profile:v", "baseline",
					"-pix_fmt", "yuv420p",
					"-bf", "0",
					"-g", fmt.Sprintf("%d", fps*2),
					"-b:v", fmt.Sprintf("%d", br),
					"-f", "h264",
					"pipe:1",
				)
				cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
				inPipe, ierr := cmd.StdinPipe()
				outPipe, oerr := cmd.StdoutPipe()
				if ierr == nil && oerr == nil && cmd.Start() == nil {
					encCmd, encIn = cmd, inPipe
					go h.readAnnexBStream(ctx, outPipe)
				}
			}
		}
		if encIn != nil {
			_, _ = encIn.Write(composed.Pix)
		}
	}
}

func (h *winHost) readAnnexBStream(ctx context.Context, r io.Reader) {
	br := bufio.NewReaderSize(r, 256*1024)
	var acc []byte
	buf := make([]byte, 32*1024)
	for ctx.Err() == nil {
		n, err := br.Read(buf)
		if n > 0 {
			acc = append(acc, buf[:n]...)
			for {
				au, isKey, rest, ok := nextAnnexBAccessUnit(acc)
				if !ok {
					break
				}
				acc = rest
				if h.eng != nil {
					h.eng.Picture(au, isKey, time.Now())
				}
			}
		}
		if err != nil {
			return
		}
	}
}

func nextAnnexBAccessUnit(data []byte) (au []byte, isKey bool, rest []byte, ok bool) {
	// Look for SPS/PPS/SEI/Slice boundaries ending after a VCL slice NAL (1..5)
	sc0 := startCode(data)
	if sc0 == 0 {
		idx := bytes.Index(data, []byte{0, 0, 1})
		if idx < 0 {
			return nil, false, data, false
		}
		if idx > 0 && data[idx-1] == 0 {
			idx--
		}
		data = data[idx:]
		sc0 = startCode(data)
	}
	sawSlice := false
	pos := 0
	for pos < len(data) {
		sc := startCode(data[pos:])
		if sc == 0 {
			break
		}
		nalHdrIdx := pos + sc
		if nalHdrIdx >= len(data) {
			break
		}
		nalType := data[nalHdrIdx] & 0x1f
		nextRel := bytes.Index(data[nalHdrIdx+1:], []byte{0, 0, 1})
		if nextRel < 0 {
			return nil, false, data, false
		}
		nextPos := nalHdrIdx + 1 + nextRel
		if nextPos > 0 && data[nextPos-1] == 0 {
			nextPos--
		}
		if nalType == nalIDR {
			isKey = true
		}
		if nalType >= nalSlice && nalType <= nalIDR {
			sawSlice = true
		} else if sawSlice && (nalType == 7 || nalType == 8 || nalType == 9 || nalType == 6) {
			out := slices.Clone(data[:pos])
			return out, isKey, data[pos:], true
		}
		if sawSlice {
			nextSC := startCode(data[nextPos:])
			if nextPos+nextSC < len(data) {
				nextType := data[nextPos+nextSC] & 0x1f
				if nextType >= nalSlice && nextType <= nalIDR {
					// Check first_mb_in_slice == 0 (exp-Golomb leading bit '1' -> 0x80) indicating a new frame
					if nextPos+nextSC+1 < len(data) && (data[nextPos+nextSC+1]&0x80) != 0 {
						out := slices.Clone(data[:nextPos])
						return out, isKey, data[nextPos:], true
					}
				}
			}
		}
		pos = nextPos
	}
	return nil, false, data, false
}

func (h *winHost) StopScreen() {
	h.mu.Lock()
	cancel, done, on := h.capCancel, h.capDone, h.capturing
	h.capturing, h.capCancel, h.capDone = false, nil, nil
	h.mu.Unlock()
	if on && cancel != nil {
		cancel()
		if done != nil {
			<-done
		}
	}
}

func (h *winHost) Keyframe() {
	h.wantKey.Store(true)
}

func (h *winHost) Bitrate(b int) {
	h.bitrate.Store(int64(b))
}

func (h *winHost) Hide(windows []uint32) {
	h.mu.Lock()
	h.hiddenIDs = slices.Clone(windows)
	h.mu.Unlock()
}

func (h *winHost) Still(ctx context.Context, quiet, most time.Duration) ([]byte, time.Time, error) {
	if quiet > 0 || most > 0 {
		if err := settled(ctx, quiet, most, h.still.since); err != nil {
			return nil, time.Time{}, err
		}
	}
	h.mu.Lock()
	d, f, beside := h.activeD, h.activeF, slices.Clone(h.beside)
	capturing := h.capturing
	shapes := h.canvas.Shapes()
	freshImg := h.lastImg
	freshAt := h.lastAt
	thumbsCopy := make(map[uint32]*image.RGBA, len(h.thumbs))
	for k, v := range h.thumbs {
		thumbsCopy[k] = v
	}
	h.mu.Unlock()

	// Reuse warm captureLoop frame directly when fresh (<320ms old) and no unrendered ink shapes exist,
	// eliminating GDI BitBlt contention with the background stillness tracker.
	maxReuseAge := 25 * time.Millisecond
	if capturing {
		maxReuseAge = 320 * time.Millisecond
	}
	if freshImg != nil && len(shapes) == 0 && freshImg.Rect.Dx() == f.W && freshImg.Rect.Dy() == f.H && time.Since(freshAt) <= maxReuseAge {
		jpg, err := EncodeFrameJPEG(freshImg)
		if err == nil {
			return jpg, freshAt, nil
		}
	}

	if f.W <= 0 || f.H <= 0 {
		ds := h.Displays()
		if len(ds) == 0 {
			return nil, time.Time{}, errors.New("no display")
		}
		d = ds[0]
		f = FrameFor(d.Rect)
	}
	raw, err := captureRectRGBA(d.Rect)
	if err != nil {
		return nil, time.Time{}, err
	}
	at := time.Now()
	composed := ComposeFrameRGBA(raw, d, f, beside, thumbsCopy, shapes)
	if composed == nil {
		return nil, time.Time{}, errors.New("failed to compose frame")
	}
	h.mu.Lock()
	h.lastImg = composed
	h.lastAt = at
	h.still.frame(composed.Pix, composed.Stride, f.W, f.H, at)
	h.mu.Unlock()

	jpg, err := EncodeFrameJPEG(composed)
	if err != nil {
		return nil, time.Time{}, err
	}
	return jpg, at, nil
}

func (h *winHost) Inspect(f Frame, beside []Thumb) ([]byte, time.Time, error) {
	h.mu.Lock()
	d := h.activeD
	shapes := h.canvas.Shapes()
	thumbsCopy := make(map[uint32]*image.RGBA, len(h.thumbs))
	for k, v := range h.thumbs {
		thumbsCopy[k] = v
	}
	h.mu.Unlock()

	raw, err := captureRectRGBA(d.Rect)
	if err != nil {
		return nil, time.Time{}, err
	}
	at := time.Now()
	composed := ComposeFrameRGBA(raw, d, f, beside, thumbsCopy, shapes)
	if composed == nil {
		return nil, time.Time{}, errors.New("failed to compose inspect frame")
	}
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, time.Time{}, errors.New("ffmpeg is required for H.264 inspect frames on Windows")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffmpegPath,
		"-loglevel", "error",
		"-f", "rawvideo", "-pix_fmt", "rgba",
		"-s", fmt.Sprintf("%dx%d", f.W, f.H),
		"-i", "pipe:0",
		"-frames:v", "1",
		"-c:v", "libx264", "-preset", "ultrafast", "-profile:v", "baseline", "-pix_fmt", "yuv420p",
		"-f", "h264", "pipe:1",
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	cmd.Stdin = bytes.NewReader(composed.Pix)
	out, err := cmd.Output()
	if err != nil || len(out) == 0 {
		return nil, time.Time{}, fmt.Errorf("ffmpeg inspect encode failed: %v", err)
	}
	return out, at, nil
}

func (h *winHost) StartMic() error {
	return h.startWinMic()
}

func (h *winHost) StopMic() {
	h.stopWinMic()
}

func (h *winHost) Speak(n int, text string) error {
	return h.speakWin(n, text)
}

func (h *winHost) Hush() {
	h.hushWin()
}

func (h *winHost) PlayStreamPCM(pcm []byte, sampleRate, channels int) error {
	return h.playStreamPCMWin(pcm, sampleRate, channels)
}

func (h *winHost) FlushStreamPCM() {
	h.flushStreamPCMWin()
}

func (h *winHost) Cursor() (float64, float64) {
	var pt wPoint
	_, _, _ = pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	return float64(pt.X), float64(pt.Y)
}

func virtualDeskNorm(x, y float64) (int32, int32) {
	vx, _, _ := pGetSystemMetrics.Call(smXVirtualScreen)
	vy, _, _ := pGetSystemMetrics.Call(smYVirtualScreen)
	vw, _, _ := pGetSystemMetrics.Call(smCxVirtualScreen)
	vh, _, _ := pGetSystemMetrics.Call(smCyVirtualScreen)
	vx32, vy32 := int32(vx), int32(vy)
	vw32, vh32 := int32(vw), int32(vh)
	if vw32 <= 1 {
		vw32 = 1920
	}
	if vh32 <= 1 {
		vh32 = 1080
	}
	nx := int32(math.Round((x - float64(vx32)) * 65535.0 / float64(vw32-1)))
	ny := int32(math.Round((y - float64(vy32)) * 65535.0 / float64(vh32-1)))
	return max(0, min(65535, nx)), max(0, min(65535, ny))
}

func sendMouseInput(dx, dy int32, data, flags uint32) error {
	in := wMouseInput{
		Type:        inputMouse,
		Dx:          dx,
		Dy:          dy,
		MouseData:   data,
		DwFlags:     flags,
		DwExtraInfo: skydiveWinMagic,
	}
	ret, _, err := pSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
	if ret == 0 {
		return fmt.Errorf("SendInput mouse failed: %v", err)
	}
	return nil
}

func sendKeyInput(vk, scan uint16, flags uint32) error {
	in := wKeybdInput{
		Type:        inputKeyboard,
		WVk:         vk,
		WScan:       scan,
		DwFlags:     flags,
		DwExtraInfo: skydiveWinMagic,
	}
	ret, _, err := pSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
	if ret == 0 {
		return fmt.Errorf("SendInput key failed: %v", err)
	}
	return nil
}

func (h *winHost) Move(x, y float64, _ string, _ Mod) error {
	_, _, _ = pSetCursorPos.Call(uintptr(int32(math.Round(x))), uintptr(int32(math.Round(y))))
	nx, ny := virtualDeskNorm(x, y)
	return sendMouseInput(nx, ny, 0, mousefMove|mousefAbsolute|mousefVirtualDesk)
}

func (h *winHost) Button(button string, down bool, x, y float64, _ int, _ Mod) error {
	_, _, _ = pSetCursorPos.Call(uintptr(int32(math.Round(x))), uintptr(int32(math.Round(y))))
	nx, ny := virtualDeskNorm(x, y)
	var flag uint32
	switch button {
	case "right":
		if down {
			flag = mousefRightDown
		} else {
			flag = mousefRightUp
		}
	case "middle":
		if down {
			flag = mousefMiddleDown
		} else {
			flag = mousefMiddleUp
		}
	default:
		if down {
			flag = mousefLeftDown
		} else {
			flag = mousefLeftUp
		}
	}
	return sendMouseInput(nx, ny, 0, flag|mousefMove|mousefAbsolute|mousefVirtualDesk)
}

func (h *winHost) Scroll(dx, dy float64, _ Mod) error {
	if dy != 0 {
		// Skydive dy > 0 scrolls down (negative Win32 wheel delta).
		delta := int32(math.Round(-dy))
		if delta == 0 {
			if dy > 0 {
				delta = -15
			} else {
				delta = 15
			}
		}
		if err := sendMouseInput(0, 0, uint32(delta), mousefWheel); err != nil {
			return err
		}
	}
	if dx != 0 {
		delta := int32(math.Round(dx))
		if delta == 0 {
			if dx > 0 {
				delta = 15
			} else {
				delta = -15
			}
		}
		if err := sendMouseInput(0, 0, uint32(delta), mousefHWheel); err != nil {
			return err
		}
	}
	return nil
}

// macToWinVK maps Skydive's canonical macOS virtual key codes to Windows VK_* codes.
var macToWinVK = map[uint16]uint16{
	0: 'A', 1: 'S', 2: 'D', 3: 'F', 4: 'H', 5: 'G', 6: 'Z', 7: 'X', 8: 'C', 9: 'V',
	11: 'B', 12: 'Q', 13: 'W', 14: 'E', 15: 'R', 16: 'Y', 17: 'T',
	18: '1', 19: '2', 20: '3', 21: '4', 22: '6', 23: '5', 24: 0xBB, // '='
	25: '9', 26: '7', 27: 0xBD, // '-'
	28: '8', 29: '0', 30: 0xDD, // ']'
	31: 'O', 32: 'U', 33: 0xDB, // '['
	34: 'I', 35: 'P', 36: 0x0D, // Return
	37: 'L', 38: 'J', 39: 0xDE, // '\''
	40: 'K', 41: 0xBA, // ';'
	42: 0xDC,                   // '\\'
	43: 0xBC,                   // ','
	44: 0xBF,                   // '/'
	45: 'N', 46: 'M', 47: 0xBE, // '.'
	48: 0x09,                                                     // Tab
	49: 0x20,                                                     // Space
	50: 0xC0,                                                     // '`'
	51: 0x08,                                                     // Backspace
	53: 0x1B,                                                     // Escape
	55: 0x5B,                                                     // VK_LWIN (or translated to VK_LCONTROL for app shortcuts)
	56: 0xA0,                                                     // VK_LSHIFT
	57: 0x14,                                                     // CapsLock
	58: 0xA4,                                                     // VK_LMENU (Alt)
	59: 0xA2,                                                     // VK_LCONTROL
	63: 0x5B,                                                     // Fn -> Win
	71: 0x0C,                                                     // Clear
	72: 0xAF,                                                     // VolumeUp
	73: 0xAE,                                                     // VolumeDown
	74: 0xAD,                                                     // VolumeMute
	76: 0x0D,                                                     // NumpadEnter
	96: 0x74, 97: 0x75, 98: 0x76, 99: 0x72, 100: 0x77, 101: 0x78, // F5,F6,F7,F3,F8,F9
	103: 0x7A, 105: 0x7C, 106: 0x7F, 107: 0x7D, 109: 0x79, 111: 0x7B, 113: 0x7E, // F11,F13,F16,F14,F10,F12,F15
	114: 0x2D, // Insert
	115: 0x24, // Home
	116: 0x21, // PageUp
	117: 0x2E, // Delete
	118: 0x73, // F4
	119: 0x23, // End
	120: 0x71, // F2
	121: 0x22, // PageDown
	122: 0x70, // F1
	123: 0x25, // Left
	124: 0x27, // Right
	125: 0x28, // Down
	126: 0x26, // Up
}

var winToMacCode = func() map[uint16]uint16 {
	m := make(map[uint16]uint16, len(macToWinVK)+8)
	for mac, win := range macToWinVK {
		if _, exists := m[win]; !exists {
			m[win] = mac
		}
	}
	m[0x10] = 56 // VK_SHIFT
	m[0xA1] = 56 // VK_RSHIFT
	m[0x11] = 59 // VK_CONTROL
	m[0xA3] = 59 // VK_RCONTROL
	m[0x12] = 58 // VK_MENU
	m[0xA5] = 58 // VK_RMENU
	m[0x5C] = 55 // VK_RWIN
	return m
}()

func isExtendedWinVK(vk uint16) bool {
	switch vk {
	case 0x21, 0x22, 0x23, 0x24, 0x25, 0x26, 0x27, 0x28, 0x2D, 0x2E, 0x5B, 0x5C, 0xA3, 0xA5:
		return true
	}
	return false
}

func resolveWinVK(code uint16) (uint16, bool) {
	if code&winVKCustomFlag != 0 {
		return code & 0xFF, true
	}
	vk, ok := macToWinVK[code]
	return vk, ok
}

// isCmdAppShortcutVK reports whether Cmd+<vk> from Skydive's canonical hotkey table
// should map to Ctrl+<vk> on Windows (copy/paste/save/undo/select_all/find/new_tab/close_window/etc.).
func isCmdAppShortcutVK(vk uint16) bool {
	switch vk {
	case 'A', 'B', 'C', 'F', 'G', 'I', 'K', 'N', 'O', 'P', 'R', 'S', 'T', 'U', 'V', 'W', 'X', 'Y', 'Z',
		'0', '1', '2', '3', '4', '5', '6', '7', '8', '9',
		0xBB, 0xBD, 0xDB, 0xDD, 0xBC, 0xBF, 0x08:
		return true
	}
	return false
}

func emitWinVK(vk uint16, down bool) error {
	scan, _, _ := pMapVirtualKeyW.Call(uintptr(vk), 0)
	var flags uint32
	if isExtendedWinVK(vk) {
		flags |= keyfExtendedKey
	}
	if !down {
		flags |= keyfKeyUp
	}
	return sendKeyInput(vk, uint16(scan), flags)
}

func (h *winHost) Key(k Key, down bool, mods Mod) error {
	vk, ok := resolveWinVK(k.Code)
	if !ok {
		return fails("unsupported_key", fmt.Sprintf("key_%d", k.Code))
	}
	// Block Win+L (lock workstation) and Ctrl+Alt+Del on Windows.
	if down {
		if vk == 'L' && (mods&ModCmd) != 0 && !h.cmdAsCtrl {
			return errDenied
		}
		if vk == 0x2E && (mods&(ModControl|ModOption)) == (ModControl|ModOption) {
			return errDenied
		}
	}
	if k.Mod == ModCmd {
		if down {
			// Default ModCmd to VK_LCONTROL on Windows so standard shortcuts (copy/paste/save/cmd+a) work seamlessly,
			// unless ModControl is already held.
			useCtrl := (mods & ModControl) == 0
			h.mu.Lock()
			h.cmdAsCtrl = useCtrl
			h.mu.Unlock()
			if useCtrl {
				return emitWinVK(0xA2, true)
			}
			return emitWinVK(0x5B, true)
		}
		h.mu.Lock()
		wasCtrl := h.cmdAsCtrl
		h.cmdAsCtrl = false
		h.mu.Unlock()
		if wasCtrl {
			return emitWinVK(0xA2, false)
		}
		return emitWinVK(0x5B, false)
	}
	// If VK_LWIN was somehow held directly and an app-shortcut key is pressed, swap to Ctrl, or block 'L'.
	if down && (mods&ModCmd) != 0 {
		h.mu.Lock()
		asCtrl := h.cmdAsCtrl
		h.mu.Unlock()
		if !asCtrl && vk == 'L' {
			return errDenied
		}
		if asCtrl && !isCmdAppShortcutVK(vk) && vk == 0x09 { // Cmd+Tab -> Alt+Tab on Windows
			_ = emitWinVK(0xA2, false)
			_ = emitWinVK(0xA4, true)
			err := emitWinVK(0x09, true)
			time.Sleep(pressed)
			_ = emitWinVK(0x09, false)
			_ = emitWinVK(0xA4, false)
			_ = emitWinVK(0xA2, true)
			return err
		}
	}
	return emitWinVK(vk, down)
}

func (h *winHost) Press(k Key, mods Mod, text string) error {
	vk, ok := resolveWinVK(k.Code)
	if !ok {
		return h.Type(text)
	}
	if vk == 'L' && (mods&ModCmd) != 0 {
		return errDenied
	}
	if vk == 0x2E && (mods&(ModControl|ModOption)) == (ModControl|ModOption) {
		return errDenied
	}
	var heldMods []uint16
	if (mods & ModControl) != 0 {
		heldMods = append(heldMods, 0xA2) // VK_LCONTROL
	}
	if (mods & ModOption) != 0 {
		heldMods = append(heldMods, 0xA4) // VK_LMENU (Alt)
	}
	if (mods & ModShift) != 0 {
		heldMods = append(heldMods, 0xA0) // VK_LSHIFT
	}
	if (mods & ModCmd) != 0 {
		heldMods = append(heldMods, 0x5B) // VK_LWIN
	}
	for _, mvk := range heldMods {
		if err := emitWinVK(mvk, true); err != nil {
			for i := len(heldMods) - 1; i >= 0; i-- {
				_ = emitWinVK(heldMods[i], false)
			}
			return err
		}
	}
	if len(heldMods) > 0 {
		defer func() {
			for i := len(heldMods) - 1; i >= 0; i-- {
				_ = emitWinVK(heldMods[i], false)
			}
		}()
		// Give Win11 WinUI3/XAML message loops time to latch modifier key state before the main key arrives.
		time.Sleep(12 * time.Millisecond)
	}
	if err := emitWinVK(vk, true); err != nil {
		return err
	}
	time.Sleep(pressed)
	return emitWinVK(vk, false)
}

func (h *winHost) Type(text string) error {
	for _, ks := range keystrokes(text) {
		if ks.key != "" {
			code := namedKeys[ks.key]
			if vk, ok := resolveWinVK(code); ok {
				if err := emitWinVK(vk, true); err != nil {
					return err
				}
				time.Sleep(2 * time.Millisecond)
				if err := emitWinVK(vk, false); err != nil {
					return err
				}
			}
			continue
		}
		for _, u := range ks.text {
			if err := sendKeyInput(0, u, keyfUnicode); err != nil {
				return err
			}
			if err := sendKeyInput(0, u, keyfUnicode|keyfKeyUp); err != nil {
				return err
			}
		}
		time.Sleep(time.Millisecond)
	}
	return nil
}

func (h *winHost) Layout(r rune) (code uint16, shift, ok bool) {
	if r <= 0 || r > 0xFFFF {
		return 0, false, false
	}
	res, _, _ := pVkKeyScanW.Call(uintptr(uint16(r)))
	v := int16(res)
	if v == -1 {
		return 0, false, false
	}
	vk := uint16(v & 0xFF)
	modBits := (v >> 8) & 0xFF
	// Reject AltGr/Ctrl combinations as bare layout keys so Type() handles them via Unicode
	if (modBits & 0x06) != 0 {
		return 0, false, false
	}
	shift = (modBits & 0x01) != 0
	if macCode, exists := winToMacCode[vk]; exists {
		return macCode, shift, true
	}
	return winVKCustomFlag | vk, shift, true
}

func (h *winHost) CmdQ(code uint16) bool {
	vk, ok := resolveWinVK(code)
	return ok && vk == 'Q'
}

func (h *winHost) Draw(c Command, f Frame) error {
	h.mu.Lock()
	err := h.canvas.Do(c, f)
	shapes := slices.Clone(h.canvas.Shapes())
	view := h.canvas.view
	h.mu.Unlock()
	h.updateOverlay(view, shapes)
	return err
}

func (h *winHost) ClearDrawings() {
	h.mu.Lock()
	h.canvas.Clear()
	view := h.canvas.view
	h.mu.Unlock()
	h.updateOverlay(view, nil)
}

func (h *winHost) Over(x, y float64, windows []uint32) bool {
	if len(windows) == 0 {
		return false
	}
	for _, id := range windows {
		var rc wRect
		vis, _, _ := pIsWindowVisible.Call(uintptr(id))
		if vis == 0 {
			continue
		}
		ok, _, _ := pGetWindowRect.Call(uintptr(id), uintptr(unsafe.Pointer(&rc)))
		if ok != 0 && x >= float64(rc.Left) && x < float64(rc.Right) && y >= float64(rc.Top) && y < float64(rc.Bottom) {
			return true
		}
	}
	return false
}

func (h *winHost) Under(x, y float64, windows []uint32) bool {
	if len(windows) == 0 {
		return false
	}
	px := int64(int32(math.Round(x)))
	py := int64(int32(math.Round(y)))
	packed := uintptr(uint32(px)) | (uintptr(uint32(py)) << 32)
	hwnd, _, _ := pWindowFromPoint.Call(packed)
	if hwnd == 0 {
		return false
	}
	root, _, _ := pGetAncestor.Call(hwnd, gaRoot)
	if root != 0 {
		hwnd = root
	}
	for _, id := range windows {
		if uintptr(id) == hwnd {
			return true
		}
	}
	return false
}

func (h *winHost) LetGo() {
	x, y := h.Cursor()
	nx, ny := virtualDeskNorm(x, y)
	for _, btn := range []struct {
		vk   int
		upFl uint32
	}{
		{0x01, mousefLeftUp},
		{0x02, mousefRightUp},
		{0x04, mousefMiddleUp},
	} {
		st, _, _ := pGetAsyncKeyState.Call(uintptr(btn.vk))
		if int16(st) < 0 {
			_ = sendMouseInput(nx, ny, 0, btn.upFl|mousefMove|mousefAbsolute|mousefVirtualDesk)
		}
	}
	for vk := uint16(0x08); vk <= 0xFE; vk++ {
		if vk == 0x01 || vk == 0x02 || vk == 0x04 {
			continue
		}
		st, _, _ := pGetAsyncKeyState.Call(uintptr(vk))
		if int16(st) < 0 {
			_ = emitWinVK(vk, false)
		}
	}
}

// Low-level user input takeover hook ("the user comes first").
var activeTapHost atomic.Pointer[winHost]

var (
	mouseHookOnce sync.Once
	kbdHookOnce   sync.Once
	mouseHookCB   uintptr
	kbdHookCB     uintptr

	lastPhysMouseInit atomic.Bool
	lastPhysMouseX    atomic.Int32
	lastPhysMouseY    atomic.Int32
)

func absInt32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

func currentWinMods() Mod {
	var m Mod
	down := func(vk int) bool {
		st, _, _ := pGetAsyncKeyState.Call(uintptr(vk))
		return int16(st) < 0
	}
	if down(0x10) || down(0xA0) || down(0xA1) {
		m |= ModShift
	}
	if down(0x11) || down(0xA2) || down(0xA3) {
		m |= ModControl
	}
	if down(0x12) || down(0xA4) || down(0xA5) {
		m |= ModOption
	}
	if down(0x5B) || down(0x5C) {
		m |= ModCmd
	}
	return m
}

func getMouseHookCallback() uintptr {
	mouseHookOnce.Do(func() {
		mouseHookCB = syscall.NewCallback(func(nCode int, wParam uintptr, ms *wMsLLHookStruct) uintptr {
			if nCode >= 0 && ms != nil {
				if ms.DwExtraInfo != skydiveWinMagic && (ms.Flags&llmhfInjected) == 0 && !isPointOnHUDWindow(ms.Pt.X, ms.Pt.Y) {
					if h := activeTapHost.Load(); h != nil && h.eng != nil {
						var kind UserKind
						emit := true
						switch wParam {
						case wmMouseMove:
							// Ignore sub-4px optical mouse sensor micro-jitter so desk vibration does not
							// spuriously trigger HUMAN_TAKEOVER_YIELD while real human movement yields instantly.
							if lastPhysMouseInit.Load() {
								dx := absInt32(ms.Pt.X - lastPhysMouseX.Load())
								dy := absInt32(ms.Pt.Y - lastPhysMouseY.Load())
								if dx+dy < 4 {
									emit = false
								}
							}
							if emit {
								lastPhysMouseX.Store(ms.Pt.X)
								lastPhysMouseY.Store(ms.Pt.Y)
								lastPhysMouseInit.Store(true)
								kind = UserMoved
							}
						case wmMouseWheel, wmMouseHWhel:
							lastPhysMouseX.Store(ms.Pt.X)
							lastPhysMouseY.Store(ms.Pt.Y)
							lastPhysMouseInit.Store(true)
							kind = UserScrolled
						case wmLButtonDn, wmRButtonDn, wmMButtonDn:
							lastPhysMouseX.Store(ms.Pt.X)
							lastPhysMouseY.Store(ms.Pt.Y)
							lastPhysMouseInit.Store(true)
							kind = UserClicked
						case wmLButtonUp, wmRButtonUp, wmMButtonUp:
							lastPhysMouseX.Store(ms.Pt.X)
							lastPhysMouseY.Store(ms.Pt.Y)
							lastPhysMouseInit.Store(true)
							kind = UserLetGo
						default:
							emit = false
						}
						if emit {
							u := UserInput{
								Kind: kind,
								X:    float64(ms.Pt.X),
								Y:    float64(ms.Pt.Y),
								Mods: currentWinMods(),
							}
							go h.eng.Input(u)
						}
					}
				}
			}
			ret, _, _ := pCallNextHookEx.Call(0, uintptr(nCode), wParam, uintptr(unsafe.Pointer(ms)))
			return ret
		})
	})
	return mouseHookCB
}

func getKbdHookCallback() uintptr {
	kbdHookOnce.Do(func() {
		kbdHookCB = syscall.NewCallback(func(nCode int, wParam uintptr, kb *wKbdLLHookStruct) uintptr {
			if nCode >= 0 && kb != nil && (wParam == wmKeyDown || wParam == wmSysKeyDown) {
				if kb.DwExtraInfo != skydiveWinMagic && (kb.Flags&llkhfInjected) == 0 && !isHUDTypingFocused() {
					if h := activeTapHost.Load(); h != nil && h.eng != nil {
						vk := uint16(kb.VkCode & 0xFF)
						code := winVKCustomFlag | vk
						if macCode, ok := winToMacCode[vk]; ok {
							code = macCode
						}
						u := UserInput{
							Kind: UserTyped,
							Code: code,
							Mods: currentWinMods(),
						}
						go h.eng.Input(u)
					}
				}
			}
			ret, _, _ := pCallNextHookEx.Call(0, uintptr(nCode), wParam, uintptr(unsafe.Pointer(kb)))
			return ret
		})
	})
	return kbdHookCB
}

func (h *winHost) StartTap() error {
	h.StopTap()
	h.tapMu.Lock()
	defer h.tapMu.Unlock()

	ready := make(chan error, 1)
	done := make(chan struct{})
	activeTapHost.Store(h)

	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(done)

		tid, _, _ := pGetCurrentThreadId.Call()
		mod, _, _ := pGetModuleHandleW.Call(0)
		hMouse, _, errM := pSetWindowsHookExW.Call(whMouseLL, getMouseHookCallback(), mod, 0)
		hKbd, _, errK := pSetWindowsHookExW.Call(whKeyboardLL, getKbdHookCallback(), mod, 0)
		if hMouse == 0 && hKbd == 0 {
			ready <- fmt.Errorf("SetWindowsHookExW failed: mouse=%v kbd=%v", errM, errK)
			return
		}
		defer func() {
			if hMouse != 0 {
				_, _, _ = pUnhookWindowsHookEx.Call(hMouse)
			}
			if hKbd != 0 {
				_, _, _ = pUnhookWindowsHookEx.Call(hKbd)
			}
		}()

		h.tapTID = uint32(tid)
		ready <- nil

		var msg wMsg
		for {
			r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
			if int32(r) <= 0 {
				return
			}
			_, _, _ = pTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
			_, _, _ = pDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
		}
	}()

	if err := <-ready; err != nil {
		activeTapHost.CompareAndSwap(h, nil)
		return err
	}
	h.tapDone = done
	return nil
}

func (h *winHost) StopTap() {
	h.tapMu.Lock()
	tid, done := h.tapTID, h.tapDone
	h.tapTID, h.tapDone = 0, nil
	h.tapMu.Unlock()
	activeTapHost.CompareAndSwap(h, nil)
	if tid != 0 && done != nil {
		_, _, _ = pPostThreadMessageW.Call(uintptr(tid), wmQuit, 0, 0)
		select {
		case <-done:
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// Transparent click-through layered window for live screen ink/shape annotations.
var (
	ovClassOnce sync.Once
	ovClassAtom uint16
	ovClassName = utf16.Encode([]rune("LocalMCPSkydiveInkOverlay\x00"))
)

func ensureOverlayClass() bool {
	ovClassOnce.Do(func() {
		mod, _, _ := pGetModuleHandleW.Call(0)
		wndProc := syscall.NewCallback(func(hwnd, msg, wParam, lParam uintptr) uintptr {
			r, _, _ := pDefWindowProcW.Call(hwnd, msg, wParam, lParam)
			return r
		})
		wc := wWndClassEx{
			CbSize:        uint32(unsafe.Sizeof(wWndClassEx{})),
			LpfnWndProc:   wndProc,
			HInstance:     mod,
			LpszClassName: &ovClassName[0],
		}
		atom, _, _ := pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
		ovClassAtom = uint16(atom)
	})
	return ovClassAtom != 0
}

func (h *winHost) updateOverlay(view Rect, shapes []Shape) {
	h.ovMu.Lock()
	defer h.ovMu.Unlock()

	if len(shapes) == 0 || view.W <= 0 || view.H <= 0 {
		if h.ovHWND != 0 {
			_, _, _ = pShowWindow.Call(h.ovHWND, swHide)
		}
		return
	}
	if h.ovHWND == 0 {
		if !ensureOverlayClass() {
			return
		}
		ready := make(chan uintptr, 1)
		go func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			mod, _, _ := pGetModuleHandleW.Call(0)
			exStyle := uintptr(wsExLayered | wsExTransparent | wsExTopMost | wsExToolWindow | wsExNoActivate)
			hwnd, _, _ := pCreateWindowExW.Call(
				exStyle,
				uintptr(unsafe.Pointer(&ovClassName[0])),
				uintptr(unsafe.Pointer(&ovClassName[0])),
				wsPopup,
				0, 0, 1, 1,
				0, 0, mod, 0,
			)
			tid, _, _ := pGetCurrentThreadId.Call()
			h.ovTID = uint32(tid)
			ready <- hwnd
			if hwnd == 0 {
				return
			}
			var msg wMsg
			for {
				r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
				if int32(r) <= 0 {
					_, _, _ = pDestroyWindow.Call(hwnd)
					return
				}
				_, _, _ = pTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
				_, _, _ = pDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
			}
		}()
		h.ovHWND = <-ready
	}
	if h.ovHWND == 0 {
		return
	}

	w := max(1, min(4096, int(math.Round(view.W))))
	ht := max(1, min(4096, int(math.Round(view.H))))
	surf := image.NewRGBA(image.Rect(0, 0, w, ht))
	DrawCanvasShapes(surf, surf.Bounds(), Rect{X: 0, Y: 0, W: view.W, H: view.H}, shapes)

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
	bi.BmiHeader.BiHeight = -int32(ht) // top-down
	bi.BmiHeader.BiPlanes = 1
	bi.BmiHeader.BiBitCount = 32
	var bits unsafe.Pointer
	dib, _, _ := pCreateDIBSection.Call(memDC, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if dib == 0 || bits == nil {
		return
	}
	defer pDeleteObject.Call(dib)

	// Copy premultiplied RGBA -> premultiplied BGRA into DIB bits
	dstSlice := unsafe.Slice((*byte)(bits), w*ht*4)
	srcPix := surf.Pix
	for i := 0; i+3 < len(dstSlice) && i+3 < len(srcPix); i += 4 {
		dstSlice[i+0] = srcPix[i+2] // B
		dstSlice[i+1] = srcPix[i+1] // G
		dstSlice[i+2] = srcPix[i+0] // R
		dstSlice[i+3] = srcPix[i+3] // A
	}

	old, _, _ := pSelectObject.Call(memDC, dib)
	defer pSelectObject.Call(memDC, old)

	dstPt := wPoint{X: int32(math.Round(view.X)), Y: int32(math.Round(view.Y))}
	sz := wSize{CX: int32(w), CY: int32(ht)}
	srcPt := wPoint{X: 0, Y: 0}
	blend := wBlendFunc{BlendOp: acSrcOver, SourceConstantAlpha: 255, AlphaFormat: acSrcAlpha}
	_, _, _ = pUpdateLayeredWindow.Call(
		h.ovHWND,
		screenDC,
		uintptr(unsafe.Pointer(&dstPt)),
		uintptr(unsafe.Pointer(&sz)),
		memDC,
		uintptr(unsafe.Pointer(&srcPt)),
		0,
		uintptr(unsafe.Pointer(&blend)),
		ulwAlpha,
	)
	_, _, _ = pShowWindow.Call(h.ovHWND, swShowNoActiv)
}
