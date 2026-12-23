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
	opts := localbundle.Options{Recorded: map[string]string{}, Deployed: map[string]string{}, Force: force}
	for i := range lf.Dependencies {
		maps.Copy(opts.Deployed, lf.Dependencies[i].DeployedHashes)
	}
	for f, hash := range lf.LocalDeployedHashes {
		if lf.LocalBundleFiles[f] {
			opts.Recorded[f] = hash
		} else {
			opts.Deployed[f] = hash
		}
	}
	maps.Copy(opts.Recorded, lf.LocalStagedHashes)
	return opts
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
		listPaths(removed)
	}
	return dropped
}

func dropPaths(files []string, hashes map[string]string, paths []string) []string {
	for _, p := range paths {
		delete(hashes, p)
	}
	return slices.DeleteFunc(slices.Clone(files), func(f string) bool { return slices.Contains(paths, f) })
}

func dropDeployedRecords(lf *lockfile.Lockfile, paths []string) {
	lf.LocalDeployedFiles = dropPaths(lf.LocalDeployedFiles, lf.LocalDeployedHashes, paths)
	for _, p := range paths {
		delete(lf.LocalBundleFiles, p)
	}
}

func recordBundleFiles(lf *lockfile.Lockfile, result *localbundle.IntegrateResult) {
	files := slices.DeleteFunc(slices.Clone(result.Files), deploy.IsMCPConfigPath)
	for i := range lf.Dependencies {
		dep := &lf.Dependencies[i]
		dep.DeployedFiles = withoutOrphanSkillDirs(dropPaths(dep.DeployedFiles, dep.DeployedHashes, files), dep.DeployedHashes)
	}
	dropDeployedRecords(lf, files)
	lf.LocalDeployedFiles = mergedPaths(withoutOrphanSkillDirs(lf.OwnDeployedFiles(), lf.LocalDeployedHashes), slices.Collect(maps.Keys(lf.LocalBundleFiles)))
	for _, f := range files {
		lf.RecordBundleFile(f, result.Hashes[f])
	}
}

func carryBundleFiles(newLock, existingLock *lockfile.Lockfile) {
	if existingLock == nil {
		return
	}
	claimed := claimedPaths(newLock)
	for f := range existingLock.LocalBundleFiles {
		if !claimed[normalizeDeployPath(f)] {
			newLock.RecordBundleFile(f, existingLock.LocalDeployedHashes[f])
		}
	}
}

func missingBundleFiles(lock *lockfile.Lockfile) []string {
	files := slices.Concat(slices.Sorted(maps.Keys(lock.LocalBundleFiles)), lock.LocalStagedFiles)
	return slices.DeleteFunc(files, func(f string) bool {
		_, err := os.Lstat(f)
		return !errors.Is(err, os.ErrNotExist)
	})
}

func warnMissingBundleFiles(run *installRun, lock *lockfile.Lockfile) {
	n := len(missingBundleFiles(lock))
	if n == 0 {
		return
	}
	run.noteDiagnostic()
	ux.Warn(os.Stderr, "%d %s of a local bundle %s not on disk; run 'apm-go install <bundle>' with that bundle to restore %s",
		n, pluralWord(n, "file", "files"), pluralWord(n, "is", "are"), pluralWord(n, "it", "them"))
}

func dropMissingBundleRecords(lf *lockfile.Lockfile, bundlePaths map[string]bool) bool {
	gone := slices.DeleteFunc(missingBundleFiles(lf), func(f string) bool { return bundlePaths[f] })
	dropDeployedRecords(lf, gone)
	lf.LocalStagedFiles = dropPaths(lf.LocalStagedFiles, lf.LocalStagedHashes, gone)
	if n := len(gone); n > 0 {
		ux.Info(os.Stdout, "apm.lock.yaml no longer records %d %s that %s not on disk and not in this bundle", n, pluralWord(n, "file", "files"), pluralWord(n, "is", "are"))
		listPaths(gone)
	}
	return len(gone) > 0
}

func listPaths(paths []string) {
	items := make([]ux.Item, 0, len(paths))
	for _, p := range paths {
		items = append(items, ux.Item{Text: p})
	}
	ux.List(os.Stdout, items)
}

func errMissingBundleFiles(lock *lockfile.Lockfile, violations []lockfile.Violation) error {
	var missing []string
	for _, v := range violations {
		if lock.LocalBundleFiles[v.Path] {
			missing = append(missing, "  - "+v.Path)
		}
	}
	n := len(missing)
	if n == 0 {
		return nil
	}
	reason := fmt.Sprintf("frozen install: apm.lock.yaml records %d %s of a local bundle that %s not on disk, and a frozen install cannot restore %s.",
		n, pluralWord(n, "file", "files"), pluralWord(n, "is", "are"), pluralWord(n, "it", "them"))
	ux.Error(os.Stdout, "%s", reason)
	for _, line := range missing {
		ux.Plain(os.Stdout, "%s", line)
	}
	ux.Info(os.Stdout, "Run 'apm-go install <bundle>' with that bundle, or commit the deployed files together with apm.lock.yaml.")
	return withSilentExitCode(1, errors.New(reason))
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

func recordUnfinishedBundle(result *localbundle.IntegrateResult, lock *lockfile.Lockfile, lockNode *yamllib.Node, cause error) error {
	failed := fmt.Errorf("deploy local bundle: %w", cause)
	if result == nil {
		return failed
	}
	n := len(result.Files) + len(result.Staged)
	if n == 0 {
		return failed
	}
	if err := persistLocalBundleDeployment(result, lock, lockNode); err != nil {
		return errors.Join(failed, err)
	}
	ux.Warn(os.Stderr, "the bundle is installed in part: %d %s recorded in apm.lock.yaml; fix the error below and run the same command again",
		n, pluralWord(n, "file", "files"))
	return failed
}

func skippedSuffix(kept []string) string {
	if len(kept) == 0 {
		return ""
	}
	return fmt.Sprintf(" (%d skipped)", len(kept))
}
