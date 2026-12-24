//go:build windows

package projector

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

func createJunction(target, link string) (err error) {
	if !filepath.IsAbs(target) || len(filepath.VolumeName(target)) != 2 {
		return fmt.Errorf("junction %s: target %s is not an absolute path on a drive", link, target)
	}
	target = filepath.Clean(target)
	buf := mountPointBuffer(`\??\`+target, target)
	if err := os.Mkdir(link, 0o755); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			os.Remove(link)
		}
	}()
	h, err := openReparsePoint(link, windows.GENERIC_WRITE)
	if err != nil {
		return fmt.Errorf("junction %s: %w", link, err)
	}
	defer windows.CloseHandle(h)
	var n uint32
	if err := windows.DeviceIoControl(h, windows.FSCTL_SET_REPARSE_POINT, &buf[0], uint32(len(buf)), nil, 0, &n, nil); err != nil {
		return fmt.Errorf("junction %s: set reparse point: %w", link, err)
	}
	return nil
}

func mountPointBuffer(substitute, print string) []byte {
	sub := utf16.Encode([]rune(substitute))
	prt := utf16.Encode([]rune(print))
	names := make([]uint16, 0, len(sub)+len(prt)+2)
	names = append(append(append(append(names, sub...), 0), prt...), 0)
	dataLen := 8 + 2*len(names)
	buf := make([]byte, 8+dataLen)
	le := binary.LittleEndian
	le.PutUint32(buf[0:], windows.IO_REPARSE_TAG_MOUNT_POINT)
	le.PutUint16(buf[4:], uint16(dataLen))
	le.PutUint16(buf[8:], 0)
	le.PutUint16(buf[10:], uint16(2*len(sub)))
	le.PutUint16(buf[12:], uint16(2*(len(sub)+1)))
	le.PutUint16(buf[14:], uint16(2*len(prt)))
	for i, c := range names {
		le.PutUint16(buf[16+2*i:], c)
	}
	return buf
}

func openReparsePoint(path string, access uint32) (windows.Handle, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	return windows.CreateFile(p, access,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
}

func RecreateLink(from, link, target string) error {
	mode, err := linkMode(from)
	if err != nil {
		return err
	}
	if mode == ModeJunction {
		return createJunction(target, link)
	}
	return os.Symlink(target, link)
}

func linkMode(path string) (Mode, error) {
	h, err := openReparsePoint(path, 0)
	if err != nil {
		return "", fmt.Errorf("open %s: %w", path, err)
	}
	defer windows.CloseHandle(h)
	buf := make([]byte, windows.MAXIMUM_REPARSE_DATA_BUFFER_SIZE)
	var n uint32
	if err := windows.DeviceIoControl(h, windows.FSCTL_GET_REPARSE_POINT, nil, 0, &buf[0], uint32(len(buf)), &n, nil); err != nil {
		return "", fmt.Errorf("read reparse point %s: %w", path, err)
	}
	if n < 4 {
		return "", fmt.Errorf("read reparse point %s: short buffer", path)
	}
	switch tag := binary.LittleEndian.Uint32(buf); tag {
	case windows.IO_REPARSE_TAG_SYMLINK:
		return ModeSymlink, nil
	case windows.IO_REPARSE_TAG_MOUNT_POINT:
		return ModeJunction, nil
	default:
		return "", fmt.Errorf("%s is a reparse point with tag %#x, neither a symlink nor a junction", path, tag)
	}
}

func probeSymlink() bool {
	dir, err := os.MkdirTemp("", "apm-symlink-probe-")
	if err != nil {
		return false
	}
	defer os.RemoveAll(dir)
	return os.Symlink(dir, filepath.Join(dir, "l")) == nil
}

func renameReplaces(TargetState, Mode) bool { return false }
