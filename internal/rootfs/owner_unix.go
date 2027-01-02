//go:build !windows

package rootfs

import (
	"os"
	"syscall"
)

func preserveOwner(tmp, old *os.File) error {
	info, err := old.Stat()
	if err != nil {
		return err
	}
	want := info.Sys().(*syscall.Stat_t)
	current, err := tmp.Stat()
	if err != nil {
		return err
	}
	have := current.Sys().(*syscall.Stat_t)
	if have.Uid == want.Uid && have.Gid == want.Gid {
		return nil
	}
	return tmp.Chown(int(want.Uid), int(want.Gid))
}
