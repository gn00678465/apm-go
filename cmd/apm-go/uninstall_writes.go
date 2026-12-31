package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/archive"
	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/ux"
	"github.com/apm-go/apm/internal/yamlcore"
	yamllib "go.yaml.in/yaml/v4"
)

func uninstalledManifest(data []byte, node *yamllib.Node, removedIdentities, mcpNames map[string]bool) ([]byte, *manifest.Manifest, error) {
	out := data
	if len(removedIdentities) > 0 {
		next, _, err := manifest.RemovePackagesFromManifest(out, node, removedIdentities)
		if err != nil {
			return nil, nil, fmt.Errorf("remove apm.yml dependency entries: %w", err)
		}
		out = next
	}
	left, err := yamlcore.SafeLoad(out)
	if err != nil {
		return nil, nil, fmt.Errorf("reparse apm.yml: %w", err)
	}
	if len(mcpNames) > 0 {
		if out, _, err = manifest.RemoveMCPServersFromManifest(out, left, mcpNames); err != nil {
			return nil, nil, fmt.Errorf("remove apm.yml mcp entries: %w", err)
		}
		if left, err = yamlcore.SafeLoad(out); err != nil {
			return nil, nil, fmt.Errorf("reparse apm.yml: %w", err)
		}
	}
	m, _, err := manifest.ParseManifest(left)
	if err != nil {
		return nil, nil, fmt.Errorf("validate apm.yml: %w", err)
	}
	return out, m, nil
}

func (p *uninstallPlan) finishWith() string {
	names := []string{"uninstall"}
	again := true
	for _, t := range p.resolution.APMTargets {
		name := t.Name
		if t.Canonical != "" || strings.HasPrefix(name, localModulesKeyPrefix) {
			again = false
			name = strings.TrimPrefix(t.IdentityKey, "local:")
		}
		names = append(names, name)
	}
	for _, t := range p.resolution.MCPTargets {
		names = append(names, t.Name)
	}
	if line := pasteable(names); !again && line != "" {
		return "run '" + line + "'"
	}
	return "retry the same uninstall command"
}

func withoutPeriod(err error) string {
	return strings.TrimSuffix(err.Error(), ".")
}

func uninstallFilesError(err error) error {
	return fmt.Errorf("Uninstall incomplete: %s. apm.yml and apm.lock.yaml still record the packages; some package files may already have been removed. Resolve the filesystem error and retry the same uninstall command to finish it.", withoutPeriod(err))
}

func uninstallLockError(err error) error {
	return fmt.Errorf("Uninstall incomplete: %s. The deployed files are already removed; apm.yml and apm.lock.yaml still record the packages. Resolve the filesystem error and retry the same uninstall command to finish it.", withoutPeriod(err))
}

func (p *uninstallPlan) manifestError(err error) error {
	return fmt.Errorf("Uninstall incomplete: %s. The deployed files are already removed and apm.lock.yaml no longer records the packages; apm.yml still declares them. Resolve the filesystem error and %s to finish it.", withoutPeriod(err), p.finishWith())
}

type moduleRemoval struct {
	key, dir string
	keep     []string
	whole    *lockfile.LockedDep
	unsure   bool
	inUse    []string
}

func (p *uninstallPlan) moduleRemovals(lock *lockfile.Lockfile, removalKeys map[string]bool) []moduleRemoval {
	var keys []string
	for _, t := range p.apmTargets {
		if key := p.removalKeyByIdentity[t.IdentityKey]; !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	for _, key := range sortedStringSet(removalKeys) {
		if !p.removedModuleKeys[key] {
			keys = append(keys, key)
		}
	}
	var whole, out []moduleRemoval
	for _, key := range keys {
		dir := p.moduleDir(lock, key)
		if !removalKeys[key] || p.refresh[dir] != nil {
			continue
		}
		if p.oldWhole[key] || p.unsureWhole[key] {
			if row := lock.FindByKey(key); !partOfAnotherPackage(row, lock) {
				locked := *row
				whole = append(whole, moduleRemoval{key: key, dir: dir, whole: &locked, unsure: p.unsureWhole[key], inUse: moduleDirsInside(dir, lock, removalKeys)})
			}
			continue
		}
		if !p.retainModule(dir) {
			r := moduleRemoval{key: key, dir: dir}
			for _, keep := range p.keepDirs {
				if archive.Within(moduleDirOf(dir), keep) {
					r.keep = append(r.keep, keep)
				}
			}
			out = append(out, r)
		}
	}
	out = slices.DeleteFunc(out, func(r moduleRemoval) bool {
		return slices.ContainsFunc(whole, func(w moduleRemoval) bool { return w.unsure && holdsModuleDir(w.dir, r.dir) })
	})
	return append(whole, out...)
}

func (p *uninstallPlan) retainModule(dir string) bool {
	return slices.ContainsFunc(p.keepDirs, func(keep string) bool { return archive.Within(keep, moduleDirOf(dir)) })
}

func pruneModule(dir string, keep []string) error {
	if err := deploy.CheckModuleDir(".", dir); err != nil {
		return err
	}
	root := moduleDirOf(dir)
	info, err := os.Lstat(root)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("expected directory at %s", root)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		child := filepath.Join(dir, entry.Name())
		full := moduleDirOf(child)
		if slices.ContainsFunc(keep, func(k string) bool { return samePath(full, k) }) {
			continue
		}
		if slices.ContainsFunc(keep, func(k string) bool { return archive.Within(full, k) }) {
			if err := pruneModule(child, keep); err != nil {
				return err
			}
		} else {
			if err := deploy.BeforeWrite(); err != nil {
				return err
			}
			if err := os.RemoveAll(full); err != nil {
				return err
			}
		}
	}
	return nil
}

func removeUninstallModuleDirs(removals []moduleRemoval) (removed, left map[string]bool, err error) {
	info, statErr := os.Stat("apm_modules")
	hadModules := statErr == nil && info.IsDir()
	removed, left = map[string]bool{}, map[string]bool{}
	var journal string
	if hadModules && len(removals) > 0 {
		journal, err = writeUninstallParentsJournal(removals)
		if err != nil {
			return removed, left, err
		}
	}
	var stuck, cleared []string
	for _, r := range removals {
		if slices.Contains(stuck, r.dir) {
			left[r.key] = true
			continue
		}
		if slices.ContainsFunc(cleared, func(dir string) bool { return strings.HasPrefix(r.dir, dir+"/") }) {
			removed[r.key] = true
			continue
		}
		err := beforeProjectWrite("apm_modules/" + r.dir)
		gone := false
		if err == nil {
			if why := r.whyKept(); why != "" {
				left[r.key] = true
				ux.Warn(os.Stderr, "%s", r.keptLine("Kept", why))
				continue
			}
			if len(r.keep) > 0 {
				err = pruneModule(r.dir, r.keep)
				gone = err == nil
			} else {
				gone, err = deploy.SafeRemoveModuleDir(".", r.dir)
			}
		}
		if err != nil {
			stuck = append(stuck, r.dir)
			left[r.key] = true
			if len(r.keep) > 0 {
				ux.Warn(os.Stderr, "Could not clean apm_modules/%s around retained packages: %v", r.dir, err)
				continue
			}
			ux.Warn(os.Stderr, "Could not remove apm_modules/%s: %v. The package is uninstalled; delete that directory by hand.", r.dir, withoutPeriod(err))
		} else if gone {
			removed[r.key] = true
			if r.whole != nil {
				cleared = append(cleared, r.dir)
			}
		}
	}
	if journal != "" {
		_ = os.Remove(journal)
	}
	if hadModules {
		if err := os.MkdirAll("apm_modules", 0o755); err != nil {
			ux.Warn(os.Stderr, "Could not keep apm_modules: %v", err)
		}
	}
	return removed, left, nil
}

func removeUninstallLockfile() error {
	if err := gitops.BeginWrite(); err != nil {
		return err
	}
	err := beforeProjectWrite("apm.lock.yaml")
	if err == nil {
		err = os.Remove("apm.lock.yaml")
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove apm.lock.yaml: %w", err)
	}
	return nil
}
