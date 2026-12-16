//go:build !windows

package globalskill

import "testing"

func platformAliases(*testing.T, string, string) map[string]string { return nil }

func unreliableSpellings(string) []string { return nil }
