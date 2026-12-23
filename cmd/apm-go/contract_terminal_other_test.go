//go:build !windows && !linux

package main

import (
	"errors"
	"runtime"
)

func runInTerminal(termCommand) ([]byte, int, error) {
	return nil, 0, errors.New("no terminal runner for " + runtime.GOOS)
}
