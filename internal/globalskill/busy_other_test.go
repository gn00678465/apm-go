//go:build !windows

package globalskill

import (
	"errors"
	"fmt"
	"os"
	"testing"
)

func holdUnreadable(path string) (func() error, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0); err != nil {
		return nil, err
	}
	if f, err := os.Open(path); err == nil {
		f.Close()
		os.Chmod(path, info.Mode().Perm())
		return nil, fmt.Errorf("%s stays readable with mode 0; run the tests as a user that file modes bind", path)
	}
	return func() error { return os.Chmod(path, info.Mode().Perm()) }, nil
}

func unreadableKinds() map[string]func(path string) (func() error, error) {
	return map[string]func(path string) (func() error, error){"mode 0": holdUnreadable}
}

func blockStateSave(t *testing.T, e svcEnv) func() {
	t.Helper()
	root := e.svc.Paths.Root()
	if err := os.Chmod(root, 0o555); err != nil {
		t.Fatal(err)
	}
	if f, err := os.CreateTemp(root, "probe"); err == nil {
		f.Close()
		os.Remove(f.Name())
		os.Chmod(root, 0o755)
		t.Skip("a directory of mode 0555 stays writable to this user")
	}
	return func() { os.Chmod(root, 0o755) }
}

func failStateCommits(t *testing.T, e *svcEnv) func() {
	t.Helper()
	e.svc.commitFault = func() error { return errors.New("state.json cannot be written") }
	return func() { e.svc.commitFault = nil }
}
