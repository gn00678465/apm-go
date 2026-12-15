//go:build !windows

package globalskill

import "os"

func observedLinkKind(string) string { return "symlink" }

func makeDirLink(target, link string, _ bool) error { return os.Symlink(target, link) }
