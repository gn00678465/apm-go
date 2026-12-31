package main

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	yamllib "go.yaml.in/yaml/v4"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/resolver"
	"github.com/apm-go/apm/internal/ux"
	"github.com/apm-go/apm/internal/yamlcore"
	"github.com/spf13/cobra"
)

// uninstallOptions carries every `apm-go uninstall` flag (un-003: the flag
// set is exactly --dry-run, -v/--verbose, -g/--global, --help).
type uninstallOptions struct {
	DryRun  bool
	Verbose bool
	Global  bool
}

func uninstallCmd() *cobra.Command {
	return newUninstallCmd(defaultGlobalDeps())
}

func newUninstallCmd(gd globalDeps) *cobra.Command {
	var opts uninstallOptions

	cmd := &cobra.Command{
		Use:          "uninstall [packages...]",
		Short:        "Remove APM packages, their integrated files, and apm.yml entries",
		Args:         bridgeArgs(uninstallBridgeFlags(), uninstallBridgeArgs, cobra.MinimumNArgs(1)),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.Global {
				return runUninstallGlobalBridge(gd, args)
			}
			return runUninstall(args, opts)
		},
	}
	cmd.Flags().BoolVar(&opts.DryRun, "dry-run", false, "preview what would be removed without changing anything")
	cmd.Flags().BoolVarP(&opts.Verbose, "verbose", "v", false, "print detailed removal information")
	cmd.Flags().BoolVarP(&opts.Global, "global", "g", false, "uninstall global skills, as apm-go global uninstall does (deprecated: use 'apm-go global ...')")
	bridgeFlagErrors(cmd)
	return cmd
}

// runUninstall is the un-001~un-103 CLI orchestration: it wires together the
// already-implemented, already-unit-tested primitives (resolveUninstallTargets,
// manifest.RemovePackagesFromManifest/RemoveMCPServersFromManifest,
// resolver.ActualOrphans, deploy.SafeRemoveModuleDir/RemoveDeployedFiles/
// RemoveMCPServersFromTargets, lockfile.RemoveKeys) into the actual command.
// Split into prepareUninstallPlan (pure computation, safe to reuse for both
// --dry-run and the real run) and applyUninstallPlan (every actual write).
func runUninstall(args []string, opts uninstallOptions) (runErr error) {
	data, node, m, err := readUninstallManifest(!opts.DryRun)
	if err != nil {
		return err
	}
	lock, lockNode, err := readUninstallLockfile()
	if err != nil {
		return err
	}
	defer func() { runErr = withoutLockedCredentials(runErr, lock) }()

	if !opts.DryRun {
		if err := recoverStopped(m, lock, "uninstall"); err != nil {
			return err
		}
	}

	if err := gitops.Stopped(); err != nil {
		return err
	}
	// The transcript of the Oracle (commands/uninstall/cli.py:285-288,
	// engine.py:676-681), issue #50 ruling R10.
	ux.Progress(os.Stdout, "Uninstalling %d package(s)...", len(args))
	plan := prepareUninstallPlan(args, m, lock, opts.DryRun)
	if err := gitops.Interrupted(); err != nil {
		return err
	}
	if err := plan.resolution.Invalid; err != nil {
		return fmt.Errorf("Error uninstalling packages: %w", err)
	}
	// The Oracle resolves every marketplace argument before it walks the
	// arguments, and prints what resolving says then (commands/uninstall/
	// engine.py:619-628). It resolves them in the order of a Python set
	// (:619), which changes from run to run, so apm-go keeps argument order.
	for _, arg := range plan.resolution.Arguments {
		printUninstallResolveLines(arg)
	}
	for _, arg := range plan.resolution.Arguments {
		printUninstallArgument(plan, arg)
	}
	if n := plan.resolution.unselected(); n > 0 {
		// The Oracle's refusal (cli.py:323-329), before anything is written.
		return fmt.Errorf("Uninstall aborted: %d requested package(s) could not be selected. Resolve the errors above and retry; no changes were made.", n)
	}
	if len(plan.resolution.APMTargets) == 0 && len(plan.resolution.MCPTargets) == 0 {
		// un-013: every argument was some flavor of not-found -- no changes.
		ux.Info(os.Stdout, "No packages found in apm.yml to remove")
		return nil
	}

	if len(plan.removedModuleKeys) > 0 {
		claims := moduleClaims{uninstall: true}
		if err := claims.roots(m); err != nil {
			return err
		}
		if lock != nil {
			if err := claims.locked(withoutReplacedRows(lock)); err != nil {
				return err
			}
		}
	}
	if lock == nil {
		for _, d := range allDirectDeps(m) {
			if id, ok := uninstallIdentity(d); ok && plan.removedIdentities[id] {
				key := plan.removalKeyByIdentity[id]
				if err := warnUntrackedDeployment(*d, m.Target, plan.refresh[plan.declaredDirs[key]] != nil); err != nil {
					return err
				}
			}
		}
	}
	if opts.DryRun {
		printUninstallDryRunPlan(plan, lock)
		return nil
	}

	return applyUninstallPlan(plan, data, node, m, lock, lockNode, opts.Verbose)
}

// uninstallPlan is prepareUninstallPlan's pure-computation result: everything
// runUninstall needs to decide what to do, before anything is written. Safe
// to compute for --dry-run too (design.md's step 8, orphan BFS, is
// deliberately done up front rather than after a --dry-run early return:
// un-080 requires the dry-run preview to include "the orphan BFS result").
type uninstallPlan struct {
	resolution *uninstallResolution
	// apmTargets and mcpTargets hold each selected entry once, in the order
	// the arguments first select it: an entry is removed and counted once
	// however many arguments name it (Oracle commands/uninstall/
	// engine.py:630-731).
	apmTargets []uninstallAPMTarget
	mcpTargets []uninstallMCPTarget
	// moduleKeyByIdentity is the apm_modules key of each matched target.
	moduleKeyByIdentity  map[string]string
	removalKeyByIdentity map[string]string
	removedIdentities    map[string]bool
	removedModuleKeys    map[string]bool
	declaredDirs         map[string]string
	asWhole              map[string]bool
	oldWhole             map[string]bool
	unsureWhole          map[string]bool
	keepDirs             []string
	// refresh holds, by directory below apm_modules, the local declarations
	// that stay and share the directory of a removed package.
	refresh        map[string][]*manifest.DependencyReference
	mcpNames       map[string]bool
	orphans        map[string]bool
	allRemovalKeys map[string]bool
	kept           []keptPackage
}

func prepareUninstallPlan(args []string, m *manifest.Manifest, lock *lockfile.Lockfile, dryRun bool) *uninstallPlan {
	resolution := resolveUninstallTargets(args, m, lock, defaultMarketplaceRegistryResolver, dryRun)

	removedIdentities := make(map[string]bool, len(resolution.APMTargets))
	removedModuleKeys := make(map[string]bool, len(resolution.APMTargets))
	moduleKeyByIdentity := make(map[string]string, len(resolution.APMTargets))
	var apmTargets []uninstallAPMTarget
	for _, t := range resolution.APMTargets {
		if removedIdentities[t.IdentityKey] {
			continue
		}
		apmTargets = append(apmTargets, t)
		removedIdentities[t.IdentityKey] = true
		moduleKeyByIdentity[t.IdentityKey] = uninstallRemovalKey(t.IdentityKey, m, lock)
	}
	var removed []*manifest.DependencyReference
	for _, d := range allDirectDeps(m) {
		if id, ok := uninstallIdentity(d); ok && removedIdentities[id] {
			removed = append(removed, d)
		}
	}
	// An entry of a removed package that a lock before issue #114 records
	// under its `git:` path is removed under its current key, as install
	// would have recorded it; the entries that stay are written back as they
	// are, since uninstall copies no package to its current key.
	if lock != nil {
		useLocalKeysForGitPaths(removed, lock)
	}
	// A removed package whose directory below apm_modules a local
	// declaration that stays shares (two local paths of one name, which only
	// the Oracle's install makes) leaves that declaration's copy there, as
	// the Oracle refreshes the slot (commands/uninstall/engine.py:85-105,
	// 177-261,846-858). The lock entries of two such local packages share
	// the key _local/<name>; each is told apart by its declared path, the
	// Oracle's key for it (models/dependency/identity.py:212-215).
	stays := requestsThatStay(m, removedIdentities, lock)
	var kept []keptPackage
	declaredDirs := map[string]string{}
	asWhole := map[string]bool{}
	refresh := map[string][]*manifest.DependencyReference{}
	removalKeyByIdentity := map[string]string{}
	for _, d := range removed {
		id, _ := uninstallIdentity(d)
		key := moduleKeyByIdentity[id]
		whole := wholePackageRow(lock, d)
		if whole != nil {
			key, asWhole[id] = whole.UniqueKey(), true
		}
		dir := cmp.Or(d.Alias, key)
		switch {
		case whole != nil:
			dir = whole.ModuleDir()
		case d.Source == "marketplace":
			dir = lockModuleDir(lock, key)
		case !d.IsLocal:
			dir = d.ModuleDir()
		}
		if stays.needs(key, d) {
			removalKeyByIdentity[id] = id
			kept = append(kept, stays.keep(key, d, lock))
			continue
		}
		survivors := localSurvivorsAt(dir, m, removedIdentities, lock)
		if len(survivors) > 0 {
			refresh[dir] = survivors
		}
		removalKey := key
		if d.IsLocal && (len(survivors) > 0 || sharesLockKey(lock, key)) {
			removalKey = id
			rekeyLocalEntry(lock, key, d.LocalPath, id, dir)
		}
		removalKeyByIdentity[id] = removalKey
		removedModuleKeys[removalKey] = true
		declaredDirs[removalKey] = dir
	}
	mcpNames := make(map[string]bool, len(resolution.MCPTargets))
	var mcpTargets []uninstallMCPTarget
	for _, t := range resolution.MCPTargets {
		if !mcpNames[t.Name] {
			mcpTargets = append(mcpTargets, t)
			mcpNames[t.Name] = true
		}
	}

	remainingRootKeys := uninstallRemainingRootKeys(m, removedIdentities, lock)
	orphans := resolver.ActualOrphans(lock, removedModuleKeys, remainingRootKeys)

	for _, k := range sortedStringSet(orphans) {
		if _, ok := stays.parent[k]; ok {
			delete(orphans, k)
			if keeps := stays.keep(k, nil, lock); keeps.unsure != "" {
				kept = append(kept, keeps)
			}
		}
	}

	for _, k := range leftWholePackages(removed, m, removedIdentities, stays, lock) {
		if !removedModuleKeys[k] {
			orphans[k] = true
		}
	}

	allRemovalKeys := make(map[string]bool, len(removedModuleKeys)+len(orphans))
	for k := range removedModuleKeys {
		allRemovalKeys[k] = true
	}
	for k := range orphans {
		allRemovalKeys[k] = true
	}

	var keepDirs []string
	if lock != nil {
		for i := range lock.Dependencies {
			d := &lock.Dependencies[i]
			if !allRemovalKeys[d.UniqueKey()] {
				keepDirs = append(keepDirs, moduleDirOf(d.ModuleDir()))
			}
		}
	} else {
		keepDirs = []string{"apm_modules"}
	}
	plan := &uninstallPlan{
		keepDirs:             keepDirs,
		resolution:           resolution,
		apmTargets:           apmTargets,
		mcpTargets:           mcpTargets,
		moduleKeyByIdentity:  moduleKeyByIdentity,
		removalKeyByIdentity: removalKeyByIdentity,
		removedIdentities:    removedIdentities,
		removedModuleKeys:    removedModuleKeys,
		declaredDirs:         declaredDirs,
		asWhole:              asWhole,
		refresh:              refresh,
		mcpNames:             mcpNames,
		orphans:              orphans,
		allRemovalKeys:       allRemovalKeys,
		kept:                 kept,
	}
	plan.markOldWholePackages(lock, removed)
	return plan
}

func (p *uninstallPlan) moduleKey(t uninstallAPMTarget) string {
	if strings.HasPrefix(t.IdentityKey, marketplaceKeyPrefix) || p.asWhole[t.IdentityKey] {
		return t.IdentityKey
	}
	return p.moduleKeyByIdentity[t.IdentityKey]
}

// removalLabel is the name the transcript gives the package removed under
// the lock key key.
func (p *uninstallPlan) removalLabel(key string) string {
	for _, t := range p.apmTargets {
		if p.removalKeyByIdentity[t.IdentityKey] == key {
			return p.moduleKey(t)
		}
	}
	return key
}

// moduleDir is the directory below apm_modules uninstall removes for key.
func (p *uninstallPlan) moduleDir(lock *lockfile.Lockfile, key string) string {
	if dir, ok := p.declaredDirs[key]; ok {
		return dir
	}
	return lockModuleDir(lock, key)
}

func uninstallRemovalKey(identity string, m *manifest.Manifest, lock *lockfile.Lockfile) string {
	if row := lockedRowOfIdentity(lock, identity); row != nil {
		return row.UniqueKey()
	}
	path, isLocal := strings.CutPrefix(identity, "local:")
	if !isLocal {
		for _, d := range allDirectDeps(m) {
			if d.IdentityKey() != identity {
				continue
			}
			if row := wholePackageRow(lock, d); row != nil && !declaresKey(m, row.RepoURL) {
				return row.UniqueKey()
			}
		}
		return identity
	}
	abs := resolveLocalSourceAbs(path)
	key := localModulesKey(abs)
	if lock != nil && lock.FindByKey(key) == nil {
		if legacy := legacyLocalModulesKey(abs); lock.FindByKey(legacy) != nil {
			return legacy
		}
	}
	return key
}

func applyUninstallPlan(plan *uninstallPlan, data []byte, node *yamllib.Node, m *manifest.Manifest, lock *lockfile.Lockfile, lockNode *yamllib.Node, verbose bool) error {
	// un-061: capture the pre-uninstall MCP server name set before anything
	// below mutates it (removeUninstallStandaloneMCP re-slices
	// lock.MCPServers in place further down, so this must be a real copy
	// taken before that call, not just a reference to the same backing
	// array).
	var oldMCP []string
	if lock != nil {
		oldMCP = append([]string(nil), lock.MCPServers...)
	}

	remainingRootKeys := uninstallRemainingRootKeys(m, plan.removedIdentities, lock)
	orphans := plan.orphans

	allRemovalKeys := make(map[string]bool, len(plan.removedModuleKeys)+len(orphans))
	for k := range plan.removedModuleKeys {
		allRemovalKeys[k] = true
	}
	for k := range orphans {
		allRemovalKeys[k] = true
	}
	if err := checkUninstallModuleDirs(plan, lock, plan.removedModuleKeys, orphans); err != nil {
		return err
	}
	if err := checkUninstallDeployPaths(lock, allRemovalKeys); err != nil {
		return err
	}
	manifestBytes, left, err := uninstalledManifest(data, node, plan.removedIdentities, plan.mcpNames)
	if err != nil {
		return err
	}
	refreshes, err := stageLocalRefreshes(plan)
	if err != nil {
		return err
	}
	// The Oracle replaces the shared directories before it writes apm.yml
	// (commands/uninstall/cli.py:436-505), so a refresh that fails leaves
	// apm.yml, the lock and apm_modules as they were. The hand-over below
	// deploys the declaration that stays from its refreshed copy.
	if err := refreshes.activate(); err != nil {
		if verbose {
			ux.Warn(os.Stderr, "%v", err)
		}
		return errors.New("Uninstall incomplete: shared-slot refresh failed. apm.yml and lockfile ownership were retained; some package files may already have been removed. Resolve the filesystem error and retry the same uninstall command, or run 'apm-go install' to restore the declared packages. Run with --verbose for detailed diagnostics.")
	}
	// The lock records the new copy's name, version and type, as install
	// records a local package from its copy.
	for key := range plan.refreshedKeys(lock) {
		if lock == nil {
			break
		}
		if d := lock.FindByKey(key); d != nil && d.Source == "local" {
			d.Name, d.Version, d.PackageType = localPackageIdentity(filepath.Join("apm_modules", filepath.FromSlash(d.ModuleDir())))
		}
	}
	removeRoot := "."
	whole := takeWholeHookFiles(lock, allRemovalKeys, plan.refreshedKeys(lock))
	handover, err := planUninstallHandover(lock, left, allRemovalKeys, plan.refreshedKeys(lock), whole.configs())
	defer handover.close()
	if serr := gitops.Interrupted(); serr != nil {
		refreshes.rollback()
		return serr
	}
	if err != nil {
		warnReintegrationSkipped(err)
	}
	if err := beforeProjectWrite("deployed files"); err != nil {
		refreshes.rollback()
		return uninstallFilesError(err)
	}
	removedFiles, keptFiles, unremoved, diags := removeUninstallDeployed(lock, allRemovalKeys)
	if err := gitops.Stopped(); err != nil {
		refreshes.rollback()
		return err
	}
	handover.restore(removeRoot)
	if err := gitops.Stopped(); err != nil {
		refreshes.rollback()
		return err
	}
	removedFiles = handover.notHandedOver(removedFiles)
	cleaned := uninstallCleanedByOwner(lock, allRemovalKeys, removedFiles)

	for _, d := range diags {
		ux.Warn(os.Stderr, "%s", d)
	}
	if len(unremoved) > 0 {
		refreshes.rollback()
		handover.printHooks(&deploy.HookOutcome{})
		return uninstallFilesError(fmt.Errorf("could not remove %s", strings.Join(unremoved, ", ")))
	}
	hooks, err := removeUninstallHooks(lock, allRemovalKeys, plan.refreshedKeys(lock), whole, handover)
	if err := gitops.Stopped(); err != nil {
		refreshes.rollback()
		return err
	}
	if err != nil {
		refreshes.rollback()
		handover.printHooks(hooks)
		return uninstallFilesError(err)
	}
	if verbose && len(removedFiles) > 0 {
		items := make([]ux.Item, len(removedFiles))
		for i, f := range removedFiles {
			items[i] = ux.Item{Text: f}
		}
		ux.List(os.Stdout, items)
	}

	recorded := recordedMCP(lock)
	mcpFailed := removeUninstallStandaloneMCP(plan.mcpNames, recorded, lock)
	if err := gitops.Stopped(); err != nil {
		refreshes.rollback()
		return err
	}

	// un-061: transitive MCP stale-diff. removeUninstallStandaloneMCP above
	// only reverse-removes MCP servers the user named directly on the
	// command line (un-064/065). This additionally recomputes the full "new"
	// MCP server set the remaining apm.yml + apm_modules tree still
	// declares, and reverse-removes whatever dropped out of oldMCP as a side
	// effect of removing an unrelated package (mirrors Python's
	// _cleanup_stale_mcp). oldMCP empty (nil lockfile, or a pre-mcp_servers
	// lockfile) fails open here -- nothing to diff against, so nothing is
	// touched.
	if len(oldMCP) > 0 {
		newMCP := computeUninstallStaleMCP(m, lock, plan.mcpNames, allRemovalKeys, remainingRootKeys)
		var stale, remaining []string
		for _, name := range oldMCP {
			if newMCP[name] {
				remaining = append(remaining, name)
			} else {
				stale = append(stale, name)
			}
		}
		if len(stale) > 0 {
			sort.Strings(stale)
			diags, err := deploy.RemoveMCPServersFromTargets(removeRoot, stale, recorded)
			if err := gitops.Stopped(); err != nil {
				refreshes.rollback()
				return err
			}
			for _, d := range diags {
				ux.Warn(os.Stderr, "%s", d)
			}
			mcpFailed = errors.Join(mcpFailed, err)
		}
		lock.MCPServers = remaining
	}
	if mcpFailed != nil {
		refreshes.rollback()
		handover.printHooks(hooks)
		reasons := slices.Compact(slices.Sorted(strings.SplitSeq(mcpFailed.Error(), "\n")))
		return uninstallFilesError(errors.New(strings.Join(reasons, "; ")))
	}

	handover.record(lock)
	removals := plan.moduleRemovals(lock, allRemovalKeys)
	if err := writeUninstallLockfile(lock, lockNode, allRemovalKeys); err != nil {
		refreshes.rollback()
		if errors.Is(err, gitops.ErrInterrupted) {
			return err
		}
		handover.printHooks(hooks)
		return uninstallLockError(err)
	}
	if err := refreshes.commit(); err != nil {
		refreshes.rollback()
		return err
	}
	if err := writeProjectManifest(manifestBytes); err != nil {
		if errors.Is(err, gitops.ErrInterrupted) {
			return err
		}
		handover.printHooks(hooks)
		return plan.manifestError(err)
	}
	removedModuleDirs, leftModuleDirs, err := removeUninstallModuleDirs(removals)
	if err != nil {
		return err
	}

	printUninstallSummary(plan, orphans, removedModuleDirs, leftModuleDirs, cleaned, keptFiles, func() {
		printRemovedHooks(hooks, "")
		handover.printHooks(hooks)
		handover.printBlocks(lock, removeRoot)
		warnStaleAgentsMD()
	})
	return nil
}

// readUninstallManifest reads and parses apm.yml (un-100: missing apm.yml is
// a hard error, there is nothing to uninstall from).
func readUninstallManifest(forEdit bool) (data []byte, node *yamllib.Node, m *manifest.Manifest, err error) {
	data, err = yamlcore.ReadFile("apm.yml", forEdit)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, nil, fmt.Errorf("apm.yml not found; nothing to uninstall")
		}
		return nil, nil, nil, fmt.Errorf("read apm.yml: %w", err)
	}
	node, err = yamlcore.SafeLoad(data)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("parse apm.yml: %w", err)
	}
	m, _, err = manifest.ParseManifest(node)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("validate apm.yml: %w", err)
	}
	return data, node, m, nil
}

// readUninstallLockfile reads apm.lock.yaml if present. A missing lockfile is
// NOT an error (un-018): every downstream consumer of lock treats a nil
// *lockfile.Lockfile as "no provenance/anchor available" and fails open
// (no deployed_files to reverse-clean, no orphan/supply-chain data to use).
func readUninstallLockfile() (lock *lockfile.Lockfile, lockNode *yamllib.Node, err error) {
	lockData, err := os.ReadFile("apm.lock.yaml")
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("read apm.lock.yaml: %w", err)
	}
	lockNode, err = yamlcore.SafeLoad(lockData)
	if err != nil {
		return nil, nil, fmt.Errorf("parse apm.lock.yaml: %w", err)
	}
	lock, err = lockfile.ParseLockfile(lockNode)
	if err != nil {
		return nil, nil, fmt.Errorf("validate apm.lock.yaml: %w", err)
	}
	return lock, lockNode, nil
}

// uninstallRemainingRootKeys computes the identity-key set of every
// dependencies.apm/devDependencies.apm entry that is NOT being removed --
// un-041's remaining_deps, reused as-is by resolver.ActualOrphans. Reuses
// uninstallIdentity (uninstall_resolve.go) so this is always the exact same
// key space removedIdentities was built from.
func uninstallRemainingRootKeys(m *manifest.Manifest, removedIdentities map[string]bool, lock *lockfile.Lockfile) map[string]bool {
	remaining := map[string]bool{}
	addRemaining := func(deps []*manifest.DependencyReference) {
		for _, d := range deps {
			if k, ok := uninstallIdentity(d); ok && !removedIdentities[k] {
				remaining[uninstallRemovalKey(k, m, lock)] = true
			}
		}
	}
	addRemaining(m.ParsedDeps)
	addRemaining(m.ParsedDevDeps)
	return remaining
}

// collectUninstallDeployedProvenance gathers the deployed_files/
// deployed_file_hashes for every key in removalKeys (un-050: this must
// happen BEFORE apm.yml/lockfile are mutated, and is the only place this
// data comes from -- a nil lock or an unmatched key simply contributes
// nothing, never an error). Iterates removalKeys in sorted order (rather
// than raw map range, whose iteration order Go deliberately randomizes)
// so that merging DeployedHashes across multiple removal keys -- if two of
// them recorded a hash for the same target-relative path -- resolves
// deterministically instead of picking a different, random winner on every
// call.
func collectUninstallDeployedProvenance(lock *lockfile.Lockfile, removalKeys map[string]bool) (files []string, hashes map[string]string) {
	hashes = map[string]string{}
	if lock == nil {
		return nil, hashes
	}
	for _, key := range sortedStringSet(removalKeys) {
		dep := lock.FindByKey(key)
		if dep == nil {
			continue
		}
		files = append(files, dep.DeployedFiles...)
		for f, h := range dep.DeployedHashes {
			hashes[f] = h
		}
	}
	sort.Strings(files)
	return files, hashes
}

func removeUninstallDeployed(lock *lockfile.Lockfile, removalKeys map[string]bool) (removed, kept, unremoved, diags []string) {
	files, hashes := collectUninstallDeployedProvenance(lock, removalKeys)
	removed, kept, diags = deploy.RemoveDeployedFiles(".", files, hashes)
	sort.Strings(removed)
	return removed, kept, deploy.UnremovedFiles(".", kept, hashes), diags
}

// atOrBelowAny reports whether the lock path f is one of paths or below one.
func atOrBelowAny(paths []string, f string) bool {
	p := normalizeDeployPath(f)
	for _, q := range paths {
		q = normalizeDeployPath(q)
		if p == q || strings.HasPrefix(p, q+"/") {
			return true
		}
	}
	return false
}

func pathExists(full string) bool {
	_, err := os.Stat(full)
	return err == nil
}

// checkUninstallModuleDirs refuses the uninstall before its first write when
// an apm_modules directory it would remove leads out of apm_modules through a
// symlink, so apm.yml, the lock, the deployed files and apm_modules stay as
// they were. Direct packages are checked first, then transitive ones, each by
// key, and the first refusal is reported in the Oracle's words
// (commands/uninstall/engine.py:931,951, cli.py:188-212). Deliberate
// deviation: the Oracle checks while it removes, so a refused transitive
// package comes after the direct packages' directories are gone.
func checkUninstallModuleDirs(plan *uninstallPlan, lock *lockfile.Lockfile, direct, transitive map[string]bool) error {
	refuse := func(label string, err error) error {
		ux.Error(os.Stderr, "Refusing to remove %s: %v", label, err)
		return errors.New("Uninstall incomplete: package deletion failed. apm.yml and lockfile ownership were retained; some package files may already have been removed. Resolve the unsafe package path and retry the same uninstall command, or run 'apm-go install' to restore the declared packages. Run with --verbose for detailed diagnostics.")
	}
	for _, key := range sortedStringSet(direct) {
		if err := deploy.CheckModuleDir(".", plan.moduleDir(lock, key)); err != nil {
			return refuse(plan.removalLabel(key), err)
		}
	}
	for _, key := range sortedStringSet(transitive) {
		if direct[key] {
			continue
		}
		if err := deploy.CheckModuleDir(".", lockModuleDir(lock, key)); err != nil {
			return refuse("transitive dep "+key, err)
		}
	}
	return nil
}

// checkUninstallDeployPaths refuses the uninstall before its first write when
// a deployed path of a removed package (the hand-over to a package that stays
// writes the same paths) leads out of its target root through a symlink
// (deploy.CheckDeployPath), so a removal or a hand-over through it cannot act
// outside the deploy root. The text is the Oracle's
// (commands/uninstall/cli.py:175-184). Deliberate deviation: the
// Oracle has removed the packages' directories by then; apm-go has written
// nothing.
func checkUninstallDeployPaths(lock *lockfile.Lockfile, removalKeys map[string]bool) error {
	root := "."
	files, hashes := collectUninstallDeployedProvenance(lock, removalKeys)
	outside := deploy.OutsideDeployPaths(root, files, hashes)
	if len(outside) == 0 {
		return nil
	}
	ux.Error(os.Stderr, "Uninstall could not remove tracked target files; manifest and lockfile ownership were preserved. Package directories may already have been removed.")
	for _, f := range outside {
		ux.Error(os.Stderr, "  - %s", f)
	}
	return errors.New("Resolve or remove the listed files, then retry uninstall.")
}

// uninstallCleanedByOwner counts the deployed files removed for each removed
// package, named as the Oracle names the owner of a file: a local package by
// its declared path, any other by its key.
func uninstallCleanedByOwner(lock *lockfile.Lockfile, removalKeys map[string]bool, removedFiles []string) []uninstallCleaned {
	if lock == nil {
		return nil
	}
	gone := make(map[string]bool, len(removedFiles))
	for _, f := range removedFiles {
		gone[f] = true
	}
	var out []uninstallCleaned
	for _, key := range sortedStringSet(removalKeys) {
		dep := lock.FindByKey(key)
		if dep == nil {
			continue
		}
		n := 0
		for _, f := range dep.DeployedFiles {
			if gone[f] {
				n++
				delete(gone, f)
			}
		}
		owner := key
		if dep.LocalPath != "" {
			owner = dep.LocalPath
		}
		if n > 0 {
			out = append(out, uninstallCleaned{owner: owner, files: n})
		}
	}
	return out
}

type uninstallCleaned struct {
	owner string
	files int
}

// removeUninstallStandaloneMCP reverse-removes every explicitly-targeted MCP
// server (un-019/064/065: `uninstall <mcp-name>` matched against
// dependencies.mcp, not a transitive-stale diff) from every target's config
// file, and drops its name from lock.MCPServers so a later uninstall's
// transitive-stale diff (un-061, deferred to 8b) doesn't see a stale name
// that's already gone from every target.
func removeUninstallStandaloneMCP(mcpNames map[string]bool, recorded map[string]map[string]bool, lock *lockfile.Lockfile) error {
	if len(mcpNames) == 0 {
		return nil
	}
	names := sortedStringSet(mcpNames)
	diags, failed := deploy.RemoveMCPServersFromTargets(".", names, recorded)
	if err := gitops.Stopped(); err != nil {
		return err
	}
	for _, d := range diags {
		ux.Warn(os.Stderr, "%s", d)
	}
	if lock == nil || len(lock.MCPServers) == 0 {
		return failed
	}
	kept := lock.MCPServers[:0]
	for _, s := range lock.MCPServers {
		if !mcpNames[s] {
			kept = append(kept, s)
		}
	}
	lock.MCPServers = kept
	return failed
}

// lockModeledTopKeys are the top-level keys of apm.lock.yaml that hold only
// what apm-go records itself.
var lockModeledTopKeys = map[string]bool{
	"lockfile_version": true, "generated_at": true, "apm_version": true,
	"dependencies": true, "deployments": true, "mcp_servers": true,
	"mcp_configs": true, "mcp_target_servers": true, "mcp_config_provenance": true,
	"local_deployed_files": true, "local_deployed_file_hashes": true, "hook_configs": true,
}

// lockHasUnmodeledKey reports whether the lock document has a top-level key
// outside lockModeledTopKeys. lockNode passed lockfile.ParseLockfile: a
// document whose root is a mapping.
func lockHasUnmodeledKey(lockNode *yamllib.Node) bool {
	root := lockNode.Content[0]
	for i := 0; i+1 < len(root.Content); i += 2 {
		if !lockModeledTopKeys[root.Content[i].Value] {
			return true
		}
	}
	return false
}

// writeUninstallLockfile removes removalKeys from lock.Dependencies and
// writes the result. The lock is deleted only when nothing is left in it: it
// stays while it records the project's own deployed files or an MCP server,
// as the Oracle's does (issue #50, item 6a), and while it has a top-level
// key apm-go does not model. The last is a deliberate deviation: the Oracle
// deletes that lock, and PRODUCT.md promises such keys survive.
func writeUninstallLockfile(lock *lockfile.Lockfile, lockNode *yamllib.Node, removalKeys map[string]bool) error {
	if lock == nil {
		return nil
	}
	lock.RemoveKeys(sortedStringSet(removalKeys))

	// mcp_configs, mcp_config_provenance and mcp_target_servers follow
	// mcp_servers.
	kept := make(map[string]bool, len(lock.MCPServers))
	for _, name := range lock.MCPServers {
		kept[name] = true
	}
	for name := range lock.MCPConfigs {
		if !kept[name] {
			delete(lock.MCPConfigs, name)
		}
	}
	for name := range lock.MCPConfigProvenance {
		if !kept[name] {
			delete(lock.MCPConfigProvenance, name)
		}
	}
	for target, servers := range lock.MCPTargetServers {
		var remaining []string
		for _, name := range servers {
			if kept[name] {
				remaining = append(remaining, name)
			}
		}
		if len(remaining) == 0 {
			delete(lock.MCPTargetServers, target)
		} else {
			lock.MCPTargetServers[target] = remaining
		}
	}

	if len(lock.Dependencies) == 0 && len(lock.LocalDeployedFiles) == 0 && len(lock.MCPServers) == 0 && len(lock.MCPTargetServers) == 0 && len(lock.HookConfigs) == 0 && !lockHasUnmodeledKey(lockNode) {
		return removeUninstallLockfile()
	}
	out, err := lockfile.WriteLockfile(lock, lockNode)
	if err != nil {
		return fmt.Errorf("serialize apm.lock.yaml: %w", err)
	}
	return writeLockfileBytes(out)
}

// printUninstallResolveLines prints what resolving a marketplace argument
// said, in the Oracle's words (commands/uninstall/engine.py:528-582): the
// registry lookup, its failure or the supply-chain guard's refusal, and that
// the argument could not be resolved.
func printUninstallResolveLines(arg *uninstallResolution) {
	if arg.RegistryLookup != "" {
		ux.Progress(os.Stdout, "Resolving %s via registry...", arg.RegistryLookup)
	}
	for _, nf := range arg.NotFound {
		switch nf.Reason {
		case uninstallNotFoundDryRunSkipped:
			ux.Warn(os.Stderr, "%s could not be resolved in dry-run (registry fallback skipped). Re-run without --dry-run, or use owner/repo notation to preview directly.", nf.Ref)
		case uninstallNotFoundUnresolvable:
			if nf.Detail != "" {
				ux.Warn(os.Stderr, "Registry lookup for %s failed: %s. Falling back to apm.yml match.", nf.Ref, nf.Detail)
			}
			printUnresolvedMarketplace(nf.Ref)
		}
	}
	for _, rej := range arg.SupplyChainRejected {
		ux.Warn(os.Stderr, "Registry resolved %s to %s, but it is not recorded in apm.lock.yaml. Refusing as a supply-chain precaution; use `apm-go uninstall %s` directly if this is correct.", rej.Ref, rej.Canonical, rej.Canonical)
		printUnresolvedMarketplace(rej.Ref)
	}
}

// printUnresolvedMarketplace is the Oracle's line for a marketplace argument
// that could not be resolved (engine.py:576-582); it names `apm-go deps
// list`, where the Oracle names `apm list`.
func printUnresolvedMarketplace(ref string) {
	ux.Error(os.Stderr, "%s could not be resolved -- use owner/repo format to uninstall directly, or run `apm-go deps list` to find the owner/repo canonical name then use `apm-go uninstall owner/repo` directly.", ref)
}

// printUninstallArgument prints the line of one argument's outcome, unless
// printUninstallResolveLines already did.
func printUninstallArgument(plan *uninstallPlan, arg *uninstallResolution) {
	for _, t := range arg.APMTargets {
		if t.Canonical != "" && t.Canonical != t.Name {
			// The Oracle names what a marketplace argument resolved to
			// (engine.py:675-679).
			ux.Success(os.Stdout, "%s - found in apm.yml (as %s)", t.Name, t.Canonical)
			continue
		}
		ux.Success(os.Stdout, "%s - found in apm.yml", plan.moduleKey(t))
	}
	for _, t := range arg.MCPTargets {
		ux.Success(os.Stdout, "%s - found in apm.yml", t.Name)
	}
	for _, nf := range arg.NotFound {
		if nf.Reason == uninstallNotFoundNoMatch {
			// un-013: by the ruling, a warning that lets the rest proceed.
			ux.Warn(os.Stderr, "%q: not found in apm.yml", nf.Name)
		}
	}
	// The Oracle's words (commands/uninstall/engine.py:686-698).
	for _, a := range arg.Ambiguous {
		if a.Locked != nil {
			ux.Success(os.Stdout, "%s - found in apm.yml", plan.moduleKey(*a.Locked))
			ux.Error(os.Stderr, "apm.lock.yaml records %d packages for %s, so uninstall cannot tell which one to remove. Nothing was changed. Run 'apm-go install' to regenerate apm.lock.yaml, then retry.%s", a.Matches, a.Name, lockfile.InstallNote("apm-go install"))
			continue
		}
		if a.Local != "" {
			ux.Error(os.Stderr, "Local dependency '%s' is ambiguous: it matches %d declarations. Use one exact path from apm.yml to uninstall a single dependency.", a.Local, a.Matches)
			continue
		}
		ux.Error(os.Stderr, "Ambiguous dependency '%s': it matches %d declarations. Use one exact path from apm.yml to uninstall a single dependency.", a.Name, a.Matches)
	}
}

// printUninstallDryRunPlan previews an uninstall without writing: what would
// leave apm.yml, which apm_modules directories exist to remove, and which
// transitive dependencies would go with them. The lines are the Oracle's
// (commands/uninstall/engine.py:745-810); a matched MCP server, which the
// Oracle does not uninstall, gets a line of the same shape.
func printUninstallDryRunPlan(plan *uninstallPlan, lock *lockfile.Lockfile) {
	keeps := map[string]string{}
	for _, r := range plan.moduleRemovals(lock, plan.allRemovalKeys) {
		if why := r.whyKept(); why != "" {
			keeps[r.key] = r.keptLine("Would keep", why)
		}
	}
	ux.Info(os.Stdout, "Dry run: Would remove %d package(s):", len(plan.apmTargets)+len(plan.mcpTargets))
	for i, t := range plan.apmTargets {
		key := plan.moduleKey(t)
		ux.Info(os.Stdout, "  - %s from apm.yml", key)
		// A directory that leads out of apm_modules is not one the real run
		// would remove; the Oracle leaves it out too (engine.py:751-767).
		removalKey := plan.removalKeyByIdentity[t.IdentityKey]
		dir := plan.moduleDir(lock, removalKey)
		if keeps[removalKey] != "" || plan.repeatsWhole(i) || deploy.CheckModuleDir(".", dir) != nil {
			continue
		}
		if _, err := os.Stat(filepath.Join("apm_modules", filepath.FromSlash(dir))); err == nil {
			if survivors := plan.refresh[dir]; len(survivors) > 0 {
				ux.Info(os.Stdout, "  - refresh %s in apm_modules/ for %d surviving declaration(s)", key, len(survivors))
			} else if !plan.retainModule(dir) {
				ux.Info(os.Stdout, "  - %s from apm_modules/", key)
			}
		}
	}
	for _, key := range sortedStringSet(plan.removedModuleKeys) {
		printUninstallDryRunHooks(lock, key)
	}
	for _, key := range sortedStringSet(plan.orphans) {
		printUninstallDryRunHooks(lock, key)
	}
	for _, t := range plan.mcpTargets {
		ux.Info(os.Stdout, "  - %s from apm.yml", t.Name)
	}
	plan.printKept()
	if len(plan.orphans) > 0 {
		ux.Info(os.Stdout, "  Transitive dependencies that would be removed:")
		for _, k := range sortedStringSet(plan.orphans) {
			ux.Info(os.Stdout, "    - %s", manifest.SafeSource(k))
		}
	}
	for _, key := range slices.Sorted(maps.Keys(keeps)) {
		ux.Warn(os.Stderr, "%s", keeps[key])
	}
	ux.Success(os.Stdout, "Dry run complete - no changes made")
}

// printUninstallSummary prints what an uninstall did, in the Oracle's words
// and order (commands/uninstall/engine.py:855-944, cli.py:495-506, :689-691):
// the directories removed from apm_modules, the deployed files cleaned for
// each package, the entries removed from apm.yml, what handedOver prints, and
// the closing count. The
// counts come from what was removed, not from what the lock listed.
func printUninstallSummary(plan *uninstallPlan, orphans, removedModuleDirs, leftModuleDirs map[string]bool, cleaned []uninstallCleaned, keptFiles []string, handedOver func()) {
	fromModules := 0
	refreshed := map[string]bool{}
	for i, t := range plan.apmTargets {
		if plan.repeatsWhole(i) {
			continue
		}
		key := plan.moduleKey(t)
		removalKey := plan.removalKeyByIdentity[t.IdentityKey]
		if dir := plan.declaredDirs[removalKey]; plan.refresh[dir] != nil {
			// The Oracle reports a refreshed directory once and does not
			// count it as removed (commands/uninstall/engine.py:842-857).
			if !refreshed[dir] {
				refreshed[dir] = true
				ux.Info(os.Stdout, "Refreshed %s in apm_modules/ for %d surviving declaration(s)", key, len(plan.refresh[dir]))
			}
		} else if removedModuleDirs[removalKey] {
			fromModules++
			ux.Info(os.Stdout, "Removed %s from apm_modules/", key)
		} else if plan.retainModule(dir) && pathExists(moduleDirOf(dir)) {
			ux.Info(os.Stdout, "Kept apm_modules/%s", dir)
		} else if !leftModuleDirs[removalKey] && !plan.keeps(t.IdentityKey) {
			ux.Warn(os.Stdout, "Package %s not found in apm_modules/", key)
		}
	}
	plan.printKept()
	for _, k := range sortedStringSet(orphans) {
		if removedModuleDirs[k] {
			ux.Info(os.Stdout, "Removed transitive dependency %s from apm_modules/", manifest.SafeSource(k))
		}
	}
	for _, c := range cleaned {
		ux.Info(os.Stdout, "Cleaned %d stale %s from %s", c.files, pluralWord(c.files, "file", "files"), manifest.SafeSource(c.owner))
	}
	if len(keptFiles) > 0 {
		ux.Warn(os.Stdout, "Kept %d deployed file(s) that were modified or are shared", len(keptFiles))
	}
	for _, t := range plan.apmTargets {
		section := "dependencies.apm"
		if t.IsDev {
			section = "devDependencies.apm"
		}
		ux.Info(os.Stdout, "Removed %s from %s in apm.yml", plan.moduleKey(t), section)
	}
	// The Oracle cannot uninstall an MCP server by name, so this line takes
	// the form of its APM package line, one per section the entry was
	// removed from (commands/uninstall/cli.py:487-495).
	for _, t := range plan.mcpTargets {
		if t.InDep {
			ux.Info(os.Stdout, "Removed %s from dependencies.mcp in apm.yml", t.Name)
		}
		if t.InDev {
			ux.Info(os.Stdout, "Removed %s from devDependencies.mcp in apm.yml", t.Name)
		}
	}
	removedPackages := len(plan.apmTargets) + len(plan.mcpTargets)
	apmYMLPath := "apm.yml"
	if abs, err := filepath.Abs("apm.yml"); err == nil {
		apmYMLPath = abs
	}
	ux.Success(os.Stdout, "Updated %s (removed %d package(s))", apmYMLPath, removedPackages)
	handedOver()

	summary := fmt.Sprintf("Removed %d package(s) from apm.yml", removedPackages)
	if fromModules > 0 {
		summary += fmt.Sprintf(", Removed %d package(s) from apm_modules/", fromModules)
	}
	ux.Success(os.Stdout, "Uninstall complete: %s", summary)
}

// sortedStringSet returns the sorted keys of a string set, for deterministic
// output ordering.
func sortedStringSet(set map[string]bool) []string {
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// lockModuleDir is the directory below apm_modules of the lock's entry for
// key, its alias when it has one, else key.
func lockModuleDir(lock *lockfile.Lockfile, key string) string {
	if lock != nil {
		if d := lock.FindByKey(key); d != nil {
			return d.ModuleDir()
		}
	}
	return key
}
