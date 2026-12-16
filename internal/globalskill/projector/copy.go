package projector

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
)

func stageCopy(source, dst string) (Digest, error) {
	want, err := HashTree(source)
	if err != nil {
		return "", fmt.Errorf("hash %s: %w", source, err)
	}
	entries, err := ListTree(source)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", source, err)
	}
	if err := os.Mkdir(dst, 0o755); err != nil {
		return "", err
	}
	if err := CopyTree(entries, dst); err != nil {
		return "", fmt.Errorf("copy %s: %w", source, err)
	}
	got, err := HashTree(dst)
	if err != nil {
		return "", fmt.Errorf("hash the copy %s: %w", dst, err)
	}
	if got != want {
		return "", fmt.Errorf("the copy of %s has digest %s, not the source's %s; the source changed while it was copied", source, got, want)
	}
	return want, nil
}

func (d Driver) discard(path string) error {
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case info.Mode()&fs.ModeSymlink != 0:
		return d.remove(path)
	case info.IsDir():
		return d.removeAll(path)
	default:
		return d.remove(path)
	}
}
