package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/apm-go/apm/internal/archive"
	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/experimental"
	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/marketplace"
	"github.com/apm-go/apm/internal/registry"
	"github.com/apm-go/apm/internal/resolver"
	"github.com/apm-go/apm/internal/ux"
	"github.com/apm-go/apm/internal/yamlcore"
	"github.com/spf13/cobra"
	yamllib "go.yaml.in/yaml/v4"
)

func updateCmd() *cobra.Command {
	return newUpdateCmd(defaultGlobalDeps())
}

func newUpdateCmd(gd globalDeps) *cobra.Command {
	var frozen bool
	var noFrozen bool
	var dryRun bool
	var global bool
	var force bool

	cmd := &cobra.Command{
		Use:   "update [package]",
		Short: "Re-resolve dependencies to their newest matching version",
		Long: `Re-resolve dependencies to their newest matching version.

The dry-run flag prints what a real update would change and returns
without writing apm.lock.yaml, without materializing or removing anything
under apm_modules/, and without deploying any change to a target. The plan
has one line per changed package (+ new, ~ changed, - no longer in
apm.yml), and local files that changed without a new version are listed
too. With nothing to change it prints "Already up to date".

With --global, it upgrades global skills as apm-go global upgrade does:
the skill named, or every global skill when none is.`,
		Args: bridgeArgs(updateBridgeFlags(), updateBridgeArgs, cobra.MaximumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if global {
				return runUpdateGlobalBridge(gd, args)
			}
			deps := &installDeps{
				tags:   newTagLister(),
				loader: newGitPackageLoader("apm_modules"),
				force:  force,
			}
			pkg := ""
			if len(args) == 1 {
				pkg = args[0]
			}
			return runUpdate(deps, frozen, noFrozen, pkg, dryRun)
		},
	}
	cmd.Flags().BoolVar(&frozen, "frozen", false, "refuse a scoped update against a frozen install (req-rs-012); auto-enabled in CI")
	cmd.Flags().BoolVar(&noFrozen, "no-frozen", false, "override CI auto-frozen detection to allow a scoped update")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "preview the update plan without applying it: no apm.lock.yaml write, no apm_modules/ mutation, no target deploy")
	cmd.Flags().BoolVarP(&global, "global", "g", false, "upgrade global skills, as apm-go global upgrade does (every one when no skill is named) (deprecated: use 'apm-go global ...')")
	cmd.Flags().BoolVar(&force, "force", false, "overwrite files apm.lock.yaml does not record where a primitive deploys")
	cmd.MarkFlagsMutuallyExclusive("frozen", "no-frozen")
	bridgeFlagErrors(cmd)
	return cmd
}

func runUpdate(deps *installDeps, frozen, noFrozen bool, pkg string, dryRun bool) (runErr error) {
	frozenFlag := frozen
	if noFrozen {
		frozen = false
	} else if !frozen && lockfile.IsCIEnvironment() {
		frozen = true
	}

	// req-rs-012: refuse a scoped update against a frozen install before any
	// disk mutation. PlanScopedUpdate below also refuses, but by then the
	// apm_modules clearing further down would already have run -- checking
	// here first keeps a refused update from having any side effect at all.
	if pkg != "" && frozen {
		return frozenConflict(frozenFlag, errors.New("cannot update in frozen install mode; use --no-frozen to override"))
	}

	data, err := os.ReadFile("apm.yml")
	if err != nil {
		return fmt.Errorf("read apm.yml: %w", err)
	}
	node, err := yamlcore.SafeLoad(data)
	if err != nil {
		return fmt.Errorf("parse apm.yml: %w", err)
	}
	m, _, err := manifest.ParseManifest(node)
	if err != nil {
		return fmt.Errorf("validate apm.yml: %w", err)
	}
	if err := m.RefuseRootParent(); err != nil {
		return err
	}
	marketplaces, err := newMarketplaceResolver(m)
	if err != nil {
		return err
	}

	// F1 (07-11-update-local-deps): mirror install.go's 1b-2 normalization so
	// a local/absolute-path dependency is copy-materialized into
	// apm_modules/_local/<name>/ on `apm update` too, instead of resolving it
	// in place (via depKey==ref.LocalPath) and deploying nothing -- or worse,
	// letting PlanFullUpdate rebuild the lockfile entry under the bare
	// LocalPath key and lose the existing deployed_files/deployed_file_hashes
	// provenance an install had already recorded under "_local/...".
	for _, dep := range m.ParsedDeps {
		normalizeLocalDep(dep)
	}
	for _, dep := range m.ParsedDevDeps {
		normalizeLocalDep(dep)
	}
	if err := marketplaces.claims.roots(m); err != nil {
		return err
	}
	// The Oracle's update has no --allow-insecure, so an http:// dependency
	// always stops it (r6-or/httpok/up.out).
	if err := checkInsecureDirect(allDirectDeps(m), false, m.DefaultHost); err != nil {
		return err
	}
	// As install refuses several detected harnesses, before anything is
	// fetched (measured, issue125 proj2-or/m6).
	if t := resolveInstallTargets("", m.Target); len(t.ambiguous) > 0 && hasContentToIntegrate(m) {
		return errMultipleHarnesses(t.ambiguous, false)
	}

	// C3 (07-11-update-local-deps): translate a scoped positional token that
	// names a local/absolute-path dependency into the same synthetic
	// apm_modules key normalizeLocalDep just gave it, mirroring
	// uninstallRemovalKey (uninstall.go:186-192) -- otherwise the
	// normalization above moves the manifest's dependency key space out from
	// under a still-relative-path `apm update ./dep-pkg` invocation and
	// PlanScopedUpdate's depKey(dep)==packageName lookup would report
	// "package not found" for a dependency that IS present.
	if pkg != "" {
		if target, n := declaredPackage(m, pkg); n > 1 {
			return fmt.Errorf("Ambiguous dependency '%s': it matches %d declarations", pkg, n)
		} else if n == 1 {
			pkg = target.IdentityKey
		} else if ref, perr := manifest.ParseDepString(pkg); perr == nil && ref.IsLocal {
			pkg = localModulesKey(resolveLocalSourceAbs(ref.LocalPath))
		}
		// The Oracle takes a dependency's alias for it too
		// (commands/_helpers.py:404-412).
		for _, dep := range allDirectDeps(m) {
			if dep.Alias != "" && dep.Alias == pkg {
				pkg = deploy.DepRefKey(dep)
				break
			}
		}
	}

	// With no apm.lock.yaml the update resolves, deploys and writes the lock
	// as an install does, as the Oracle's does (measured, issue125 upd-or).
	var existingLock *lockfile.Lockfile
	var existingNode *yamllib.Node
	lockData, err := os.ReadFile("apm.lock.yaml")
	switch {
	case err == nil:
		lockNode, err := yamlcore.SafeLoad(lockData)
		if err != nil {
			return fmt.Errorf("parse apm.lock.yaml: %w", err)
		}
		if existingLock, err = lockfile.ParseLockfile(lockNode); err != nil {
			return fmt.Errorf("validate apm.lock.yaml: %w", err)
		}
		existingNode = lockNode
	case !os.IsNotExist(err):
		return fmt.Errorf("read apm.lock.yaml: %w", err)
	}
	defer func() { runErr = withoutLockedCredentials(runErr, existingLock) }()
	// With no package to update and only MCP servers, the Oracle's update
	// configures them and ends there, with no .gitignore and its own lines
	// (commands/update.py:322-379,644), also when it is given a package. A
	// project with its own content, or a lock that still records packages,
	// takes the update of before.
	serviceOnly := len(m.ParsedDeps)+len(m.ParsedDevDeps) == 0 &&
		(existingLock == nil || len(existingLock.Dependencies) == 0) &&
		(len(m.MCPServers)+len(m.MCPDevServers) > 0 || existingLock != nil && len(existingLock.MCPServers) > 0) &&
		len(deploy.CollectLocalPrimitives(".")) == 0
	if serviceOnly {
		pkg = ""
	}
	oldLock := existingLock
	if oldLock == nil {
		oldLock = &lockfile.Lockfile{}
	}

	// Registry access is experimental; mirrors runInstall's gate (regular
	// and dev dependencies both in scope).
	for _, d := range allDirectDeps(m) {
		if d.Source == "registry" {
			if err := experimental.RequireEnabled("registries"); err != nil {
				return err
			}
			break
		}
	}

	marketplaces.lock = existingLock
	marketplaceProvenance := make(map[string]*marketplace.Provenance)
	resolveDirect := func() error {
		var err error
		if pkg, err = marketplaces.resolveRootsForUpdate(m, marketplaceProvenance, pkg); err != nil {
			return withoutPrefixOfMarketplaces("update", err)
		}
		if err := checkInsecureDirect(allDirectDeps(m), false, m.DefaultHost); err != nil {
			return err
		}
		for _, dep := range slices.Concat(m.ParsedDeps, m.ParsedDevDeps) {
			if err := marketplaces.admitLocal(dep); err != nil {
				return err
			}
		}
		return nil
	}

	if dryRun {
		return runUpdateDryRun(m, existingLock, deps, marketplaces, marketplaceProvenance, func() (string, error) {
			err := resolveDirect()
			return pkg, err
		}, serviceOnly)
	}
	if err := recoverDecided(m, existingLock); err != nil {
		return fmt.Errorf("update: %w", err)
	}
	if err := resolveDirect(); err != nil {
		return err
	}

	if err := recoverStopped(m, existingLock); err != nil {
		return fmt.Errorf("update: %w", err)
	}
	modules := &replacedModules{}
	defer modules.rollback()

	// Composite loader: registry-sourced deps go through the HTTP consumer,
	// everything else via git (mirrors runInstall).
	regLoader := &registry.Loader{
		Registries:      m.Registries,
		DefaultRegistry: m.DefaultRegistry,
		ModulesDir:      "apm_modules",
		Next:            deps.loader,
		MaxBytes:        deps.maxArchiveBytes,
		MaxEntries:      deps.maxEntries,
		Place:           modules.place,
		LockedHash:      lockedArchiveHash(existingLock),
	}
	if placer, ok := deps.loader.(interface {
		PlaceWith(func(string, func(string) error) error)
	}); ok {
		placer.PlaceWith(modules.place)
	}

	// req-lk-010: force a from-scratch download for the update's scope, even
	// if the re-resolved tag doesn't change -- LoadPackage's req-lk-007
	// skip-if-matching optimization would otherwise keep trusting the
	// existing checkout instead of re-running the download callback.
	for _, key := range directGitSemverUpdateScope(m, pkg) {
		// repo_url and virtual_path are only charset-validated at parse time,
		// not checked for ".." traversal (unlike local-path deps) -- a ".."
		// segment can resolve to somewhere else entirely under apm_modules
		// (e.g. a sibling package's directory, or apm_modules itself), which
		// a plain Contained check after the join would not catch since that
		// still counts as "inside" apm_modules. ContainedKey rejects any ".."
		// segment outright before joining/cleaning the path.
		if !archive.ContainedKey("apm_modules", key) {
			return fmt.Errorf("refusing to clear %q outside apm_modules", key)
		}
		installDir := filepath.Join("apm_modules", key)
		if err := archive.CheckWithin("apm_modules", installDir); err != nil {
			return fmt.Errorf("refusing to clear %q: %w", key, err)
		}
		if err := modules.replace(installDir); err != nil {
			return fmt.Errorf("clear %s before update: %w", key, err)
		}
	}

	insecure := updateInsecureLoader(m, regLoader)
	tags := newTagCommits(deps.tags)
	proxy := newProxyTracker()
	loader := remoteChangeLoader{next: insecure, lock: existingLock, scope: newUpdateScope(m, existingLock, pkg), tags: tags, proxy: proxy}
	if pinner, ok := regLoader.Next.(interface{ PinCheckout(string, gitops.Pin) }); ok {
		loader.pin = pinner.PinCheckout
	}
	resolverCfg := marketplaces.config(regLoader)
	resolverCfg.LoadedCommit = loadedCommit(regLoader, "apm_modules")
	var result *resolver.ResolutionResult
	if pkg == "" {
		result, err = resolver.PlanFullUpdate(m, existingLock, tags, loader, resolverCfg)
	} else {
		result, err = resolver.PlanScopedUpdate(m, oldLock, tags, loader, resolverCfg, pkg, frozen)
	}
	if err != nil {
		return withoutPrefixOfMarketplaces("update", err)
	}
	if err := insecure.reportInsecure(result.Deps); err != nil {
		return err
	}

	marketplaces.addProvenance(marketplaceProvenance, result.MarketplaceProvenance)

	// AC-B2-5/C2: `update` has no --skill flag and no per-call requested
	// package concept, but it must still respect every dependency's
	// ALREADY-persisted apm.yml skills: subset -- computed via the same
	// effectiveSkillSubsets single-source-of-truth runInstall uses (with a
	// nil requestedKeys/cliSubset, since there's nothing to union here),
	// fed to both buildLockfile and deployAndFinalize so update's lockfile
	// and deploy filter never disagree.
	effectiveSubsets := effectiveSkillSubsets(m, nil, nil)
	offered, err := skillsOffered(result.Deps, marketplaceProvenance, "apm_modules")
	if err != nil {
		return fmt.Errorf("update: %w", err)
	}
	applyOfferedSkills(effectiveSubsets, offered, m, result.Deps, skillRequest{})
	newLock, err := buildLockfile(result, existingLock, regLoader, effectiveSubsets, nil, nil, false, marketplaceProvenance, marketplaces.localDeps(m), "apm_modules")
	if err != nil {
		return err
	}
	proxy.applyKeptRemotes(newLock)

	planBase := oldLock
	if existingLock != nil {
		planBase = lockUnderCurrentKeys(existingLock, m)
	}
	plan := updatePlan(planBase, plannedDeps(newLock, result, pkg), nil)
	if err := gitops.Stopped(); err != nil {
		return err
	}
	printUpdatePlan(plan)

	chosen := resolveInstallTargets("", m.Target)
	targets, targetDiags := chosen.targets, chosen.diags
	if (len(result.Deps) > 0 || len(m.MCPServers)+len(m.MCPDevServers) > 0) && len(targets) == 0 {
		for _, d := range targetDiags {
			ux.Error(os.Stderr, "%s", d)
		}
		return errNoDeployTarget(false)
	}

	err = deployAndFinalize(m, "", effectiveSubsets, nil, nil, nil, nil, false, pkg != "", map[string]bool{pkg: true}, result, newLock, existingLock, existingNode, node, serviceOnly, deps.force, nil, modules, proxy)
	if err == nil {
		err = marketplaces.recordInstalledRefs(newLock)
	}
	return err
}

// serviceOnlyDone is the last line of an update with MCP servers alone
// (commands/update.py:379).
const serviceOnlyDone = "MCP/LSP configuration reconciled. No APM dependencies to update."

// directGitSemverUpdateScope returns the apm_modules/<key> keys that must be
// cleared before re-resolving, so a from-scratch download happens even when
// the winning tag doesn't change (req-lk-010). pkg == "" means every direct
// git-semver dependency is in scope (full update); otherwise only pkg itself
// is cleared, not its transitive subtree, to avoid an unnecessary re-clone
// of everything reachable from it. Regular and dev dependencies are both in
// scope (F3-adjacent: `apm update` resolves devDependencies.apm exactly like
// dependencies.apm, mirroring Python's apm_deps + dev_apm_deps).
func directGitSemverUpdateScope(m *manifest.Manifest, pkg string) []string {
	var keys []string
	for _, dep := range allDirectDeps(m) {
		if resolver.ClassifyReference(dep) != resolver.KindGitSemver {
			continue
		}
		key := dep.RepoURL
		if dep.VirtualPath != "" {
			key += "/" + dep.VirtualPath
		}
		if pkg != "" && key != pkg {
			continue
		}
		keys = append(keys, dep.ModuleDir())
	}
	return keys
}

// updateInsecureLoader is the HTTP policy of an update, which takes neither
// --allow-insecure nor --allow-insecure-host: no transitive http://
// dependency is fetched.
func updateInsecureLoader(m *manifest.Manifest, next resolver.PackageLoader) *insecureLoader {
	return &insecureLoader{next: next, refs: map[string]*manifest.DependencyReference{},
		policy: newInsecurePolicy(allDirectDeps(m), false, nil, m.DefaultHost)}
}
