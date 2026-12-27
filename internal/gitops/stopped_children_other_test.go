//go:build !windows

package gitops

import (
	"os/exec"
	"os/signal"
	"runtime"
	"slices"
	"syscall"
)

const findsOrphans = runtime.GOOS == "linux"

func ignoreStop() { signal.Ignore(syscall.SIGTERM, syscall.SIGINT) }

func inNewGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func isRunning(pid int) bool {
	return slices.ContainsFunc(runningProcesses(), func(p process) bool { return p.pid == pid })
}
