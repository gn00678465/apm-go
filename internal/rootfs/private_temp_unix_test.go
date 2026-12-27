//go:build !windows

package rootfs

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestTempFileOfAReplacedFileIsPrivateUntilItIsWhole(t *testing.T) {
	defer syscall.Umask(syscall.Umask(0o022))
	forced := os.FileMode(0o644)
	for name, tc := range map[string]struct {
		old, writing, final os.FileMode
		forced              *os.FileMode
	}{
		"replaced": {old: 0o664, writing: 0o600, final: 0o664},
		"private":  {old: 0o600, writing: 0o600, final: 0o600},
		"new":      {writing: 0o644, final: 0o644},
		"forced":   {old: 0o600, writing: 0o600, final: 0o644, forced: &forced},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "out")
			if tc.old != 0 {
				if err := os.WriteFile(path, nil, 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(path, tc.old); err != nil {
					t.Fatal(err)
				}
			}
			rw, err := OpenRootWriter(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer rw.Close()
			f, err := rw.CreateAtomic("out", "out")
			if tc.forced != nil {
				f.Close()
				f, err = rw.createAtomic("out", tc.forced)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if _, err := f.Write([]byte("content")); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(filepath.Join(dir, f.tmpRel))
			if err != nil {
				t.Fatal(err)
			}
			if got := info.Mode().Perm(); got != tc.writing {
				t.Errorf("mode while written = %o, want %o", got, tc.writing)
			}
			if err := f.Commit(); err != nil {
				t.Fatal(err)
			}
			if info, err = os.Stat(path); err != nil {
				t.Fatal(err)
			}
			if got := info.Mode().Perm(); got != tc.final {
				t.Errorf("final mode = %o, want %o", got, tc.final)
			}
		})
	}
}
