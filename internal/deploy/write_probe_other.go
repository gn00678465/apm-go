//go:build !windows

package deploy

import "golang.org/x/sys/unix"

func probeReplace(string) error { return nil }

func probeCreate(dir string, _ bool) error {
	return unix.Access(dir, unix.W_OK|unix.X_OK)
}
