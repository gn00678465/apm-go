package main

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/ux"
)

// localSurvivorsAt returns the local declarations of apm.yml that stay and
// whose directory below apm_modules is dir, as the Oracle's
// _surviving_local_refs_at_install_path finds them
// (commands/uninstall/engine.py:85-105).
func localSurvivorsAt(dir string, m *manifest.Manifest, removedIdentities map[string]bool, lock *lockfile.Lockfile) []*manifest.DependencyReference {
	var survivors []*manifest.DependencyReference
	for _, d := range allDirectDeps(m) {
		if !d.IsLocal {
			continue
		}
		id, ok := uninstallIdentity(d)
		if !ok || removedIdentities[id] {
			continue
		}
		if cmp.Or(d.Alias, uninstallRemovalKey(id, lock)) == dir {
			survivors = append(survivors, d)
		}
	}
	return survivors
}

// sharesLockKey reports whether the lock has more than one entry under key.
func sharesLockKey(lock *lockfile.Lockfile, key string) bool {
	if lock == nil {
		return false
	}
	n := 0
	for i := range lock.Dependencies {
		if lock.Dependencies[i].UniqueKey() == key {
			n++
		}
	}
	return n > 1
}

// rekeyLocalEntry moves the local entry of key whose local_path is path to
// the key id, its directory kept as dir, so that removing it under id leaves
// the entry of another declaration of the same key.
func rekeyLocalEntry(lock *lockfile.Lockfile, key, path, id, dir string) {
	if lock == nil {
		return
	}
	abs := resolveLocalSourceAbs(path)
	for i := range lock.Dependencies {
		d := &lock.Dependencies[i]
		if d.Source != "local" || d.UniqueKey() != key || resolveLocalSourceAbs(d.LocalPath) != abs {
			continue
		}
		d.RepoURL = id
		d.VirtualPath = ""
		d.Alias = dir
		lock.Reindex()
		return
	}
}

type localRefreshes struct {
	staged  map[string]string
	cleanup []string
	modules replacedModules
	parents []string
}

// stageLocalRefreshes copies the one declaration that stays in each shared
// directory into a staging directory, before any write, as the Oracle stages
// them (commands/uninstall/engine.py:177-261): a directory that more than one
// declaration would still share, a copy that fails, or a copy that is no
// package ends the uninstall with nothing changed.
func stageLocalRefreshes(plan *uninstallPlan) (*localRefreshes, error) {
	lock, err := lockFingerprint()
	if err != nil {
		return nil, fmt.Errorf("Error uninstalling packages: read apm.lock.yaml: %w", err)
	}
	r := &localRefreshes{staged: map[string]string{}, modules: replacedModules{prefix: uninstallBackupPrefix, lock: lock}}
	dirs := sortedStringSet(stringKeys(plan.refresh))
	for _, dir := range dirs {
		if err := checkOldRefreshBackup(dir); err != nil {
			return nil, err
		}
	}
	for _, dir := range dirs {
		r.parents = append(r.parents, absentParents(filepath.Join("apm_modules", filepath.FromSlash(dir)))...)
		survivors := plan.refresh[dir]
		label := plan.refreshLabel(dir)
		if len(survivors) > 1 {
			ux.Error(os.Stdout, "Cannot preserve %s because %d declarations would still share one install slot. Use exact paths from apm.yml in one uninstall command so at most one declaration remains.", label, len(survivors))
			r.discard()
			return nil, errors.New("Error uninstalling packages: Multiple local declarations would remain in one shared install slot. No manifest changes were made.")
		}
		staged, err := stageLocalCopy(survivors[0], &r.cleanup)
		if err != nil {
			ux.Error(os.Stdout, "Failed to refresh %s from its declared local path. Check the exact path in apm.yml, run 'apm-go install', and retry.", label)
			r.discard()
			return nil, errors.New("Error uninstalling packages: A surviving local dependency could not be staged. No manifest changes were made.")
		}
		r.staged[dir] = staged
	}
	return r, nil
}

func stringKeys[V any](m map[string]V) map[string]bool {
	keys := make(map[string]bool, len(m))
	for k := range m {
		keys[k] = true
	}
	return keys
}

// stageLocalCopy copies d into a new staging directory directly below
// apm_modules and returns the copy's path. The Oracle stages below
// apm_modules/_local (commands/uninstall/engine.py:192-195), which is inside
// the directory it replaces when the declarations share it through
// `alias: _local`, so its refresh fails there; a staging directory beside
// every package directory cannot be inside the one replaced.
func stageLocalCopy(d *manifest.DependencyReference, cleanup *[]string) (string, error) {
	if err := os.MkdirAll("apm_modules", 0o755); err != nil {
		return "", err
	}
	root, err := newScratch(uninstallRefreshPrefix)
	if err != nil {
		return "", err
	}
	*cleanup = append(*cleanup, root)
	ref := *d
	normalizeLocalDep(&ref)
	ref.Alias = ""
	if _, err := newGitPackageLoader(root).LoadPackage(&ref, ""); err != nil {
		return "", err
	}
	staged := filepath.Join(root, filepath.FromSlash(deploy.DepRefDir(&ref)))
	// The Oracle refuses a local source with no package marker
	// (install/phases/local_content.py:253-266), then validates the staged
	// copy (commands/uninstall/engine.py:235-243), so a marker that does not
	// load never replaces a working copy.
	if !hasPackageMarker(staged) {
		return "", fmt.Errorf("%s: no apm.yml, SKILL.md or plugin.json", d.LocalPath)
	}
	if err := deploy.PackageError(staged); err != nil {
		return "", fmt.Errorf("%s: %w", d.LocalPath, err)
	}
	return staged, nil
}

func checkOldRefreshBackup(dir string) error {
	dest := path.Join("apm_modules", dir)
	backup := path.Join(path.Dir(dest), "."+path.Base(dest)+".apm-uninstall-backup")
	there, err := present(filepath.FromSlash(backup))
	if err != nil {
		return fmt.Errorf("Error uninstalling packages: read %s: %w", backup, err)
	}
	if !there {
		return nil
	}
	advice := fmt.Sprintf("Delete it if you do not need it, or move it out of apm_modules, and run the same command again. If %s is not complete, first put %s in its place.", dest, backup)
	if there, err := present(filepath.FromSlash(dest)); err == nil && !there {
		advice = fmt.Sprintf("%s is missing: rename %s to %s, and run the same command again.", dest, backup, dest)
	}
	return fmt.Errorf("Error uninstalling packages: %s is in the way. An apm-go up to v0.4.4 keeps the content of %s there while uninstall replaces it, and leaves it when it is stopped; nothing shows that this one is apm-go's, so it is not deleted. %s No changes were made.", backup, dest, advice)
}

func (r *localRefreshes) activate() error {
	for _, dir := range sortedStringSet(stringKeys(r.staged)) {
		if err := r.activateOne(dir); err != nil {
			r.rollback()
			return fmt.Errorf("refresh apm_modules/%s: %w", dir, err)
		}
	}
	return nil
}

func (r *localRefreshes) activateOne(dir string) error {
	if err := deploy.CheckModuleDir(".", dir); err != nil {
		return err
	}
	dest := filepath.Join("apm_modules", filepath.FromSlash(dir))
	if err := beforeProjectWrite("apm_modules/" + dir); err != nil {
		return err
	}
	if err := r.modules.replace(dest); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	if err := beforeProjectWrite("new apm_modules/" + dir); err != nil {
		return err
	}
	return os.Rename(r.staged[dir], dest)
}

func (r *localRefreshes) rollback() {
	r.modules.rollback()
	r.discard()
}

func (r *localRefreshes) commit() {
	if r.modules.store != "" {
		_ = beforeProjectWrite("backup of apm_modules")
	}
	r.modules.commit()
	r.discard()
}

func (r *localRefreshes) discard() {
	for _, root := range r.cleanup {
		_ = dropScratch(root)
	}
	r.cleanup = nil
	removeEmpty(r.parents)
}

// refreshedKeys returns the lock keys of the declarations whose directory the
// uninstall refreshes.
func (p *uninstallPlan) refreshedKeys(lock *lockfile.Lockfile) map[string]bool {
	keys := map[string]bool{}
	for _, survivors := range p.refresh {
		for _, d := range survivors {
			if id, ok := uninstallIdentity(d); ok {
				keys[uninstallRemovalKey(id, lock)] = true
			}
		}
	}
	return keys
}

// refreshLabel is the Oracle's public label of the package a shared
// directory refresh stands for: its apm_modules key.
func (p *uninstallPlan) refreshLabel(dir string) string {
	for _, t := range p.apmTargets {
		if p.declaredDirs[p.removalKeyByIdentity[t.IdentityKey]] == dir {
			return p.moduleKey(t)
		}
	}
	return dir
}
