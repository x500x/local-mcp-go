//go:build windows

package skydive

import (
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var (
	wShell32               = syscall.NewLazyDLL("shell32.dll")
	pShellExecuteW         = wShell32.NewProc("ShellExecuteW")
	pGetForegroundWin      = wUser32.NewProc("GetForegroundWindow")
	pSetForegroundWin      = wUser32.NewProc("SetForegroundWindow")
	pIsIconicWin           = wUser32.NewProc("IsIconic")
	pBringWindowToTopWin   = wUser32.NewProc("BringWindowToTop")
	pAllowSetForegroundWin = wUser32.NewProc("AllowSetForegroundWindow")
	pAttachThreadInputWin  = wUser32.NewProc("AttachThreadInput")
	pGetWinThreadPID       = wUser32.NewProc("GetWindowThreadProcessId")
	pEnumWindowsWin        = wUser32.NewProc("EnumWindows")
	pGetWindowTextWWin     = wUser32.NewProc("GetWindowTextW")
	pGetClassNameWWin      = wUser32.NewProc("GetClassNameW")
	pSwitchToThisWindowWin = wUser32.NewProc("SwitchToThisWindow")
)

const (
	swShowNormal     = 1
	swShowMin        = 6
	swShowMax        = 3
	swShowRestore    = 9
	hwndTopMostWin   = ^uintptr(0) // -1
	hwndNoTopMostWin = ^uintptr(1) // -2
	swpNoSizeWin     = 0x0001
	swpNoMoveWin     = 0x0002
	swpShowWindowWin = 0x0040
)

func isSkydiveOverlayHWND(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	globalWinHUD.mu.Lock()
	hudHwnd := globalWinHUD.hwnd
	globalWinHUD.mu.Unlock()
	return hudHwnd != 0 && hwnd == hudHwnd
}

func reflexWindowShowState(mode string) bool {
	hwnd, _, _ := pGetForegroundWin.Call()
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
	case "资源管理器", "文件夹", "explorer":
		aliases = append(aliases, "explorer", "文件资源管理器")
	case "记事本", "记实本", "计事本", "纪事本", "notepad":
		aliases = append(aliases, "notepad", "记事本")
	case "计算器", "计蒜器", "calc", "calculator":
		aliases = append(aliases, "calculator", "calc", "计算器")
	case "微信", "wechat":
		aliases = append(aliases, "wechat", "weixin", "微信")
	}

	var best ReflexWindow
	bestScore := 0
	for _, w := range windows {
		if w.HWND == 0 || isSkydiveOverlayHWND(uintptr(w.HWND)) {
			continue
		}
		tNorm := stripPunctAndSpace(w.Title)
		pNorm := stripPunctAndSpace(strings.TrimSuffix(strings.ToLower(w.Process), ".exe"))
		for _, al := range aliases {
			sc := 0
			switch {
			case tNorm == al || pNorm == al:
				sc = 100
			case strings.Contains(tNorm, al):
				sc = 85
			case strings.Contains(pNorm, al):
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
	// WM_SYSCOMMAND(SC_CLOSE) mirrors clicking the window's top-right [X] button (critical for Win11 WinUI3/XAML Notepad),
	// followed by WM_CLOSE for classic Win32 windows that do not handle SC_CLOSE directly.
	_, _, _ = pPostMessageW.Call(hwnd, wmSysCommand, scClose, 0)
	_, _, _ = pPostMessageW.Call(hwnd, wmClose, 0, 0)
	return true
}

func reflexCloseForegroundWindow() bool {
	hwnd, _, _ := pGetForegroundWin.Call()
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
	if iconic, _, _ := pIsIconicWin.Call(hwnd); iconic != 0 {
		_, _, _ = pShowWindow.Call(hwnd, swShowRestore)
	} else {
		_, _, _ = pShowWindow.Call(hwnd, swShowNormal)
	}
	curTID, _, _ := pGetCurrentThreadId.Call()
	fg, _, _ := pGetForegroundWin.Call()
	var fgTID uintptr
	if fg != 0 && fg != hwnd {
		fgTID, _, _ = pGetWinThreadPID.Call(fg, 0)
	}
	attached := false
	if fgTID != 0 && curTID != 0 && fgTID != curTID {
		r, _, _ := pAttachThreadInputWin.Call(curTID, fgTID, 1)
		attached = r != 0
	}
	_, _, _ = pBringWindowToTopWin.Call(hwnd)
	// Bypass Windows 11 ForegroundLockTimeout from background daemon: TOPMOST -> NOTOPMOST raises window onto user's screen!
	_, _, _ = pSetWindowPos.Call(hwnd, hwndTopMostWin, 0, 0, 0, 0, swpNoMoveWin|swpNoSizeWin|swpShowWindowWin)
	_, _, _ = pSetWindowPos.Call(hwnd, hwndNoTopMostWin, 0, 0, 0, 0, swpNoMoveWin|swpNoSizeWin|swpShowWindowWin)
	_, _, _ = pSetForegroundWin.Call(hwnd)
	_, _, _ = pSwitchToThisWindowWin.Call(hwnd, 1)
	if attached {
		_, _, _ = pAttachThreadInputWin.Call(curTID, fgTID, 0)
	}
	// Ensure Skydive floating bar stays topmost above the newly raised app window
	globalWinHUD.mu.Lock()
	hudHwnd := globalWinHUD.hwnd
	globalWinHUD.mu.Unlock()
	if hudHwnd != 0 {
		_, _, _ = pSetWindowPos.Call(hudHwnd, hwndTopMostWin, 0, 0, 0, 0, swpNoMoveWin|swpNoSizeWin|0x0010)
	}
}

func snapshotInteractiveWindows() map[uintptr]string {
	out := make(map[uintptr]string, 48)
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
		t := strings.ToLower(syscall.UTF16ToString(titleBuf[:n1]))
		c := strings.ToLower(syscall.UTF16ToString(classBuf[:n2]))
		if c == "progman" || c == "workerw" || c == "shell_traywnd" || strings.HasPrefix(c, "shellhandwriting") {
			return 1
		}
		out[hwnd] = t + "|" + c
		return 1
	})
	_, _, _ = pEnumWindowsWin.Call(cb, 0)
	return out
}

func targetWindowKeywords(target string) []string {
	low := strings.ToLower(strings.TrimSpace(target))
	switch {
	case strings.Contains(low, "notepad"):
		return []string{"notepad", "记事本"}
	case strings.Contains(low, "calc"):
		return []string{"计算器", "calculator", "applicationframewindow"}
	case strings.Contains(low, "mspaint"):
		return []string{"画图", "paint"}
	case strings.Contains(low, "taskmgr"):
		return []string{"任务管理器", "taskmanager", "taskmgr"}
	case strings.Contains(low, "explorer"):
		return []string{"cabinetwclass", "资源管理器", "explorer"}
	case strings.Contains(low, "ms-settings"):
		return []string{"设置", "settings", "applicationframewindow"}
	case strings.Contains(low, "msedge"):
		return []string{"edge", "chrome_widgetwin_1"}
	case strings.Contains(low, "chrome"):
		return []string{"chrome", "chrome_widgetwin_1"}
	case strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://"):
		return []string{"chrome_widgetwin_1", "mozilla"}
	case strings.Contains(low, "powershell") || strings.Contains(low, "cmd"):
		return []string{"cascadia_hosting_window_class", "consolewindowclass", "powershell", "cmd"}
	}
	return nil
}

// LaunchDesktopTargetForeground opens target (an executable path, app name, folder, or URL) on the interactive
// Windows desktop, delegates single-instance Store apps (Notepad, Calculator, Paint) to explorer.exe on the active
// Virtual Desktop, and waits up to ~480ms to raise the resulting window into the foreground.
func LaunchDesktopTargetForeground(target string) bool {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return false
	}
	before := snapshotInteractiveWindows()
	if !shellOpenTarget(trimmed, "") {
		return false
	}
	kws := targetWindowKeywords(trimmed)
	deadline := time.Now().Add(480 * time.Millisecond)
	for time.Now().Before(deadline) {
		time.Sleep(35 * time.Millisecond)
		cur := snapshotInteractiveWindows()
		for h, meta := range cur {
			if _, existed := before[h]; !existed {
				if len(kws) == 0 {
					forceForegroundHWND(h)
					return true
				}
				for _, kw := range kws {
					if strings.Contains(meta, kw) {
						forceForegroundHWND(h)
						return true
					}
				}
			}
		}
		if time.Now().After(deadline.Add(-260*time.Millisecond)) && len(kws) > 0 {
			for h, meta := range cur {
				for _, kw := range kws {
					if strings.Contains(meta, kw) {
						forceForegroundHWND(h)
						return true
					}
				}
			}
		}
	}
	return true
}

func shellOpenTarget(target, args string) bool {
	runtime.LockOSThread()
	origDesk, _, _ := pGetThreadDesktop.Call(func() uintptr { tid, _, _ := pGetCurrentThreadId.Call(); return tid }())
	inDesk, _, _ := pOpenInputDesktop.Call(0, 0, 0x10000000)
	switched := false
	if inDesk != 0 {
		if r, _, _ := pSetThreadDesktop.Call(inDesk); r != 0 {
			switched = true
		}
	}
	before := snapshotInteractiveWindows()
	_, _, _ = pAllowSetForegroundWin.Call(0xFFFFFFFF)

	launchFile := target
	launchArgs := args
	// On Windows 11, launching via explorer.exe delegates activation to the interactive shell token so single-instance
	// Store apps (Notepad, Calculator, Settings, Paint) always open on the user's current active Virtual Desktop!
	lowT := strings.ToLower(strings.TrimSpace(target))
	if args == "" && (lowT == "notepad.exe" || lowT == "calc.exe" || lowT == "mspaint.exe") {
		if expPath, err := exec.LookPath("explorer.exe"); err == nil {
			if fullApp, err2 := exec.LookPath(target); err2 == nil {
				launchFile = expPath
				launchArgs = fullApp
			}
		}
	}

	verb, err := syscall.UTF16PtrFromString("open")
	if err != nil {
		if switched && origDesk != 0 {
			_, _, _ = pSetThreadDesktop.Call(origDesk)
		}
		if inDesk != 0 {
			_, _, _ = pCloseDesktop.Call(inDesk)
		}
		runtime.UnlockOSThread()
		return false
	}
	filePtr, err := syscall.UTF16PtrFromString(launchFile)
	if err != nil {
		if switched && origDesk != 0 {
			_, _, _ = pSetThreadDesktop.Call(origDesk)
		}
		if inDesk != 0 {
			_, _, _ = pCloseDesktop.Call(inDesk)
		}
		runtime.UnlockOSThread()
		return false
	}
	var argPtr *uint16
	if launchArgs != "" {
		argPtr, _ = syscall.UTF16PtrFromString(launchArgs)
	}
	ret, _, _ := pShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(filePtr)),
		uintptr(unsafe.Pointer(argPtr)),
		0,
		swShowNormal,
	)
	if switched && origDesk != 0 {
		_, _, _ = pSetThreadDesktop.Call(origDesk)
	}
	if inDesk != 0 {
		_, _, _ = pCloseDesktop.Call(inDesk)
	}
	runtime.UnlockOSThread()
	if ret <= 32 {
		return false
	}

	kws := targetWindowKeywords(target)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		dOrig, _, _ := pGetThreadDesktop.Call(func() uintptr { tid, _, _ := pGetCurrentThreadId.Call(); return tid }())
		dIn, _, _ := pOpenInputDesktop.Call(0, 0, 0x10000000)
		dSw := false
		if dIn != 0 {
			if r, _, _ := pSetThreadDesktop.Call(dIn); r != 0 {
				dSw = true
			}
		}
		defer func() {
			if dSw && dOrig != 0 {
				_, _, _ = pSetThreadDesktop.Call(dOrig)
			}
			if dIn != 0 {
				_, _, _ = pCloseDesktop.Call(dIn)
			}
		}()

		deadline := time.Now().Add(950 * time.Millisecond)
		for time.Now().Before(deadline) {
			time.Sleep(45 * time.Millisecond)
			cur := snapshotInteractiveWindows()
			// 1. Prefer brand-new top-level window that wasn't visible before launch
			for h, meta := range cur {
				if _, existed := before[h]; !existed {
					if len(kws) == 0 {
						forceForegroundHWND(h)
						return
					}
					for _, kw := range kws {
						if strings.Contains(meta, kw) {
							forceForegroundHWND(h)
							return
						}
					}
				}
			}
			// 2. After 220ms, if single-instance app reused an existing background window, raise that matching window!
			if time.Now().After(deadline.Add(-730*time.Millisecond)) && len(kws) > 0 {
				for h, meta := range cur {
					for _, kw := range kws {
						if strings.Contains(meta, kw) {
							forceForegroundHWND(h)
							return
						}
					}
				}
			}
		}
	}()
	return true
}

func reflexLaunchKnownTarget(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	low := strings.ToLower(trimmed)
	norm := stripPunctAndSpace(trimmed)

	// Direct URL or domain name (e.g. "github.com", "https://...")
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
		{[]string{"记事本", "notepad"}, "notepad.exe", "", "记事本"},
		{[]string{"计算器", "calc", "calculator"}, "calc.exe", "", "计算器"},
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
