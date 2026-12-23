package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/archive"
	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/marketplace"
	"github.com/apm-go/apm/internal/registry"
	"github.com/apm-go/apm/internal/resolver"
	"github.com/apm-go/apm/internal/ux"
)

func runUpdateDryRun(m *manifest.Manifest, existingLock *lockfile.Lockfile, deps *installDeps, pkg string, resolverCfg resolver.ResolverConfig) error {
	scratch, err := os.MkdirTemp("", "apm-go-update-dry-run-*")
	if err != nil {
		return fmt.Errorf("update --dry-run: create scratch directory: %w", err)
	}
	defer os.RemoveAll(scratch)
	run := &updateDryRun{
		m: m, existingLock: existingLock, pkg: pkg, force: deps.force,
		modulesDir: filepath.Join(scratch, "apm_modules"), root: filepath.Join(scratch, "project"),
	}
	if err := os.Mkdir(run.root, 0o755); err != nil {
		return fmt.Errorf("update --dry-run: create scratch directory: %w", err)
	}
	if err := run.preview(deps, resolverCfg); err != nil {
		return projectPathsError(err, scratch)
	}
	return nil
}

type updateDryRun struct {
	m                *manifest.Manifest
	existingLock     *lockfile.Lockfile
	pkg              string
	force            bool
	modulesDir, root string
}

func (r *updateDryRun) preview(deps *installDeps, resolverCfg resolver.ResolverConfig) error {
	oldLock := &lockfile.Lockfile{}
	if r.existingLock != nil {
		oldLock = r.existingLock
	}
	gitLoader := newGitPackageLoader(r.modulesDir)
	regLoader := &registry.Loader{
		Registries:      r.m.Registries,
		DefaultRegistry: r.m.DefaultRegistry,
		ModulesDir:      r.modulesDir,
		Next:            gitLoader,
		MaxBytes:        deps.maxArchiveBytes,
		MaxEntries:      deps.maxEntries,
	}
	insecure := updateInsecureLoader(r.m, regLoader)
	tags := newTagCommits(deps.tags)
	remote := remoteChangeLoader{next: insecure, lock: r.existingLock, scope: newUpdateScope(r.m, r.existingLock, r.pkg), tags: tags}
	if pinner, ok := gitLoader.(interface{ PinCheckout(string, gitops.Pin) }); ok {
		remote.pin = pinner.PinCheckout
	}
	loader := checkoutCopyLoader{next: remote, modulesDir: r.modulesDir, cleared: directGitSemverUpdateScope(r.m, r.pkg)}

	var result *resolver.ResolutionResult
	var err error
	if r.pkg == "" {
		result, err = resolver.PlanFullUpdate(r.m, r.existingLock, tags, loader, resolverCfg)
	} else {
		result, err = resolver.PlanScopedUpdate(r.m, oldLock, tags, loader, resolverCfg, r.pkg, false)
	}
	if err != nil {
		return fmt.Errorf("update --dry-run: %w", err)
	}
	if err := insecure.reportInsecure(result.Deps); err != nil {
		return err
	}
	provenance := make(map[string]*marketplace.Provenance)
	mergeMarketplaceProvenance(provenance, result.MarketplaceProvenance)
	subsets := effectiveSkillSubsets(r.m, nil, nil)
	newLock, err := buildLockfile(result, r.existingLock, regLoader, subsets, nil, nil, false, provenance, localDirectDeps(r.m), r.modulesDir)
	if err != nil {
		return err
	}

	prevLock := oldLock
	if r.existingLock != nil {
		prevLock = lockUnderCurrentKeys(r.existingLock, r.m)
	}
	planned := slices.Clone(plannedDeps(newLock, result, r.pkg))
	chosen := resolveInstallTargets("", r.m.Target)
	if (len(result.Deps) > 0 || len(r.m.MCPServers)+len(r.m.MCPDevServers) > 0) && len(chosen.targets) == 0 {
		printUpdatePlan(updatePlan(prevLock, planned, nil))
		for _, d := range chosen.diags {
			ux.Warn(os.Stdout, "%s", d)
		}
		ux.Warn(os.Stdout, "no deployment target detected; 'apm-go update' will stop here until a target is set (add targets: to apm.yml, or create a harness marker such as .claude/)")
		return nil
	}
	outcome, err := r.trial(result, newLock, prevLock, subsets, chosen.targets)
	if err != nil {
		printUpdatePlan(updatePlan(prevLock, planned, nil))
		return err
	}
	rows := r.rows(prevLock, newLock, planned, outcome)
	printUpdatePlan(rows)
	if outcome.mcpFailure != nil {
		return outcome.mcpFailure
	}
	if len(rows) == 0 {
		ux.Info(os.Stdout, upToDate)
	}
	return nil
}

type dryRunOutcome struct {
	targets    []string
	orphans    []lockfile.LockedDep
	moduleDirs []string
	rewritten  []string
	mcpFailure error
}

func (r *updateDryRun) trial(result *resolver.ResolutionResult, newLock, prevLock *lockfile.Lockfile, subsets map[string][]string, targets []string) (*dryRunOutcome, error) {
	out := &dryRunOutcome{targets: targets}
	for i := range result.Deps {
		out.moduleDirs = append(out.moduleDirs, result.Deps[i].ModuleDir())
	}
	slices.Sort(out.moduleDirs)
	var only map[string]bool
	if r.pkg != "" {
		only = listedDeps(result, map[string]bool{r.pkg: true}, true)
		delete(only, "")
	}
	if r.existingLock != nil {
		out.orphans = orphanDeps(prevLock, newLock)
	}
	kept := out.orphans
	if only != nil {
		out.orphans = nil
	}
	var failed, refused map[string]bool
	if len(targets) > 0 {
		r.copyDeployed()
		var filter *deploy.SkillFilter
		if len(subsets) > 0 {
			filter = &deploy.SkillFilter{Subsets: subsets}
		}
		opts := []deploy.RunOption{deploy.WithOnly(only), deploy.WithModulesDir(r.modulesDir)}
		if r.force {
			opts = append(opts, deploy.WithForce())
		}
		deployed, err := deploy.Run(targets, ".", r.m, result, filter, r.root, lockManaged(r.existingLock, "."), opts...)
		if err == nil {
			err = deployed.Unfinished
		}
		if err != nil {
			return nil, fmt.Errorf("deploy: %w", err)
		}
		if err := refuseLinkedPaths(deployed); err != nil {
			return nil, fmt.Errorf("deploy: %w", err)
		}
		failed, refused = deployed.FailedBuckets, rejectedSet(deployed.RejectedPaths)
		recordDeployed(newLock, prevLock, deployed, only)
		if deployed.MCPFailure != nil {
			out.mcpFailure = deployed.MCPFailure
			keepMCPState(newLock, r.existingLock)
		} else if len(deployed.MCPProvenance) > 0 {
			recordDeployedMCP(newLock, r.m, deployed)
		}
		cleanup := cleanStaleDeployments(r.m, prevLock, r.existingLock, newLock, kept, deployed, targets, only, r.root)
		if only == nil {
			kept = cleanup.orphans.kept
		}
		if out.mcpFailure == nil {
			if err := removeStaleMCPServers(".", r.root, targets, deployed.DeclaredMCPServers, r.existingLock, func(string, string) {}); err != nil {
				out.mcpFailure = err
				addMCPState(newLock, r.existingLock)
			}
		}
		if out.rewritten, err = r.rewritten(refused); err != nil {
			return nil, err
		}
	}
	mergeOldRecords(newLock, prevLock, r.existingLock, kept, failed, refused, targets, r.root)
	newLock.PathTargets = pathTargets(newLock, r.existingLock, targets)
	return out, nil
}

func (r *updateDryRun) rows(prevLock, newLock *lockfile.Lockfile, planned []lockfile.LockedDep, outcome *dryRunOutcome) []planRow {
	changed := func(bucket deploy.DeployBucket, oldFiles []string, oldHashes map[string]string, newFiles []string, newHashes map[string]string) bool {
		return contentChanged(r.existingLock, outcome.targets, bucket, oldFiles, oldHashes, newFiles, newHashes)
	}
	rows := updatePlan(prevLock, planned, func(old, dep *lockfile.LockedDep) (planRow, bool) {
		if dep.Source != "local" {
			if old.ResolvedCommit == "" || dep.ResolvedCommit == "" || old.ResolvedCommit == dep.ResolvedCommit {
				return planRow{}, false
			}
			name := planName(dep)
			if version := lockedVersion(dep); version != "" {
				name += "#" + version
			}
			return planRow{ux.SymbolUpdate, fmt.Sprintf("%s (%s -> %s)", name, shortCommit(old.ResolvedCommit), shortCommit(dep.ResolvedCommit))}, true
		}
		differs := packageInstalled(dep.ModuleDir()) && r.copyDiffers(dep.ModuleDir())
		if now := newLock.FindByKey(dep.UniqueKey()); !differs && now != nil {
			differs = changed(deploy.DependencyBucket, old.DeployedFiles, old.DeployedHashes, now.DeployedFiles, now.DeployedHashes)
		}
		return planRow{ux.SymbolUpdate, planName(dep) + " (local files changed)"}, differs
	})
	if changed(deploy.LocalBucket, prevLock.LocalDeployedFiles, prevLock.LocalDeployedHashes, newLock.LocalDeployedFiles, newLock.LocalDeployedHashes) {
		rows = append(rows, planRow{ux.SymbolUpdate, "<project root> (local files changed)"})
	}
	for i := range outcome.orphans {
		rows = append(rows, planRow{ux.SymbolRemove, planName(&outcome.orphans[i]) + " (no longer in apm.yml)"})
	}
	if len(rows) > 0 {
		return rows
	}
	if r.existingLock == nil || !lockfile.IsSemanticEqual(r.existingLock, newLock) {
		return []planRow{{ux.SymbolUpdate, "apm.lock.yaml (would be updated)"}}
	}
	for _, dir := range outcome.moduleDirs {
		if r.copyDiffers(dir) {
			rows = append(rows, planRow{ux.SymbolUpdate, "apm_modules/" + dir + " (would be rewritten)"})
		}
	}
	for _, f := range outcome.rewritten {
		rows = append(rows, planRow{ux.SymbolUpdate, f + " (would be rewritten)"})
	}
	return rows
}

func packageInstalled(moduleDir string) bool {
	info, err := os.Stat(filepath.Join("apm_modules", filepath.FromSlash(moduleDir)))
	return err == nil && info.IsDir()
}

func (r *updateDryRun) copyDiffers(moduleDir string) bool {
	before, errBefore := lockfile.ComputePackageHash(filepath.Join("apm_modules", filepath.FromSlash(moduleDir)))
	after, errAfter := lockfile.ComputePackageHash(filepath.Join(r.modulesDir, filepath.FromSlash(moduleDir)))
	return errBefore != nil || errAfter != nil || before != after || !packageInstalled(moduleDir)
}

func contentChanged(oldLock *lockfile.Lockfile, targets []string, bucket deploy.DeployBucket, oldFiles []string, oldHashes map[string]string, newFiles []string, newHashes map[string]string) bool {
	for f, hash := range newHashes {
		if old, ok := oldHashes[f]; ok && old != hash {
			return true
		}
	}
	recorded := managedPaths(oldLock)
	deployedBefore := func(target string) bool {
		if len(recorded) == 0 {
			return true
		}
		for f := range recorded {
			if deploy.TargetsGovernPath([]string{target}, deploy.DependencyBucket, f) || deploy.TargetsGovernPath([]string{target}, deploy.LocalBucket, f) {
				return true
			}
		}
		return false
	}
	onlyIn := func(files, others []string) bool {
		for _, f := range files {
			if slices.Contains(others, f) || deploy.IsMCPConfigPath(f) {
				continue
			}
			for _, t := range targets {
				if deploy.TargetsGovernPath([]string{t}, bucket, f) && deployedBefore(t) {
					return true
				}
			}
		}
		return false
	}
	return onlyIn(newFiles, oldFiles) || onlyIn(oldFiles, newFiles)
}

func shortCommit(commit string) string {
	return commit[:min(8, len(commit))]
}

func (r *updateDryRun) copyDeployed() {
	paths := deploy.MCPConfigPaths()
	for f := range managedPaths(r.existingLock) {
		if archive.ContainedKey(".", f) && !deploy.TakenOver(".", f) {
			paths = append(paths, f)
		}
	}
	for _, f := range paths {
		src, dst := filepath.FromSlash(f), filepath.Join(r.root, filepath.FromSlash(f))
		info, err := os.Stat(src)
		if err != nil {
			continue
		}
		if info.IsDir() {
			_ = os.MkdirAll(dst, 0o755)
			continue
		}
		if data, err := os.ReadFile(src); err == nil {
			_ = os.MkdirAll(filepath.Dir(dst), 0o755)
			_ = os.WriteFile(dst, data, 0o600)
		}
	}
}

func (r *updateDryRun) rewritten(refused map[string]bool) ([]string, error) {
	var paths []string
	err := filepath.WalkDir(r.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(r.root, p)
		if err != nil {
			return err
		}
		f := filepath.ToSlash(rel)
		if refused[f] {
			return nil
		}
		want, err := lockfile.HashDeployedFile(p)
		if err != nil {
			return err
		}
		skill := deploy.SkillDirOf(f)
		if got, err := lockfile.HashDeployedFile(rel); err == nil && got == want && !isSymlink(skill) {
			return nil
		}
		if skill != "" {
			f = skill
		}
		if !slices.Contains(paths, f) {
			paths = append(paths, f)
		}
		return nil
	})
	return paths, err
}

func isSymlink(rel string) bool {
	if rel == "" {
		return false
	}
	info, err := os.Lstat(filepath.FromSlash(rel))
	return err == nil && info.Mode()&os.ModeSymlink != 0
}

func refuseLinkedPaths(deployed *deploy.DeployResult) error {
	for key, dr := range deployed.PerDep {
		var files []string
		for _, f := range dr.Files {
			skill := deploy.SkillDirOf(f)
			var err error
			switch {
			case skill == "":
				err = deploy.CheckDeployWrite(".", f)
			case !isSymlink(skill):
				err = deploy.CheckDeployPath(".", f)
			}
			if err == nil {
				files = append(files, f)
				continue
			}
			var outside *archive.ContainmentError
			switch {
			case !errors.As(err, &outside), skill != "", strings.HasSuffix(f, ".json"):
				if deployed.FailedBuckets == nil {
					deployed.FailedBuckets = map[string]bool{}
				}
				deployed.FailedBuckets[key] = true
			case strings.Contains(f, "/rules/"), strings.HasPrefix(f, ".github/instructions/"):
				return outside
			}
			if deployed.RejectedPaths == nil {
				deployed.RejectedPaths = map[string][]string{}
			}
			deployed.RejectedPaths[key] = append(deployed.RejectedPaths[key], f)
			delete(dr.Hashes, f)
		}
		dr.Files = files
	}
	return nil
}

type checkoutCopyLoader struct {
	next       resolver.PackageLoader
	modulesDir string
	cleared    []string
}

func (l checkoutCopyLoader) LoadPackage(ref *manifest.DependencyReference, resolvedRef string) (*manifest.Manifest, error) {
	dir := deploy.DepRefDir(ref)
	if dir != "" && ref.LocalSourcePath == "" && !ref.IsLocal && ref.Source != "registry" && ref.VirtualPath == "" && !slices.Contains(l.cleared, dir) {
		if err := l.copyCheckout(dir, ref.Alias); err != nil {
			return nil, err
		}
	}
	return l.next.LoadPackage(ref, resolvedRef)
}

func (l checkoutCopyLoader) copyCheckout(dir, alias string) error {
	src := filepath.Join("apm_modules", filepath.FromSlash(dir))
	if err := archive.CheckPackageDir("apm_modules", src, alias); err != nil {
		return err
	}
	dst := filepath.Join(l.modulesDir, filepath.FromSlash(dir))
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	if info, err := os.Stat(filepath.Join(src, ".git")); err != nil || !info.IsDir() {
		return nil
	}
	if err := os.CopyFS(dst, os.DirFS(src)); err != nil {
		return os.RemoveAll(dst)
	}
	return nil
}

func projectPathsError(err error, scratch string) error {
	project, absErr := filepath.Abs(".")
	if absErr != nil {
		return err
	}
	text := err.Error()
	replace := func(scratch, project string) {
		for _, spell := range []func(string) string{
			func(p string) string { return p },
			filepath.ToSlash,
			func(p string) string { return strings.ReplaceAll(p, `\`, `\\`) },
		} {
			for _, dir := range []string{filepath.Join(scratch, "project"), scratch} {
				text = strings.ReplaceAll(text, "'"+spell(dir), "'"+spell(project))
				text = strings.ReplaceAll(text, spell(dir+string(filepath.Separator)), "")
				text = strings.ReplaceAll(text, spell(dir), spell(project))
			}
		}
	}
	realScratch, scratchErr := archive.RealPath(scratch)
	realProject, projectErr := archive.RealPath(project)
	if scratchErr == nil && projectErr == nil {
		replace(realScratch, realProject)
	}
	replace(scratch, project)
	if text == err.Error() {
		return err
	}
	return &projectPathError{text: text, err: err}
}

type projectPathError struct {
	text string
	err  error
}

func (e *projectPathError) Error() string { return e.text }
func (e *projectPathError) Unwrap() error { return e.err }
