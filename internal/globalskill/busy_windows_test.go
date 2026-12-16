//go:build windows

package globalskill

import (
	"fmt"
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

func holdUnreadable(path string) (func() error, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return nil, fmt.Errorf("open %s with no sharing: %w", path, err)
	}
	return func() error { return windows.CloseHandle(h) }, nil
}

func blockStateSave(t *testing.T, e svcEnv) func() {
	t.Helper()
	f, err := os.Open(e.svc.Paths.StateFile())
	if err != nil {
		t.Fatal(err)
	}
	return func() { f.Close() }
}

func failStateCommits(t *testing.T, e *svcEnv) func() {
	return blockStateSave(t, *e)
}
