//go:build !windows

package projector

func plainVolume(p string) (string, error) { return p, nil }
