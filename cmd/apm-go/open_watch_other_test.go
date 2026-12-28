//go:build !windows && !linux

package main

import "errors"

const watchesOpens = false

type openWatch struct{}

func watchOpens(string) (*openWatch, error) {
	return nil, errors.New("this system does not tell when a file is opened")
}

func (*openWatch) opened() bool { return false }

func (*openWatch) release() {}
