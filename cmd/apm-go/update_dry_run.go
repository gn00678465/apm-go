package main

import (
	"bytes"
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
	"github.com/apm-go/apm/internal/globalskill/projector"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/marketplace"
	"github.com/apm-go/apm/internal/registry"
	"github.com/apm-go/apm/internal/resolver"
	"github.com/apm-go/apm/internal/ux"
)

const serviceOnlyPreview = "[dry-run] would reconcile MCP/LSP configuration; no files written"

func runUpdateDryRun(m *manifest.Manifest, existingLock *lockfile.Lockfile, deps *installDeps, marketplaces *marketplaceResolver, provenance map[string]*marketplace.Provenance, resolveDirect func() (string, error), serviceOnly bool) error {
	scratch, err := os.MkdirTemp("", "apm-go-update-dry-run-*")
	if err != nil {
		return fmt.Errorf("update --dry-run: create scratch directory: %w", err)
	}
	restoreTemp := useTempDir(scratch)
	defer func() {
		restoreTemp()
		if err := gitops.RemoveTemp(scratch); err != nil {
			ux.Warn(os.Stdout, "could not remove the temporary directory %s: %v; delete it by hand", scratch, err)
		}
	}()
	run := &updateDryRun{
		m: m, existingLock: existingLock, provenance: provenance, resolveDirect: resolveDirect, force: deps.force, serviceOnly: serviceOnly,
		modulesDir: filepath.Join(scratch, "apm_modules"), root: filepath.Join(scratch, "project"),
		clones: map[string]bool{}, copied: map[string]bool{}, reused: map[string]bool{},
	}
	if err := os.Mkdir(run.root, 0o755); err != nil {
		return fmt.Errorf("update --dry-run: create scratch directory: %w", err)
	}
	if err := run.preview(deps, marketplaces); err != nil {
		return projectPathsError(err, scratch)
	}
	return nil
}

func useTempDir(dir string) (restore func()) {
	var undo []func()
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		old, set := os.LookupEnv(name)
		os.Setenv(name, dir)
		undo = append(undo, func() {
			if set {
				os.Setenv(name, old)
			} else {
				os.Unsetenv(name)
			}
		})
	}
	return func() {
		for _, f := range undo {
			f()
		}
	}
}

type updateDryRun struct {
	m                *manifest.Manifest
	existingLock     *lockfile.Lockfile
	provenance       map[string]*marketplace.Provenance
	resolveDirect    func() (string, error)
	pkg              string
	force            bool
	serviceOnly      bool
	modulesDir, root string

	clones, copied, reused map[string]bool

	left leftModules
}

func (r *updateDryRun) preview(deps *installDeps, marketplaces *marketplaceResolver) error {
	oldLock := &lockfile.Lockfile{}
	if r.existingLock != nil {
		oldLock = r.existingLock
	}
	var err error
	if r.left, err = decidedByStopped(r.m, r.existingLock); err != nil {
		return fmt.Errorf("update --dry-run: %w", err)
	}
	marketplaces.left = r.left
	if r.pkg, err = r.resolveDirect(); err != nil {
		return err
	}
	if r.left, err = leftByStopped(r.m, r.existingLock); err != nil {
		return fmt.Errorf("update --dry-run: %w", err)
	}
	marketplaces.left = r.left
	gitLoader := newGitPackageLoader(r.modulesDir)
	regLoader := &registry.Loader{
		Registries:      r.m.Registries,
		DefaultRegistry: r.m.DefaultRegistry,
		ModulesDir:      r.modulesDir,
		Next:            gitLoader,
		MaxBytes:        deps.maxArchiveBytes,
		MaxEntries:      deps.maxEntries,
		LockedHash:      lockedArchiveHash(r.existingLock),
	}
	copies := checkoutCopyLoader{next: regLoader, pins: map[string]gitops.Pin{}, run: r, cleared: directGitSemverUpdateScope(r.m, r.pkg)}
	if pinner, ok := gitLoader.(interface{ PinCheckout(string, gitops.Pin) }); ok {
		copies.pin = pinner.PinCheckout
	}
	insecure := updateInsecureLoader(r.m, copies)
	tags := newTagCommits(deps.tags)
	proxy := newProxyTracker()
	loader := remoteChangeLoader{
		next: insecure, lock: r.existingLock, scope: newUpdateScope(r.m, r.existingLock, r.pkg), tags: tags, proxy: proxy,
		checkoutDir: func(dir string) string {
			if slices.Contains(copies.cleared, dir) {
				return ""
			}
			return r.left.at(filepath.Join("apm_modules", filepath.FromSlash(dir)))
		},
	}
	if copies.pin != nil {
		loader.pin = copies.pinCheckout
	}

	resolverCfg := marketplaces.config(regLoader)
	resolverCfg.LoadedCommit = loadedCommit(regLoader, r.modulesDir)
	var result *resolver.ResolutionResult
	if r.pkg == "" {
		result, err = resolver.PlanFullUpdate(r.m, r.existingLock, tags, loader, resolverCfg)
	} else {
		result, err = resolver.PlanScopedUpdate(r.m, oldLock, tags, loader, resolverCfg, r.pkg, false)
	}
	if err != nil {
		return withoutPrefixOfMarketplaces("update --dry-run", err)
	}
	if err := insecure.reportInsecure(result.Deps); err != nil {
		return err
	}
	marketplaces.addProvenance(r.provenance, result.MarketplaceProvenance)
	subsets := effectiveSkillSubsets(r.m, nil, nil)
	offered, err := skillsOffered(result.Deps, r.provenance, r.modulesDir)
	if err != nil {
		return fmt.Errorf("update --dry-run: %w", err)
	}
	applyOfferedSkills(subsets, offered, r.m, result.Deps, skillRequest{})
	newLock, err := buildLockfile(result, r.existingLock, regLoader, subsets, nil, nil, false, r.provenance, marketplaces.localDeps(r.m), r.modulesDir)
	if err != nil {
		return err
	}
	proxy.applyKeptRemotes(newLock)

	if err := gitops.Stopped(); err != nil {
		return err
	}
	prevLock := oldLock
	if r.existingLock != nil {
		prevLock = lockUnderCurrentKeys(r.existingLock, r.m)
	}
	planned := slices.Clone(plannedDeps(newLock, result, r.pkg))
	chosen := resolveInstallTargets("", r.m.Target)
	if r.serviceOnly && len(chosen.targets) == 0 {
		ux.Info(os.Stdout, serviceOnlyPreview)
		return nil
	}
	if (len(result.Deps) > 0 || len(r.m.MCPServers)+len(r.m.MCPDevServers) > 0) && len(chosen.targets) == 0 {
		printUpdatePlan(updatePlan(prevLock, planned, nil))
		printUpdateProxyWarnings(proxy)
		for _, d := range chosen.diags {
			ux.Warn(os.Stdout, "%s", d)
		}
		ux.Warn(os.Stdout, "no deployment target detected; 'apm-go update' will stop here until a target is set (add targets: to apm.yml, or create a harness marker such as .claude/)")
		return nil
	}
	outcome, err := r.trial(result, newLock, prevLock, subsets, chosen.targets)
	if ierr := gitops.Interrupted(); ierr != nil {
		return ierr
	}
	if r.serviceOnly {
		ux.Info(os.Stdout, serviceOnlyPreview)
		if err != nil {
			return err
		}
		return errors.Join(outcome.mcpFailure, writeFailuresError(outcome.writeErrors, nothingWritten))
	}
	if err != nil {
		printUpdatePlan(updatePlan(prevLock, planned, nil))
		return err
	}
	rows := r.rows(prevLock, newLock, planned, outcome)
	if err := gitops.Stopped(); err != nil {
		return err
	}
	printUpdatePlan(rows)
	printUpdateProxyWarnings(proxy)
	if err := errors.Join(outcome.mcpFailure, writeFailuresError(outcome.writeErrors, nothingWritten)); err != nil {
		return err
	}
	if len(rows) == 0 {
		if n := proxy.skippedCount(); n > 0 {
			ux.Info(os.Stdout, "%s", noUpdatesProxySkipped(n))
		} else {
			ux.Info(os.Stdout, upToDate)
		}
	}
	return nil
}

type dryRunOutcome struct {
	hookSource string
	targets    []string
	orphans    []lockfile.LockedDep
	moduleDirs []string
	rewritten  []string
	mcpFailure error

	writeErrors []*deploy.WriteError
}

func (r *updateDryRun) trial(result *resolver.ResolutionResult, newLock, prevLock *lockfile.Lockfile, subsets map[string][]string, targets []string) (*dryRunOutcome, error) {
	defer deploy.SetBeforeWrite(gitops.Interrupted)()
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
	oldPrev, oldLock := prevLock, r.existingLock
	if len(targets) > 0 {
		r.copyDeployed()
		var filter *deploy.SkillFilter
		if len(subsets) > 0 {
			filter = &deploy.SkillFilter{Subsets: subsets}
		}
		opts := []deploy.RunOption{deploy.WithOnly(only), deploy.WithModulesDir(r.modulesDir), deploy.WithStop(gitops.Interrupted)}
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
		for _, diag := range deployed.CaseConflicts {
			ux.Warn(os.Stderr, "%s", diag.Warning)
		}
		if err := refuseLinkedPaths(deployed); err != nil {
			return nil, fmt.Errorf("deploy: %w", err)
		}
		hooks := reconcileHooks(r.m, prevLock, newLock, deployed, targets, only, r.root)
		hookWrites, err := deploy.SplitWriteErrors(hooks.Err)
		if err != nil {
			return nil, fmt.Errorf("deploy: %w", err)
		}
		deployed.WriteErrors = append(deployed.WriteErrors, hookWrites...)
		failed, refused = deployed.FailedBuckets, keptPaths(deployed)
		out.hookSource = deployed.HookSource
		oldPrev, oldLock = withoutHookFiles(prevLock, hooks.Blocked), withoutHookFiles(r.existingLock, hooks.Blocked)
		if r.existingLock != nil {
			kept = orphanDeps(oldPrev, newLock)
		}
		recordDeployed(newLock, prevLock, deployed, only)
		if deployed.MCPFailure != nil {
			out.mcpFailure = deployed.MCPFailure
			keepMCPState(newLock, r.existingLock)
		} else {
			recordDeployedMCP(newLock, r.existingLock, r.m, deployed, targets, r.root)
		}
		cleanup := cleanStaleDeployments(r.m, oldPrev, oldLock, newLock, kept, deployed, targets, only, r.root)
		if only == nil {
			kept = cleanup.orphans.kept
		}
		if out.mcpFailure == nil {
			if err := removeStaleMCPServers(".", r.root, targets, deployed.DeclaredMCPServers, r.existingLock, func(string, string) {}); err != nil {
				out.mcpFailure = err
				addMCPState(newLock, r.existingLock, r.root)
			}
		}
		if out.rewritten, err = r.rewritten(refused); err != nil {
			return nil, err
		}
		if out.writeErrors, err = r.unwritable(refused); err != nil {
			return nil, err
		}
		out.writeErrors = append(out.writeErrors, deployed.WriteErrors...)
	}
	mergeOldRecords(newLock, oldPrev, oldLock, kept, failed, refused, targets, r.root)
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
	if changed(deploy.LocalBucket, prevLock.LocalDeployedFiles, prevLock.LocalDeployedHashes, newLock.LocalDeployedFiles, newLock.LocalDeployedHashes) ||
		hooksChanged(prevLock, newLock, outcome.hookSource) {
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
	for _, store := range r.left.stores {
		rows = append(rows, planRow{ux.SymbolRemove, filepath.ToSlash(store) + " (left by a command that was stopped)"})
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
	if r.reused[moduleDir] {
		return false
	}
	sub := filepath.FromSlash(moduleDir)
	return treesDiffer(filepath.Join("apm_modules", sub), filepath.Join(r.modulesDir, sub), r.clones[moduleDir])
}

func treesDiffer(a, b string, skipRootGit bool) bool {
	inA, errA := treeEntries(a, skipRootGit)
	inB, errB := treeEntries(b, skipRootGit)
	if errA != nil || errB != nil || len(inA) != len(inB) {
		return true
	}
	for rel, entry := range inA {
		other, ok := inB[rel]
		if !ok || !sameEntryMode(entry, other) {
			return true
		}
		switch pathA, pathB := filepath.Join(a, rel), filepath.Join(b, rel); {
		case entry.Type()&fs.ModeSymlink != 0:
			toA, errA := os.Readlink(pathA)
			toB, errB := os.Readlink(pathB)
			if errA != nil || errB != nil || toA != toB {
				return true
			}
		case entry.Type().IsRegular() && !sameBytes(pathA, pathB):
			return true
		}
	}
	return false
}

func treeEntries(root string, skipRootGit bool) (map[string]fs.DirEntry, error) {
	entries := map[string]fs.DirEntry{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if skipRootGit && rel == ".git" {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		entries[rel] = d
		return nil
	})
	return entries, err
}

func sameEntryMode(a, b fs.DirEntry) bool {
	infoA, errA := a.Info()
	infoB, errB := b.Info()
	return errA == nil && errB == nil && infoA.Mode() == infoB.Mode()
}

func sameMode(a, b string) bool {
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	return errA == nil && errB == nil && infoA.Mode() == infoB.Mode()
}

func sameBytes(a, b string) bool {
	dataA, errA := os.ReadFile(a)
	dataB, errB := os.ReadFile(b)
	return errA == nil && errB == nil && bytes.Equal(dataA, dataB)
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
	paths := append(deploy.MCPConfigPaths(), deploy.HookFilePaths()...)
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
			_ = os.Chmod(dst, info.Mode().Perm())
		}
	}
}

func (r *updateDryRun) rewritten(refused map[string]bool) ([]string, error) {
	refusedSkills := map[string]bool{}
	for f := range refused {
		refusedSkills[deploy.SkillDirOf(f)] = true
	}
	var paths []string
	err := filepath.WalkDir(r.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(r.root, p)
		if err != nil {
			return err
		}
		f := filepath.ToSlash(rel)
		skill := deploy.SkillDirOf(f)
		switch {
		case d.IsDir():
			if skill == "" || refusedSkills[skill] {
				return nil
			}
			if info, err := os.Stat(rel); err == nil && info.IsDir() {
				return nil
			}
		case refused[f]:
			return nil
		case sameBytes(p, rel) && sameMode(p, rel) && !isSymlink(skill) && (skill == "" || !isSymlink(f)):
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

func (r *updateDryRun) unwritable(refused map[string]bool) ([]*deploy.WriteError, error) {
	var out []*deploy.WriteError
	err := filepath.WalkDir(r.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(r.root, p)
		if err != nil {
			return err
		}
		if f := filepath.ToSlash(rel); !refused[f] && !sameBytes(p, rel) && !isSymlink(deploy.SkillDirOf(f)) {
			writes, rest := deploy.SplitWriteErrors(deploy.CheckWritable(".", f))
			out = append(out, writes...)
			return rest
		}
		return nil
	})
	return out, err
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
	next    resolver.PackageLoader
	pin     func(dir string, pin gitops.Pin)
	pins    map[string]gitops.Pin
	run     *updateDryRun
	cleared []string
}

func (l checkoutCopyLoader) pinCheckout(dir string, pin gitops.Pin) {
	l.pins[dir] = pin
	l.pin(dir, pin)
}

func (l checkoutCopyLoader) LoadPackage(ref *manifest.DependencyReference, resolvedRef string) (*manifest.Manifest, error) {
	if source := ref.LocalSourcePath; source != "" {
		moved := *ref
		moved.LocalSourcePath = l.run.left.readFrom(source)
		m, err := l.next.LoadPackage(&moved, resolvedRef)
		return m, atPath(err, moved.LocalSourcePath, source)
	}
	dir := deploy.DepRefDir(ref)
	if dir != "" && !ref.IsLocal && ref.Source != "registry" {
		l.run.clones[dir] = normalizeDeployPath(ref.VirtualPath) == "."
		if l.pin != nil && (ref.VirtualPath == "" || l.pins[dir].Locked) && !slices.Contains(l.cleared, dir) {
			if err := l.offerCheckout(dir, ref.Alias); err != nil {
				return nil, err
			}
		}
	}
	return l.next.LoadPackage(ref, resolvedRef)
}

func (l checkoutCopyLoader) offerCheckout(dir, alias string) error {
	installed := filepath.Join("apm_modules", filepath.FromSlash(dir))
	if err := archive.CheckPackageDir("apm_modules", installed, alias); err != nil {
		return err
	}
	dst := filepath.Join(l.run.modulesDir, filepath.FromSlash(dir))
	src := l.run.left.at(installed)
	if src == "" || pathExists(dst) && !l.run.copied[dir] {
		return nil
	}
	l.run.copied[dir], l.run.reused[dir] = false, false
	pin := l.pins[dir]
	pin.Checkout = src
	pin.Take = func() error {
		if !pathExists(dst) {
			if err := copyCheckout(src, dst); err != nil {
				return fmt.Errorf("copy %s: %w", src, err)
			}
		}
		l.run.copied[dir], l.run.reused[dir] = true, src == installed
		return nil
	}
	l.pin(dir, pin)
	return nil
}

func copyCheckout(src, dst string) error {
	from, err := filepath.EvalSymlinks(src)
	if err != nil {
		return err
	}
	if from, err = filepath.Abs(from); err != nil {
		return err
	}
	return filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, p)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		switch {
		case d.IsDir():
			return os.MkdirAll(to, 0o755)
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			if inside, err := filepath.Rel(from, target); filepath.IsAbs(target) && err == nil && filepath.IsLocal(inside) {
				target = filepath.Join(dst, inside)
			}
			return projector.RecreateLink(p, to, target)
		case !d.Type().IsRegular():
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(to, data, info.Mode().Perm()|0o200)
	})
}

var pathSpellings = []func(string) string{
	func(p string) string { return p },
	filepath.ToSlash,
	func(p string) string { return strings.ReplaceAll(p, `\`, `\\`) },
}

func packagePathsError(err error, incoming, dir string) error {
	text := err.Error()
	for _, spell := range pathSpellings {
		text = strings.ReplaceAll(text, spell(incoming), spell(dir))
	}
	return &projectPathError{text: text, err: err}
}

func atPath(err error, from, path string) error {
	if err == nil || from == path {
		return err
	}
	return packagePathsError(err, from, path)
}

func projectPathsError(err error, scratch string) error {
	project, absErr := filepath.Abs(".")
	if absErr != nil {
		return err
	}
	text := err.Error()
	replace := func(scratch, project string) {
		for _, spell := range pathSpellings {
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
