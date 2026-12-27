package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func runInTerminal(c termCommand) ([]byte, int, error) {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, 0, err
	}
	defer master.Close()
	fd := int(master.Fd())
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		return nil, 0, err
	}
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		return nil, 0, err
	}
	if err := unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, &unix.Winsize{Row: termRows, Col: termCols}); err != nil {
		return nil, 0, err
	}
	slave, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, 0, err
	}
	cmd := exec.Command(c.exe, c.args...)
	cmd.Dir, cmd.Env = c.dir, append(c.env, "TERM=xterm-256color", "COLORTERM=truecolor")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	err = cmd.Start()
	slave.Close()
	if err != nil {
		return nil, 0, err
	}

	start := time.Now()
	var out termOutput
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		buf := make([]byte, 8192)
		for {
			n, err := master.Read(buf)
			out.add(buf[:n])
			if err != nil {
				return
			}
		}
	}()
	done := make(chan struct{})
	driven := make(chan struct{})
	go func() {
		defer close(driven)
		out.drive(start, c.script, done, func(s string) { master.WriteString(s) })
	}()
	var timedOut atomic.Bool
	timer := time.AfterFunc(termTimeout, func() {
		timedOut.Store(true)
		cmd.Process.Kill()
	})
	err = cmd.Wait()
	timer.Stop()
	close(done)
	<-driven
	<-drained
	var exit *exec.ExitError
	switch {
	case timedOut.Load():
		return out.bytes(), 0, out.noExit(start)
	case err != nil && !errors.As(err, &exit):
		return out.bytes(), 0, err
	}
	return out.bytes(), cmd.ProcessState.ExitCode(), nil
}
