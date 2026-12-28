package main

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"sort"

	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/security"
	"github.com/apm-go/apm/internal/ux"
)

// collectDeployedFilePaths returns the deduplicated, sorted set of every
// deployed file path recorded in lock, across BOTH dependency entries and
// the project's own local self-entry -- `audit --content` must scan
// deps + local, not just one (Phase 7 checklist A2).
func collectDeployedFilePaths(lock *lockfile.Lockfile) []string {
	seen := make(map[string]bool)
	var paths []string
	add := func(list []string) {
		for _, p := range list {
			if p == "" || seen[p] {
				continue
			}
			seen[p] = true
			paths = append(paths, p)
		}
	}
	for i := range lock.Dependencies {
		add(lock.Dependencies[i].DeployedFiles)
	}
	add(lock.LocalDeployedFiles)
	add(slices.Collect(maps.Keys(lock.HookConfigs)))
	sort.Strings(paths)
	return paths
}

// runAuditContentScan implements `apm-go audit --content`: a hidden-Unicode
// scan over every deployed file recorded in apm.lock.yaml, mirroring the
// content-scan pillar of Python's bare `apm audit` (content_scanner.py). It
// reuses internal/security's shared scanner (the same one `pack` already
// runs warn-only over bundle sources, internal/pack/bundle/producer.go)
// rather than re-implementing the suspicious-range table.
//
// Exit codes (checklist A4): 0 clean (or info-only), 1 critical findings
// present, 2 warning-only (no critical).
func runAuditContentScan(out, errOut io.Writer, lock *lockfile.Lockfile) error {
	// The lock lists a deployed skill's directory next to its files (the
	// Oracle's layout); only files are scanned and counted.
	var paths []string
	for _, p := range collectDeployedFilePaths(lock) {
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			continue
		}
		paths = append(paths, p)
	}

	var all []security.ScanFinding
	for _, p := range paths {
		all = append(all, security.ScanFile(p)...)
	}

	if err := gitops.Stopped(); err != nil {
		return err
	}
	if len(all) == 0 {
		ux.Success(out, "audit --content: %d file(s) scanned, no hidden characters", len(paths))
		return nil
	}

	hasCritical, counts := security.Classify(all)
	for _, f := range all {
		msg := fmt.Sprintf("%s: %s %s at %s:%d:%d (%s)",
			f.Severity, f.Category, f.Codepoint, f.File, f.Line, f.Column, f.Description)
		switch f.Severity {
		case security.SeverityCritical:
			ux.Error(errOut, "%s", msg)
		case security.SeverityWarning:
			ux.Warn(errOut, "%s", msg)
		default:
			ux.Info(errOut, "%s", msg)
		}
	}

	if hasCritical {
		return withExitCode(1, fmt.Errorf("audit --content failed: %d critical finding(s), %d warning(s) across %d file(s)",
			counts[security.SeverityCritical], counts[security.SeverityWarning], len(paths)))
	}
	if counts[security.SeverityWarning] > 0 {
		ux.Warn(errOut, "audit --content: %d warning(s) across %d file(s), no critical findings",
			counts[security.SeverityWarning], len(paths))
		return withSilentExitCode(2, errors.New("audit --content: warnings only"))
	}

	// Only info-level findings (e.g. a leading BOM) -- not actionable.
	ux.Info(out, "audit --content: %d file(s) scanned, %d info-level finding(s) (no action needed)",
		len(paths), counts[security.SeverityInfo])
	return nil
}
