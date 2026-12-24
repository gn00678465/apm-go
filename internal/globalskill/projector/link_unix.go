//go:build !windows

package projector

import (
	"fmt"
	"os"
)

func createJunction(target, link string) error {
	return fmt.Errorf("junction %s: directory junctions exist only on Windows", link)
}

func RecreateLink(_, link, target string) error { return os.Symlink(target, link) }

func linkMode(string) (Mode, error) { return ModeSymlink, nil }

func probeSymlink() bool { return true }

func renameReplaces(existing TargetState, m Mode) bool {
	return m == ModeSymlink && existing != RealDir
}
