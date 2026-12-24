package main

import (
	"os"

	"github.com/apm-go/apm/internal/compile"
	"github.com/apm-go/apm/internal/ux"
)

func warnStaleAgentsMD() bool {
	m, _, err := loadCompileManifest(".")
	if err != nil {
		return false
	}
	if _, err := compileTargets("", m.Target, "."); err != nil || !compile.AgentsMDOutOfDate(".", m) {
		return false
	}
	ux.Warn(os.Stdout, "AGENTS.md is out of date; run 'apm-go compile' to update it")
	return true
}
