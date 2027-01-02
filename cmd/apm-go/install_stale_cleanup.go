package main

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
)

// staleCleanup is the outcome for one lock bucket: the project's own .apm/
// content or one dependency.
type staleCleanup struct {
	label   string
	removed []string // lock-relative paths, sorted
	diags   []string
}

func cleanStaleDeployedFiles(existingLock, newLock *lockfile.Lockfile, failed, rejected map[string]bool, targets, declared []string, deployRoot string) []staleCleanup {
	claimed := claimedPaths(newLock)

	var results []staleCleanup
	clean := func(label string, bucket deploy.DeployBucket, oldFiles []string, oldHashes map[string]string) {
		var stale, warnings []string
		for _, f := range oldFiles {
			if claimedFile(deployRoot, claimed, f, &warnings) || deploy.IsMCPConfigPath(f) || !staleTargetPath(targets, declared, bucket, f) || rejected[normalizeDeployPath(f)] {
				continue
			}
			stale = append(stale, f)
		}
		if len(stale) == 0 && len(warnings) == 0 {
			return
		}
		removed, _, diags := deploy.RemoveDeployedFiles(deployRoot, stale, oldHashes)
		diags = append(diags, warnings...)
		if len(removed) > 0 || len(diags) > 0 {
			sort.Strings(removed)
			results = append(results, staleCleanup{label: label, removed: removed, diags: diags})
		}
	}

	if !failed[""] {
		clean("<local .apm/>", deploy.LocalBucket, existingLock.LocalDeployedFiles, existingLock.LocalDeployedHashes)
	}
	for i := range newLock.Dependencies {
		key := newLock.Dependencies[i].UniqueKey()
		old := existingLock.FindByKey(key)
		if old == nil || failed[key] {
			continue
		}
		clean(key, deploy.DependencyBucket, old.DeployedFiles, old.DeployedHashes)
	}
	return results
}

func staleTargetPath(targets, declared []string, bucket deploy.DeployBucket, f string) bool {
	switch {
	case deploy.TargetsGovernPath(targets, bucket, f):
		return true
	case len(declared) == 0 || deploy.TargetsGovernPath(declared, bucket, f):
		return false
	}
	return deploy.TargetsGovernPath(deploy.AllTargets(), bucket, f)
}

// rejectedSet is every path of deploy.DeployResult.RejectedPaths, normalized:
// a refused path is the user's whichever package records it.
func rejectedSet(byBucket map[string][]string) map[string]bool {
	set := make(map[string]bool)
	for _, paths := range byBucket {
		for _, f := range paths {
			set[normalizeDeployPath(f)] = true
		}
	}
	return set
}

func claimedFile(root string, claimed map[string]bool, file string, diags *[]string) bool {
	name := normalizeDeployPath(file)
	if claimed[name] {
		return true
	}
	for other := range claimed {
		same, err := deploy.CompareFiles(root, name, other)
		if err != nil {
			if diags != nil {
				*diags = append(*diags, fmt.Sprintf("keeping %s: %v", file, err))
			}
			return diags != nil
		}
		if same {
			return true
		}
	}
	return false
}

// claimedPaths is every path newLock records for this run, normalized.
func claimedPaths(newLock *lockfile.Lockfile) map[string]bool {
	claimed := make(map[string]bool)
	for _, f := range newLock.LocalDeployedFiles {
		claimed[normalizeDeployPath(f)] = true
	}
	for _, d := range newLock.Dependencies {
		for _, f := range d.DeployedFiles {
			claimed[normalizeDeployPath(f)] = true
		}
	}
	return claimed
}

// orphanDeps returns the dependencies the previous lock records and this run
// no longer resolves, transitive ones included, as the Oracle compares the
// old lock with intended_dep_keys (install/phases/resolve.py:975-980).
// existingLock is lockUnderCurrentKeys' view of the old lock.
func orphanDeps(existingLock, newLock *lockfile.Lockfile) []lockfile.LockedDep {
	var orphans []lockfile.LockedDep
	for i := range existingLock.Dependencies {
		old := &existingLock.Dependencies[i]
		if newLock.FindByKey(old.UniqueKey()) == nil {
			orphans = append(orphans, *old)
		}
	}
	return orphans
}

// lockUnderCurrentKeys returns the old lock's records with each local entry
// in the format before issue #50 that a local dependency of m still declares
// under that dependency's current key, matched as useLegacyLocalKeys matches
// it, and each git entry of a `git:` local path as useLocalKeysForGitPaths
// turns it, so the stale cleanup and the lock merge find the package's old
// record. An old-format entry no dependency declares keeps its key and is an
// orphan. existingLock is not changed: the lock write and
// removeLegacyLocalModules read the keys it was written with.
func lockUnderCurrentKeys(existingLock *lockfile.Lockfile, m *manifest.Manifest) *lockfile.Lockfile {
	prev := &lockfile.Lockfile{
		Dependencies:        slices.Clone(existingLock.Dependencies),
		LocalDeployedFiles:  existingLock.LocalDeployedFiles,
		LocalDeployedHashes: existingLock.LocalDeployedHashes,
		LocalBundleFiles:    existingLock.LocalBundleFiles,
		HookConfigs:         existingLock.HookConfigs,
	}
	for _, dep := range slices.Concat(m.ParsedDeps, m.ParsedDevDeps) {
		if dep.LocalSourcePath == "" || existingLock.FindByKey(dep.RepoURL) != nil {
			continue
		}
		legacy := legacyLocalModulesKey(dep.LocalSourcePath)
		for i := range prev.Dependencies {
			if old := &prev.Dependencies[i]; old.UniqueKey() == legacy && isLegacyLocalEntry(old) {
				old.RepoURL = dep.RepoURL
			}
		}
	}
	useLocalKeysForGitPaths(allDirectDeps(m), prev)
	return prev
}

// orphanCleanup is what cleanOrphanedDeployedFiles did.
type orphanCleanup struct {
	removed []string // lock-relative paths of every orphan, sorted
	diags   []string
	kept    []lockfile.LockedDep
}

func cleanOrphanedDeployedFiles(orphans []lockfile.LockedDep, newLock *lockfile.Lockfile, rejected map[string]bool, deployRoot string) orphanCleanup {
	claimed := claimedPaths(newLock)
	allTargets := deploy.AllTargets()
	var out orphanCleanup
	for _, dep := range orphans {
		var candidates, refused []string
		for _, f := range dep.DeployedFiles {
			if rejected[normalizeDeployPath(f)] {
				refused = append(refused, f)
				continue
			}
			if claimedFile(deployRoot, claimed, f, &out.diags) || deploy.IsMCPConfigPath(f) || !staleTargetPath(allTargets, nil, deploy.DependencyBucket, f) {
				continue
			}
			candidates = append(candidates, f)
		}
		if len(candidates) == 0 && len(refused) == 0 {
			continue
		}
		key := dep.UniqueKey()
		var removed, diags []string
		switch {
		case len(candidates) == 0:
		default:
			removed, _, diags = deploy.RemoveDeployedFiles(deployRoot, candidates, dep.DeployedHashes)
		}
		out.removed = append(out.removed, removed...)
		out.diags = append(out.diags, diags...)
		left, hashes := mergeDeployedFiles(append(notTakenOver(key, candidates, allTargets), refused...), dep.DeployedHashes, nil, nil, deployRoot)
		if len(left) > 0 {
			dep.DeployedFiles, dep.DeployedHashes = left, hashes
			out.kept = append(out.kept, dep)
		}
	}
	sort.Strings(out.removed)
	return out
}

func withSkillDirs(files []string) []string {
	out := append([]string(nil), files...)
	seen := make(map[string]bool, len(files))
	for _, f := range files {
		seen[f] = true
	}
	for _, f := range files {
		segs := strings.Split(normalizeDeployPath(f), "/")
		for i := 0; i+2 < len(segs); i++ {
			if segs[i] != "skills" {
				continue
			}
			if dir := strings.Join(segs[:i+2], "/"); !seen[dir] {
				seen[dir] = true
				out = append(out, dir)
			}
			break
		}
	}
	sort.Strings(out)
	return out
}

// withoutOrphanSkillDirs drops from a merged file list each skill directory
// entry (<root>/skills/<name>, no hash) that has no file below it left in the
// list. The entry follows its files: whether the path exists says nothing,
// because a directory the user filled, or a skill symlink the user pointed
// elsewhere, is still there after the skill is gone.
func withoutOrphanSkillDirs(files []string, hashes map[string]string) []string {
	out := files[:0:0]
	for _, f := range files {
		segs := strings.Split(normalizeDeployPath(f), "/")
		_, hashed := hashes[f]
		if !hashed && len(segs) >= 2 && segs[len(segs)-2] == "skills" && !hasFileBelow(files, f) {
			continue
		}
		out = append(out, f)
	}
	return out
}

func hasFileBelow(files []string, dir string) bool {
	prefix := normalizeDeployPath(dir) + "/"
	for _, f := range files {
		if strings.HasPrefix(normalizeDeployPath(f), prefix) {
			return true
		}
	}
	return false
}

func notTakenOver(bucket string, files, targets []string) []string {
	kind := deploy.DependencyBucket
	if bucket == "" {
		kind = deploy.LocalBucket
	}
	out := files[:0:0]
	for _, f := range files {
		if deploy.TargetsGovernPath(targets, kind, f) && deploy.TakenOver(".", f) {
			continue
		}
		out = append(out, f)
	}
	return out
}
