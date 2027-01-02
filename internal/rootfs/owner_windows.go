package rootfs

import (
	"os"

	"golang.org/x/sys/windows"
)

func fileOwner(f *os.File) (*windows.SID, error) {
	sd, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return nil, err
	}
	sid, _, err := sd.Owner()
	return sid, err
}

func preserveOwner(tmp, old *os.File) error {
	want, err := fileOwner(old)
	if err != nil {
		return err
	}
	have, err := fileOwner(tmp)
	if err != nil || have.Equals(want) {
		return err
	}
	return windows.SetSecurityInfo(windows.Handle(tmp.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, want, nil, nil, nil)
}
