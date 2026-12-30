//go:build windows

package core

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modOle32             = windows.NewLazySystemDLL("ole32.dll")
	procCoInitializeEx   = modOle32.NewProc("CoInitializeEx")
	procCoUninitialize   = modOle32.NewProc("CoUninitialize")
	procCoCreateInstance = modOle32.NewProc("CoCreateInstance")
	// {00021401-0000-0000-C000-000000000046}
	clsidShellLink = windows.GUID{
		Data1: 0x00021401,
		Data2: 0x0000,
		Data3: 0x0000,
		Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46},
	}
	// {000214F9-0000-0000-C000-000000000046}
	iidIShellLinkW = windows.GUID{
		Data1: 0x000214F9,
		Data2: 0x0000,
		Data3: 0x0000,
		Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46},
	}
	// {0000010b-0000-0000-C000-000000000046}
	iidIPersistFile = windows.GUID{
		Data1: 0x0000010b,
		Data2: 0x0000,
		Data3: 0x0000,
		Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46},
	}
)

const (
	clsctxInprocServer    = 0x1
	coinitApartmentThread = 0x2
	swShowMinNoActive     = 7
)

type shellLinkWVtbl struct {
	QueryInterface      uintptr // 0
	AddRef              uintptr // 1
	Release             uintptr // 2
	GetPath             uintptr // 3
	GetIDList           uintptr // 4
	SetIDList           uintptr // 5
	GetDescription      uintptr // 6
	SetDescription      uintptr // 7
	GetWorkingDirectory uintptr // 8
	SetWorkingDirectory uintptr // 9
	GetArguments        uintptr // 10
	SetArguments        uintptr // 11
	GetHotkey           uintptr // 12
	SetHotkey           uintptr // 13
	GetShowCmd          uintptr // 14
	SetShowCmd          uintptr // 15
	GetIconLocation     uintptr // 16
	SetIconLocation     uintptr // 17
	SetRelativePath     uintptr // 18
	Resolve             uintptr // 19
	SetPath             uintptr // 20
}

type iShellLinkW struct {
	vtbl *shellLinkWVtbl
}

type persistFileVtbl struct {
	QueryInterface uintptr // 0
	AddRef         uintptr // 1
	Release        uintptr // 2
	GetClassID     uintptr // 3
	IsDirty        uintptr // 4
	Load           uintptr // 5
	Save           uintptr // 6
	SaveCompleted  uintptr // 7
	GetCurFile     uintptr // 8
}

type iPersistFile struct {
	vtbl *persistFileVtbl
}

// CreateWindowsShortcutLNK writes a native Windows Shell Link (.lnk) via IShellLinkW COM
// without relying on VBScript (wscript.exe) or external PowerShell processes.
func CreateWindowsShortcutLNK(lnkPath, targetExe, arguments, workDir, description string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThread)
	// S_OK (0) or S_FALSE (1) must balance CoUninitialize; RPC_E_CHANGED_MODE (0x80010106) is fine without uninit.
	if hr == 0 || hr == 1 {
		defer procCoUninitialize.Call()
	}

	var sl *iShellLinkW
	hr, _, _ = procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidShellLink)),
		0,
		clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidIShellLinkW)),
		uintptr(unsafe.Pointer(&sl)),
	)
	if int32(hr) < 0 || sl == nil {
		return fmt.Errorf("CoCreateInstance(CLSID_ShellLink) failed: HRESULT 0x%08x", uint32(hr))
	}
	defer syscall.SyscallN(sl.vtbl.Release, uintptr(unsafe.Pointer(sl)))

	targetPtr, err := syscall.UTF16PtrFromString(targetExe)
	if err != nil {
		return err
	}
	if r, _, _ := syscall.SyscallN(sl.vtbl.SetPath, uintptr(unsafe.Pointer(sl)), uintptr(unsafe.Pointer(targetPtr))); int32(r) < 0 {
		return fmt.Errorf("IShellLinkW::SetPath failed: HRESULT 0x%08x", uint32(r))
	}
	if arguments != "" {
		argPtr, err := syscall.UTF16PtrFromString(arguments)
		if err != nil {
			return err
		}
		if r, _, _ := syscall.SyscallN(sl.vtbl.SetArguments, uintptr(unsafe.Pointer(sl)), uintptr(unsafe.Pointer(argPtr))); int32(r) < 0 {
			return fmt.Errorf("IShellLinkW::SetArguments failed: HRESULT 0x%08x", uint32(r))
		}
	}
	if workDir != "" {
		wdPtr, err := syscall.UTF16PtrFromString(workDir)
		if err != nil {
			return err
		}
		if r, _, _ := syscall.SyscallN(sl.vtbl.SetWorkingDirectory, uintptr(unsafe.Pointer(sl)), uintptr(unsafe.Pointer(wdPtr))); int32(r) < 0 {
			return fmt.Errorf("IShellLinkW::SetWorkingDirectory failed: HRESULT 0x%08x", uint32(r))
		}
	}
	if description != "" {
		descPtr, err := syscall.UTF16PtrFromString(description)
		if err != nil {
			return err
		}
		_, _, _ = syscall.SyscallN(sl.vtbl.SetDescription, uintptr(unsafe.Pointer(sl)), uintptr(unsafe.Pointer(descPtr)))
	}
	_, _, _ = syscall.SyscallN(sl.vtbl.SetShowCmd, uintptr(unsafe.Pointer(sl)), uintptr(swShowMinNoActive))
	_, _, _ = syscall.SyscallN(sl.vtbl.SetIconLocation, uintptr(unsafe.Pointer(sl)), uintptr(unsafe.Pointer(targetPtr)), 0)

	var pf *iPersistFile
	hr, _, _ = syscall.SyscallN(
		sl.vtbl.QueryInterface,
		uintptr(unsafe.Pointer(sl)),
		uintptr(unsafe.Pointer(&iidIPersistFile)),
		uintptr(unsafe.Pointer(&pf)),
	)
	if int32(hr) < 0 || pf == nil {
		return fmt.Errorf("QueryInterface(IPersistFile) failed: HRESULT 0x%08x", uint32(hr))
	}
	defer syscall.SyscallN(pf.vtbl.Release, uintptr(unsafe.Pointer(pf)))

	lnkPtr, err := syscall.UTF16PtrFromString(lnkPath)
	if err != nil {
		return err
	}
	hr, _, _ = syscall.SyscallN(pf.vtbl.Save, uintptr(unsafe.Pointer(pf)), uintptr(unsafe.Pointer(lnkPtr)), 1)
	if int32(hr) < 0 {
		return fmt.Errorf("IPersistFile::Save(%s) failed: HRESULT 0x%08x", lnkPath, uint32(hr))
	}
	return nil
}

// ReadWindowsShortcutLNK inspects an existing .lnk file via IShellLinkW COM (used for diagnostics and tests).
func ReadWindowsShortcutLNK(lnkPath string) (targetExe, arguments, workDir string, err error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThread)
	if hr == 0 || hr == 1 {
		defer procCoUninitialize.Call()
	}

	var sl *iShellLinkW
	hr, _, _ = procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidShellLink)),
		0,
		clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidIShellLinkW)),
		uintptr(unsafe.Pointer(&sl)),
	)
	if int32(hr) < 0 || sl == nil {
		return "", "", "", fmt.Errorf("CoCreateInstance(CLSID_ShellLink) failed: HRESULT 0x%08x", uint32(hr))
	}
	defer syscall.SyscallN(sl.vtbl.Release, uintptr(unsafe.Pointer(sl)))

	var pf *iPersistFile
	hr, _, _ = syscall.SyscallN(
		sl.vtbl.QueryInterface,
		uintptr(unsafe.Pointer(sl)),
		uintptr(unsafe.Pointer(&iidIPersistFile)),
		uintptr(unsafe.Pointer(&pf)),
	)
	if int32(hr) < 0 || pf == nil {
		return "", "", "", fmt.Errorf("QueryInterface(IPersistFile) failed: HRESULT 0x%08x", uint32(hr))
	}
	defer syscall.SyscallN(pf.vtbl.Release, uintptr(unsafe.Pointer(pf)))

	lnkPtr, err := syscall.UTF16PtrFromString(lnkPath)
	if err != nil {
		return "", "", "", err
	}
	if r, _, _ := syscall.SyscallN(pf.vtbl.Load, uintptr(unsafe.Pointer(pf)), uintptr(unsafe.Pointer(lnkPtr)), 0); int32(r) < 0 {
		return "", "", "", fmt.Errorf("IPersistFile::Load failed: HRESULT 0x%08x", uint32(r))
	}

	var buf [1024]uint16
	if r, _, _ := syscall.SyscallN(sl.vtbl.GetPath, uintptr(unsafe.Pointer(sl)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0, 0); int32(r) >= 0 {
		targetExe = syscall.UTF16ToString(buf[:])
	}
	buf = [1024]uint16{}
	if r, _, _ := syscall.SyscallN(sl.vtbl.GetArguments, uintptr(unsafe.Pointer(sl)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))); int32(r) >= 0 {
		arguments = syscall.UTF16ToString(buf[:])
	}
	buf = [1024]uint16{}
	if r, _, _ := syscall.SyscallN(sl.vtbl.GetWorkingDirectory, uintptr(unsafe.Pointer(sl)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))); int32(r) >= 0 {
		workDir = syscall.UTF16ToString(buf[:])
	}
	return targetExe, arguments, workDir, nil
}
