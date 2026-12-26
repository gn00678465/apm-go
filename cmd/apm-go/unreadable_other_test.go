//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func withMode(t *testing.T, path string, mode os.FileMode) (release func()) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root reads and removes a file whatever its mode")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Chmod(mode); err != nil {
		t.Fatal(err)
	}
	release = func() {
		_ = f.Chmod(info.Mode().Perm())
		_ = f.Close()
	}
	t.Cleanup(release)
	return release
}

func holdUnreadable(t *testing.T, path string) (release func()) {
	t.Helper()
	return withMode(t, path, 0)
}

func holdUndeletable(t *testing.T, path string) (release func()) {
	t.Helper()
	return withMode(t, filepath.Dir(path), 0o555)
}

func linkDirectory(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func holdUncreatable(t *testing.T, dir string) (release func()) {
	t.Helper()
	return withMode(t, dir, 0o555)
}

func holdUnwritable(t *testing.T, path string, replaced bool) (release func()) {
	t.Helper()
	if replaced {
		return withMode(t, filepath.Dir(path), 0o555)
	}
	return withMode(t, path, 0o444)
}
