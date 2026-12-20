//go:build !windows

package agent

import (
	"os/exec"
	"syscall"
	"time"
)

// terminateGrace is how long to wait after SIGTERM before sending SIGKILL.
const terminateGrace = 5 * time.Second

func configureCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killTree sends SIGTERM to the process group, waits up to terminateGrace
// for the process to exit, then sends SIGKILL to the whole process group.
func killTree(cmd *exec.Cmd, done <-chan struct{}) {
	if cmd.Process == nil {
		return
	}
	select {
	case <-done:
		return
	default:
	}
	pgid := cmd.Process.Pid
	_ = syscall.Kill(-pgid, syscall.SIGTERM)
	timer := time.NewTimer(terminateGrace)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
	// Kill any remaining processes in the group as well.
	_ = syscall.Kill(-pgid, syscall.SIGKILL)
}

// killLeftovers kills what remains of the process group after the group
// leader has exited.
func killLeftovers(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}
