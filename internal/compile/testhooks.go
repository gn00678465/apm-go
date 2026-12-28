package compile

import "os"

func SetChmodForTest(replacement func(*os.File, os.FileMode) error) (restore func()) {
	old := chmod
	chmod = replacement
	return func() { chmod = old }
}
