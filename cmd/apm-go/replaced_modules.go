package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/apm-go/apm/internal/archive"
	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/ux"
)

const (
	updateBackupPrefix     = ".apm-update-backup-"
	updateBackupDone       = ".done"
	uninstallRefreshPrefix = ".apm-uninstall-refresh-"
)

func isModulesScratch(name string) bool {
	return strings.HasPrefix(name, updateBackupPrefix) || strings.HasPrefix(name, uninstallRefreshPrefix)
}

type replacedModules struct {
	store   string
	newRoot bool
	steps   []moduleStep
}

type moduleStep struct {
	dir, entry string
	replaced   bool
	parents    []string
}

func (s moduleStep) content() string { return filepath.Join(s.entry, "content") }

func (s moduleStep) kind() string {
	if s.replaced {
		return "replaced"
	}
	return "created"
}

func (r *replacedModules) noteAbsent(dir string) error {
	if r == nil {
		return nil
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		return nil
	}
	return r.record(moduleStep{dir: dir, parents: absentParents(dir)})
}

func (r *replacedModules) replace(dir string) error {
	if _, err := os.Lstat(dir); os.IsNotExist(err) {
		return r.noteAbsent(dir)
	}
	if err := r.record(moduleStep{dir: dir, replaced: true}); err != nil {
		return err
	}
	return os.Rename(dir, r.steps[len(r.steps)-1].content())
}

func (r *replacedModules) record(step moduleStep) error {
	if r.store == "" {
		_, err := os.Lstat("apm_modules")
		r.newRoot = os.IsNotExist(err)
		if err := os.MkdirAll("apm_modules", 0o755); err != nil {
			return err
		}
		if r.store, err = os.MkdirTemp("apm_modules", updateBackupPrefix); err != nil {
			return err
		}
	}
	rel, err := filepath.Rel("apm_modules", step.dir)
	if err != nil {
		return err
	}
	step.entry = filepath.Join(r.store, strconv.Itoa(len(r.steps)))
	if err := os.Mkdir(step.entry, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(step.entry, step.kind()), []byte(filepath.ToSlash(rel)+"\n"), 0o644); err != nil {
		return err
	}
	r.steps = append(r.steps, step)
	return nil
}

func (r *replacedModules) commit() {
	if r == nil {
		return
	}
	r.steps = nil
	r.dropStore()
}

func (r *replacedModules) rollback() {
	restored := true
	for _, step := range slices.Backward(r.steps) {
		if step.replaced && !pathExists(step.content()) {
			continue
		}
		if err := step.undo(); err != nil {
			dir := filepath.ToSlash(step.dir)
			if !step.replaced {
				ux.Warn(os.Stderr, "could not remove %s: %v", dir, err)
				continue
			}
			restored = false
			ux.Warn(os.Stderr, "could not restore %s: %v; what it held before this update is in %s", dir, err, filepath.ToSlash(step.content()))
		}
	}
	r.steps = nil
	if restored {
		r.dropStore()
		if r.newRoot {
			removeEmpty([]string{"apm_modules"})
		}
	}
}

func (s moduleStep) undo() error {
	rel, err := filepath.Rel("apm_modules", s.dir)
	if err != nil {
		return err
	}
	if err := deploy.CheckModuleDir(".", filepath.ToSlash(rel)); err != nil {
		return err
	}
	if err := os.RemoveAll(s.dir); err != nil {
		return err
	}
	if s.replaced {
		if err := os.MkdirAll(filepath.Dir(s.dir), 0o755); err != nil {
			return err
		}
		if err := os.Rename(s.content(), s.dir); err != nil {
			return err
		}
	}
	removeEmpty(s.parents)
	return os.RemoveAll(s.entry)
}

func (r *replacedModules) dropStore() {
	if r.store == "" {
		return
	}
	if done := r.store + updateBackupDone; os.Rename(r.store, done) == nil {
		r.store = done
	}
	if err := os.RemoveAll(r.store); err != nil {
		ux.Warn(os.Stderr, "could not remove %s: %v", filepath.ToSlash(r.store), err)
	}
	r.store = ""
}

func recoverStoppedUpdate(lock *lockfile.Lockfile) error {
	stores, err := leftStores()
	if err != nil {
		return err
	}
	for _, store := range stores {
		for _, step := range slices.Backward(leftSteps(store)) {
			if err := step.recover(lock); err != nil {
				return fmt.Errorf("restore %s, which a stopped update replaced: %w", filepath.ToSlash(step.dir), err)
			}
		}
		(&replacedModules{store: store}).dropStore()
	}
	return nil
}

func leftStores() ([]string, error) {
	entries, err := os.ReadDir("apm_modules")
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	var stores []string
	for _, e := range entries {
		if e.IsDir() && isModulesScratch(e.Name()) {
			stores = append(stores, filepath.Join("apm_modules", e.Name()))
		}
	}
	return stores, nil
}

type leftModules struct {
	stores []string
	undone []moduleStep
}

func leftByStoppedUpdate(lock *lockfile.Lockfile) (left leftModules, err error) {
	if left.stores, err = leftStores(); err != nil {
		return leftModules{}, err
	}
	for _, store := range left.stores {
		for _, step := range slices.Backward(leftSteps(store)) {
			if step.undoes(left.at(step.dir), lock) {
				left.undone = append(left.undone, step)
			}
		}
	}
	return left, nil
}

func (l leftModules) at(dir string) string {
	for _, step := range slices.Backward(l.undone) {
		rel, err := filepath.Rel(step.dir, dir)
		switch {
		case err != nil || !filepath.IsLocal(rel):
		case step.replaced:
			return filepath.Join(step.content(), rel)
		default:
			return ""
		}
	}
	return dir
}

func leftSteps(store string) []moduleStep {
	if name := filepath.Base(store); !strings.HasPrefix(name, updateBackupPrefix) || strings.HasSuffix(name, updateBackupDone) {
		return nil
	}
	var steps []moduleStep
	for n := 0; ; n++ {
		entry := filepath.Join(store, strconv.Itoa(n))
		for _, replaced := range []bool{true, false} {
			step := moduleStep{entry: entry, replaced: replaced}
			data, err := os.ReadFile(filepath.Join(entry, step.kind()))
			if rel, whole := strings.CutSuffix(string(data), "\n"); err == nil && whole && rel != "" {
				step.dir = filepath.Join("apm_modules", filepath.FromSlash(rel))
				for dir := filepath.Dir(step.dir); archive.Contained("apm_modules", dir) && dir != "apm_modules"; dir = filepath.Dir(dir) {
					step.parents = append(step.parents, dir)
				}
				steps = append(steps, step)
			}
		}
		if !pathExists(entry) && !pathExists(filepath.Join(store, strconv.Itoa(n+1))) {
			return steps
		}
	}
}

func (s moduleStep) undoes(current string, lock *lockfile.Lockfile) bool {
	locked := lockedAt(lock, s.dir)
	if locked != nil && (locked.Source == "local" || current != "" && holdsLocked(current, locked)) {
		return false
	}
	return !s.replaced || locked != nil && backsUpLocked(s.content(), locked)
}

func (s moduleStep) recover(lock *lockfile.Lockfile) error {
	if !s.undoes(s.dir, lock) {
		return nil
	}
	if err := s.undo(); err != nil {
		return err
	}
	if !s.replaced {
		return nil
	}
	ux.Info(os.Stdout, "Restored %s, which a stopped update had replaced", filepath.ToSlash(s.dir))
	return nil
}

func lockedAt(lock *lockfile.Lockfile, dir string) *lockfile.LockedDep {
	if lock == nil {
		return nil
	}
	for i := range lock.Dependencies {
		if filepath.Join("apm_modules", filepath.FromSlash(lock.Dependencies[i].ModuleDir())) == dir {
			return &lock.Dependencies[i]
		}
	}
	return nil
}

func hashesToLocked(dir string, locked *lockfile.LockedDep) bool {
	hash, err := lockfile.ComputePackageHash(dir)
	return err == nil && locked.ContentHash != "" && hash == locked.ContentHash
}

func holdsLocked(dir string, locked *lockfile.LockedDep) bool {
	if locked.Source == "registry" || locked.VirtualPath != "" {
		return hashesToLocked(dir, locked)
	}
	return gitops.Reusable(dir, &manifest.DependencyReference{}, locked.ResolvedRef, gitops.Pin{Commit: locked.ResolvedCommit, Head: locked.ResolvedCommit})
}

func backsUpLocked(dir string, locked *lockfile.LockedDep) bool {
	if locked.Source == "registry" || locked.VirtualPath != "" {
		return hashesToLocked(dir, locked)
	}
	if locked.ResolvedCommit == "" || !pathExists(filepath.Join(dir, ".git")) {
		return false
	}
	head, err := gitops.ResolveCommit(dir)
	return err == nil && head == locked.ResolvedCommit
}

func absentParents(path string) []string {
	var absent []string
	for dir := filepath.Dir(path); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if _, err := os.Lstat(dir); !os.IsNotExist(err) {
			break
		}
		absent = append(absent, dir)
	}
	return absent
}

func removeEmpty(dirs []string) {
	for _, dir := range dirs {
		_ = os.Remove(dir)
	}
}
