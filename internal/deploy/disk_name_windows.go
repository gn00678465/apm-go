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
	name, err := windows.UTF16PtrFromString(extendedPath(filepath.Join(dir, part)))
	if err != nil {
		return part
	}
	h, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return part
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
	if err != nil || int(n) >= len(buf) {
		return part
	}
	final := windows.UTF16ToString(buf[:n])
	if found := final[strings.LastIndexByte(final, '\\')+1:]; strings.EqualFold(found, part) {
		return found
	}
	return part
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
