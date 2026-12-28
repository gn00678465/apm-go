//go:build windows

package main

import (
	"errors"
	"time"

	"golang.org/x/sys/windows"
)

const requestBatchOplock = 0x00090008

const watchesOpens = true

type openWatch struct {
	file    windows.Handle
	pending *windows.Overlapped
}

func watchOpens(path string) (*openWatch, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	file, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		return nil, err
	}
	broken, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, errors.Join(err, windows.CloseHandle(file))
	}
	w := &openWatch{file: file, pending: &windows.Overlapped{HEvent: broken}}
	err = windows.DeviceIoControl(file, requestBatchOplock, nil, 0, nil, 0, nil, w.pending)
	if !errors.Is(err, windows.ERROR_IO_PENDING) {
		w.release()
		return nil, errors.Join(errors.New("the oplock was not granted"), err)
	}
	return w, nil
}

func (w *openWatch) opened() bool {
	got, err := windows.WaitForSingleObject(w.pending.HEvent, uint32(time.Millisecond.Milliseconds()))
	return err == nil && got == windows.WAIT_OBJECT_0
}

func (w *openWatch) release() {
	_ = windows.CloseHandle(w.file)
	_ = windows.CloseHandle(w.pending.HEvent)
}
