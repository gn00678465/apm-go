//go:build !windows

package main

import (
	"os"
	"os/exec"
	"syscall"
)

var interruptions = map[string]func(cmd *exec.Cmd) error{
	"interrupt": func(cmd *exec.Cmd) error { return cmd.Process.Signal(os.Interrupt) },
	"terminate": func(cmd *exec.Cmd) error { return cmd.Process.Signal(syscall.SIGTERM) },
}

func consoleGroup(self *os.Process) *os.Process { return self }

func inOwnGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}
