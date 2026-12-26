//go:build windows

package globalskill

import (
	"fmt"
	"os"
	"os/exec"
	"testing"

	"golang.org/x/sys/windows"
)

func holdUnreadable(path string) (func() error, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, fmt.Errorf("open %s with no sharing: %w", path, err)
	}
	return func() error { return windows.CloseHandle(h) }, nil
}

func denyRead(path string) (func() error, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	icacls := func(args ...string) error {
		if out, err := exec.Command("icacls", append([]string{path}, args...)...).CombinedOutput(); err != nil {
			return fmt.Errorf("icacls %s %v: %w: %s", path, args, err, out)
		}
		return nil
	}
	who := "*" + user.User.Sid.String()
	release := func() error { return icacls("/remove:d", who) }
	if err := icacls("/deny", who+":(RD)"); err != nil {
		return nil, err
	}
	if f, err := os.Open(path); err == nil {
		_, err = f.Read(make([]byte, 1))
		f.Close()
		if err == nil {
			return nil, fmt.Errorf("%s stays readable: %v", path, release())
		}
	}
	return release, nil
}

func unreadableKinds() map[string]func(path string) (func() error, error) {
	return map[string]func(path string) (func() error, error){"open elsewhere": holdUnreadable, "denied": denyRead}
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
