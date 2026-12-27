//go:build !windows

package rootfs

import (
	"fmt"
	"io/fs"
	"path"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func renameKeeps(fs.FileInfo) bool { return false }

func (rw *RootWriter) checkRemovable(dir string) error {
	checked := ""
	return fs.WalkDir(rw.FS(), dir, func(p string, d fs.DirEntry, err error) error {
		parent := path.Dir(p)
		if err != nil || p == dir || parent == checked {
			return err
		}
		checked = parent
		f, err := rw.root.Open(filepath.FromSlash(parent))
		if err != nil {
			return err
		}
		defer f.Close()
		if err := unix.Faccessat(int(f.Fd()), ".", unix.W_OK|unix.X_OK, 0); err != nil {
			return fmt.Errorf("%s cannot be deleted: %w", p[len(dir)+1:], err)
		}
		return nil
	})
}
