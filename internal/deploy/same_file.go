package deploy

import (
	"os"
	"path/filepath"
	"strings"
)

func SameFile(root, a, b string) bool {
	same, _ := CompareFiles(root, a, b)
	return same
}

func CompareFiles(root, a, b string) (bool, error) {
	if a == b {
		return true, nil
	}
	if !strings.EqualFold(a, b) {
		return false, nil
	}
	infoA, errA := os.Lstat(filepath.Join(root, filepath.FromSlash(a)))
	infoB, errB := os.Lstat(filepath.Join(root, filepath.FromSlash(b)))
	for _, err := range []error{errA, errB} {
		if err != nil && !os.IsNotExist(err) {
			return false, err
		}
	}
	return errA == nil && errB == nil && os.SameFile(infoA, infoB), nil
}
