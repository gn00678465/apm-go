package main

import (
	"os"
	"os/exec"
	"testing"

	"golang.org/x/sys/windows"
)

func holdUnreadable(t *testing.T, path string) (release func()) {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	held := true
	release = func() {
		if held {
			held = false
			windows.CloseHandle(h)
		}
	}
	t.Cleanup(release)
	return release
}

func holdUndeletable(t *testing.T, path string) (release func()) {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return func() { windows.CloseHandle(h) }
}

func linkDirectory(t *testing.T, target, link string) {
	t.Helper()
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v\n%s", err, out)
	}
}

func holdUncreatable(t *testing.T, dir string) (release func()) {
	t.Helper()
	icacls := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("icacls", append([]string{dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("icacls %v: %v\n%s", args, err, out)
		}
	}
	icacls("/deny", "*S-1-1-0:(WD,AD)")
	held := true
	release = func() {
		if held {
			held = false
			icacls("/remove:d", "*S-1-1-0")
		}
	}
	t.Cleanup(release)
	return release
}

func holdUnwritable(t *testing.T, path string, _ bool) (release func()) {
	t.Helper()
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	release = func() { _ = os.Chmod(path, 0o644) }
	t.Cleanup(release)
	return release
}
