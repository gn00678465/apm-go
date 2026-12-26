package main

import (
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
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

type replacedModules struct {
	prefix  string
	lock    string
	store   string
	newRoot bool
	steps   []moduleStep
}

type moduleStep struct {
	dir, entry string
	lock       string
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
	if there, err := present(dir); there || err != nil {
		return err
	}
	return r.record(moduleStep{dir: dir, parents: absentParents(dir)})
}

func (r *replacedModules) replace(dir string) error {
	there, err := present(dir)
	if err != nil {
		return err
	}
	if !there {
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
		if r.store, err = newScratch(cmp.Or(r.prefix, updateBackupPrefix)); err != nil {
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
	text := filepath.ToSlash(rel) + "\n"
	if step.lock = r.lock; step.lock != "" {
		text += step.lock + "\n"
	}
	if err := os.WriteFile(filepath.Join(step.entry, step.kind()), []byte(text), 0o644); err != nil {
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
		if there, err := present(step.content()); step.replaced && !there && err == nil {
			continue
		}
		if err := step.undo(); err != nil {
			dir := filepath.ToSlash(step.dir)
			if !step.replaced {
				ux.Warn(os.Stderr, "could not remove %s: %v", dir, err)
				continue
			}
			restored = false
			ux.Warn(os.Stderr, "could not restore %s: %v; what it held before this %s is in %s", dir, err, step.command(), filepath.ToSlash(step.content()))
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

func (s moduleStep) command() string { return stoppedCommand(filepath.Base(filepath.Dir(s.entry))) }

func (s moduleStep) check() error {
	rel, err := filepath.Rel("apm_modules", s.dir)
	if err != nil {
		return err
	}
	return deploy.CheckModuleDir(".", filepath.ToSlash(rel))
}

func (s moduleStep) undo() error {
	if err := s.check(); err != nil {
		return err
	}
	if s.replaced {
		if _, err := os.Lstat(s.content()); err != nil {
			return err
		}
	}
	if err := gitops.RemoveTemp(s.dir); err != nil {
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
	if done := strings.TrimSuffix(r.store, backupDone) + backupDone; os.Rename(r.store, done) == nil {
		r.store = done
	}
	if err := dropScratch(r.store); err != nil {
		ux.Warn(os.Stderr, "could not remove %s: %v", filepath.ToSlash(r.store), err)
	}
	r.store = ""
}

func recoverStopped(m *manifest.Manifest, lock *lockfile.Lockfile, commands ...string) error {
	left, err := leftByStopped(m, lock, commands...)
	if err != nil {
		return err
	}
	for _, step := range left.undone {
		if err := step.undo(); err != nil {
			return restoreError(step, err)
		}
		if step.replaced {
			ux.Info(os.Stdout, "Restored %s, which a stopped %s had replaced", filepath.ToSlash(step.dir), step.command())
		}
	}
	for _, store := range left.stores {
		(&replacedModules{store: store}).dropStore()
	}
	return nil
}

func restoreError(step moduleStep, err error) error {
	return fmt.Errorf("restore %s, which a stopped %s replaced: %w", filepath.ToSlash(step.dir), step.command(), err)
}

type leftModules struct {
	stores []string
	undone []moduleStep
}

func leftByStopped(m *manifest.Manifest, lock *lockfile.Lockfile, commands ...string) (left leftModules, err error) {
	if left.stores, err = leftScratch("apm_modules", declaredModuleDirs(m, lock)); err != nil {
		return leftModules{}, err
	}
	if len(commands) > 0 {
		left.stores = slices.DeleteFunc(left.stores, func(store string) bool {
			return !slices.Contains(commands, stoppedCommand(filepath.Base(store)))
		})
	}
	for _, store := range left.stores {
		steps, err := leftSteps(store)
		if err != nil {
			return leftModules{}, leftError(store, err)
		}
		for _, step := range slices.Backward(steps) {
			undoes, err := step.undoes(left.at(step.dir), lock)
			if undoes && err == nil {
				err = step.check()
			}
			if err != nil {
				return leftModules{}, restoreError(step, err)
			}
			if undoes {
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

func leftSteps(store string) ([]moduleStep, error) {
	if name := filepath.Base(store); !isBackup(name) || strings.HasSuffix(name, backupDone) {
		return nil, nil
	}
	entries, err := os.ReadDir(store)
	if err != nil {
		return nil, err
	}
	var numbers []int
	for _, e := range entries {
		if n, ok := entryNumber(e.Name()); ok {
			numbers = append(numbers, n)
		}
	}
	slices.Sort(numbers)
	var steps []moduleStep
	for _, n := range numbers {
		for _, replaced := range []bool{true, false} {
			step := moduleStep{entry: filepath.Join(store, strconv.Itoa(n)), replaced: replaced}
			data, err := os.ReadFile(filepath.Join(step.entry, step.kind()))
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return nil, err
			}
			rel, whole := strings.CutSuffix(string(data), "\n")
			if !whole || rel == "" {
				continue
			}
			rel, step.lock, _ = strings.Cut(rel, "\n")
			step.dir = filepath.Join("apm_modules", filepath.FromSlash(rel))
			for dir := filepath.Dir(step.dir); archive.Contained("apm_modules", dir) && dir != "apm_modules"; dir = filepath.Dir(dir) {
				step.parents = append(step.parents, dir)
			}
			steps = append(steps, step)
		}
	}
	return steps, nil
}

func (s moduleStep) undoes(current string, lock *lockfile.Lockfile) (bool, error) {
	if s.lock != "" {
		return s.undoesUninstall(current)
	}
	locked := lockedAt(lock, s.dir)
	if locked == nil {
		return !s.replaced, nil
	}
	if locked.Source == "local" {
		return false, nil
	}
	if current != "" {
		if holds, err := holdsLocked(current, locked); holds || err != nil {
			return false, err
		}
	}
	if !s.replaced {
		return true, nil
	}
	return backsUpLocked(s.content(), locked)
}

func (s moduleStep) undoesUninstall(current string) (bool, error) {
	if there, err := present(s.content()); s.replaced && !there {
		return false, err
	}
	if there, err := present(current); !there {
		return err == nil, err
	}
	lock, err := lockFingerprint()
	return err == nil && lock == s.lock, err
}

func lockFingerprint() (string, error) {
	data, err := os.ReadFile("apm.lock.yaml")
	if os.IsNotExist(err) {
		return "no apm.lock.yaml", nil
	}
	return fmt.Sprintf("apm.lock.yaml %x", sha256.Sum256(data)), err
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

func hashesToLocked(dir string, locked *lockfile.LockedDep) (bool, error) {
	if there, err := present(dir); !there || locked.ContentHash == "" {
		return false, err
	}
	hash, err := lockfile.ComputePackageHash(dir)
	return err == nil && hash == locked.ContentHash, err
}

func holdsLocked(dir string, locked *lockfile.LockedDep) (bool, error) {
	if locked.Source == "registry" || locked.VirtualPath != "" {
		return hashesToLocked(dir, locked)
	}
	if there, err := present(dir); !there {
		return false, err
	}
	if gitops.Reusable(dir, &manifest.DependencyReference{}, locked.ResolvedRef, gitops.Pin{Commit: locked.ResolvedCommit, Head: locked.ResolvedCommit}) {
		return true, nil
	}
	var refused *exec.ExitError
	if _, err := gitops.ResolveCommit(dir); err != nil && !errors.As(err, &refused) {
		return false, err
	}
	return false, readable(dir)
}

func backsUpLocked(dir string, locked *lockfile.LockedDep) (bool, error) {
	if locked.Source == "registry" || locked.VirtualPath != "" {
		return hashesToLocked(dir, locked)
	}
	if locked.ResolvedCommit == "" {
		return false, nil
	}
	git := filepath.Join(dir, ".git")
	for _, path := range []string{dir, git, filepath.Join(git, "HEAD")} {
		if there, err := present(path); !there {
			return false, err
		}
	}
	if err := readable(git); err != nil {
		return false, err
	}
	head, err := gitops.ResolveCommit(dir)
	var refused *exec.ExitError
	if errors.As(err, &refused) {
		return false, fmt.Errorf("read the commit of %s: %s", filepath.ToSlash(dir), gitops.GitFailureReason(string(refused.Stderr)))
	}
	return err == nil && head == locked.ResolvedCommit, err
}

func readable(root string) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			var f *os.File
			if f, err = os.Open(path); err == nil {
				_, err = io.Copy(io.Discard, f)
				f.Close()
			}
		}
		if os.IsNotExist(err) {
			return nil
		}
		return err
	})
}

func present(path string) (bool, error) {
	_, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	return err == nil, err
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
