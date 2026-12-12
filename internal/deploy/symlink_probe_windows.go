package deploy

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

func canSymlink() bool {
	dir, err := os.MkdirTemp("", "apm-go-symlink-probe-")
	if err != nil {
		return true
	}
	defer os.RemoveAll(dir)
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, nil, 0o644); err != nil {
		return true
	}
	err = os.Symlink(target, filepath.Join(dir, "link"))
	return !errors.Is(err, syscall.ERROR_PRIVILEGE_NOT_HELD)
}
