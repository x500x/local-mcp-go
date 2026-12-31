//go:build windows

package skydive

import (
	"os/exec"
	"strings"
	"syscall"
	"unsafe"
)

var (
	wShell32             = syscall.NewLazyDLL("shell32.dll")
	pShellExecuteW       = wShell32.NewProc("ShellExecuteW")
	pGetForegroundWin    = wUser32.NewProc("GetForegroundWindow")
	pSetForegroundWin    = wUser32.NewProc("SetForegroundWindow")
	pIsIconicWin         = wUser32.NewProc("IsIconic")
	pBringWindowToTopWin = wUser32.NewProc("BringWindowToTop")
)

const (
	swShowNormal  = 1
	swShowMin     = 6
	swShowMax     = 3
	swShowRestore = 9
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

func reflexActivateMatchingWindow(windows []ReflexWindow, rawQuery string) (string, bool) {
	qNorm := stripPunctAndSpace(rawQuery)
	if qNorm == "" {
		return "", false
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
	case "记事本", "notepad":
		aliases = append(aliases, "notepad", "记事本")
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
		return "", false
	}
	hwnd := uintptr(best.HWND)
	if iconic, _, _ := pIsIconicWin.Call(hwnd); iconic != 0 {
		_, _, _ = pShowWindow.Call(hwnd, swShowRestore)
	}
	_, _, _ = pBringWindowToTopWin.Call(hwnd)
	_, _, _ = pSetForegroundWin.Call(hwnd)
	lbl := strings.TrimSpace(best.Title)
	if lbl == "" {
		lbl = best.Process
	}
	return lbl, true
}

func shellOpenTarget(target, args string) bool {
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
	ret, _, _ := pShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(filePtr)),
		uintptr(unsafe.Pointer(argPtr)),
		0,
		swShowNormal,
	)
	return ret > 32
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
