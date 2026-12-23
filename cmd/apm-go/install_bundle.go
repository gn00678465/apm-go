package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/localbundle"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/ux"
	"github.com/apm-go/apm/internal/yamlcore"
	yamllib "go.yaml.in/yaml/v4"
)

func resolveBundleTargets(targetFlag string) (targets, diags []string, err error) {
	var declared []string
	if targetFlag == "" {
		if declared, err = declaredTargets(); err != nil {
			return nil, nil, err
		}
	}
	targets, diags = deploy.ResolveTargets(targetFlag, declared, ".")
	return targets, diags, nil
}

func declaredTargets() ([]string, error) {
	data, err := os.ReadFile("apm.yml")
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read apm.yml: %w", err)
	}
	node, err := yamlcore.SafeLoad(data)
	if err != nil {
		return nil, fmt.Errorf("parse apm.yml: %w", err)
	}
	m, _, err := manifest.ParseManifest(node)
	if err != nil {
		return nil, fmt.Errorf("validate apm.yml: %w", err)
	}
	return m.Target, nil
}

func readBundleLock() (*lockfile.Lockfile, *yamllib.Node, error) {
	data, err := os.ReadFile("apm.lock.yaml")
	if errors.Is(err, os.ErrNotExist) {
		return &lockfile.Lockfile{Version: "1"}, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read apm.lock.yaml: %w", err)
	}
	node, err := yamlcore.SafeLoad(data)
	if err != nil {
		return nil, nil, fmt.Errorf("parse apm.lock.yaml: %w", err)
	}
	lf, err := lockfile.ParseLockfile(node)
	if err != nil {
		return nil, nil, fmt.Errorf("validate apm.lock.yaml: %w", err)
	}
	return lf, node, nil
}

func bundleOptions(lf *lockfile.Lockfile, force bool) localbundle.Options {
	recorded := maps.Clone(lf.LocalDeployedHashes)
	if recorded == nil {
		recorded = map[string]string{}
	}
	maps.Copy(recorded, lf.LocalStagedHashes)
	return localbundle.Options{Recorded: recorded, Force: force}
}

func cleanRetiredInstructions(lf *lockfile.Lockfile, targets []string) bool {
	retired := localbundle.RetiredInstructionFiles(targets, lf.LocalDeployedFiles)
	if len(retired) == 0 {
		return false
	}
	removed, _, diags := deploy.RemoveDeployedFiles(".", retired, lf.LocalDeployedHashes)
	for _, d := range diags {
		ux.Warn(os.Stderr, "%s", d)
	}
	dropped := false
	for _, f := range retired {
		if _, err := os.Lstat(f); !errors.Is(err, os.ErrNotExist) {
			continue
		}
		dropDeployedRecords(lf, []string{f})
		dropped = true
	}
	if n := len(removed); n > 0 {
		sort.Strings(removed)
		ux.Info(os.Stdout, "Cleaned %d stale instruction %s of an earlier bundle install", n, pluralWord(n, "file", "files"))
		items := make([]ux.Item, 0, n)
		for _, f := range removed {
			items = append(items, ux.Item{Text: f})
		}
		ux.List(os.Stdout, items)
	}
	return dropped
}

func dropDeployedRecords(lf *lockfile.Lockfile, paths []string) {
	lf.LocalDeployedFiles = slices.DeleteFunc(lf.LocalDeployedFiles, func(r string) bool { return slices.Contains(paths, r) })
	for _, p := range paths {
		delete(lf.LocalDeployedHashes, p)
	}
}

func printStagedHint(result *localbundle.IntegrateResult, targets []string) {
	n := localbundle.CompilableStaged(result.Staged)
	if n == 0 {
		return
	}
	ux.Warn(os.Stderr, "%d %s for %s not in AGENTS.md yet; run 'apm-go compile' to write AGENTS.md",
		n, pluralWord(n, "instruction", "instructions"), strings.Join(localbundle.StagingTargets(targets), ", ")+pluralWord(n, " is", " are"))
}

func mergedPaths(old, added []string) []string {
	merged := slices.Concat(old, added)
	slices.Sort(merged)
	return slices.Compact(merged)
}

func mergedHashes(old, added map[string]string) map[string]string {
	merged := maps.Clone(old)
	if merged == nil {
		merged = map[string]string{}
	}
	maps.Copy(merged, added)
	return merged
}
