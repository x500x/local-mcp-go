//go:build !windows

package core

import (
	"os/exec"
	"sync"
	"syscall"
)

// ProcTree tracks a Unix process group (PGID) so killing/canceling terminates
// all descendant processes and prevents orphaned grandchildren from holding stdio pipes open.
type ProcTree struct {
	mu   sync.Mutex
	pgid int
}

// PrepareProcTree places cmd into its own Unix process group before Start.
func PrepareProcTree(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

// AttachProcTree records the child's process group ID after Start.
func AttachProcTree(cmd *exec.Cmd) *ProcTree {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return nil
	}
	return &ProcTree{pgid: cmd.Process.Pid}
}

// Close clears tracking state after normal completion.
func (pt *ProcTree) Close() {
	if pt == nil {
		return
	}
	pt.mu.Lock()
	pt.pgid = 0
	pt.mu.Unlock()
}

// Kill sends SIGKILL to the entire negative process group (-pgid).
func (pt *ProcTree) Kill() {
	if pt == nil {
		return
	}
	pt.mu.Lock()
	pgid := pt.pgid
	pt.pgid = 0
	pt.mu.Unlock()
	if pgid > 0 {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
	}
}
