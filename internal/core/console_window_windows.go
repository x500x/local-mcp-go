//go:build windows

package core

import (
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

const (
	swShowNormal             = 1
	swShow                   = 5
	swRestore                = 9
	gaRootOwner              = 3
	consoleWindowClassName   = "ConsoleWindowClass"
	pseudoConsoleClassName   = "PseudoConsoleWindow"
	wtHostingWindowClassName = "CASCADIA_HOSTING_WINDOW_CLASS"
	createNewConsole         = 0x00000010
	createUnicodeEnvironment = 0x00000400
	stdInputHandle           = ^uintptr(10 - 1)
	stdOutputHandle          = ^uintptr(11 - 1)
	stdErrorHandle           = ^uintptr(12 - 1)
)

var (
	consoleKernel32           = syscall.NewLazyDLL("kernel32.dll")
	consoleUser32             = syscall.NewLazyDLL("user32.dll")
	procGetConsoleWindow      = consoleKernel32.NewProc("GetConsoleWindow")
	procGetConsoleProcessList = consoleKernel32.NewProc("GetConsoleProcessList")
	procAllocConsole          = consoleKernel32.NewProc("AllocConsole")
	procFreeConsole           = consoleKernel32.NewProc("FreeConsole")
	procGetStdHandle          = consoleKernel32.NewProc("GetStdHandle")
	procSetStdHandle          = consoleKernel32.NewProc("SetStdHandle")
	procShowWindow            = consoleUser32.NewProc("ShowWindow")
	procIsWindowVisible       = consoleUser32.NewProc("IsWindowVisible")
	procIsIconic              = consoleUser32.NewProc("IsIconic")
	procSetForegroundConsole  = consoleUser32.NewProc("SetForegroundWindow")
	procGetAncestor           = consoleUser32.NewProc("GetAncestor")
	procGetClassNameW         = consoleUser32.NewProc("GetClassNameW")
	procEnumWindows           = consoleUser32.NewProc("EnumWindows")

	windowHookMu    sync.RWMutex
	windowHookFn    func(hidden bool)
	consoleWindowMu sync.Mutex
	managedStdFiles []*os.File

	wtTabEnumMu     sync.Mutex
	wtTabEnumOwner  uintptr
	wtTabEnumCount  int
	wtTabEnumCB     = syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		if consoleWindowClass(hwnd) != pseudoConsoleClassName {
			return 1
		}
		owner, _, _ := procGetAncestor.Call(hwnd, gaRootOwner)
		if owner == wtTabEnumOwner {
			wtTabEnumCount++
		}
		return 1
	})
)

// SetWindowVisibilityHook registers the process-level callback invoked when HideWindow changes from /admin.
func SetWindowVisibilityHook(fn func(hidden bool)) {
	windowHookMu.Lock()
	windowHookFn = fn
	windowHookMu.Unlock()
}

// ApplyConsoleWindowHidden invokes the registered console window visibility hook if configured.
func ApplyConsoleWindowHidden(hidden bool) {
	windowHookMu.RLock()
	fn := windowHookFn
	windowHookMu.RUnlock()
	if fn != nil {
		fn(hidden)
	}
}

func consoleWindowClass(hwnd uintptr) string {
	if hwnd == 0 {
		return ""
	}
	var buf [64]uint16
	n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:n])
}

// resolveConsoleDisplayWindow resolves the real visible window for a console HWND.
// For classic conhost.exe (ConsoleWindowClass), it returns (hwnd, true).
// For Windows Terminal / ConPTY (PseudoConsoleWindow), it returns (GA_ROOTOWNER, false)
// when an owner window exists, or (0, false) otherwise.
func resolveConsoleDisplayWindow(hwnd uintptr) (uintptr, bool) {
	if hwnd == 0 {
		return 0, false
	}
	if consoleWindowClass(hwnd) == consoleWindowClassName {
		return hwnd, true
	}
	owner, _, _ := procGetAncestor.Call(hwnd, gaRootOwner)
	if owner != 0 && owner != hwnd {
		return owner, false
	}
	return 0, false
}

func isConsoleHandle(h syscall.Handle) bool {
	if h == 0 || h == syscall.InvalidHandle {
		return false
	}
	var mode uint32
	return syscall.GetConsoleMode(h, &mode) == nil
}

// consoleAttachedProcessCount returns the number of processes attached to the current console.
func consoleAttachedProcessCount() int {
	var pids [16]uint32
	n, _, _ := procGetConsoleProcessList.Call(uintptr(unsafe.Pointer(&pids[0])), uintptr(len(pids)))
	return int(n)
}

// countPseudoConsolesForOwner counts how many Windows Terminal PseudoConsoleWindow tabs
// belong to the given CASCADIA_HOSTING_WINDOW_CLASS owner HWND.
func countPseudoConsolesForOwner(owner uintptr) int {
	if owner == 0 {
		return 0
	}
	wtTabEnumMu.Lock()
	defer wtTabEnumMu.Unlock()
	wtTabEnumOwner = owner
	wtTabEnumCount = 0
	procEnumWindows.Call(wtTabEnumCB, 0)
	wtTabEnumOwner = 0
	return wtTabEnumCount
}

// isDedicatedTerminalWindow reports whether owner is a Windows Terminal window hosting
// exclusively this single process and tab (safe to hide directly via ShowWindow(SW_HIDE)).
func isDedicatedTerminalWindow(hwnd, owner uintptr) bool {
	if hwnd == 0 || owner == 0 || owner == hwnd {
		return false
	}
	if consoleWindowClass(owner) != wtHostingWindowClassName {
		return false
	}
	if consoleAttachedProcessCount() > 1 {
		return false
	}
	return countPseudoConsolesForOwner(owner) <= 1
}

// ShouldDetachConsoleForHide reports whether starting with --hide-window / HIDE_WINDOW=1
// should re-exec silently via CREATE_NO_WINDOW and exit the foreground process.
// On Windows 11 where Windows Terminal (wt.exe) is the default terminal, FreeConsole alone
// often leaves a DefTerm tab open or leaves a parent shell tab frozen; detaching via
// CREATE_NO_WINDOW ensures the WT tab closes or returns to the prompt immediately.
func ShouldDetachConsoleForHide() bool {
	hwnd, _, _ := procGetConsoleWindow.Call()
	if hwnd == 0 {
		return false
	}
	if consoleAttachedProcessCount() > 1 {
		// Launched inside an existing interactive shell (pwsh/cmd in WT or conhost):
		// detach so the user's shell prompt is freed instead of hiding their shell.
		return true
	}
	return consoleWindowClass(hwnd) != consoleWindowClassName
}

// IsConsoleWindowVisible reports whether the current process has a visible Windows console window.
func IsConsoleWindowVisible() bool {
	hwnd, _, _ := procGetConsoleWindow.Call()
	if hwnd == 0 {
		return false
	}
	target, classic := resolveConsoleDisplayWindow(hwnd)
	if target == 0 {
		if classic {
			return false
		}
		vis, _, _ := procIsWindowVisible.Call(hwnd)
		return vis != 0
	}
	vis, _, _ := procIsWindowVisible.Call(target)
	return vis != 0
}

func detachConsoleLocked() {
	prevManaged := managedStdFiles
	managedStdFiles = nil
	var toClose []*os.File
	var rawToClose []syscall.Handle

	origOut, _, _ := procGetStdHandle.Call(stdOutputHandle)
	origErr, _, _ := procGetStdHandle.Call(stdErrorHandle)
	origIn, _, _ := procGetStdHandle.Call(stdInputHandle)

	if devNullOut, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0); err == nil {
		usedOut := false
		if os.Stdout != nil && isConsoleHandle(syscall.Handle(os.Stdout.Fd())) {
			toClose = append(toClose, os.Stdout)
			os.Stdout = devNullOut
			procSetStdHandle.Call(stdOutputHandle, devNullOut.Fd())
			usedOut = true
		} else if isConsoleHandle(syscall.Handle(origOut)) {
			procSetStdHandle.Call(stdOutputHandle, devNullOut.Fd())
			rawToClose = append(rawToClose, syscall.Handle(origOut))
			usedOut = true
		}
		if os.Stderr != nil && isConsoleHandle(syscall.Handle(os.Stderr.Fd())) {
			if len(toClose) == 0 || toClose[len(toClose)-1] != os.Stderr {
				toClose = append(toClose, os.Stderr)
			}
			os.Stderr = devNullOut
			procSetStdHandle.Call(stdErrorHandle, devNullOut.Fd())
			usedOut = true
		} else if isConsoleHandle(syscall.Handle(origErr)) && origErr != origOut {
			procSetStdHandle.Call(stdErrorHandle, devNullOut.Fd())
			rawToClose = append(rawToClose, syscall.Handle(origErr))
			usedOut = true
		}
		if usedOut {
			managedStdFiles = append(managedStdFiles, devNullOut)
		} else {
			_ = devNullOut.Close()
		}
	}
	if devNullIn, err := os.OpenFile(os.DevNull, os.O_RDONLY, 0); err == nil {
		if os.Stdin != nil && isConsoleHandle(syscall.Handle(os.Stdin.Fd())) {
			toClose = append(toClose, os.Stdin)
			os.Stdin = devNullIn
			procSetStdHandle.Call(stdInputHandle, devNullIn.Fd())
			managedStdFiles = append(managedStdFiles, devNullIn)
		} else if isConsoleHandle(syscall.Handle(origIn)) {
			procSetStdHandle.Call(stdInputHandle, devNullIn.Fd())
			rawToClose = append(rawToClose, syscall.Handle(origIn))
			managedStdFiles = append(managedStdFiles, devNullIn)
		} else {
			_ = devNullIn.Close()
		}
	}
	for _, f := range toClose {
		_ = f.Close()
	}
	for _, h := range rawToClose {
		_ = syscall.CloseHandle(h)
	}
	for _, f := range prevManaged {
		if f != os.Stdin && f != os.Stdout && f != os.Stderr {
			_ = f.Close()
		}
	}
	procFreeConsole.Call()
}

// HideConsoleWindowForRuntime hides the console window at runtime (from tray or /admin).
// For classic conhost or a dedicated single-tab Windows Terminal window, it hides in-place
// with ShowWindow(SW_HIDE) and returns (true, false).
// When trapped inside a shared multi-tab Windows Terminal window or parent shell tab where
// ShowWindow would hide unrelated tabs and FreeConsole leaves the tab open, it returns
// (false, true) so the caller can perform a seamless CREATE_NO_WINDOW restart.
func HideConsoleWindowForRuntime() (hidden bool, needsRestart bool) {
	consoleWindowMu.Lock()
	defer consoleWindowMu.Unlock()

	hwnd, _, _ := procGetConsoleWindow.Call()
	if hwnd == 0 {
		return true, false
	}
	procCount := consoleAttachedProcessCount()
	if consoleWindowClass(hwnd) == consoleWindowClassName {
		if procCount > 1 {
			return false, true
		}
		procShowWindow.Call(hwnd, swHide)
		if vis, _, _ := procIsWindowVisible.Call(hwnd); vis == 0 {
			return true, false
		}
		return false, true
	}

	target, _ := resolveConsoleDisplayWindow(hwnd)
	if isDedicatedTerminalWindow(hwnd, target) {
		procShowWindow.Call(target, swHide)
		if vis, _, _ := procIsWindowVisible.Call(target); vis == 0 {
			return true, false
		}
	}
	// Shared multi-tab Windows Terminal window, parent shell tab, or UIPI-protected WT owner:
	// recommend a clean CREATE_NO_WINDOW restart so the WT tab closes/releases cleanly.
	return false, true
}

// SetConsoleWindowVisible shows or hides the current process's Windows console window.
// For classic conhost.exe windows and dedicated single-tab Windows Terminal windows, it uses
// ShowWindow(SW_HIDE/SW_SHOW) to preserve scrollback and avoid leaving orphaned WT tabs.
// For shared multi-tab Windows Terminal / ConPTY consoles, hiding detaches via FreeConsole,
// and showing allocates a fresh console on demand and brings it to the foreground.
// Returns (visible, allocated).
func SetConsoleWindowVisible(visible bool) (bool, bool) {
	consoleWindowMu.Lock()
	defer consoleWindowMu.Unlock()

	hwnd, _, _ := procGetConsoleWindow.Call()
	allocated := false
	if !visible {
		if hwnd == 0 {
			return false, false
		}
		if consoleWindowClass(hwnd) == consoleWindowClassName {
			procShowWindow.Call(hwnd, swHide)
			return false, false
		}
		target, _ := resolveConsoleDisplayWindow(hwnd)
		if isDedicatedTerminalWindow(hwnd, target) {
			procShowWindow.Call(target, swHide)
			if vis, _, _ := procIsWindowVisible.Call(target); vis == 0 {
				return false, false
			}
		}
		detachConsoleLocked()
		return false, false
	}
	if hwnd == 0 {
		ret, _, _ := procAllocConsole.Call()
		if ret == 0 {
			// A process launched with CREATE_NO_WINDOW is attached to a windowless console,
			// so AllocConsole fails with ERROR_ACCESS_DENIED until FreeConsole detaches it.
			procFreeConsole.Call()
			ret, _, _ = procAllocConsole.Call()
		}
		if ret != 0 {
			allocated = true
			prevManaged := managedStdFiles
			managedStdFiles = nil
			if out, err := os.OpenFile("CONOUT$", os.O_RDWR, 0); err == nil {
				os.Stdout = out
				os.Stderr = out
				procSetStdHandle.Call(stdOutputHandle, out.Fd())
				procSetStdHandle.Call(stdErrorHandle, out.Fd())
				managedStdFiles = append(managedStdFiles, out)
			}
			if in, err := os.OpenFile("CONIN$", os.O_RDWR, 0); err == nil {
				os.Stdin = in
				procSetStdHandle.Call(stdInputHandle, in.Fd())
				managedStdFiles = append(managedStdFiles, in)
			}
			for _, f := range prevManaged {
				if f != os.Stdin && f != os.Stdout && f != os.Stderr {
					_ = f.Close()
				}
			}
			hwnd, _, _ = procGetConsoleWindow.Call()
		}
	}
	if hwnd == 0 {
		return false, allocated
	}
	target, classic := resolveConsoleDisplayWindow(hwnd)
	if target == 0 && !classic && allocated {
		// On Windows 11 with Windows Terminal as Default Terminal, AllocConsole attaches
		// its CASCADIA_HOSTING_WINDOW_CLASS owner asynchronously; wait briefly to focus it.
		for i := 0; i < 10 && target == 0; i++ {
			time.Sleep(30 * time.Millisecond)
			hwnd, _, _ = procGetConsoleWindow.Call()
			target, _ = resolveConsoleDisplayWindow(hwnd)
		}
	}
	if target == 0 {
		return true, allocated
	}
	iconic, _, _ := procIsIconic.Call(target)
	if iconic != 0 {
		procShowWindow.Call(target, swRestore)
	} else {
		procShowWindow.Call(target, swShow)
		if vis, _, _ := procIsWindowVisible.Call(target); vis == 0 {
			// When launched with STARTF_USESHOWWINDOW=SW_HIDE, the first ShowWindow call
			// honors the startup flag; a second SW_SHOW actually makes the window visible.
			procShowWindow.Call(target, swShow)
		}
	}
	procSetForegroundConsole.Call(target)
	return true, allocated
}

// StartRestartProcess launches the replacement LocalMCP process on restart / self-update.
// When hideWindow is false, it creates a fresh visible console window with default console stdio
// so the restarted process always displays its window normally instead of disappearing.
func StartRestartProcess(exe string, args []string, workDir string, env []string, hideWindow bool) (int, error) {
	if hideWindow {
		c := HideWindow(exec.Command(exe, args...))
		c.Dir = workDir
		c.Env = env
		if err := c.Start(); err != nil {
			return 0, err
		}
		return c.Process.Pid, nil
	}

	appName, err := syscall.UTF16PtrFromString(exe)
	if err != nil {
		return 0, err
	}
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, syscall.EscapeArg(exe))
	for _, a := range args {
		parts = append(parts, syscall.EscapeArg(a))
	}
	cmdUTF16, err := syscall.UTF16FromString(strings.Join(parts, " "))
	if err != nil {
		return 0, err
	}

	var dirPtr *uint16
	if workDir != "" {
		dirPtr, err = syscall.UTF16PtrFromString(workDir)
		if err != nil {
			return 0, err
		}
	}

	flags := uint32(createNewConsole)
	var envPtr *uint16
	if len(env) > 0 {
		var block []uint16
		for _, kv := range env {
			if kv == "" {
				continue
			}
			block = append(block, utf16.Encode([]rune(kv))...)
			block = append(block, 0)
		}
		if len(block) > 0 {
			block = append(block, 0)
			envPtr = &block[0]
			flags |= createUnicodeEnvironment
		}
	}

	si := &syscall.StartupInfo{
		Cb:         uint32(unsafe.Sizeof(syscall.StartupInfo{})),
		Flags:      startfUseShowWindow,
		ShowWindow: swShowNormal,
	}
	var pi syscall.ProcessInformation
	if err := syscall.CreateProcess(appName, &cmdUTF16[0], nil, nil, false, flags, envPtr, dirPtr, si, &pi); err != nil {
		return 0, err
	}
	_ = syscall.CloseHandle(pi.Thread)
	_ = syscall.CloseHandle(pi.Process)
	return int(pi.ProcessId), nil
}
