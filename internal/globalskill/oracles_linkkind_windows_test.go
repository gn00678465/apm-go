//go:build windows

package globalskill

import (
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"

	"golang.org/x/sys/windows"
)

func observedLinkKind(path string) string {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "unreadable"
	}
	h, err := windows.CreateFile(p, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "unreadable"
	}
	defer windows.CloseHandle(h)
	buf := make([]byte, windows.MAXIMUM_REPARSE_DATA_BUFFER_SIZE)
	var n uint32
	if err := windows.DeviceIoControl(h, windows.FSCTL_GET_REPARSE_POINT, nil, 0, &buf[0], uint32(len(buf)), &n, nil); err != nil || n < 4 {
		return "unreadable"
	}
	switch binary.LittleEndian.Uint32(buf) {
	case windows.IO_REPARSE_TAG_SYMLINK:
		return "symlink"
	case windows.IO_REPARSE_TAG_MOUNT_POINT:
		return "junction"
	}
	return "other reparse point"
}

func makeDirLink(target, link string, junction bool) error {
	if !junction {
		return os.Symlink(target, link)
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		return fmt.Errorf("mklink /J %s %s: %v: %s", link, target, err, out)
	}
	return nil
}
