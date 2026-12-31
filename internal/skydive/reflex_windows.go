//go:build windows

package skydive

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

var (
	wShell32                        = syscall.NewLazyDLL("shell32.dll")
	pShellExecuteW                  = wShell32.NewProc("ShellExecuteW")
	pGetForegroundWin               = wUser32.NewProc("GetForegroundWindow")
	pSetForegroundWin               = wUser32.NewProc("SetForegroundWindow")
	pSetFocusWin                    = wUser32.NewProc("SetFocus")
	pIsIconicWin                    = wUser32.NewProc("IsIconic")
	pIsWindowEnabledWin             = wUser32.NewProc("IsWindowEnabled")
	pBringWindowToTopWin            = wUser32.NewProc("BringWindowToTop")
	pAllowSetForegroundWin          = wUser32.NewProc("AllowSetForegroundWindow")
	pAttachThreadInputWin           = wUser32.NewProc("AttachThreadInput")
	pGetWinThreadPID                = wUser32.NewProc("GetWindowThreadProcessId")
	pEnumWindowsWin                 = wUser32.NewProc("EnumWindows")
	pEnumDesktopWindowsWin          = wUser32.NewProc("EnumDesktopWindows")
	pEnumChildWindowsWin            = wUser32.NewProc("EnumChildWindows")
	pGetWindowTextWWin              = wUser32.NewProc("GetWindowTextW")
	pGetClassNameWWin               = wUser32.NewProc("GetClassNameW")
	pSwitchToThisWindowWin          = wUser32.NewProc("SwitchToThisWindow")
	pSendMessageTimeoutWWin         = wUser32.NewProc("SendMessageTimeoutW")
	pOpenProcessWin                 = sdKernel32.NewProc("OpenProcess")
	pCreateProcessWWin              = sdKernel32.NewProc("CreateProcessW")
	pQueryFullProcessImageNameWWin  = sdKernel32.NewProc("QueryFullProcessImageNameW")
	pCloseHandleWin                 = sdKernel32.NewProc("CloseHandle")
)

const (
	swShowNormal            = 1
	swShowMin               = 6
	swShowMax               = 3
	swShowRestore           = 9
	hwndTopMostWin          = ^uintptr(0) // -1
	hwndNoTopMostWin        = ^uintptr(1) // -2
	swpNoSizeWin            = 0x0001
	swpNoMoveWin            = 0x0002
	swpShowWindowWin        = 0x0040
	wmGetTextLengthWin      = 0x000E
	emSetSelWin             = 0x00B1
	emScrollCaretWin        = 0x00B7
	emReplaceSelWin         = 0x00C2
	smtoBlockAbortIfHungWin = 0x0003
	procQueryLimitedInfoWin = 0x1000
)

func isNativeDesktopHost(h Host) bool {
	_, ok := h.(*winHost)
	return ok
}

func isSkydiveOverlayHWND(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	globalWinHUD.mu.Lock()
	hudHwnd := globalWinHUD.hwnd
	globalWinHUD.mu.Unlock()
	return hudHwnd != 0 && hwnd == hudHwnd
}

func winClassNameLower(hwnd uintptr) string {
	if hwnd == 0 {
		return ""
	}
	var buf [128]uint16
	n, _, _ := pGetClassNameWWin.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 || int(n) >= len(buf) {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(syscall.UTF16ToString(buf[:n])))
}

func winTitleText(hwnd uintptr) string {
	if hwnd == 0 {
		return ""
	}
	var buf [256]uint16
	n, _, _ := pGetWindowTextWWin.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 || int(n) >= len(buf) {
		return ""
	}
	return strings.TrimSpace(syscall.UTF16ToString(buf[:n]))
}

func winProcessBaseLower(hwnd uintptr) string {
	if hwnd == 0 {
		return ""
	}
	var pid uint32
	_, _, _ = pGetWinThreadPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 {
		return ""
	}
	h, _, _ := pOpenProcessWin.Call(procQueryLimitedInfoWin, 0, uintptr(pid))
	if h == 0 {
		return ""
	}
	defer pCloseHandleWin.Call(h)
	var buf [260]uint16
	sz := uint32(len(buf))
	r, _, _ := pQueryFullProcessImageNameWWin.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&sz)))
	if r == 0 || sz == 0 || int(sz) > len(buf) {
		return ""
	}
	return strings.ToLower(filepath.Base(string(utf16.Decode(buf[:sz]))))
}

func isDirectUTF16EditClass(clsLow string) bool {
	if clsLow == "" || strings.Contains(clsLow, "scintilla") {
		return false
	}
	return clsLow == "edit" || clsLow == "richeditd2dpt" || strings.HasPrefix(clsLow, "richedit") || strings.Contains(clsLow, "richedit")
}

var findEditChildMu sync.Mutex

// findBestEditableChildHWND locates the largest visible, enabled Win32/WinUI3 edit or RichEdit surface inside root
// (such as RichEditD2DPT inside Windows 11 Notepad). When utf16DirectOnly is true, Scintilla is excluded.
func findBestEditableChildHWND(root uintptr, utf16DirectOnly bool) uintptr {
	if root == 0 {
		return 0
	}
	findEditChildMu.Lock()
	defer findEditChildMu.Unlock()

	var best uintptr
	bestArea := int32(0)
	cb := syscall.NewCallback(func(child uintptr, _ uintptr) uintptr {
		vis, _, _ := pIsWindowVisible.Call(child)
		if vis == 0 {
			return 1
		}
		en, _, _ := pIsWindowEnabledWin.Call(child)
		if en == 0 {
			return 1
		}
		cls := winClassNameLower(child)
		if utf16DirectOnly {
			if !isDirectUTF16EditClass(cls) {
				return 1
			}
		} else if !isDirectUTF16EditClass(cls) && !strings.Contains(cls, "scintilla") {
			return 1
		}
		var rc wRect
		if ok, _, _ := pGetWindowRect.Call(child, uintptr(unsafe.Pointer(&rc))); ok == 0 {
			return 1
		}
		w := rc.Right - rc.Left
		h := rc.Bottom - rc.Top
		if w < 24 || h < 16 {
			return 1
		}
		area := w * h
		// Prefer RichEditD2DPT / RichEdit over small search boxes
		if strings.Contains(cls, "richedit") {
			area += 1000000
		}
		if area > bestArea {
			bestArea = area
			best = child
		}
		return 1
	})
	_, _, _ = pEnumChildWindowsWin.Call(root, cb, 0)
	return best
}

func focusEditableChildOfWindow(root uintptr) uintptr {
	editChild := findBestEditableChildHWND(root, false)
	if editChild == 0 {
		return 0
	}
	curTID, _, _ := pGetCurrentThreadId.Call()
	winTID, _, _ := pGetWinThreadPID.Call(root, 0)
	attached := false
	if curTID != 0 && winTID != 0 && curTID != winTID {
		r, _, _ := pAttachThreadInputWin.Call(curTID, winTID, 1)
		attached = r != 0
	}
	_, _, _ = pSetFocusWin.Call(editChild)
	if attached {
		_, _, _ = pAttachThreadInputWin.Call(curTID, winTID, 0)
	}
	return editChild
}

func unlockWinForeground() {
	_, _, _ = pAllowSetForegroundWin.Call(0xFFFFFFFF)
	// Sending an unassigned virtual key (0xE8) tagged with skydiveWinMagic satisfies Win11's
	// input-process check for SetForegroundWindow without producing any character, menu, or hook side effects.
	_ = sendKeyInput(0xE8, 0, 0)
	_ = sendKeyInput(0xE8, 0, keyfKeyUp)
}

var (
	inputDeskActOnce sync.Once
	inputDeskActCh   chan func()
)

func runOnInputDesktop(fn func()) {
	inputDeskActOnce.Do(func() {
		inputDeskActCh = make(chan func(), 16)
		go func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			for task := range inputDeskActCh {
				inDesk, _, _ := pOpenInputDesktop.Call(0, 0, 0x10000000)
				if inDesk == 0 {
					inDesk, _, _ = pOpenInputDesktop.Call(0, 0, 0x01FF)
				}
				if inDesk != 0 {
					_, _, _ = pSetThreadDesktop.Call(inDesk)
				}
				task()
				if inDesk != 0 {
					_, _, _ = pCloseDesktop.Call(inDesk)
				}
			}
		}()
	})
	done := make(chan struct{})
	inputDeskActCh <- func() {
		defer close(done)
		fn()
	}
	<-done
}

func getInteractiveForegroundHWND() uintptr {
	if fg, _, _ := pGetForegroundWin.Call(); fg != 0 {
		return fg
	}
	var fg uintptr
	runOnInputDesktop(func() {
		fg, _, _ = pGetForegroundWin.Call()
	})
	return fg
}

func reflexWindowShowState(mode string) bool {
	hwnd := getInteractiveForegroundHWND()
	if hwnd == 0 || isSkydiveOverlayHWND(hwnd) {
		return false
	}
	switch mode {
	case "minimize":
		_, _, _ = pShowWindow.Call(hwnd, swShowMin)
		return true
	case "maximize":
		_, _, _ = pShowWindow.Call(hwnd, swShowMax)
		return true
	}
	return false
}

func strictAppWindowMatch(w ReflexWindow, qNorm string) (int, bool) {
	pNorm := stripPunctAndSpace(strings.TrimSuffix(strings.ToLower(w.Process), ".exe"))
	cLow := strings.ToLower(strings.TrimSpace(w.ClassName))
	tNorm := stripPunctAndSpace(w.Title)
	switch qNorm {
	case "记事本", "记实本", "计事本", "纪事本", "notepad", "notepadexe":
		if pNorm == "notepad" || cLow == "notepad" {
			return 100, true
		}
		return 0, true
	case "计算器", "计蒜器", "calc", "calculator", "calcexe":
		if strings.Contains(pNorm, "calc") || (cLow == "applicationframewindow" && (strings.Contains(tNorm, "计算器") || strings.Contains(tNorm, "calculator"))) {
			return 100, true
		}
		return 0, true
	case "画图", "mspaint", "paint", "mspaintexe":
		if strings.Contains(pNorm, "mspaint") || pNorm == "paint" {
			return 100, true
		}
		return 0, true
	case "资源管理器", "文件资源管理器", "文件夹", "explorer", "explorerexe":
		if cLow == "cabinetwclass" || (pNorm == "explorer" && cLow != "shell_traywnd" && cLow != "progman") {
			return 100, true
		}
		return 0, true
	}
	return 0, false
}

func matchReflexWindow(windows []ReflexWindow, rawQuery string) (ReflexWindow, bool) {
	qNorm := stripPunctAndSpace(rawQuery)
	if qNorm == "" {
		return ReflexWindow{}, false
	}
	aliases := []string{qNorm}
	switch qNorm {
	case "浏览器", "网页", "browser":
		aliases = append(aliases, "msedge", "chrome", "firefox", "brave", "arc")
	case "编辑器", "代码", "vscode", "vs":
		aliases = append(aliases, "visualstudiocode", "code", "cursor", "windsurf")
	case "终端", "命令行", "控制台", "terminal":
		aliases = append(aliases, "windowsterminal", "powershell", "pwsh", "cmd")
	case "微信", "wechat":
		aliases = append(aliases, "wechat", "weixin", "微信")
	}

	var best ReflexWindow
	bestScore := 0
	for _, w := range windows {
		if w.HWND == 0 || isSkydiveOverlayHWND(uintptr(w.HWND)) {
			continue
		}
		if sc, handled := strictAppWindowMatch(w, qNorm); handled {
			if sc > bestScore {
				bestScore = sc
				best = w
			}
			continue
		}
		tNorm := stripPunctAndSpace(w.Title)
		pNorm := stripPunctAndSpace(strings.TrimSuffix(strings.ToLower(w.Process), ".exe"))
		for _, al := range aliases {
			sc := 0
			switch {
			case pNorm == al || tNorm == al:
				sc = 100
			case strings.Contains(pNorm, al):
				sc = 90
			case strings.Contains(tNorm, al):
				sc = 80
			}
			if sc > bestScore {
				bestScore = sc
				best = w
			}
		}
	}
	if bestScore == 0 || best.HWND == 0 {
		return ReflexWindow{}, false
	}
	return best, true
}

func reflexActivateMatchingWindow(windows []ReflexWindow, rawQuery string) (string, bool) {
	best, ok := matchReflexWindow(windows, rawQuery)
	if !ok {
		return "", false
	}
	forceForegroundHWND(uintptr(best.HWND))
	lbl := strings.TrimSpace(best.Title)
	if lbl == "" {
		lbl = best.Process
	}
	return lbl, true
}

func postCleanWindowClose(hwnd uintptr) bool {
	if hwnd == 0 || isSkydiveOverlayHWND(hwnd) {
		return false
	}
	if root, _, _ := pGetAncestor.Call(hwnd, gaRoot); root != 0 && !isSkydiveOverlayHWND(root) {
		hwnd = root
	}
	const (
		wmClose      = 0x0010
		wmSysCommand = 0x0112
		scClose      = 0xF060
	)
	_, _, _ = pPostMessageW.Call(hwnd, wmSysCommand, scClose, 0)
	_, _, _ = pPostMessageW.Call(hwnd, wmClose, 0, 0)
	return true
}

func reflexCloseForegroundWindow() bool {
	hwnd := getInteractiveForegroundHWND()
	return postCleanWindowClose(hwnd)
}

func reflexCloseMatchingWindow(windows []ReflexWindow, rawQuery string) (string, bool) {
	best, ok := matchReflexWindow(windows, rawQuery)
	if !ok {
		return "", false
	}
	if !postCleanWindowClose(uintptr(best.HWND)) {
		return "", false
	}
	lbl := strings.TrimSpace(best.Title)
	if lbl == "" {
		lbl = best.Process
	}
	return lbl, true
}

func forceForegroundHWND(hwnd uintptr) {
	if hwnd == 0 || isSkydiveOverlayHWND(hwnd) {
		return
	}
	runOnInputDesktop(func() {
		_, _, _ = pAllowSetForegroundWin.Call(0xFFFFFFFF)
		if iconic, _, _ := pIsIconicWin.Call(hwnd); iconic != 0 {
			_, _, _ = pShowWindow.Call(hwnd, swShowRestore)
		} else {
			_, _, _ = pShowWindow.Call(hwnd, swShowNormal)
		}
		curTID, _, _ := pGetCurrentThreadId.Call()
		fg, _, _ := pGetForegroundWin.Call()
		winTID, _, _ := pGetWinThreadPID.Call(hwnd, 0)
		var fgTID uintptr
		if fg != 0 && fg != hwnd {
			fgTID, _, _ = pGetWinThreadPID.Call(fg, 0)
		}
		attFG := false
		if fgTID != 0 && curTID != 0 && fgTID != curTID {
			r, _, _ := pAttachThreadInputWin.Call(curTID, fgTID, 1)
			attFG = r != 0
		}
		attWin := false
		if winTID != 0 && curTID != 0 && winTID != curTID && winTID != fgTID {
			r, _, _ := pAttachThreadInputWin.Call(curTID, winTID, 1)
			attWin = r != 0
		}

		// Hold VK_MENU (0x12) + unassigned 0xE8 (cancels lone-Alt menu-bar activation) across SetForegroundWindow
		// so win32kfull!CanForceForeground grants true foreground ownership from a background daemon.
		_ = sendKeyInput(0x12, 0x38, 0)
		_ = sendKeyInput(0xE8, 0, 0)
		_ = sendKeyInput(0xE8, 0, keyfKeyUp)
		_, _, _ = pBringWindowToTopWin.Call(hwnd)
		_, _, _ = pSetWindowPos.Call(hwnd, hwndTopMostWin, 0, 0, 0, 0, swpNoMoveWin|swpNoSizeWin|swpShowWindowWin)
		_, _, _ = pSetWindowPos.Call(hwnd, hwndNoTopMostWin, 0, 0, 0, 0, swpNoMoveWin|swpNoSizeWin|swpShowWindowWin)
		_, _, _ = pSetForegroundWin.Call(hwnd)
		_, _, _ = pSwitchToThisWindowWin.Call(hwnd, 1)
		_ = sendKeyInput(0x12, 0x38, keyfKeyUp)

		for range 12 {
			if curFG, _, _ := pGetForegroundWin.Call(); curFG == hwnd {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if editChild := findBestEditableChildHWND(hwnd, false); editChild != 0 {
			_, _, _ = pSetFocusWin.Call(editChild)
		}
		if attWin {
			_, _, _ = pAttachThreadInputWin.Call(curTID, winTID, 0)
		}
		if attFG {
			_, _, _ = pAttachThreadInputWin.Call(curTID, fgTID, 0)
		}

		globalWinHUD.mu.Lock()
		hudHwnd := globalWinHUD.hwnd
		globalWinHUD.mu.Unlock()
		if hudHwnd != 0 {
			_, _, _ = pSetWindowPos.Call(hudHwnd, hwndTopMostWin, 0, 0, 0, 0, swpNoMoveWin|swpNoSizeWin|0x0010)
		}
	})
}

type winSnapEntry struct {
	title string
	class string
	proc  string
}

var snapWinMu sync.Mutex

func snapshotInteractiveWindows() map[uintptr]winSnapEntry {
	snapWinMu.Lock()
	defer snapWinMu.Unlock()

	out := make(map[uintptr]winSnapEntry, 48)
	var titleBuf [256]uint16
	var classBuf [128]uint16
	cb := syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		if hwnd == 0 || isSkydiveOverlayHWND(hwnd) {
			return 1
		}
		vis, _, _ := pIsWindowVisible.Call(hwnd)
		if vis == 0 {
			return 1
		}
		var rc wRect
		_, _, _ = pGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
		if rc.Right-rc.Left < 140 || rc.Bottom-rc.Top < 90 {
			return 1
		}
		n1, _, _ := pGetWindowTextWWin.Call(hwnd, uintptr(unsafe.Pointer(&titleBuf[0])), uintptr(len(titleBuf)))
		n2, _, _ := pGetClassNameWWin.Call(hwnd, uintptr(unsafe.Pointer(&classBuf[0])), uintptr(len(classBuf)))
		t := strings.TrimSpace(syscall.UTF16ToString(titleBuf[:n1]))
		c := strings.ToLower(strings.TrimSpace(syscall.UTF16ToString(classBuf[:n2])))
		if c == "progman" || c == "workerw" || c == "shell_traywnd" || strings.HasPrefix(c, "shellhandwriting") {
			return 1
		}
		out[hwnd] = winSnapEntry{
			title: t,
			class: c,
			proc:  winProcessBaseLower(hwnd),
		}
		return 1
	})
	runOnInputDesktop(func() {
		_, _, _ = pEnumWindowsWin.Call(cb, 0)
	})
	if len(out) == 0 {
		_, _, _ = pEnumWindowsWin.Call(cb, 0)
	}
	return out
}

func matchesLaunchedTarget(target string, e winSnapEntry) (matched bool, needsEditChild bool) {
	low := strings.ToLower(strings.TrimSpace(target))
	base := strings.ToLower(filepath.Base(low))
	tLow := strings.ToLower(e.title)
	switch {
	case strings.Contains(base, "notepad") || low == "记事本" || low == "记实本" || low == "计事本":
		return e.class == "notepad" || e.proc == "notepad.exe", true
	case strings.Contains(base, "calc") || low == "计算器":
		return strings.Contains(e.proc, "calc") || (e.class == "applicationframewindow" && (strings.Contains(tLow, "计算器") || strings.Contains(tLow, "calculator"))), false
	case strings.Contains(base, "mspaint") || low == "画图" || low == "paint":
		return strings.Contains(e.proc, "mspaint") || strings.Contains(e.proc, "paint"), false
	case strings.Contains(base, "taskmgr") || low == "任务管理器":
		return strings.Contains(e.proc, "taskmgr"), false
	case strings.Contains(base, "explorer") || low == "资源管理器" || low == "文件资源管理器":
		return e.class == "cabinetwclass", false
	case strings.HasPrefix(low, "ms-settings"):
		return e.class == "applicationframewindow" && (strings.Contains(tLow, "设置") || strings.Contains(tLow, "settings")), false
	case strings.Contains(base, "msedge") || low == "edge":
		return e.proc == "msedge.exe", false
	case strings.Contains(base, "chrome") || low == "谷歌浏览器":
		return e.proc == "chrome.exe", false
	case strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://"):
		return e.class == "chrome_widgetwin_1" || strings.Contains(e.class, "mozilla"), false
	case strings.Contains(base, "powershell") || strings.Contains(base, "pwsh") || strings.Contains(base, "cmd"):
		return e.class == "cascadia_hosting_window_class" || e.class == "consolewindowclass" || strings.Contains(e.proc, "windowsterminal") || e.proc == "powershell.exe" || e.proc == "pwsh.exe" || e.proc == "cmd.exe", false
	case strings.Contains(low, "typora"):
		return e.proc == "typora.exe", false
	}
	return false, false
}

func waitAndRaiseTargetWindow(target string, before map[uintptr]winSnapEntry, maxWait time.Duration) (uintptr, string) {
	hasMatcher := false
	for _, probe := range []winSnapEntry{{class: "notepad", proc: "notepad.exe"}, {class: "applicationframewindow", title: "计算器"}, {class: "cabinetwclass"}, {proc: "chrome.exe"}, {proc: "msedge.exe"}, {proc: "powershell.exe"}, {proc: "typora.exe"}, {proc: "mspaint.exe"}, {proc: "taskmgr.exe"}} {
		if m, _ := matchesLaunchedTarget(target, probe); m {
			hasMatcher = true
			break
		}
	}

	deadline := time.Now().Add(maxWait)
	start := time.Now()
	for time.Now().Before(deadline) {
		time.Sleep(40 * time.Millisecond)
		cur := snapshotInteractiveWindows()
		// 1. Prefer a newly created window matching target
		for h, entry := range cur {
			if _, existed := before[h]; existed {
				continue
			}
			if !hasMatcher {
				forceForegroundHWND(h)
				return h, entry.title
			}
			if ok, needEdit := matchesLaunchedTarget(target, entry); ok {
				if needEdit && findBestEditableChildHWND(h, false) == 0 && time.Now().Before(deadline.Add(-120*time.Millisecond)) {
					continue
				}
				forceForegroundHWND(h)
				return h, entry.title
			}
		}
		// 2. Single-instance Store apps (Win11 Notepad, Calculator, Settings) may reuse an existing window after ~320ms
		if hasMatcher && time.Since(start) >= 320*time.Millisecond {
			for h, entry := range cur {
				if ok, needEdit := matchesLaunchedTarget(target, entry); ok {
					if needEdit && findBestEditableChildHWND(h, false) == 0 && time.Now().Before(deadline.Add(-120*time.Millisecond)) {
						continue
					}
					forceForegroundHWND(h)
					return h, entry.title
				}
			}
		}
	}
	return 0, ""
}

// LaunchDesktopTargetForeground opens target on the interactive Windows desktop, delegates single-instance Store apps
// (Notepad, Calculator, Paint) to explorer.exe on the active Virtual Desktop, and waits synchronously until the target
// window (and its inner RichEditD2DPT editor surface when applicable) is visible and foregrounded.
func LaunchDesktopTargetForeground(target string) bool {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return false
	}
	before := snapshotInteractiveWindows()
	if !shellOpenTargetInternal(trimmed, "", false) {
		return false
	}
	_, _ = waitAndRaiseTargetWindow(trimmed, before, 2200*time.Millisecond)
	return true
}

// FocusOrLaunchWindow activates an already-open window matching query (using strict process/class matching so browser
// tabs mentioning "记事本" never hijack Notepad) or launches it synchronously if not open yet, returning (hwnd, title, ok).
func FocusOrLaunchWindow(query string) (uintptr, string, bool) {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return 0, "", false
	}
	cur := snapshotInteractiveWindows()
	wins := make([]ReflexWindow, 0, len(cur))
	for h, e := range cur {
		wins = append(wins, ReflexWindow{
			HWND:      int64(h),
			Process:   e.proc,
			Title:     e.title,
			ClassName: e.class,
		})
	}
	if best, ok := matchReflexWindow(wins, trimmed); ok && best.HWND != 0 {
		h := uintptr(best.HWND)
		forceForegroundHWND(h)
		return h, cmpStrWin(best.Title, best.Process), true
	}

	launchTarget := trimmed
	low := strings.ToLower(trimmed)
	switch low {
	case "记事本", "记实本", "计事本", "纪事本", "notepad":
		launchTarget = "notepad.exe"
	case "计算器", "计蒜器", "calc", "calculator":
		launchTarget = "calc.exe"
	case "画图", "paint", "mspaint":
		launchTarget = "mspaint.exe"
	case "资源管理器", "文件资源管理器", "explorer":
		launchTarget = "explorer.exe"
	}
	before := cur
	if !shellOpenTargetInternal(launchTarget, "", false) {
		return 0, "", false
	}
	h, title := waitAndRaiseTargetWindow(launchTarget, before, 2400*time.Millisecond)
	if h == 0 {
		return 0, "", false
	}
	return h, cmpStrWin(title, launchTarget), true
}

// DirectWriteWindowEdit writes UTF-8 text directly into a native Win32/WinUI3 edit or RichEdit surface (such as
// RichEditD2DPT in Windows 11 Notepad) via EM_SETSEL + EM_REPLACESEL with Undo enabled, bypassing clipboard races,
// Chinese IME composition interception, and XAML toolbar focus traps. Returns (totalChars, true) on success.
func DirectWriteWindowEdit(hwnd uintptr, text string, clearFirst bool, appendAtEnd bool) (int, bool) {
	targetRoot := hwnd
	if targetRoot == 0 {
		targetRoot = getInteractiveForegroundHWND()
	}
	if targetRoot == 0 || isSkydiveOverlayHWND(targetRoot) {
		return 0, false
	}
	if root, _, _ := pGetAncestor.Call(targetRoot, gaRoot); root != 0 && !isSkydiveOverlayHWND(root) {
		targetRoot = root
	}
	editChild := findBestEditableChildHWND(targetRoot, true)
	if editChild == 0 {
		return 0, false
	}
	if fg := getInteractiveForegroundHWND(); fg != targetRoot {
		forceForegroundHWND(targetRoot)
	} else {
		focusEditableChildOfWindow(targetRoot)
	}

	var msgRes uintptr
	if clearFirst {
		okSel, _, _ := pSendMessageTimeoutWWin.Call(editChild, emSetSelWin, 0, ^uintptr(0), smtoBlockAbortIfHungWin, 150, uintptr(unsafe.Pointer(&msgRes)))
		if okSel == 0 {
			return 0, false
		}
		empty := uint16(0)
		okClr, _, _ := pSendMessageTimeoutWWin.Call(editChild, emReplaceSelWin, 1, uintptr(unsafe.Pointer(&empty)), smtoBlockAbortIfHungWin, 250, uintptr(unsafe.Pointer(&msgRes)))
		if okClr == 0 {
			return 0, false
		}
	} else if appendAtEnd {
		const endPos = uintptr(0x7FFFFFFF)
		_, _, _ = pSendMessageTimeoutWWin.Call(editChild, emSetSelWin, endPos, endPos, smtoBlockAbortIfHungWin, 150, uintptr(unsafe.Pointer(&msgRes)))
	}

	if text != "" {
		norm := strings.ReplaceAll(text, "\r\n", "\n")
		norm = strings.ReplaceAll(norm, "\r", "\n")
		norm = strings.ReplaceAll(norm, "\n", "\r\n")
		u16 := append(utf16.Encode([]rune(norm)), 0)
		okRep, _, _ := pSendMessageTimeoutWWin.Call(editChild, emReplaceSelWin, 1, uintptr(unsafe.Pointer(&u16[0])), smtoBlockAbortIfHungWin, 800, uintptr(unsafe.Pointer(&msgRes)))
		if okRep == 0 {
			return 0, false
		}
		_, _, _ = pSendMessageTimeoutWWin.Call(editChild, emScrollCaretWin, 0, 0, smtoBlockAbortIfHungWin, 80, uintptr(unsafe.Pointer(&msgRes)))
	}

	var totalLen uintptr
	_, _, _ = pSendMessageTimeoutWWin.Call(editChild, wmGetTextLengthWin, 0, 0, smtoBlockAbortIfHungWin, 80, uintptr(unsafe.Pointer(&totalLen)))
	return int(totalLen), true
}

func cmpStrWin(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func shellOpenTarget(target, args string) bool {
	return shellOpenTargetInternal(target, args, true)
}

type winStartupInfoW struct {
	Cb              uint32
	LpReserved      *uint16
	LpDesktop       *uint16
	LpTitle         *uint16
	DwX             uint32
	DwY             uint32
	DwXSize         uint32
	DwYSize         uint32
	DwXCountChars   uint32
	DwYCountChars   uint32
	DwFillAttribute uint32
	DwFlags         uint32
	WShowWindow     uint16
	CbReserved2     uint16
	LpReserved2     *byte
	HStdInput       uintptr
	HStdOutput      uintptr
	HStdError       uintptr
}

type winProcessInfo struct {
	HProcess    uintptr
	HThread     uintptr
	DwProcessId uint32
	DwThreadId  uint32
}

func launchExeOnDefaultDesktop(exePath, args string) bool {
	resolved := exePath
	if !filepath.IsAbs(resolved) {
		if looked, err := exec.LookPath(exePath); err == nil && looked != "" {
			resolved = looked
		} else {
			return false
		}
	}
	cmdLine := `"` + resolved + `"`
	if strings.TrimSpace(args) != "" {
		cmdLine += " " + args
	}
	cmdPtr, err := syscall.UTF16PtrFromString(cmdLine)
	if err != nil {
		return false
	}
	deskPtr, _ := syscall.UTF16PtrFromString(`WinSta0\Default`)
	var si winStartupInfoW
	si.Cb = uint32(unsafe.Sizeof(si))
	si.LpDesktop = deskPtr
	si.DwFlags = 0x00000001 // STARTF_USESHOWWINDOW
	si.WShowWindow = swShowNormal
	var pi winProcessInfo
	r, _, _ := pCreateProcessWWin.Call(
		0,
		uintptr(unsafe.Pointer(cmdPtr)),
		0,
		0,
		0,
		0,
		0,
		0,
		uintptr(unsafe.Pointer(&si)),
		uintptr(unsafe.Pointer(&pi)),
	)
	if r == 0 {
		return false
	}
	if pi.HThread != 0 {
		_, _, _ = pCloseHandleWin.Call(pi.HThread)
	}
	if pi.HProcess != 0 {
		_, _, _ = pCloseHandleWin.Call(pi.HProcess)
	}
	return true
}

func shellOpenTargetInternal(target, args string, asyncRaise bool) bool {
	var before map[uintptr]winSnapEntry
	if asyncRaise {
		before = snapshotInteractiveWindows()
	}

	low := strings.ToLower(strings.TrimSpace(target))
	launched := false
	// Launch .exe targets directly onto WinSta0\Default via CreateProcessW (~120ms, zero explorer.exe COM stall,
	// and immune to inheriting hidden desktops like LocalMCPHidden).
	if !strings.Contains(low, "://") && !strings.HasPrefix(low, "ms-") && !strings.HasPrefix(low, "mailto:") && strings.HasSuffix(low, ".exe") {
		runOnInputDesktop(func() {
			_, _, _ = pAllowSetForegroundWin.Call(0xFFFFFFFF)
		})
		launched = launchExeOnDefaultDesktop(target, args)
	}
	if !launched {
		verb, err := syscall.UTF16PtrFromString("open")
		if err != nil {
			return false
		}
		filePtr, err := syscall.UTF16PtrFromString(target)
		if err != nil {
			return false
		}
		var argPtr *uint16
		if args != "" {
			argPtr, _ = syscall.UTF16PtrFromString(args)
		}
		var ret uintptr
		runOnInputDesktop(func() {
			_, _, _ = pAllowSetForegroundWin.Call(0xFFFFFFFF)
			ret, _, _ = pShellExecuteW.Call(
				0,
				uintptr(unsafe.Pointer(verb)),
				uintptr(unsafe.Pointer(filePtr)),
				uintptr(unsafe.Pointer(argPtr)),
				0,
				swShowNormal,
			)
		})
		if ret <= 32 {
			return false
		}
	}

	if asyncRaise {
		go func() {
			_, _ = waitAndRaiseTargetWindow(target, before, 2500*time.Millisecond)
		}()
	}
	return true
}

func reflexLaunchKnownTarget(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	low := strings.ToLower(trimmed)
	norm := stripPunctAndSpace(trimmed)

	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") {
		if shellOpenTarget(trimmed, "") {
			return trimmed, true
		}
	}
	for _, sfx := range []string{".com", ".cn", ".org", ".net", ".io", ".dev", ".ai"} {
		if !strings.ContainsAny(low, " \t") && strings.Contains(low, sfx) {
			u := "https://" + low
			if shellOpenTarget(u, "") {
				return low, true
			}
		}
	}

	known := []struct {
		keys   []string
		target string
		args   string
		label  string
	}{
		{[]string{"浏览器", "网页浏览器", "默认浏览器", "browser"}, "https://www.bing.com", "", "浏览器"},
		{[]string{"edge", "edge浏览器", "微软浏览器"}, "msedge.exe", "", "Microsoft Edge"},
		{[]string{"chrome", "谷歌浏览器", "chrome浏览器"}, "chrome.exe", "", "Google Chrome"},
		{[]string{"记事本", "记实本", "计事本", "纪事本", "notepad"}, "notepad.exe", "", "记事本"},
		{[]string{"计算器", "计蒜器", "calc", "calculator"}, "calc.exe", "", "计算器"},
		{[]string{"画图", "mspaint", "paint"}, "mspaint.exe", "", "画图"},
		{[]string{"任务管理器", "taskmgr", "taskmanager"}, "taskmgr.exe", "", "任务管理器"},
		{[]string{"资源管理器", "文件资源管理器", "此电脑", "我的电脑", "文件夹", "explorer"}, "explorer.exe", "", "文件资源管理器"},
		{[]string{"系统设置", "windows设置", "电脑设置", "系统偏好"}, "ms-settings:", "", "Windows 设置"},
		{[]string{"声音设置", "麦克风设置", "音频设置"}, "ms-settings:sound", "", "Windows 声音设置"},
		{[]string{"蓝牙设置", "蓝牙"}, "ms-settings:bluetooth", "", "蓝牙设置"},
		{[]string{"网络设置", "wifi设置"}, "ms-settings:network", "", "网络设置"},
		{[]string{"终端", "命令行", "terminal", "powershell"}, "powershell.exe", "", "PowerShell 终端"},
		{[]string{"cmd", "命令提示符"}, "cmd.exe", "", "CMD"},
		{[]string{"控制面板", "controlpanel"}, "control.exe", "", "控制面板"},
		{[]string{"github", "代码仓库"}, "https://github.com", "", "GitHub"},
		{[]string{"百度", "baidu"}, "https://www.baidu.com", "", "百度"},
		{[]string{"谷歌", "google"}, "https://www.google.com", "", "Google"},
		{[]string{"b站", "哔哩哔哩", "bilibili"}, "https://www.bilibili.com", "", "哔哩哔哩"},
		{[]string{"youtube", "油管"}, "https://www.youtube.com", "", "YouTube"},
	}

	for _, item := range known {
		for _, k := range item.keys {
			if norm == stripPunctAndSpace(k) {
				if item.target == "chrome.exe" {
					if _, err := exec.LookPath("chrome.exe"); err != nil && !shellOpenTarget(item.target, item.args) {
						if shellOpenTarget("msedge.exe", "") {
							return "Microsoft Edge", true
						}
					}
				}
				if shellOpenTarget(item.target, item.args) {
					return item.label, true
				}
			}
		}
	}
	return "", false
}
