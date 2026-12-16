package main

import (
	"errors"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/manifest"
)

// installTargets is what install and update deploy to.
type installTargets struct {
	targets, diags []string
	// ambiguous names, sorted, the harnesses a project detected when it
	// detected more than one; targets is then empty.
	ambiguous []string
}

func resolveInstallTargets(targetFlag string, manifestTargets []string) installTargets {
	targets, diags, ambiguous := deploy.ResolveInstallTargets(targetFlag, manifestTargets, ".")
	return installTargets{targets: targets, diags: diags, ambiguous: ambiguous}
}

// hasContentToIntegrate reports whether an install of m has a package, an MCP
// server or the project's own content to integrate: the Oracle resolves the
// targets, and refuses several detected harnesses, only then
// (install/phases/targets.py; measured, issue125 proj2-or/m7).
func hasContentToIntegrate(m *manifest.Manifest) bool {
	return len(m.ParsedDeps) > 0 || len(m.ParsedDevDeps) > 0 || len(m.MCPServers) > 0 || len(m.MCPDevServers) > 0 ||
		len(deploy.CollectLocalPrimitives(".")) > 0
}

// errMultipleHarnesses refuses a project in which several harnesses were
// detected and nothing names the targets, with exit 2, as the Oracle's
// AmbiguousHarnessError does (core/target_detection.py:1145-1146). The first
// line is the Oracle's; the rest is apm-go's own, because the Oracle's text
// names `apm targets` and `install --dry-run`, which apm-go does not have
// (owner ruling, issue #125 comment 6282389166, item 1).
func errMultipleHarnesses(ambiguous []string) error {
	var b strings.Builder
	b.WriteString("Multiple harnesses detected: " + strings.Join(ambiguous, ", ") + "\n\n")
	b.WriteString("To fix, do one of the following:\n")
	b.WriteString("  1. Pass --target <name> (e.g. --target " + ambiguous[0] + ")\n")
	b.WriteString("  2. Add a targets: field to apm.yml, e.g.:\n")
	b.WriteString("       targets:\n")
	b.WriteString("         - " + ambiguous[0] + "\n")
	return withExitCode(2, &multipleHarnessError{err: errors.New(b.String())})
}

// multipleHarnessError is errMultipleHarnesses's failure, printed with no
// usage text, as noDeployTargetError is.
type multipleHarnessError struct{ err error }

func (e *multipleHarnessError) Error() string { return e.err.Error() }
func (e *multipleHarnessError) Unwrap() error { return e.err }

// sortedTargets is the targets of the Targets: line, sorted as the Oracle's
// resolve_targets sorts them (core/target_detection.py:1121-1135).
func sortedTargets(targets []string) string {
	return strings.Join(slices.Sorted(slices.Values(targets)), ", ")
}
