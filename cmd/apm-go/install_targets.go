package main

import (
	"errors"
	"fmt"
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

func errMultipleHarnesses(ambiguous []string, takesTargetFlag bool) error {
	return withExitCode(2, fmt.Errorf("Multiple harnesses detected: %s\n\n%s", strings.Join(ambiguous, ", "),
		targetFixes(ambiguous[0], takesTargetFlag)))
}

func errNoDeployTarget(takesTargetFlag bool) error {
	var b strings.Builder
	b.WriteString("no deployment target detected\n\nScanned for these harness markers (none found):\n")
	for _, sig := range manifest.HarnessSignals {
		if deploy.Adapters[sig.Target] != nil {
			b.WriteString("  - " + sig.Path + "\n")
		}
	}
	b.WriteString("\n" + targetFixes("claude", takesTargetFlag,
		"Create one of the marker paths above so apm-go can auto-detect a target"))
	return withExitCode(2, errors.New(b.String()))
}

func targetFixes(example string, takesTargetFlag bool, more ...string) string {
	fixes := append([]string{"Add a targets: field to apm.yml, e.g.:\n       targets:\n         - " + example}, more...)
	if takesTargetFlag {
		fixes = append([]string{"Pass --target <name> (e.g. --target " + example + ")"}, fixes...)
	}
	if len(fixes) == 1 {
		return "To fix, do the following:\n  " + fixes[0] + "\n"
	}
	var b strings.Builder
	b.WriteString("To fix, do one of the following:\n")
	for i, fix := range fixes {
		fmt.Fprintf(&b, "  %d. %s\n", i+1, fix)
	}
	return b.String()
}

// sortedTargets is the targets of the Targets: line, sorted as the Oracle's
// resolve_targets sorts them (core/target_detection.py:1121-1135).
func sortedTargets(targets []string) string {
	return strings.Join(slices.Sorted(slices.Values(targets)), ", ")
}
