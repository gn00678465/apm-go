package deploy

import (
	"os"
	"path/filepath"
	"strings"
)

func SameFile(root, a, b string) bool {
	if a == b {
		return true
	}
	if !strings.EqualFold(a, b) {
		return false
	}
	infoA, errA := os.Lstat(filepath.Join(root, filepath.FromSlash(a)))
	infoB, errB := os.Lstat(filepath.Join(root, filepath.FromSlash(b)))
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}
