package main

import (
	"bytes"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/archive"
	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/registry"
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

type unpackArchive func(row *lockfile.LockedDep, into string) error

func unpackLocked(m *manifest.Manifest, deps *installDeps) unpackArchive {
	registries := m.Registries
	limits := archive.Limits{MaxBytes: deps.maxArchiveBytes, MaxEntries: deps.maxEntries}
	return func(row *lockfile.LockedDep, into string) error {
		if row.ResolvedURL == "" || row.ResolvedHash == "" {
			return errors.New("apm.lock.yaml does not record its archive")
		}
		client, err := registry.ClientForURL(row.ResolvedURL, registries)
		if err != nil {
			return err
		}
		body, _, err := client.FetchURL(row.ResolvedURL)
		if err != nil {
			return registry.RemediateFetchAuth(err, row.ResolvedURL, registries)
		}
		if err := lockfile.VerifyArchiveBytes(body, row.ResolvedHash); err != nil {
			return err
		}
		_, err = archive.SafeExtract(bytes.NewReader(body), into, limits)
		return err
	}
}

func removeWholePackages(oldLock, newLock *lockfile.Lockfile, result *resolver.ResolutionResult, unpack unpackArchive) {
	if oldLock == nil || result == nil || unpack == nil {
		return
	}
	for i := range oldLock.Dependencies {
		old := &oldLock.Dependencies[i]
		if !isWholeRegistryPackage(old) {
			continue
		}
		dir := old.ModuleDir()
		taken := slices.ContainsFunc(result.Deps, func(d resolver.ResolvedDep) bool {
			return d.Key == old.RepoURL || dir == d.ModuleDir() || strings.HasPrefix(dir, d.ModuleDir()+"/")
		})
		replaced := slices.ContainsFunc(result.Deps, func(d resolver.ResolvedDep) bool {
			return d.Kind == resolver.KindRegistry && d.RepoURL == old.RepoURL
		})
		if taken || !replaced || deploy.CheckModuleDir(".", dir) != nil {
			continue
		}
		if there, err := present(moduleDirOf(dir)); err == nil && !there {
			continue
		}
		if len(dirsAround(dir, newLock, map[string]bool{old.RepoURL: true})) == 0 {
			continue
		}
		kept, err := removeWholePackage(old, newLock, unpack)
		switch {
		case gitops.Stopped() != nil:
			return
		case err != nil:
			ux.Warn(os.Stderr, "Kept apm_modules/%s: apm.yml now takes only a directory of %s, and the files there could not be compared with the package: %v. Delete that directory by hand and run 'apm-go install'.%s", dir, old.Label(), err, lockfile.InstallNote("apm-go install"))
		case len(kept) > 0:
			ux.Warn(os.Stderr, "Kept %d file(s) in apm_modules/%s that %s %s does not have or that were changed: %s", len(kept), dir, old.Label(), old.Version, strings.Join(kept, ", "))
		}
	}
}

func removeWholePackage(old *lockfile.LockedDep, newLock *lockfile.Lockfile, unpack unpackArchive) ([]string, error) {
	scratch, err := os.MkdirTemp("", "apm-go-whole-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(scratch)
	published := filepath.Join(scratch, "package")
	if err := unpack(old, published); err != nil {
		return nil, err
	}
	dir := old.ModuleDir()
	inside := map[string]bool{}
	for _, d := range newLock.Dependencies {
		inside[d.ModuleDir()] = d.UniqueKey() != old.RepoURL
	}
	kept, err := removePublished(dir, published, inside)
	for parent := path.Dir(dir); err == nil && parent != "." && os.Remove(moduleDirOf(parent)) == nil; {
		parent = path.Dir(parent)
	}
	return kept, err
}

func removePublished(rel, published string, inside map[string]bool) ([]string, error) {
	entries, err := os.ReadDir(moduleDirOf(rel))
	if err != nil {
		return nil, err
	}
	var kept []string
	for _, e := range entries {
		child, counterpart := path.Join(rel, e.Name()), filepath.Join(published, e.Name())
		switch {
		case inside[child]:
		case e.IsDir():
			below, err := removePublished(child, counterpart, inside)
			if err != nil {
				return nil, err
			}
			kept = append(kept, below...)
		case !e.Type().IsRegular() || !sameFile(moduleDirOf(child), counterpart):
			kept = append(kept, "apm_modules/"+child)
		default:
			if err := beforeProjectWrite("apm_modules/" + child); err != nil {
				return nil, err
			}
			if err := os.Remove(moduleDirOf(child)); err != nil {
				return nil, err
			}
		}
	}
	_ = os.Remove(moduleDirOf(rel))
	return kept, nil
}

func sameFile(a, b string) bool {
	x, err := os.ReadFile(a)
	if err != nil {
		return false
	}
	y, err := os.ReadFile(b)
	return err == nil && bytes.Equal(x, y)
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
