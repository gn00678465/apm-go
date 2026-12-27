package rootfs

import "io/fs"

func renameKeeps(info fs.FileInfo) bool { return info.Mode()&0o200 == 0 }

func (rw *RootWriter) checkRemovable(string) error { return nil }
