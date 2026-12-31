package main

import (
	"fmt"
	"io/fs"
	"os"
	"path"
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

func wholePackageRow(lock *lockfile.Lockfile, ref *manifest.DependencyReference) *lockfile.LockedDep {
	if lock == nil || ref.Source != "registry" || ref.VirtualPath == "" || lock.FindByKey(ref.IdentityKey()) != nil {
		return nil
	}
	if row := lock.FindByKey(ref.RepoURL); row != nil && isWholeRegistryPackage(row) {
		return row
	}
	return nil
}

func isWholeRegistryPackage(row *lockfile.LockedDep) bool {
	return row.Source == "registry" && row.VirtualPath == ""
}

func declaresKey(m *manifest.Manifest, key string) bool {
	return slices.ContainsFunc(allDirectDeps(m), func(d *manifest.DependencyReference) bool { return d.IdentityKey() == key })
}

func leftWholePackages(removed []*manifest.DependencyReference, m *manifest.Manifest, removedIdentities map[string]bool, stays *stayingRequests, lock *lockfile.Lockfile) []string {
	if lock == nil {
		return nil
	}
	var left []string
	for _, d := range removed {
		row := lock.FindByKey(d.RepoURL)
		if d.Source != "registry" || d.VirtualPath == "" || row == nil || !isWholeRegistryPackage(row) {
			continue
		}
		_, needed := stays.parent[row.RepoURL]
		used := slices.ContainsFunc(allDirectDeps(m), func(o *manifest.DependencyReference) bool {
			return o.RepoURL == row.RepoURL && !removedIdentities[o.IdentityKey()]
		})
		if !needed && !used {
			left = append(left, row.RepoURL)
		}
	}
	return left
}

func warnWholePackagesLeft(oldLock, newLock *lockfile.Lockfile, result *resolver.ResolutionResult) {
	if oldLock == nil || result == nil || gitops.Stopped() != nil {
		return
	}
	for i := range oldLock.Dependencies {
		old := &oldLock.Dependencies[i]
		replaced := slices.ContainsFunc(result.Deps, func(d resolver.ResolvedDep) bool {
			return d.Kind == resolver.KindRegistry && d.RepoURL == old.RepoURL
		})
		if !isWholeRegistryPackage(old) || !replaced || newLock.FindByKey(old.UniqueKey()) != nil {
			continue
		}
		dir := old.ModuleDir()
		there, err := present(moduleDirOf(dir))
		if err == nil && !there || partOfAnotherPackage(old, newLock) {
			continue
		}
		ux.Warn(os.Stderr, "apm_modules/%s holds the whole package %s, installed by an earlier apm-go. %s", dir, old.Label(), deleteByHand(moduleDirsInside(dir, newLock, nil)))
	}
}

func partOfAnotherPackage(old *lockfile.LockedDep, lock *lockfile.Lockfile) bool {
	return slices.ContainsFunc(lock.Dependencies, func(d lockfile.LockedDep) bool {
		return d.UniqueKey() != old.UniqueKey() && holdsModuleDir(d.ModuleDir(), old.ModuleDir())
	})
}

func withoutReplacedRows(lock *lockfile.Lockfile) *lockfile.Lockfile {
	return &lockfile.Lockfile{Dependencies: slices.DeleteFunc(slices.Clone(lock.Dependencies), func(old lockfile.LockedDep) bool {
		return isWholeRegistryPackage(&old) && slices.ContainsFunc(lock.Dependencies, func(d lockfile.LockedDep) bool {
			return d.Source == "registry" && d.RepoURL == old.RepoURL && d.VirtualPath != "" && (d.ModuleDir() == old.ModuleDir() || holdsModuleDir(d.ModuleDir(), old.ModuleDir()))
		})
	})}
}

func deleteByHand(inUse []string) string {
	if len(inUse) == 0 {
		return "apm-go no longer uses that directory; check it for files of your own, then delete it by hand."
	}
	keep := "apm_modules/" + strings.Join(inUse, ", apm_modules/")
	return "apm-go still uses " + keep + " and nothing else there; check the rest for files of your own, then delete it by hand, but keep " + keep + "."
}

func holdsModuleDir(outer, inner string) bool {
	root, err := os.Stat(moduleDirOf(outer))
	if err != nil {
		return false
	}
	for ; inner != "."; inner = path.Dir(inner) {
		if info, err := os.Stat(moduleDirOf(inner)); err == nil && os.SameFile(root, info) {
			return true
		}
	}
	return false
}

func moduleDirsInside(dir string, lock *lockfile.Lockfile, going map[string]bool) []string {
	var inside []string
	for i := range lock.Dependencies {
		row := &lock.Dependencies[i]
		if !going[row.UniqueKey()] && holdsModuleDir(dir, row.ModuleDir()) {
			inside = append(inside, row.ModuleDir())
		}
	}
	slices.Sort(inside)
	return slices.Compact(inside)
}

func (p *uninstallPlan) markOldWholePackages(lock *lockfile.Lockfile, removed []*manifest.DependencyReference) {
	p.oldWhole = map[string]bool{}
	if lock == nil {
		return
	}
	requests := slices.Clone(removed)
	for key := range p.allRemovalKeys {
		deps, _ := deploy.LoadDependencyDeps(declaringPackage(lock, key), moduleDirOf(p.moduleDir(lock, key)))
		requests = append(requests, deps...)
	}
	for _, d := range requests {
		row := lock.FindByKey(d.RepoURL)
		if d.Source == "registry" && d.VirtualPath != "" && row != nil && isWholeRegistryPackage(row) && p.allRemovalKeys[row.UniqueKey()] {
			p.oldWhole[row.UniqueKey()] = true
		}
	}
	for _, d := range requests {
		delete(p.oldWhole, d.IdentityKey())
	}
}

func (r moduleRemoval) whyKept() string {
	if r.whole == nil {
		return ""
	}
	dir := moduleDirOf(r.dir)
	if there, err := present(dir); err == nil && !there {
		return ""
	}
	if len(r.inUse) > 0 {
		return "another package is installed in it"
	}
	if r.whole.ContentHash == "" {
		return "apm.lock.yaml records no content_hash to compare it with"
	}
	unhashed := ""
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		if name := d.Name(); name == ".git" || name == "__pycache__" || rel == ".apm-pin" || !d.IsDir() && !d.Type().IsRegular() {
			unhashed = filepath.ToSlash(p)
			return filepath.SkipAll
		}
		return nil
	})
	if err == nil && unhashed != "" {
		return "the content_hash in apm.lock.yaml does not cover " + unhashed
	}
	same := false
	if err == nil {
		same, err = hashesToLocked(dir, r.whole)
	}
	switch {
	case err != nil:
		return fmt.Sprintf("it could not be read: %v", err)
	case !same:
		return "its files are not the ones apm.lock.yaml records; some were added, changed or deleted"
	}
	return ""
}

func (r moduleRemoval) keptLine(kept, why string) string {
	return fmt.Sprintf("%s apm_modules/%s, the whole package %s installed by an earlier apm-go: %s. %s", kept, r.dir, r.whole.Label(), why, deleteByHand(r.inUse))
}

func dirsAround(dir string, lock *lockfile.Lockfile, going map[string]bool) []string {
	var inside []string
	if lock != nil {
		for i := range lock.Dependencies {
			row := &lock.Dependencies[i]
			if rel := row.ModuleDir(); !going[row.UniqueKey()] && strings.HasPrefix(rel, dir+"/") {
				inside = append(inside, rel)
			}
		}
	}
	if len(inside) == 0 {
		return []string{dir}
	}
	entries, err := os.ReadDir(filepath.Join("apm_modules", filepath.FromSlash(dir)))
	if err != nil {
		return nil
	}
	var around []string
	for _, e := range entries {
		rel := path.Join(dir, e.Name())
		switch {
		case slices.Contains(inside, rel):
		case slices.ContainsFunc(inside, func(d string) bool { return strings.HasPrefix(d, rel+"/") }):
			around = append(around, dirsAround(rel, lock, going)...)
		default:
			around = append(around, rel)
		}
	}
	return around
}
