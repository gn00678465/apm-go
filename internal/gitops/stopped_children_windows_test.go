package gitops

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

const findsOrphans = true

func ignoreStop() {}

func inNewGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
}

func isRunning(pid int) bool {
	process, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return false
	}
	defer func() { _ = windows.CloseHandle(process) }()
	ended, _ := windows.WaitForSingleObject(process, 0)
	return ended != windows.WAIT_OBJECT_0
}
