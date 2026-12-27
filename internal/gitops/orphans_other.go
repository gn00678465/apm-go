//go:build !windows && !linux

package gitops

func adoptOrphans() error { return nil }
