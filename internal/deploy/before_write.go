package deploy

import "os"

var beforeWrite = func() error { return nil }

func SetBeforeWrite(ask func() error) (restore func()) {
	prev := beforeWrite
	beforeWrite = ask
	return func() { beforeWrite = prev }
}

func BeforeWrite() error {
	ask := beforeWrite
	if activeDeployMode.stop != nil {
		ask = activeDeployMode.stop
	}
	err := ask()
	if err != nil {
		activeDeployMode.stopped = err
	}
	return err
}

func makeDir(dir string) error {
	if info, err := os.Stat(dir); err == nil && info.IsDir() {
		return nil
	}
	if err := BeforeWrite(); err != nil {
		return err
	}
	return os.MkdirAll(dir, 0o755)
}
