package deploy

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"github.com/apm-go/apm/internal/archive"
)

func CheckWritable(root, rel string) error {
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if slices.Contains(MCPConfigPaths(), rel) && archive.CheckWithin(root, abs) != nil {
		return nil
	}
	replaced := slices.Contains(slices.Concat(MCPConfigPaths(), HookFilePaths()), rel)
	info, err := os.Stat(abs)
	switch {
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		err = probeParent(filepath.Dir(abs))
	case err != nil:
	case replaced && !info.IsDir():
		if err = probeReplace(abs); err == nil {
			err = probeCreate(filepath.Dir(abs), false)
		}
	default:
		var f *os.File
		if f, err = os.OpenFile(abs, os.O_WRONLY, 0); err == nil {
			err = f.Close()
		}
	}
	if err != nil {
		return &WriteError{rel, err}
	}
	return nil
}

func probeParent(dir string) error {
	for missing := false; ; missing = true {
		info, err := os.Stat(dir)
		if err == nil {
			if !info.IsDir() {
				return &fs.PathError{Op: "mkdir", Path: dir, Err: syscall.ENOTDIR}
			}
			return probeCreate(dir, missing)
		}
		if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) || filepath.Dir(dir) == dir {
			return err
		}
		dir = filepath.Dir(dir)
	}
}
