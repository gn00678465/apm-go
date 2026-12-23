//go:build !windows && !linux

package ux

import "testing"

const ptySupported = false

func runInPTY(t *testing.T, _ []string, _ ...string) (string, uint32) {
	t.Helper()
	return "", 0
}
