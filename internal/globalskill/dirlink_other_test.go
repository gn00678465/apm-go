//go:build !windows

package globalskill

import "testing"

func dirLinkKinds() map[string]func(t *testing.T, target, link string) {
	return map[string]func(t *testing.T, target, link string){"symlink": symlink}
}
