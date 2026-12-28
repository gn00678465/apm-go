//go:build linux

package main

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

const watchesOpens = true

type openWatch struct{ file *os.File }

func watchOpens(path string) (*openWatch, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	if _, err := unix.FcntlInt(file.Fd(), unix.F_SETLEASE, unix.F_WRLCK); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return &openWatch{file}, nil
}

func (w *openWatch) opened() bool {
	time.Sleep(time.Millisecond)
	held, err := unix.FcntlInt(w.file.Fd(), unix.F_GETLEASE, 0)
	return err == nil && held != unix.F_WRLCK
}

func (w *openWatch) release() { _ = w.file.Close() }
