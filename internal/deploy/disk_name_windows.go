package deploy

import (
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func diskName(dir, part string) string {
	if part == "." || part == ".." || strings.ContainsAny(part, `*?<>"`) {
		return part
	}
	name, err := win32Path(filepath.Join(dir, part))
	if err != nil {
		return part
	}
	found, ok := openedName(name)
	if !ok {
		found, ok = entryName(name)
	}
	if ok && strings.EqualFold(found, part) {
		return found
	}
	return part
}

func openedName(name *uint16) (string, bool) {
	h, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return "", false
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
	if err != nil || int(n) >= len(buf) {
		return "", false
	}
	final := windows.UTF16ToString(buf[:n])
	return final[strings.LastIndexByte(final, '\\')+1:], true
}

func entryName(name *uint16) (string, bool) {
	var data windows.Win32finddata
	h, err := windows.FindFirstFile(name, &data)
	if err != nil {
		return "", false
	}
	windows.FindClose(h)
	return windows.UTF16ToString(data.FileName[:]), true
}

func win32Path(p string) (*uint16, error) {
	u, err := windows.UTF16FromString(p)
	if err != nil {
		return nil, err
	}
	if len(u) > windows.MAX_PATH {
		return windows.UTF16PtrFromString(extendedPath(p))
	}
	return &u[0], nil
}

func extendedPath(p string) string {
	switch {
	case strings.HasPrefix(p, `\\?\`), strings.HasPrefix(p, `\\.\`):
		return p
	case strings.HasPrefix(p, `\\`):
		return `\\?\UNC\` + p[2:]
	case len(p) >= 3 && p[1] == ':' && p[2] == '\\':
		return `\\?\` + p
	}
	return p
}
