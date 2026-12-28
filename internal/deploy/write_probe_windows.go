package deploy

import "golang.org/x/sys/windows"

const (
	fileAddFile         = 0x2
	fileAddSubdirectory = 0x4
)

func probeReplace(path string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	attrs, err := windows.GetFileAttributes(name)
	if err != nil {
		return err
	}
	if attrs&windows.FILE_ATTRIBUTE_READONLY != 0 {
		return windows.ERROR_ACCESS_DENIED
	}
	return probeAccess(path, windows.DELETE)
}

func probeCreate(dir string, subdirectory bool) error {
	if subdirectory {
		return probeAccess(dir, fileAddSubdirectory)
	}
	return probeAccess(dir, fileAddFile)
}

func probeAccess(path string, access uint32) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	h, err := windows.CreateFile(name, access, share, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return err
	}
	return windows.CloseHandle(h)
}
