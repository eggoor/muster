//go:build windows

package agent

import (
	"os/exec"
	"strconv"
)

func configureCmd(cmd *exec.Cmd) {
}

// killTree force-kills the process tree with taskkill, falling back to
// Process.Kill.
func killTree(cmd *exec.Cmd, done <-chan struct{}) {
	if cmd.Process == nil {
		return
	}
	select {
	case <-done:
		return
	default:
	}
	pid := strconv.Itoa(cmd.Process.Pid)
	if err := exec.Command("taskkill", "/T", "/F", "/PID", pid).Run(); err != nil {
		_ = cmd.Process.Kill()
	}
}

// killLeftovers does nothing on Windows: the main process has already been
// waited for, so its PID may belong to an unrelated process by now, and
// taskkill /T would follow that one. The leftover processes keep running
// with their output pipes closed.
func killLeftovers(cmd *exec.Cmd) {}
