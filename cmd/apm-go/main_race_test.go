//go:build race

package main

import "flag"

func init() {
	raiseParallel = func() {
		flag.Parse()
		given := false
		flag.Visit(func(f *flag.Flag) { given = given || f.Name == "test.parallel" })
		if !given {
			flag.Set("test.parallel", "16")
		}
	}
}
