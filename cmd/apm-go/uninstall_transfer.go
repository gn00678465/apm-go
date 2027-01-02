package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/resolver"
	"github.com/apm-go/apm/internal/ux"
)

// uninstallHandover holds the paths of the removed packages that a package
// which stays also deploys (issue #74). The lock records a shared path under
// the first-declared package only, so without this step uninstalling that
// package deletes a file the other one still provides.
//
// Only these paths are touched: deploying every remaining package in place
// would rewrite files the user changed in them. Oracle 0.33.0 picks the owner
// of a shared file in its own way. Removing a package that is not that owner
// gives the same result here; removing that owner deviates: Oracle deletes the
// file, redeploys the remaining packages to other targets, and records no
// owner for it (commands/uninstall/engine.py:1106-1419).
type uninstallHandover struct {
	hooks      []deploy.HookEntry
	hookSource string
	hookFiles  []deploy.HookEntry
	hookBytes  map[string][]byte
	trialDir   string
	// owner maps each handed-over lock path to the bucket that deploys it in
	// the trial: a lock key, or "" for the project's own content.
	owner map[string]string
	// hashes holds the trial's hash of each handed-over file; a skill
	// directory entry has none.
	hashes map[string]string
	// before holds the hash each handed-over file had on disk before the
	// removal; a path with nothing readable there has none.
	before map[string]string
	// order lists the buckets as install prints them: the direct dependencies
	// in the order apm.yml declares them, then the others in lock order, then
	// the project's own content.
	order []string
	// parentLinks holds, before the removal, each symlink on a handed-over
	// path above it and above a skill's directory (a project's .claude linked
	// elsewhere), by slash path, with its target. The removal deletes such a
	// link with the directories it leaves empty, so restore makes it again
	// before it puts the files back through it.
	parentLinks map[string]string
	// notes holds the trial's notes about the files it deployed; written,
	// the handed-over paths restore wrote.
	notes          []deploy.CommandNote
	written        map[string]bool
	refreshed      map[string]bool
	refreshedOld   map[string][]string
	refreshedPaths []string
	old            map[string]string
	root           string
	// refreshing holds the paths the refresh of a package's copy decides: each
	// goes to the bucket the trial gives it, with that bucket's content, and is
	// recorded under it alone. recorded holds every path the lock had before
	// the uninstall, the paths install writes over.
	refreshing map[string]bool
	recorded   map[string]bool
}

func planUninstallHandover(lock *lockfile.Lockfile, m *manifest.Manifest, removalKeys, refreshed map[string]bool, hookFiles []string) (*uninstallHandover, error) {
	// With no lock no package recorded a path to hand over.
	if lock == nil {
		return nil, nil
	}
	removed, _ := collectUninstallDeployedProvenance(lock, removalKeys)
	governed := slices.Concat(removed, hookFiles)
	var refreshedPaths []string
	refreshedOld := map[string][]string{}
	for key := range refreshed {
		if dep := lock.FindByKey(key); dep != nil {
			refreshedOld[key] = dep.DeployedFiles
			refreshedPaths = append(refreshedPaths, dep.DeployedFiles...)
		}
		for config, sources := range lock.HookConfigs {
			if sources[key] != "" {
				governed = append(governed, config)
			}
		}
	}
	governed = append(governed, refreshedPaths...)
	var targets []string
	for name := range deploy.Adapters {
		for _, p := range governed {
			if deploy.TargetsGovernPath([]string{name}, deploy.DependencyBucket, p) {
				targets = append(targets, name)
				break
			}
		}
	}
	if len(targets) == 0 {
		return nil, nil
	}
	sort.Strings(targets)

	// install hands deploy.Run the manifest with each local dependency under
	// its apm_modules key, the one a lock from before issue #50 names when it
	// has it; without that a local package loses its declaration order and its
	// skills: subset.
	useLockedMarketplaceRefs(m, lock)
	for _, d := range allDirectDeps(m) {
		normalizeLocalDep(d)
	}
	useLegacyLocalKeys(m, lock)
	useGitPathKeys(m, lock)
	useLockedAliases(allDirectDeps(m), lock)
	result := &resolver.ResolutionResult{}
	for i := range lock.Dependencies {
		d := &lock.Dependencies[i]
		if removalKeys[d.UniqueKey()] {
			continue
		}
		result.Deps = append(result.Deps, lockedResolvedDep(d))
	}
	var filter *deploy.SkillFilter
	subsets, _ := persistedSkillSubsets(m)
	addTransitiveSubsets(subsets, m, lock)
	if len(subsets) > 0 {
		filter = &deploy.SkillFilter{Subsets: subsets}
	}
	trialDir, err := os.MkdirTemp("", "apm-go-uninstall-*")
	if err != nil {
		return nil, err
	}
	h := &uninstallHandover{trialDir: trialDir, owner: map[string]string{}, hashes: map[string]string{}, before: map[string]string{}, parentLinks: map[string]string{}, written: map[string]bool{}, refreshed: refreshed, refreshedOld: refreshedOld, refreshedPaths: refreshedPaths, old: map[string]string{}}
	listed := map[string]bool{}
	for _, d := range allDirectDeps(m) {
		if key := deploy.DepRefKey(d); key != "" && !listed[key] {
			listed[key] = true
			h.order = append(h.order, key)
		}
	}
	for _, dep := range result.Deps {
		if !listed[dep.Key] {
			listed[dep.Key] = true
			h.order = append(h.order, dep.Key)
		}
	}
	h.order = append(h.order, "")
	trial, err := deploy.Run(targets, ".", m, result, filter, trialDir, lockManaged(lock, "."), deploy.WithStop(gitops.Interrupted))
	if err == nil {
		err = trial.Unfinished
	}
	if err != nil {
		h.close()
		return nil, err
	}
	h.notes, h.hooks, h.hookSource, h.hookFiles = trial.CommandNotes, trial.Hooks, trial.HookSource, trial.ChangedHooks
	h.hookBytes = map[string][]byte{}
	for _, e := range h.hookFiles {
		if data, err := os.ReadFile(filepath.FromSlash(e.Config)); err == nil {
			h.hookBytes[e.Config] = data
		}
	}

	deployedBy := map[string]string{}
	for key, dr := range trial.PerDep {
		files := dr.Files
		for _, f := range withSkillDirs(files) {
			deployedBy[f] = key
		}
	}
	bundled := slices.Collect(maps.Keys(lock.LocalBundleFiles))
	take := func(key, p string) {
		if lock.LocalBundleFiles[p] || len(newNames(".", []string{p}, bundled)) > 0 {
			return
		}
		h.owner[p] = key
		if hash, ok := trial.PerDep[key].Hashes[p]; ok {
			h.hashes[p] = hash
		}
	}
	trialName := func(p string) string {
		if _, ok := deployedBy[p]; !ok {
			for q := range deployedBy {
				if deploy.SameFile(".", p, q) {
					return q
				}
			}
		}
		return p
	}
	handOver := func(p string) {
		p = trialName(p)
		if dir := deploy.SkillDirOf(p); dir != "" {
			dir = trialName(dir)
			key, ok := deployedBy[dir]
			if !ok {
				return
			}
			take(key, dir)
			for _, f := range trial.PerDep[key].Files {
				if strings.HasPrefix(f, dir+"/") {
					take(key, f)
				}
			}
			return
		}
		if key, ok := deployedBy[p]; ok {
			take(key, p)
		}
	}
	for _, p := range removed {
		handOver(p)
	}
	h.refreshing = map[string]bool{}
	h.recorded = managedPaths(lock)
	if len(refreshed) > 0 {
		for _, p := range refreshedPaths {
			if _, ok := h.owner[p]; !ok {
				handOver(p)
			}
		}
		// The trial deploys to every target that governs a path of the old
		// record, a skill below .agents/skills to targets install does not
		// deploy to; a path the new copy adds is taken on the install's
		// targets alone.
		active := refreshTargets(lock, m)
		for key := range refreshed {
			if dr, ok := trial.PerDep[key]; ok {
				files := dr.Files
				for _, f := range withSkillDirs(files) {
					if deploy.TargetsGovernPath(active, deploy.DependencyBucket, f) {
						handOver(f)
					}
				}
			}
		}
		h.hooks = slices.DeleteFunc(h.hooks, func(e deploy.HookEntry) bool {
			target, _ := deploy.HookConfigTarget(e.Config)
			return refreshed[e.DepKey] && !slices.Contains(active, target)
		})
		for p, key := range h.owner {
			if refreshed[key] || slices.Contains(refreshedPaths, p) || anyBelow(refreshedPaths, p) {
				h.refreshing[p] = true
			}
		}
	}
	root := "."
	h.root = root
	for i := range lock.Dependencies {
		for p, hash := range lock.Dependencies[i].DeployedHashes {
			if _, ok := h.owner[p]; ok {
				h.old[p] = hash
			}
		}
	}
	for p, hash := range lock.LocalDeployedHashes {
		if _, ok := h.owner[p]; ok {
			h.old[p] = hash
		}
	}
	for p, key := range h.owner {
		// A refreshed package's files are written again, so the block counts
		// them integrated, as the Oracle cleans them before it redeploys
		// (commands/uninstall/cli.py:516-524,544-585).
		if hash, err := lockfile.HashDeployedFile(filepath.Join(root, filepath.FromSlash(p))); err == nil && !refreshed[key] {
			h.before[p] = hash
		}
		segs := strings.Split(p, "/")
		for i := 0; i < len(segs)-1 && (i == 0 || segs[i-1] != "skills"); i++ {
			rel := strings.Join(segs[:i+1], "/")
			if target, err := os.Readlink(filepath.Join(root, filepath.FromSlash(rel))); err == nil {
				h.parentLinks[rel] = target
			}
		}
	}
	return h, nil
}

// refreshTargets is the targets the next install deploys a refreshed package
// to. When the project's signals name several harnesses or none, that install
// is refused or deploys nowhere, so the targets are read from the lock: each
// target that alone governs a path it records (.claude/agents/x.md, not
// .agents/skills/x). With none, no path the new copy adds is taken.
func refreshTargets(lock *lockfile.Lockfile, m *manifest.Manifest) []string {
	if targets := resolveInstallTargets("", m.Target).targets; len(targets) > 0 {
		return targets
	}
	var targets []string
	note := func(bucket deploy.DeployBucket, p string) {
		var only []string
		for name := range deploy.Adapters {
			if deploy.TargetsGovernPath([]string{name}, bucket, p) {
				only = append(only, name)
			}
		}
		if len(only) == 1 && !slices.Contains(targets, only[0]) {
			targets = append(targets, only[0])
		}
	}
	for i := range lock.Dependencies {
		for _, p := range lock.Dependencies[i].DeployedFiles {
			note(deploy.DependencyBucket, p)
		}
	}
	for _, p := range lock.LocalDeployedFiles {
		note(deploy.LocalBucket, p)
	}
	for config := range lock.HookConfigs {
		note(deploy.LocalBucket, config)
	}
	sort.Strings(targets)
	return targets
}

func (h *uninstallHandover) close() {
	if h != nil {
		_ = gitops.RemoveTemp(h.trialDir)
	}
}

// restore puts the trial's entry at each handed-over path that has nothing
// on it under root. A path that is still there was kept by the removal (the
// user changed it, or it is the user's symlink) and is not written, except
// for a path the refresh decides that the lock recorded: its file or skill
// directory is replaced with the content of the bucket the trial gives it, as
// install writes over a recorded path (and as the Oracle cleans the package's
// files and redeploys every remaining package whatever the content, measured
// with Oracle 0.33.0 for a skill and an agent the user edited). A path that
// cannot be restored is reported and no longer handed over.
func (h *uninstallHandover) restore(root string) {
	if h == nil {
		return
	}
	links := make([]string, 0, len(h.parentLinks))
	for rel := range h.parentLinks {
		links = append(links, rel)
	}
	sort.Strings(links)
	var brokenLinks []string
	for _, rel := range links {
		dst := filepath.Join(root, filepath.FromSlash(rel))
		if _, err := os.Lstat(dst); !os.IsNotExist(err) {
			continue
		}
		if gitops.BeginWrite() != nil {
			return
		}
		err := os.MkdirAll(filepath.Dir(dst), 0o755)
		if err == nil {
			err = os.Symlink(h.parentLinks[rel], dst)
		}
		if err != nil {
			warnReintegrationSkipped(fmt.Errorf("restore symlink %s: %w", rel, err))
			brokenLinks = append(brokenLinks, rel)
		}
	}
	// A path a refreshed package's old copy deployed and its new copy does
	// not is removed, as the Oracle cleans every path of the package before
	// it deploys it again (commands/uninstall/cli.py:516-524).
	for _, key := range slices.Sorted(maps.Keys(h.refreshedOld)) {
		for _, p := range h.refreshedOld[key] {
			if _, kept := h.owner[p]; kept || atOrBelowAny(brokenLinks, p) {
				continue
			}
			if err := h.clearForRefresh(root, p); errors.Is(err, gitops.ErrInterrupted) {
				return
			} else if err != nil {
				warnReintegrationSkipped(fmt.Errorf("remove %s: %w", p, err))
			}
		}
	}
	paths := make([]string, 0, len(h.owner))
	for p := range h.owner {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		if atOrBelowAny(brokenLinks, p) {
			delete(h.owner, p)
			delete(h.hashes, p)
			continue
		}
		if h.refreshing[p] && h.wasRecorded(p) {
			if err := h.clearForRefresh(root, p); errors.Is(err, gitops.ErrInterrupted) {
				return
			} else if err != nil {
				warnReintegrationSkipped(fmt.Errorf("restore %s: %w", p, err))
				delete(h.owner, p)
				delete(h.hashes, p)
				continue
			}
		}
		_, statErr := os.Lstat(filepath.Join(root, filepath.FromSlash(p)))
		if err := restoreFromTrial(h.trialDir, root, p); errors.Is(err, gitops.ErrInterrupted) {
			return
		} else if err != nil {
			warnReintegrationSkipped(fmt.Errorf("restore %s: %w", p, err))
			delete(h.owner, p)
			delete(h.hashes, p)
		} else if os.IsNotExist(statErr) {
			h.written[p] = true
		}
	}
}

func (h *uninstallHandover) clearForRefresh(root, p string) error {
	segs := strings.Split(p, "/")
	for i := range segs {
		full := filepath.Join(root, filepath.Join(segs[:i+1]...))
		info, err := os.Lstat(full)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		last := i == len(segs)-1
		skillDir := i > 0 && segs[i-1] == "skills"
		if info.Mode()&os.ModeSymlink != 0 {
			switch {
			case skillDir && !last:
				// The skill's directory is a path of its own, cleared first.
				return nil
			case skillDir:
				// install replaces a symlink at a skill's directory by the
				// skill and writes nothing through it.
				if err := deploy.CheckDeployPath(root, p); err != nil {
					return err
				}
				return removeOnceWriting(full, os.Remove)
			case last:
				return nil
			case !last:
				continue
			}
		} else if !last {
			continue
		}
		if err := deploy.CheckDeployPath(root, p); err != nil {
			return err
		}
		switch {
		case info.Mode()&os.ModeSymlink != 0, info.Mode().IsRegular():
			return removeOnceWriting(full, os.Remove)
		case info.IsDir() && deploy.SkillDirOf(p) == p:
			return removeOnceWriting(full, os.RemoveAll)
		}
	}
	return nil
}

func removeOnceWriting(path string, remove func(string) error) error {
	if err := gitops.BeginWrite(); err != nil {
		return err
	}
	return remove(path)
}

func restoreFromTrial(trialDir, root, p string) error {
	segs := strings.Split(p, "/")
	for i := range segs {
		rel := filepath.Join(segs[:i+1]...)
		dst := filepath.Join(root, rel)
		info, err := os.Lstat(dst)
		if err == nil {
			isSkillDir := i > 0 && segs[i-1] == "skills"
			if info.Mode()&os.ModeSymlink != 0 && (i == len(segs)-1 || isSkillDir) {
				return nil
			}
			continue
		}
		if !os.IsNotExist(err) {
			return err
		}
		src := filepath.Join(trialDir, rel)
		sinfo, err := os.Lstat(src)
		if err != nil {
			return err
		}
		check := deploy.CheckDeployWrite
		if sinfo.Mode()&os.ModeSymlink != 0 {
			check = deploy.CheckDeployPath
		}
		if err := check(root, filepath.ToSlash(rel)); err != nil {
			return err
		}
		if err := gitops.BeginWrite(); err != nil {
			return err
		}
		switch {
		case sinfo.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(src)
			if err != nil {
				return err
			}
			return os.Symlink(target, dst)
		case sinfo.IsDir():
			if err := os.Mkdir(dst, sinfo.Mode().Perm()); err != nil {
				return err
			}
		default:
			return copyNewFile(src, dst, sinfo.Mode().Perm())
		}
	}
	return nil
}

func copyNewFile(src, dst string, perm os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// notHandedOver drops the handed-over paths from the removal's list, so they
// are not reported as cleaned.
func (h *uninstallHandover) notHandedOver(removed []string) []string {
	if h == nil || len(h.owner) == 0 {
		return removed
	}
	aliases := newNames(h.root, removed, slices.Collect(maps.Keys(h.owner)))
	out := removed[:0:0]
	for _, f := range removed {
		if _, ok := h.owner[f]; !ok && aliases[f] == "" {
			out = append(out, f)
		}
	}
	return out
}

// record adds each handed-over path to the lock record of the bucket that
// deploys it, with the trial's hash. A refreshed package's record is made
// again from what the refresh gives it, as the Oracle replaces it
// (commands/uninstall/lockfile_state.py:69-82), and a path the refresh
// decides is recorded under the bucket the trial gives it alone, as the next
// install records it; a path a refreshed package recorded that the trial
// gives to no bucket leaves every record. A file the refresh did not write
// (the user's symlink) and that lacks the trial's content keeps the hash the
// lock had for it, or is not recorded when the lock had none, so the lock
// does not record content that is not on disk.
func (h *uninstallHandover) record(lock *lockfile.Lockfile) {
	if h == nil {
		return
	}
	userKept := func(p string) bool {
		return h.refreshing[p] && !h.writtenAt(p) && !h.holdsTrialContent(p)
	}
	byOwner := map[string][]string{}
	for key := range h.refreshedOld {
		byOwner[key] = nil
	}
	for p, key := range h.owner {
		if _, recorded := h.old[p]; userKept(p) && !recorded && h.hashes[p] != "" {
			continue
		}
		byOwner[key] = append(byOwner[key], p)
	}
	lock.LocalDeployedFiles = lock.OwnDeployedFiles()
	for key, paths := range byOwner {
		files, hashes := &lock.LocalDeployedFiles, &lock.LocalDeployedHashes
		if key != "" {
			dep := lock.FindByKey(key)
			if dep == nil {
				continue
			}
			files, hashes = &dep.DeployedFiles, &dep.DeployedHashes
		}
		if h.refreshed[key] {
			*files, *hashes = nil, nil
		}
		seen := make(map[string]bool, len(*files))
		for _, f := range *files {
			seen[f] = true
		}
		merged := append([]string(nil), *files...)
		for _, p := range paths {
			if !seen[p] {
				merged = append(merged, p)
			}
		}
		*files = withSkillDirs(merged)
		for _, p := range paths {
			hash, ok := h.hashes[p]
			if ok && userKept(p) {
				hash, ok = h.old[p]
			}
			if !ok {
				continue
			}
			if *hashes == nil {
				*hashes = map[string]string{}
			}
			(*hashes)[p] = hash
		}
		*files = withoutOrphanSkillDirs(*files, *hashes)
	}
	gone := map[string]bool{}
	for _, p := range h.refreshedPaths {
		if _, ok := h.owner[p]; !ok {
			gone[p] = true
		}
	}
	drop := func(key string, files *[]string, hashes map[string]string) {
		*files = slices.DeleteFunc(*files, func(f string) bool {
			owner, owned := h.owner[f]
			if !gone[f] && (!owned || !h.refreshing[f] || owner == key) {
				return false
			}
			delete(hashes, f)
			return true
		})
	}
	for i := range lock.Dependencies {
		d := &lock.Dependencies[i]
		drop(d.UniqueKey(), &d.DeployedFiles, d.DeployedHashes)
	}
	drop("", &lock.LocalDeployedFiles, lock.LocalDeployedHashes)
	lock.LocalDeployedFiles = mergedPaths(lock.LocalDeployedFiles, slices.Collect(maps.Keys(lock.LocalBundleFiles)))
}

// wasRecorded reports whether the lock before the uninstall recorded the
// slash path p, or a path below it.
func (h *uninstallHandover) wasRecorded(p string) bool {
	if h.recorded[p] {
		return true
	}
	for q := range h.recorded {
		if strings.HasPrefix(q, p+"/") {
			return true
		}
	}
	return false
}

func (h *uninstallHandover) writtenAt(p string) bool {
	dir := deploy.SkillDirOf(p)
	return h.written[p] || dir != "" && h.written[dir]
}

// holdsTrialContent reports whether the file at the handed-over path p has
// the content the trial deployed there.
func (h *uninstallHandover) holdsTrialContent(p string) bool {
	onDisk, err := lockfile.HashDeployedFile(filepath.Join(h.root, filepath.FromSlash(p)))
	return err == nil && onDisk == h.hashes[p]
}

// anyBelow reports whether one of paths is below the slash path p.
func anyBelow(paths []string, p string) bool {
	for _, q := range paths {
		if strings.HasPrefix(q, p+"/") {
			return true
		}
	}
	return false
}

// printBlocks prints, for each package that received a path, the lines of its
// install block without the header, as the Oracle prints them after
// "Updated <apm.yml>" (commands/uninstall/engine.py:1106-1419). They count
// every file the lock now records for the package. A file is adopted when it
// had the recorded hash on disk before the removal, as the Oracle's redeploy
// adopts a file already there with the bytes it would write and integrates
// any other (integration/instruction_integrator.py:452-485,
// base_integrator.py:429); a handed-over file is judged by h.before, since
// restore has rewritten it. The Oracle prints them for every remaining
// package; apm-go prints them only for one that received a path, so an
// uninstall that hands nothing over prints what it printed before.
func (h *uninstallHandover) printBlocks(lock *lockfile.Lockfile, root string) {
	if h == nil || lock == nil {
		return
	}
	received := map[string]bool{}
	for _, key := range h.owner {
		received[key] = true
	}
	for _, key := range h.order {
		if !received[key] {
			continue
		}
		files, hashes := lock.OwnDeployedFiles(), lock.LocalDeployedHashes
		if key != "" {
			dep := lock.FindByKey(key)
			if dep == nil {
				continue
			}
			files, hashes = dep.DeployedFiles, dep.DeployedHashes
		}
		// A refreshed package's file that restore did not write, below the
		// user's symlink, is not counted.
		if h.refreshed[key] {
			files = slices.DeleteFunc(slices.Clone(files), func(f string) bool {
				return h.owner[f] == key && !h.written[f]
			})
		}
		before := map[string]string{}
		for _, f := range files {
			if _, handedOver := h.owner[f]; handedOver {
				if hash, ok := h.before[f]; ok {
					before[f] = hash
				}
			} else if hash, err := lockfile.HashDeployedFile(filepath.Join(root, filepath.FromSlash(f))); err == nil {
				before[f] = hash
			}
		}
		printInstallBlockLines(files, hashes, before)
	}
	// The Oracle's redeploy warns about each agent it writes again, after
	// every block (commands/uninstall/engine.py:1381-1413); an agent it
	// adopts gets no warning.
	for _, key := range h.order {
		for _, n := range h.notes {
			if n.DepKey == key && n.Path != "" && h.written[n.Path] && h.owner[n.Path] == key && h.before[n.Path] != h.hashes[n.Path] {
				ux.WarnAt(os.Stdout, "  ", "%s", commandNoteText(n))
			}
		}
	}
}

func (h *uninstallHandover) printHooks(out *deploy.HookOutcome) {
	if h == nil {
		return
	}
	changed := &deploy.DeployResult{}
	seen := map[string]bool{}
	for _, e := range h.hookFiles {
		if !h.written[e.Config] || h.owner[e.Config] != e.DepKey || seen[e.Config] {
			continue
		}
		seen[e.Config] = true
		data, err := os.ReadFile(filepath.Join(h.trialDir, filepath.FromSlash(e.Config)))
		switch old, there := h.hookBytes[e.Config]; {
		case err != nil || there && string(old) == string(data):
		case e.Target == "copilot":
			changed.ChangedHooks = append(changed.ChangedHooks, deploy.ChangedCopilotHooks(e, data, old)...)
		default:
			changed.ChangedHooks = append(changed.ChangedHooks, slices.DeleteFunc(slices.Clone(h.hookFiles), func(o deploy.HookEntry) bool { return o.Config != e.Config })...)
		}
	}
	written := *out
	written.Added = slices.DeleteFunc(slices.Clone(out.Added), func(e deploy.HookEntry) bool { return !slices.Contains(out.Written, e.Config) })
	entries := changedHooks(changed, &written)
	for _, key := range h.order {
		printChangedHooks(hookSourceLabel(cmp.Or(key, h.hookSource), h.hookSource), entries[key])
	}
}

// warnReintegrationSkipped reports a hand-over that did not happen. The
// second sentence is the Oracle's (commands/uninstall/engine.py:1405-1408);
// the first names the error, since the trial covers every remaining package
// at once.
func warnReintegrationSkipped(err error) {
	ux.Warn(os.Stderr, "Re-integration skipped: %v. Run 'apm-go install' to rebuild integrated files.%s", err, lockfile.InstallNote("apm-go install"))
}
