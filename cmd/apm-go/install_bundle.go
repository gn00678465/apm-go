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
	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/localbundle"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/pack/bundle"
	"github.com/apm-go/apm/internal/ux"
	"github.com/apm-go/apm/internal/yamlcore"
	yamllib "go.yaml.in/yaml/v4"
)

func resolveBundleTargets(targetFlag string) (targets, diags []string, m *manifest.Manifest, err error) {
	m, warnings, err := bundleManifest()
	switch {
	case targetFlag == "" && err != nil:
		return nil, nil, nil, err
	case targetFlag == "":
		manifest.PrintWarnings(warnings)
	case err != nil:
		m = &manifest.Manifest{}
	}
	targets, diags = deploy.ResolveTargets(targetFlag, m.Target, ".")
	return targets, diags, m, nil
}

func bundleManifest() (*manifest.Manifest, []manifest.Diagnostic, error) {
	data, err := os.ReadFile("apm.yml")
	if errors.Is(err, os.ErrNotExist) {
		return &manifest.Manifest{}, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read apm.yml: %w", err)
	}
	node, err := yamlcore.SafeLoad(data)
	if err != nil {
		return nil, nil, fmt.Errorf("parse apm.yml: %w", err)
	}
	m, warnings, err := manifest.ParseManifestQuietly(node)
	if err != nil {
		return nil, nil, fmt.Errorf("validate apm.yml: %w", err)
	}
	return m, warnings, nil
}

func readBundleLock() (*lockfile.Lockfile, *yamllib.Node, error) {
	lf, node, err := readUninstallLockfile()
	if lf == nil && err == nil {
		lf = &lockfile.Lockfile{Version: "1"}
	}
	return lf, node, err
}

func bundleOptions(lf *lockfile.Lockfile, m *manifest.Manifest, force bool) localbundle.Options {
	opts := localbundle.Options{
		Recorded: map[string]string{}, Staged: map[string]string{}, Deployed: map[string]string{},
		HookOwners: map[string]string{}, ModuleDirs: declaredModuleDirs(m, lf), Force: force,
	}
	for _, f := range lf.OwnDeployedFiles() {
		opts.HookOwners[f] = "the project"
	}
	for i := range lf.Dependencies {
		for _, f := range lf.Dependencies[i].DeployedFiles {
			opts.HookOwners[f] = lf.Dependencies[i].UniqueKey()
		}
	}
	for config, sources := range lf.HookConfigs {
		for source := range sources {
			if lf.LocalBundleFiles[config] {
				opts.HookOwners[config] = source
			}
		}
	}
	files := lf.OwnDeployedFiles()
	for i := range lf.Dependencies {
		files = slices.Concat(files, lf.Dependencies[i].DeployedFiles)
	}
	for _, f := range files {
		opts.Deployed[f] = ""
	}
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
	for _, f := range lf.LocalStagedFiles {
		if hash, ok := lf.LocalStagedHashes[f]; ok && deploy.IsStagedFile(f) {
			opts.Staged[f] = hash
		}
	}
	return opts
}

func claimEarlierBundleFiles(lf *lockfile.Lockfile, earlier []localbundle.EarlierFile) {
	if len(lf.LocalBundleFiles) > 0 {
		return
	}
	for _, f := range earlier {
		if hash, ok := lf.LocalDeployedHashes[f.Path]; ok && f.Path == f.Place && hash == f.Hash {
			lf.RecordBundleFile(f.Path, hash)
		}
	}
}

func newNames(root string, recorded, names []string) map[string]string {
	byFold := map[string][]string{}
	for _, f := range names {
		byFold[strings.ToLower(f)] = append(byFold[strings.ToLower(f)], f)
	}
	renamed := map[string]string{}
	for _, f := range recorded {
		same := byFold[strings.ToLower(f)]
		if slices.Contains(same, f) {
			continue
		}
		if i := slices.IndexFunc(same, func(name string) bool { return deploy.SameFile(root, f, name) }); i >= 0 {
			renamed[f] = same[i]
		}
	}
	return renamed
}

func renamedPaths(files []string, names map[string]string) []string {
	out := slices.Clone(files)
	for i, f := range out {
		if name, ok := names[f]; ok {
			out[i] = name
		}
	}
	return out
}

func renamedKeys[V any](values map[string]V, names map[string]string) map[string]V {
	out := maps.Clone(values)
	for old, name := range names {
		if v, ok := out[old]; ok {
			delete(out, old)
			out[name] = v
		}
	}
	return out
}

func withLocalNames(lf *lockfile.Lockfile, names map[string]string) *lockfile.Lockfile {
	if len(names) == 0 {
		return lf
	}
	out := *lf
	out.LocalDeployedFiles = renamedPaths(lf.LocalDeployedFiles, names)
	out.LocalDeployedHashes = renamedKeys(lf.LocalDeployedHashes, names)
	out.LocalBundleFiles = renamedKeys(lf.LocalBundleFiles, names)
	out.HookConfigs = renamedKeys(lf.HookConfigs, names)
	return &out
}

func useBundleNames(lf *lockfile.Lockfile, result *localbundle.IntegrateResult) {
	recorded := slices.Concat(lf.LocalDeployedFiles, lf.LocalStagedFiles)
	for i := range lf.Dependencies {
		recorded = append(recorded, lf.Dependencies[i].DeployedFiles...)
	}
	names := newNames(".", recorded, slices.Concat(result.Files, result.Staged))
	if len(names) == 0 {
		return
	}
	*lf = *withLocalNames(lf, names)
	lf.LocalStagedFiles = renamedPaths(lf.LocalStagedFiles, names)
	lf.LocalStagedHashes = renamedKeys(lf.LocalStagedHashes, names)
	lf.PathTargets = renamedKeys(lf.PathTargets, names)
	for i := range lf.Dependencies {
		dep := &lf.Dependencies[i]
		dep.DeployedFiles = renamedPaths(dep.DeployedFiles, names)
		dep.DeployedHashes = renamedKeys(dep.DeployedHashes, names)
	}
}

func bundleFilesUnderNewNames(prevLock, existingLock, newLock *lockfile.Lockfile, root string) (prev, existing *lockfile.Lockfile) {
	if existingLock == nil {
		return prevLock, existingLock
	}
	names := newNames(root, slices.Collect(maps.Keys(existingLock.LocalBundleFiles)), slices.Collect(maps.Keys(claimedPaths(newLock))))
	return withLocalNames(prevLock, names), withLocalNames(existingLock, names)
}

func cleanRetiredFiles(lf *lockfile.Lockfile, kind string, retired []string) bool {
	if len(retired) == 0 {
		return false
	}
	removed, _, diags := deploy.RemoveDeployedFiles(".", retired, lf.LocalDeployedHashes)
	if gitops.Stopped() != nil {
		return false
	}
	for _, d := range diags {
		ux.Warn(os.Stderr, "%s", d)
	}
	dropped := false
	for _, f := range retired {
		if _, err := os.Lstat(f); !deploy.IsAbsent(err) {
			continue
		}
		dropDeployedRecords(lf, []string{f})
		dropped = true
	}
	if n := len(removed); n > 0 {
		sort.Strings(removed)
		ux.Info(os.Stdout, "Cleaned %d stale %s %s of an earlier bundle install", n, kind, pluralWord(n, "file", "files"))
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

func retiredHookFiles(result *localbundle.IntegrateResult, targets []string, lock *lockfile.Lockfile) []string {
	retired, unknown := result.RetiredHookFiles(targets, lock)
	for _, f := range unknown {
		if _, err := os.Lstat(f); deploy.IsAbsent(err) {
			retired = append(retired, f)
			continue
		}
		ux.Warn(os.Stderr, "keeping %q: an earlier bundle install left this hook file, and apm.lock.yaml does not say which bundle it is from; if you no longer use that bundle, delete the file and run this command again", f)
	}
	return retired
}

func retiredInstructionFiles(result *localbundle.IntegrateResult, bundleDir string, meta *bundle.PackMetadata, targets []string, lock *lockfile.Lockfile) []string {
	retired, other := result.RetiredInstructionFiles(bundleDir, meta, targets, lock.LocalDeployedFiles)
	for _, f := range other {
		if _, err := os.Lstat(f); deploy.IsAbsent(err) {
			retired = append(retired, f)
			continue
		}
		ux.Warn(os.Stderr, "keeping %q: an earlier bundle install left this instruction file, and it may belong to another bundle; reinstall that bundle to migrate it to the new path", f)
	}
	return retired
}

func dropDeployedRecords(lf *lockfile.Lockfile, paths []string) {
	lf.LocalDeployedFiles = dropPaths(lf.LocalDeployedFiles, lf.LocalDeployedHashes, paths)
	for _, p := range paths {
		delete(lf.LocalBundleFiles, p)
		if _, shared := deploy.HookConfigTarget(p); !shared && lf.HookConfigs[p] != nil {
			lf.HookConfigs = maps.Clone(lf.HookConfigs)
			delete(lf.HookConfigs, p)
		}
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
	lf.HookConfigs = maps.Clone(lf.HookConfigs)
	for _, f := range result.CopilotHooks {
		if lf.HookConfigs == nil {
			lf.HookConfigs = map[string]map[string]string{}
		}
		lf.HookConfigs[f] = map[string]string{deploy.BundleHookSource + result.Slug: result.Hashes[f]}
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
	newLock.HookConfigs = maps.Clone(newLock.HookConfigs)
	maps.DeleteFunc(newLock.HookConfigs, func(f string, _ map[string]string) bool {
		_, shared := deploy.HookConfigTarget(f)
		return !shared && !newLock.LocalBundleFiles[f]
	})
}

func missingBundleFiles(lock *lockfile.Lockfile) []string {
	files := slices.Concat(slices.Sorted(maps.Keys(lock.LocalBundleFiles)), lock.LocalStagedFiles)
	return slices.DeleteFunc(files, func(f string) bool {
		_, err := os.Lstat(f)
		return !deploy.IsAbsent(err)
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

func skippedSuffix(kept []string) string {
	if len(kept) == 0 {
		return ""
	}
	return fmt.Sprintf(" (%d skipped)", len(kept))
}
