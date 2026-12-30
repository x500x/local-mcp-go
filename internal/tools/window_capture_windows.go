//go:build windows

package tools

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// WindowCaptureMeta holds metadata for a single-window screenshot capture.
type WindowCaptureMeta struct {
	WindowID int64  `json:"window_id"`
	Title    string `json:"title,omitempty"`
	AppName  string `json:"app_name,omitempty"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	Method   string `json:"captureMethod,omitempty"`
}

var (
	wcUser32   = syscall.NewLazyDLL("user32.dll")
	wcGdi32    = syscall.NewLazyDLL("gdi32.dll")
	wcKernel32 = syscall.NewLazyDLL("kernel32.dll")
	wcShell32  = syscall.NewLazyDLL("shell32.dll")

	wcEnumWindows             = wcUser32.NewProc("EnumWindows")
	wcIsWindow                = wcUser32.NewProc("IsWindow")
	wcIsWindowVisible         = wcUser32.NewProc("IsWindowVisible")
	wcIsIconic                = wcUser32.NewProc("IsIconic")
	wcGetWindowTextW          = wcUser32.NewProc("GetWindowTextW")
	wcGetWindowTextLengthW    = wcUser32.NewProc("GetWindowTextLengthW")
	wcGetWindowThreadProcID   = wcUser32.NewProc("GetWindowThreadProcessId")
	wcGetWindowRect           = wcUser32.NewProc("GetWindowRect")
	wcGetForegroundWindow     = wcUser32.NewProc("GetForegroundWindow")
	wcSetForegroundWindow     = wcUser32.NewProc("SetForegroundWindow")
	wcGetWindowLongPtrW       = wcUser32.NewProc("GetWindowLongPtrW")
	wcSetWindowPos            = wcUser32.NewProc("SetWindowPos")
	wcShowWindow              = wcUser32.NewProc("ShowWindow")
	wcPrintWindow             = wcUser32.NewProc("PrintWindow")
	wcGetDC                   = wcUser32.NewProc("GetDC")
	wcReleaseDC               = wcUser32.NewProc("ReleaseDC")
	wcOpenInputDesktop        = wcUser32.NewProc("OpenInputDesktop")
	wcGetThreadDesktop        = wcUser32.NewProc("GetThreadDesktop")
	wcSetThreadDesktop        = wcUser32.NewProc("SetThreadDesktop")
	wcCloseDesktop            = wcUser32.NewProc("CloseDesktop")
	wcGetCurrentThreadID      = wcKernel32.NewProc("GetCurrentThreadId")
	wcCreateCompatibleDC      = wcGdi32.NewProc("CreateCompatibleDC")
	wcDeleteDC                = wcGdi32.NewProc("DeleteDC")
	wcCreateCompatibleBitmap  = wcGdi32.NewProc("CreateCompatibleBitmap")
	wcSelectObject            = wcGdi32.NewProc("SelectObject")
	wcDeleteObject            = wcGdi32.NewProc("DeleteObject")
	wcGetDIBits               = wcGdi32.NewProc("GetDIBits")
	wcBitBlt                  = wcGdi32.NewProc("BitBlt")
	wcGetSystemMetrics        = wcUser32.NewProc("GetSystemMetrics")
	wcOpenProcess             = wcKernel32.NewProc("OpenProcess")
	wcCloseHandle             = wcKernel32.NewProc("CloseHandle")
	wcQueryFullProcessImageNW = wcKernel32.NewProc("QueryFullProcessImageNameW")
	wcShellExecuteW           = wcShell32.NewProc("ShellExecuteW")
)

const (
	wcGWLExStyle        = ^uintptr(19) // -20
	wcWSExTopMost       = 0x00000008
	wcHWNDTopMost       = ^uintptr(0) // -1
	wcHWNDNoTopMost     = ^uintptr(1) // -2
	wcHWNDBottom        = uintptr(1)
	wcSWPNoSize         = 0x0001
	wcSWPNoMove         = 0x0002
	wcSWPNoActivate     = 0x0010
	wcSWShowNoActivate  = 4
	wcSWShowMinNoActive = 7
	wcPWRenderFull      = 0x00000002
	wcProcQueryLimited  = 0x1000
	wcBiRGB             = 0
	wcDibRGBColors      = 0
	wcSRCCopy           = 0x00CC0020
	wcCaptureBlt        = 0x40000000
	wcSMCXScreen        = 0
	wcSMCYSCREEN        = 1
	wcSMXVirtualScreen  = 76
	wcSMYVirtualScreen  = 77
	wcSMCXVirtualScreen = 78
	wcSMCYVirtualScreen = 79
)

type wcRect struct {
	Left, Top, Right, Bottom int32
}

type wcBitmapInfoHeader struct {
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

type wcBitmapInfo struct {
	BmiHeader wcBitmapInfoHeader
	BmiColors [1]uint32
}

func getWindowTitleW(hwnd uintptr) string {
	n, _, _ := wcGetWindowTextLengthW.Call(hwnd)
	if n == 0 {
		return ""
	}
	buf := make([]uint16, n+1)
	wcGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return syscall.UTF16ToString(buf)
}

func getWindowProcessName(hwnd uintptr) string {
	var pid uint32
	wcGetWindowThreadProcID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 {
		return ""
	}
	hProc, _, _ := wcOpenProcess.Call(wcProcQueryLimited, 0, uintptr(pid))
	if hProc == 0 {
		return ""
	}
	defer wcCloseHandle.Call(hProc)
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	ok, _, _ := wcQueryFullProcessImageNW.Call(hProc, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if ok == 0 || size == 0 {
		return ""
	}
	full := syscall.UTF16ToString(buf[:size])
	return strings.TrimSuffix(filepath.Base(full), filepath.Ext(full))
}

func findTargetWindowWindows(appQuery string) (uintptr, string, string, error) {
	q := strings.ToLower(strings.TrimSpace(appQuery))
	qNoExe := strings.TrimSuffix(q, ".exe")
	if q == "" {
		return 0, "", "", fmt.Errorf("app query is empty")
	}

	type candidate struct {
		hwnd  uintptr
		title string
		proc  string
		score int
		area  int64
	}
	var best candidate

	cb := syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		vis, _, _ := wcIsWindowVisible.Call(hwnd)
		iconic, _, _ := wcIsIconic.Call(hwnd)
		if vis == 0 && iconic == 0 {
			return 1
		}
		title := getWindowTitleW(hwnd)
		proc := getWindowProcessName(hwnd)
		if title == "" && proc == "" {
			return 1
		}
		pLow := strings.ToLower(proc)
		tLow := strings.ToLower(title)

		score := 0
		if pLow == qNoExe || pLow+".exe" == q {
			score = 100
		} else if pLow != "" && (strings.Contains(pLow, qNoExe) || strings.Contains(qNoExe, pLow)) {
			score = 70
		} else if tLow != "" && strings.Contains(tLow, q) {
			score = 50
			// Boost ApplicationFrameHost (UWP) windows matched by title
			if pLow == "applicationframehost" {
				score = 65
			}
		}
		if score == 0 {
			return 1
		}
		var rc wcRect
		wcGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
		w := int64(rc.Right - rc.Left)
		h := int64(rc.Bottom - rc.Top)
		area := int64(0)
		if w > 0 && h > 0 {
			area = w * h
		}
		if iconic == 0 && area > 0 {
			score += 10
		}
		if score > best.score || (score == best.score && area > best.area) {
			best = candidate{hwnd: hwnd, title: title, proc: proc, score: score, area: area}
		}
		return 1
	})
	wcEnumWindows.Call(cb, 0)

	if best.hwnd == 0 {
		return 0, "", "", fmt.Errorf("no window matched app %q", appQuery)
	}
	return best.hwnd, best.title, best.proc, nil
}

func downscaleRGBAFast(src *image.RGBA, maxWidth int) *image.RGBA {
	if src == nil || maxWidth < 320 {
		return src
	}
	srcW := src.Rect.Dx()
	srcH := src.Rect.Dy()
	if srcW <= 0 || srcH <= 0 || srcW <= maxWidth {
		return src
	}
	dstW := maxWidth
	dstH := max(1, int((int64(srcH)*int64(dstW)+int64(srcW)/2)/int64(srcW)))
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	srcPix := src.Pix
	srcStride := src.Stride
	dstPix := dst.Pix
	dstStride := dst.Stride

	for dy := 0; dy < dstH; dy++ {
		sy0 := dy * srcH / dstH
		sy1 := min(srcH, max(sy0+1, (dy+1)*srcH/dstH))
		dstRow := dy * dstStride
		for dx := 0; dx < dstW; dx++ {
			sx0 := dx * srcW / dstW
			sx1 := min(srcW, max(sx0+1, (dx+1)*srcW/dstW))
			var rSum, gSum, bSum, count uint32
			for sy := sy0; sy < sy1; sy++ {
				rowOff := sy * srcStride
				for sx := sx0; sx < sx1; sx++ {
					i := rowOff + sx*4
					rSum += uint32(srcPix[i])
					gSum += uint32(srcPix[i+1])
					bSum += uint32(srcPix[i+2])
					count++
				}
			}
			outOff := dstRow + dx*4
			dstPix[outOff] = uint8(rSum / count)
			dstPix[outOff+1] = uint8(gSum / count)
			dstPix[outOff+2] = uint8(bSum / count)
			dstPix[outOff+3] = 255
		}
	}
	return dst
}

func captureVirtualScreenRGBACurrentThread() (*image.RGBA, error) {
	vx, _, _ := wcGetSystemMetrics.Call(wcSMXVirtualScreen)
	vy, _, _ := wcGetSystemMetrics.Call(wcSMYVirtualScreen)
	vw, _, _ := wcGetSystemMetrics.Call(wcSMCXVirtualScreen)
	vh, _, _ := wcGetSystemMetrics.Call(wcSMCYVirtualScreen)
	x0 := int32(vx)
	y0 := int32(vy)
	w := int(int32(vw))
	h := int(int32(vh))
	if w <= 0 || h <= 0 {
		pw, _, _ := wcGetSystemMetrics.Call(wcSMCXScreen)
		ph, _, _ := wcGetSystemMetrics.Call(wcSMCYSCREEN)
		x0, y0 = 0, 0
		w, h = int(int32(pw)), int(int32(ph))
	}
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("virtual screen has empty bounds (%dx%d)", w, h)
	}

	screenDC, _, _ := wcGetDC.Call(0)
	if screenDC == 0 {
		return nil, fmt.Errorf("GetDC(0) failed")
	}
	defer wcReleaseDC.Call(0, screenDC)

	memDC, _, _ := wcCreateCompatibleDC.Call(screenDC)
	if memDC == 0 {
		return nil, fmt.Errorf("CreateCompatibleDC failed")
	}
	defer wcDeleteDC.Call(memDC)

	bmp, _, _ := wcCreateCompatibleBitmap.Call(screenDC, uintptr(w), uintptr(h))
	if bmp == 0 {
		return nil, fmt.Errorf("CreateCompatibleBitmap failed")
	}
	defer wcDeleteObject.Call(bmp)

	oldObj, _, _ := wcSelectObject.Call(memDC, bmp)
	defer wcSelectObject.Call(memDC, oldObj)

	// Use pure SRCCOPY (without CAPTUREBLT, which stalls Windows 10/11 DWM by ~180-250ms; DWM already composites layered windows).
	bltOk, _, _ := wcBitBlt.Call(memDC, 0, 0, uintptr(w), uintptr(h), screenDC, uintptr(x0), uintptr(y0), wcSRCCopy)
	if bltOk == 0 {
		return nil, fmt.Errorf("BitBlt failed (desktop may be locked or non-input desktop)")
	}

	var bi wcBitmapInfo
	bi.BmiHeader.BiSize = uint32(unsafe.Sizeof(bi.BmiHeader))
	bi.BmiHeader.BiWidth = int32(w)
	bi.BmiHeader.BiHeight = -int32(h) // top-down DIB
	bi.BmiHeader.BiPlanes = 1
	bi.BmiHeader.BiBitCount = 32
	bi.BmiHeader.BiCompression = wcBiRGB

	img := image.NewRGBA(image.Rect(0, 0, w, h))
	lines, _, _ := wcGetDIBits.Call(
		memDC,
		bmp,
		0,
		uintptr(h),
		uintptr(unsafe.Pointer(&img.Pix[0])),
		uintptr(unsafe.Pointer(&bi)),
		wcDibRGBColors,
	)
	if lines == 0 {
		return nil, fmt.Errorf("GetDIBits failed")
	}
	pix := img.Pix
	for i := 0; i+3 < len(pix); i += 4 {
		pix[i], pix[i+2] = pix[i+2], pix[i]
		pix[i+3] = 255
	}
	return img, nil
}

var (
	wcInputDeskOnce   sync.Once
	wcInputDeskReqCh  chan chan wcInputDeskResp
	wcPreferInputDesk atomic.Bool
)

type wcInputDeskResp struct {
	img *image.RGBA
	err error
}

func captureVirtualScreenViaInputDeskWorker() (*image.RGBA, error) {
	wcInputDeskOnce.Do(func() {
		wcInputDeskReqCh = make(chan chan wcInputDeskResp, 4)
		go func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()

			var attached uintptr
			attach := func() bool {
				if attached != 0 {
					return true
				}
				inDesk, _, _ := wcOpenInputDesktop.Call(0, 0, 0x10000000)
				if inDesk == 0 {
					inDesk, _, _ = wcOpenInputDesktop.Call(0, 0, 0x01FF)
				}
				if inDesk == 0 {
					return false
				}
				if ok, _, _ := wcSetThreadDesktop.Call(inDesk); ok == 0 {
					wcCloseDesktop.Call(inDesk)
					return false
				}
				attached = inDesk
				return true
			}
			for reply := range wcInputDeskReqCh {
				if !attach() {
					reply <- wcInputDeskResp{err: fmt.Errorf("OpenInputDesktop unavailable")}
					continue
				}
				img, err := captureVirtualScreenRGBACurrentThread()
				if err != nil {
					wcCloseDesktop.Call(attached)
					attached = 0
					if attach() {
						img, err = captureVirtualScreenRGBACurrentThread()
					}
				}
				reply <- wcInputDeskResp{img: img, err: err}
			}
		}()
	})
	reply := make(chan wcInputDeskResp, 1)
	wcInputDeskReqCh <- reply
	r := <-reply
	return r.img, r.err
}

// captureVirtualScreenPNGWindows captures the entire Windows virtual desktop directly via in-process Win32 GDI
// (~15-35ms, zero PowerShell cold-start or temp disk I/O, including persistent OpenInputDesktop hop & direct RGBA downscale).
func captureVirtualScreenPNGWindows(maxWidth int) ([]byte, int, int, error) {
	var img *image.RGBA
	var err error
	if !wcPreferInputDesk.Load() {
		img, err = captureVirtualScreenRGBACurrentThread()
	}
	if img == nil {
		img, err = captureVirtualScreenViaInputDeskWorker()
		if err != nil {
			return nil, 0, 0, err
		}
		wcPreferInputDesk.Store(true)
	}

	img = downscaleRGBAFast(img, maxWidth)
	w, h := img.Rect.Dx(), img.Rect.Dy()

	var buf bytes.Buffer
	buf.Grow(min(w*h, 512*1024))
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, 0, 0, err
	}
	return buf.Bytes(), w, h, nil
}

func captureWindowBitmapPNG(hwnd uintptr) ([]byte, int, int, string, error) {
	var rc wcRect
	ok, _, _ := wcGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
	if ok == 0 {
		return nil, 0, 0, "", fmt.Errorf("GetWindowRect failed for hwnd %d", hwnd)
	}
	w := int(rc.Right - rc.Left)
	h := int(rc.Bottom - rc.Top)
	if w <= 0 || h <= 0 {
		return nil, 0, 0, "", fmt.Errorf("target window has empty bounds (%dx%d)", w, h)
	}

	screenDC, _, _ := wcGetDC.Call(0)
	if screenDC == 0 {
		return nil, 0, 0, "", fmt.Errorf("GetDC failed")
	}
	defer wcReleaseDC.Call(0, screenDC)

	memDC, _, _ := wcCreateCompatibleDC.Call(screenDC)
	if memDC == 0 {
		return nil, 0, 0, "", fmt.Errorf("CreateCompatibleDC failed")
	}
	defer wcDeleteDC.Call(memDC)

	bmp, _, _ := wcCreateCompatibleBitmap.Call(screenDC, uintptr(w), uintptr(h))
	if bmp == 0 {
		return nil, 0, 0, "", fmt.Errorf("CreateCompatibleBitmap failed")
	}
	defer wcDeleteObject.Call(bmp)

	oldObj, _, _ := wcSelectObject.Call(memDC, bmp)
	defer wcSelectObject.Call(memDC, oldObj)

	method := "PrintWindow(PW_RENDERFULLCONTENT)"
	pwOk, _, _ := wcPrintWindow.Call(hwnd, memDC, wcPWRenderFull)
	if pwOk == 0 {
		method = "PrintWindow(0)"
		pwOk, _, _ = wcPrintWindow.Call(hwnd, memDC, 0)
		if pwOk == 0 {
			return nil, 0, 0, "", fmt.Errorf("PrintWindow failed for hwnd %d", hwnd)
		}
	}

	var bi wcBitmapInfo
	bi.BmiHeader.BiSize = uint32(unsafe.Sizeof(bi.BmiHeader))
	bi.BmiHeader.BiWidth = int32(w)
	bi.BmiHeader.BiHeight = -int32(h) // top-down DIB
	bi.BmiHeader.BiPlanes = 1
	bi.BmiHeader.BiBitCount = 32
	bi.BmiHeader.BiCompression = wcBiRGB

	raw := make([]byte, w*h*4)
	lines, _, _ := wcGetDIBits.Call(
		memDC,
		bmp,
		0,
		uintptr(h),
		uintptr(unsafe.Pointer(&raw[0])),
		uintptr(unsafe.Pointer(&bi)),
		wcDibRGBColors,
	)
	if lines == 0 {
		return nil, 0, 0, "", fmt.Errorf("GetDIBits failed")
	}

	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	// Convert BGRA -> RGBA with opaque alpha
	for i := 0; i < len(raw); i += 4 {
		img.Pix[i+0] = raw[i+2]
		img.Pix[i+1] = raw[i+1]
		img.Pix[i+2] = raw[i+0]
		img.Pix[i+3] = 255
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, 0, 0, "", err
	}
	return buf.Bytes(), w, h, method, nil
}

func captureSingleWindow(_ context.Context, windowID int64, appQuery string) ([]byte, WindowCaptureMeta, error) {
	var hwnd uintptr
	var title, proc string

	if windowID > 0 {
		hwnd = uintptr(windowID)
		valid, _, _ := wcIsWindow.Call(hwnd)
		if valid == 0 {
			return nil, WindowCaptureMeta{}, fmt.Errorf("window_id %d is not a valid window", windowID)
		}
		title = getWindowTitleW(hwnd)
		proc = getWindowProcessName(hwnd)
	} else {
		var err error
		hwnd, title, proc, err = findTargetWindowWindows(appQuery)
		if err != nil {
			return nil, WindowCaptureMeta{}, err
		}
	}

	iconic, _, _ := wcIsIconic.Call(hwnd)
	if iconic != 0 {
		fg, _, _ := wcGetForegroundWindow.Call()
		fgWasTopMost := false
		if fg != 0 && fg != hwnd {
			exStyle, _, _ := wcGetWindowLongPtrW.Call(fg, wcGWLExStyle)
			fgWasTopMost = (exStyle & wcWSExTopMost) != 0
			if !fgWasTopMost {
				wcSetWindowPos.Call(fg, wcHWNDTopMost, 0, 0, 0, 0, wcSWPNoMove|wcSWPNoSize|wcSWPNoActivate)
			}
		}
		defer func() {
			wcShowWindow.Call(hwnd, wcSWShowMinNoActive)
			if fg != 0 && fg != hwnd {
				if !fgWasTopMost {
					wcSetWindowPos.Call(fg, wcHWNDNoTopMost, 0, 0, 0, 0, wcSWPNoMove|wcSWPNoSize|wcSWPNoActivate)
				}
				wcSetForegroundWindow.Call(fg)
			}
		}()
		wcShowWindow.Call(hwnd, wcSWShowNoActivate)
		wcSetWindowPos.Call(hwnd, wcHWNDBottom, 0, 0, 0, 0, wcSWPNoMove|wcSWPNoSize|wcSWPNoActivate)
		time.Sleep(120 * time.Millisecond)
	}

	pngBytes, w, h, method, err := captureWindowBitmapPNG(hwnd)
	if err != nil {
		return nil, WindowCaptureMeta{}, err
	}
	return pngBytes, WindowCaptureMeta{
		WindowID: int64(hwnd),
		Title:    title,
		AppName:  proc,
		Width:    w,
		Height:   h,
		Method:   method,
	}, nil
}

func snapshotVisibleTopWindows() map[uintptr]struct{} {
	out := make(map[uintptr]struct{}, 64)
	cb := syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		vis, _, _ := wcIsWindowVisible.Call(hwnd)
		if vis != 0 {
			out[hwnd] = struct{}{}
		}
		return 1
	})
	wcEnumWindows.Call(cb, 0)
	return out
}

// openTargetBackground launches target on Windows with SW_SHOWNOACTIVATE while
// temporarily shielding the current foreground window and pushing newly created
// top-level windows to HWND_BOTTOM so they do not steal focus.
func openTargetBackground(target string) error {
	before := snapshotVisibleTopWindows()
	fg, _, _ := wcGetForegroundWindow.Call()
	fgWasTopMost := false
	if fg != 0 {
		exStyle, _, _ := wcGetWindowLongPtrW.Call(fg, wcGWLExStyle)
		fgWasTopMost = (exStyle & wcWSExTopMost) != 0
		if !fgWasTopMost {
			wcSetWindowPos.Call(fg, wcHWNDTopMost, 0, 0, 0, 0, wcSWPNoMove|wcSWPNoSize|wcSWPNoActivate)
		}
	}
	defer func() {
		if fg != 0 {
			if !fgWasTopMost {
				wcSetWindowPos.Call(fg, wcHWNDNoTopMost, 0, 0, 0, 0, wcSWPNoMove|wcSWPNoSize|wcSWPNoActivate)
			}
			wcSetForegroundWindow.Call(fg)
		}
	}()

	verbPtr, err := syscall.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	targetPtr, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	ret, _, callErr := wcShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verbPtr)),
		uintptr(unsafe.Pointer(targetPtr)),
		0,
		0,
		wcSWShowNoActivate,
	)
	if ret <= 32 {
		return fmt.Errorf("ShellExecuteW failed (code=%d): %v", ret, callErr)
	}

	deadline := time.Now().Add(800 * time.Millisecond)
	firstSeen := time.Time{}
	for time.Now().Before(deadline) {
		time.Sleep(40 * time.Millisecond)
		nowWins := snapshotVisibleTopWindows()
		for h := range nowWins {
			if _, existed := before[h]; existed || h == fg {
				continue
			}
			wcSetWindowPos.Call(h, wcHWNDBottom, 0, 0, 0, 0, wcSWPNoMove|wcSWPNoSize|wcSWPNoActivate)
			if firstSeen.IsZero() {
				firstSeen = time.Now()
				extra := firstSeen.Add(300 * time.Millisecond)
				if extra.Before(deadline) {
					deadline = extra
				}
			}
		}
	}
	return nil
}
