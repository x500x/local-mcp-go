//go:build windows

package core

import (
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ProcTree manages a Windows Job Object (with taskkill /T fallback) so killing/canceling
// a child command terminates its entire descendant process tree and releases inherited pipes.
type ProcTree struct {
	mu  sync.Mutex
	pid int
	job windows.Handle
}

// PrepareProcTree configures cmd before Start so it can be cleanly tracked and terminated as a tree.
func PrepareProcTree(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
}

// AttachProcTree binds a started cmd to a KILL_ON_JOB_CLOSE Windows Job Object.
func AttachProcTree(cmd *exec.Cmd) *ProcTree {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	pt := &ProcTree{pid: cmd.Process.Pid}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return pt
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
		},
	}
	_, err = windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	)
	if err != nil {
		_ = windows.CloseHandle(job)
		return pt
	}
	hProc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		_ = windows.CloseHandle(job)
		return pt
	}
	defer windows.CloseHandle(hProc)
	if err := windows.AssignProcessToJobObject(job, hProc); err != nil {
		_ = windows.CloseHandle(job)
		return pt
	}
	pt.job = job
	return pt
}

// Close releases OS handles without forcibly terminating if already exited,
// or terminates remaining descendants when the job handle closes.
func (pt *ProcTree) Close() {
	if pt == nil {
		return
	}
	pt.mu.Lock()
	job := pt.job
	pt.job = 0
	pt.pid = 0
	pt.mu.Unlock()
	if job != 0 {
		_ = windows.CloseHandle(job)
	}
}

// Kill forcibly terminates the entire child process tree.
func (pt *ProcTree) Kill() {
	if pt == nil {
		return
	}
	pt.mu.Lock()
	job := pt.job
	pid := pt.pid
	pt.job = 0
	pt.pid = 0
	pt.mu.Unlock()

	if job != 0 {
		_ = windows.TerminateJobObject(job, 1)
		_ = windows.CloseHandle(job)
		return
	}
	if pid > 0 {
		_ = HideWindow(exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))).Run()
	}
}
