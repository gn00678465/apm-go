//go:build !windows

package projector

import (
	"fmt"
	"os"
)

func createSymlink(target, link string) error { return os.Symlink(target, link) }

func createJunction(target, link string) error {
	return fmt.Errorf("junction %s: directory junctions exist only on Windows", link)
}

func linkMode(string) (Mode, error) { return ModeSymlink, nil }

func probeSymlink() bool { return true }
