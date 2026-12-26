//go:build !windows

package compile

import (
	"os"
	"syscall"
)

func keepOwner(tmp *os.File, old os.FileInfo) {
	want, ok := old.Sys().(*syscall.Stat_t)
	if !ok {
		return
	}
	if err := tmp.Chown(int(want.Uid), int(want.Gid)); err != nil {
		_ = tmp.Chown(-1, int(want.Gid))
	}
}
