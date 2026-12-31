package main

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/resolver"
	"github.com/apm-go/apm/internal/ux"
)

const notInLockfile = "<not in lockfile>"

func frozenViolationError(lock *lockfile.Lockfile, path, expected, observed string) error {
	if observed == "" {
		observed = "<missing>"
	}
	return fmt.Errorf("frozen install: content-integrity violation: %s expected %s, observed %s%s",
		path, expected, observed, oldSharedHookLockHint(lock, path))
}

// frozenDeployPlan is what a frozen install deploys to. A nil plan is a frozen
// install with every locked file in place: it verifies and deploys nothing.
type missingMCPServer struct {
	target string
	name   string
}

type frozenDeployPlan struct {
	targets []string
	// missing holds the locked paths with nothing at them.
	missing      map[string]bool
	missingHooks []deploy.HookViolation
	missingMCP   []missingMCPServer
}

func planFrozenDeploy(lock *lockfile.Lockfile, m *manifest.Manifest, haveManifest bool, targetFlag string) (*frozenDeployPlan, error) {
	deployRoot := "."
	viol := lockfile.VerifyDeployedState(lock, deployRoot)
	hooks := deploy.CheckHooks(deployRoot, lock.HookConfigs)
	for _, v := range hooks {
		if !v.Missing || strings.HasPrefix(v.Source, deploy.BundleHookSource) {
			return nil, frozenHookError(v)
		}
	}
	var missingMCP []missingMCPServer
	for _, target := range slices.Sorted(maps.Keys(lock.MCPTargetServers)) {
		servers := lock.MCPTargetServers[target]
		if len(servers) == 0 || !slices.Contains(deploy.MCPTargets(), target) {
			continue
		}
		present, err := deploy.MCPServersIn(deployRoot, target)
		if err != nil {
			return nil, fmt.Errorf("frozen install: %s: %w", deploy.MCPConfigLabel(target), err)
		}
		var oracleCopilot map[string]bool
		oracleChecked := false
		for _, name := range servers {
			if present[name] {
				continue
			}
			if target == "copilot" {
				if !oracleChecked {
					oracleChecked = true
					oracleCopilot, err = deploy.OracleCopilotMCPServersIn(deployRoot)
					if err != nil {
						return nil, fmt.Errorf("frozen install: .github/mcp.json: %w", err)
					}
				}
				if oracleCopilot[name] {
					continue
				}
			}
			missingMCP = append(missingMCP, missingMCPServer{target: target, name: name})
		}
	}
	if len(viol) == 0 && len(hooks) == 0 && len(missingMCP) == 0 {
		return nil, nil
	}
	for _, v := range viol {
		_, err := os.Lstat(filepath.Join(deployRoot, filepath.FromSlash(v.Path)))
		if v.Observed != "" || !errors.Is(err, fs.ErrNotExist) {
			return nil, frozenViolationError(lock, v.Path, v.Expected, v.Observed)
		}
	}
	if err := errMissingBundleFiles(lock, viol); err != nil {
		return nil, err
	}
	// Without apm.yml there are no direct dependencies and no target to
	// deploy from.
	if !haveManifest && len(viol) > 0 {
		return nil, frozenViolationError(lock, viol[0].Path, viol[0].Expected, "")
	}
	if !haveManifest && len(hooks) > 0 {
		return nil, frozenHookError(hooks[0])
	}
	if !haveManifest {
		return nil, fmt.Errorf("frozen install: MCP server %q missing from %s", missingMCP[0].name, deploy.MCPConfigLabel(missingMCP[0].target))
	}
	chosen := resolveInstallTargets(targetFlag, m.Target)
	targets, targetDiags := chosen.targets, chosen.diags
	for _, d := range targetDiags {
		ux.Warn(os.Stderr, "%s", d)
	}
	if len(targets) == 0 {
		return nil, errNoDeployTarget(true)
	}
	// A path no target of this run governs would not be written by the deploy.
	for _, v := range viol {
		if !frozenTargetsGovern(lock, targets, v.Path) {
			return nil, frozenViolationError(lock, v.Path, v.Expected, "")
		}
	}
	missing := make(map[string]bool, len(viol))
	for _, v := range viol {
		missing[v.Path] = true
	}
	for _, v := range hooks {
		if target, _ := deploy.HookConfigTarget(v.Config); !slices.Contains(targets, target) {
			return nil, frozenHookError(v)
		}
	}
	for _, ms := range missingMCP {
		if !slices.Contains(targets, ms.target) {
			return nil, fmt.Errorf("frozen install: MCP server %q missing from %s", ms.name, deploy.MCPConfigLabel(ms.target))
		}
	}
	return &frozenDeployPlan{targets: targets, missing: missing, missingHooks: hooks, missingMCP: missingMCP}, nil
}

// frozenTargetsGovern reports whether targets govern relPath in every bucket
// of the lock that records it.
func frozenTargetsGovern(lock *lockfile.Lockfile, targets []string, relPath string) bool {
	for i := range lock.Dependencies {
		if _, ok := lock.Dependencies[i].DeployedHashes[relPath]; ok &&
			!deploy.TargetsGovernPath(targets, deploy.DependencyBucket, relPath) {
			return false
		}
	}
	if _, ok := lock.LocalDeployedHashes[relPath]; ok &&
		!deploy.TargetsGovernPath(targets, deploy.LocalBucket, relPath) {
		return false
	}
	return true
}

func copyMissingLocal(loader resolver.PackageLoader, marketplaces *marketplaceResolver, deps []*manifest.DependencyReference) error {
	_ = gitops.CleanStaleLocalCopyStages("apm_modules")
	for _, dep := range deps {
		if dep.LocalSourcePath == "" {
			continue
		}
		dir := filepath.Dir(filepath.Join("apm_modules", filepath.FromSlash(deploy.DepRefDir(dep))))
		_ = gitops.CleanStaleLocalCopyStagesIn("apm_modules", dir)
	}
	missing := slices.DeleteFunc(slices.Clone(deps), func(dep *manifest.DependencyReference) bool {
		_, err := os.Stat(filepath.Join("apm_modules", filepath.FromSlash(deploy.DepRefDir(dep))))
		return dep.LocalSourcePath == "" || err == nil
	})
	for _, dep := range missing {
		if err := marketplaces.admitLocal(dep); err != nil {
			return err
		}
	}
	marketplaces.noteAbsent(missing)
	for _, dep := range missing {
		if _, err := loader.LoadPackage(dep, ""); err != nil {
			return fmt.Errorf("frozen install: copy local package %s: %w", dep.LocalDeclaredPath, err)
		}
	}
	return nil
}

// run deploys what the lock pins and verifies the result. It runs after the
// registry and git sources of the lock are in apm_modules/. The deploy is
// tried in a temporary directory first, so a deploy that would not reproduce
// the lock fails with the deploy root as it was; the sources this run put in
// apm_modules/ stay, as the source step leaves them.
func (p *frozenDeployPlan) run(deps *installDeps, m *manifest.Manifest, lock *lockfile.Lockfile, targetFlag string) error {
	// deploy.Run finds the transitive dependencies in this list.
	result := &resolver.ResolutionResult{}
	for i := range lock.Dependencies {
		d := &lock.Dependencies[i]
		result.Deps = append(result.Deps, lockedResolvedDep(d))
	}
	var filter *deploy.SkillFilter
	subsets := effectiveSkillSubsets(m, nil, nil)
	addTransitiveSubsets(subsets, m, lock)
	if len(subsets) > 0 {
		filter = &deploy.SkillFilter{Subsets: subsets}
	}
	trialDir, err := os.MkdirTemp("", "apm-go-frozen-*")
	if err != nil {
		return fmt.Errorf("frozen install: create trial deploy directory: %w", err)
	}
	defer gitops.RemoveTemp(trialDir)
	// Whether a path is the user's is read in the real deploy root, so the
	// trial leaves out what the deploy in place leaves.
	managed := lockManaged(lock, ".")
	managed.NoAdopt = true
	trial, err := deploy.Run(p.targets, ".", m, result, filter, trialDir, managed, deploy.WithStop(gitops.Interrupted))
	if err == nil {
		err = errors.Join(trial.Unfinished, writeFailuresError(trial.WriteErrors, "Nothing is installed: the trial deploy in the temporary directory failed."))
	}
	if err == nil && trial.MCPFailure != nil {
		// The deploy in place would write no MCP config either.
		err = fmt.Errorf("frozen install: %w", trial.MCPFailure)
	} else if err == nil {
		if err = frozenDeployMatchesLock(trial, lock); err == nil {
			err = p.missingDeployed(trial, lock)
		}
		if err == nil {
			_, err = p.planHooks(trial.Hooks, lock)
		}
		if err == nil {
			err = p.checkMissingMCP(trialDir)
		}
	} else {
		err = fmt.Errorf("frozen install: deploy: %w", err)
	}
	if err != nil {
		if trial != nil {
			warnFrozenDeploy(trial.Diags)
		}
		return err
	}

	inPlaceManaged := *managed
	inPlaceManaged.MCP = nil
	deployed, err := deploy.Run(p.targets, ".", m, result, filter, "", &inPlaceManaged)
	if err == nil {
		err = gitops.Stopped()
	}
	if err == nil {
		err = deployed.Unfinished
	}
	if err != nil {
		return fmt.Errorf("frozen install: deploy: %w", err)
	}
	if deployed.MCPFailure != nil {
		return fmt.Errorf("frozen install: %w", deployed.MCPFailure)
	}
	warnFrozenDeploy(deployed.Diags)

	if err := frozenDeployMatchesLock(deployed, lock); err != nil {
		return err
	}
	entries := mergedHooks(deployed.Hooks, lock)
	if len(deployed.WriteErrors) == 0 {
		if entries, err = p.planHooks(deployed.Hooks, lock); err != nil {
			return err
		}
	}
	out := deploy.ReconcileHooks(".", deploy.HookRequest{Entries: entries, Recorded: lock.HookConfigs, Keep: func(string, string) bool { return true }})
	if err := gitops.Stopped(); err != nil {
		return err
	}
	hookWrites, err := deploy.SplitWriteErrors(out.Err)
	if err != nil {
		return fmt.Errorf("frozen install: deploy: %w", err)
	}
	for _, d := range out.Diags {
		ux.Warn(os.Stderr, "%s", d)
	}
	after := othersInstalled
	if slices.ContainsFunc(deployed.WriteErrors, func(w *deploy.WriteError) bool { return deploy.NamesMCPConfig(w.Path) }) {
		after = othersInstalledBy(targetFlag)
	}
	if err := writeFailuresError(append(deployed.WriteErrors, hookWrites...), after); err != nil {
		return fmt.Errorf("frozen install: %w", err)
	}
	if hooks := deploy.CheckHooks(".", lock.HookConfigs); len(hooks) > 0 {
		return frozenHookError(hooks[0])
	}
	if viol := lockfile.VerifyDeployedState(lock, "."); len(viol) > 0 {
		return frozenViolationError(lock, viol[0].Path, viol[0].Expected, viol[0].Observed)
	}
	if err := p.checkMissingMCP("."); err != nil {
		return err
	}
	return nil
}

func (p *frozenDeployPlan) checkMissingMCP(root string) error {
	if len(p.missingMCP) == 0 {
		return nil
	}
	cache := map[string]map[string]bool{}
	for _, ms := range p.missingMCP {
		present, ok := cache[ms.target]
		if !ok {
			var err error
			present, err = deploy.MCPServersIn(root, ms.target)
			if err != nil {
				return fmt.Errorf("frozen install: %s: %w", deploy.MCPConfigLabel(ms.target), err)
			}
			cache[ms.target] = present
		}
		if !present[ms.name] {
			return fmt.Errorf("frozen install: MCP server %q missing from %s", ms.name, deploy.MCPConfigLabel(ms.target))
		}
	}
	return nil
}

func warnFrozenDeploy(diags []string) {
	for _, d := range diags {
		if kept, ok := strings.CutSuffix(d, deploy.RunAgainWithForce); ok {
			d = kept + "run 'apm-go install --force' to overwrite it." + lockfile.InstallNote("apm-go install --force")
		}
		ux.Warn(os.Stderr, "%s", d)
	}
}

// missingDeployed reports the first locked path with nothing at it that the
// deploy did not write in the bucket that records it, in VerifyDeployedState's
// order: deploying would leave it missing.
func (p *frozenDeployPlan) missingDeployed(deployed *deploy.DeployResult, lock *lockfile.Lockfile) error {
	check := func(key string, locked map[string]string) error {
		var written map[string]string
		if dr := deployed.PerDep[key]; dr != nil {
			written = dr.Hashes
		}
		for _, path := range slices.Sorted(maps.Keys(locked)) {
			if p.missing[path] && written[path] == "" {
				return frozenViolationError(lock, path, locked[path], "")
			}
		}
		return nil
	}
	for i := range lock.Dependencies {
		if err := check(lock.Dependencies[i].UniqueKey(), lock.Dependencies[i].DeployedHashes); err != nil {
			return err
		}
	}
	return check("", lock.LocalDeployedHashes)
}

// frozenDeployMatchesLock reports the first file this deploy wrote that the
// lock does not record with the same hash in the same bucket: the sources are
// not what the lock was written from. Buckets are in VerifyDeployedState's
// order, then the buckets the lock does not have; paths ascend in each.
func frozenDeployMatchesLock(deployed *deploy.DeployResult, lock *lockfile.Lockfile) error {
	check := func(key string, locked map[string]string) error {
		dr := deployed.PerDep[key]
		if dr == nil {
			return nil
		}
		hashes := dr.Hashes
		for _, path := range slices.Sorted(maps.Keys(hashes)) {
			written := hashes[path]
			if written == "" {
				continue
			}
			expected, ok := locked[path]
			if !ok {
				return frozenViolationError(lock, path, notInLockfile, written)
			}
			// The lock may record a bare hex digest (req-lk-016), so the
			// parsed digests are compared, as VerifyDeployedState does.
			algo, expectedHex, err := lockfile.ParseHashEnvelope(expected)
			_, writtenHex, _ := lockfile.ParseHashEnvelope(written)
			if err != nil || algo != "sha256" || expectedHex != writtenHex {
				return frozenViolationError(lock, path, expected, written)
			}
		}
		return nil
	}
	inLock := map[string]bool{"": true}
	for i := range lock.Dependencies {
		key := lock.Dependencies[i].UniqueKey()
		inLock[key] = true
		if err := check(key, lock.Dependencies[i].DeployedHashes); err != nil {
			return err
		}
	}
	if err := check("", lock.LocalDeployedHashes); err != nil {
		return err
	}
	for _, key := range slices.Sorted(maps.Keys(deployed.PerDep)) {
		if inLock[key] {
			continue
		}
		if err := check(key, nil); err != nil {
			return err
		}
	}
	return nil
}

// useLockedAliases gives each direct dependency the lock entry's alias, for a
// deploy that takes its packages from the lock: the alias names the directory
// below apm_modules the lock's packages are in, and a lock an apm-go before
// issue #151 wrote records none although apm.yml declares one.
func useLockedAliases(deps []*manifest.DependencyReference, lock *lockfile.Lockfile) {
	for _, d := range deps {
		if entry := lock.FindByKey(deploy.DepRefKey(d)); entry != nil {
			d.Alias = entry.Alias
		}
	}
}

// lockedResolvedDep is the dependency a lock entry records, for a deploy that
// takes its packages from the lock (a frozen install, the uninstall
// hand-over).
func lockedResolvedDep(d *lockfile.LockedDep) resolver.ResolvedDep {
	return resolver.ResolvedDep{
		Key:               d.UniqueKey(),
		Kind:              lockedKind(d),
		RepoURL:           d.RepoURL,
		Host:              d.Host,
		Port:              d.Port,
		ArtifactoryPrefix: d.RegistryPrefix,
		VirtualPath:       d.VirtualPath,
		Constraint:        d.Constraint,
		ResolvedTag:       d.ResolvedTag,
		ResolvedRef:       d.ResolvedRef,
		Commit:            d.ResolvedCommit,
		Depth:             d.Depth,
		ResolvedBy:        d.ResolvedBy,
		TargetSubset:      d.TargetSubset,
		Alias:             d.Alias,
		Insecure:          d.IsInsecure,
		AllowInsecure:     d.AllowInsecure,
	}
}

func useDeclaredScheme(ref *manifest.DependencyReference, row *lockfile.LockedDep, m *manifest.Manifest, lock *lockfile.Lockfile) {
	declares := func(d *manifest.DependencyReference, row *lockfile.LockedDep) bool {
		return !d.SchemeUnknown && deploy.DepRefKey(d) == row.UniqueKey() && hostLabel(d) == hostLabel(ref)
	}
	for range lock.Dependencies {
		parent := lock.FindByKey(row.ResolvedBy)
		if row.ResolvedBy == "" || parent == nil || parent.RepoURL != row.RepoURL || slices.ContainsFunc(allDirectDeps(m), func(d *manifest.DependencyReference) bool { return declares(d, row) }) {
			break
		}
		row = parent
	}
	for _, d := range allDirectDeps(m) {
		if declares(d, row) {
			if d.Scheme == "ssh" || d.Scheme == "git" {
				ref.Scheme, ref.SSHUser = d.Scheme, d.SSHUser
			}
			return
		}
	}
	ref.SchemeUnknown = row.DiscoveredVia != ""
}
