//go:build !windows

package harness

import (
	"os/exec"
	"syscall"
	"time"
)

func interruptProcess(cmd *exec.Cmd) {
	_ = cmd.Process.Signal(syscall.SIGTERM)
}

// terminate ends the listed processes: SIGTERM, a short grace, then SIGKILL.
// Every signal is preceded by a check that the PID still is the same process.
func terminate(members []procID) {
	signal := func(sig syscall.Signal) (left int) {
		table, err := listProcesses()
		if err != nil {
			return 0
		}
		for _, m := range members {
			if running(table, m) {
				left++
				_ = syscall.Kill(m.PID, sig)
			}
		}
		return left
	}
	if signal(syscall.SIGTERM) == 0 {
		return
	}
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		time.Sleep(100 * time.Millisecond)
		if signal(0) == 0 {
			return
		}
	}
	signal(syscall.SIGKILL)
}
