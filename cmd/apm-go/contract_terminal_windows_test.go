package main

import (
	"fmt"
	"os"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func runInTerminal(c termCommand) ([]byte, int, error) {
	inRead, inWrite, err := os.Pipe()
	if err != nil {
		return nil, 0, err
	}
	defer inWrite.Close()
	outRead, outWrite, err := os.Pipe()
	if err != nil {
		inRead.Close()
		return nil, 0, err
	}
	defer outRead.Close()
	var console windows.Handle
	err = windows.CreatePseudoConsole(windows.Coord{X: termCols, Y: termRows}, windows.Handle(inRead.Fd()), windows.Handle(outWrite.Fd()), 0, &console)
	inRead.Close()
	outWrite.Close()
	if err != nil {
		return nil, 0, fmt.Errorf("CreatePseudoConsole: %w", err)
	}
	closed := false
	closeConsole := func() {
		if !closed {
			closed = true
			windows.ClosePseudoConsole(console)
		}
	}
	defer closeConsole()

	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return nil, 0, err
	}
	defer attrs.Delete()
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, *(*unsafe.Pointer)(unsafe.Pointer(&console)), unsafe.Sizeof(console)); err != nil {
		return nil, 0, err
	}
	startup := &windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	startup.Cb = uint32(unsafe.Sizeof(*startup))
	startup.Flags = windows.STARTF_USESTDHANDLES

	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{c.exe}, c.args...)))
	if err != nil {
		return nil, 0, err
	}
	dir, err := windows.UTF16PtrFromString(c.dir)
	if err != nil {
		return nil, 0, err
	}
	var block []uint16
	for _, kv := range c.env {
		u, err := windows.UTF16FromString(kv)
		if err != nil {
			return nil, 0, err
		}
		block = append(block, u...)
	}
	block = append(block, 0)

	var proc windows.ProcessInformation
	flags := uint32(windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_UNICODE_ENVIRONMENT)
	if err := windows.CreateProcess(nil, line, nil, nil, false, flags, &block[0], dir, &startup.StartupInfo, &proc); err != nil {
		return nil, 0, fmt.Errorf("CreateProcess: %w", err)
	}
	defer windows.CloseHandle(proc.Process)
	windows.CloseHandle(proc.Thread)

	start := time.Now()
	var out termOutput
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		buf := make([]byte, 8192)
		for {
			n, err := outRead.Read(buf)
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
		out.drive(start, c.script, done, func(s string) { inWrite.WriteString(s) })
	}()

	event, err := windows.WaitForSingleObject(proc.Process, uint32(termTimeout/time.Millisecond))
	timedOut := event == uint32(windows.WAIT_TIMEOUT)
	if timedOut {
		windows.TerminateProcess(proc.Process, 1)
		windows.WaitForSingleObject(proc.Process, windows.INFINITE)
	}
	close(done)
	<-driven
	if err != nil {
		return out.bytes(), 0, err
	}
	var code uint32
	if err := windows.GetExitCodeProcess(proc.Process, &code); err != nil {
		return out.bytes(), 0, err
	}
	closeConsole()
	<-drained
	if timedOut {
		return out.bytes(), 0, out.noExit(start)
	}
	return out.bytes(), int(code), nil
}
