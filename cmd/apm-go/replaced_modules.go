package main

import (
	"os"
	"path/filepath"
	"strconv"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/ux"
)

type replacedModules struct {
	store string
	steps []moduleStep
}

type moduleStep struct {
	dir, backup string
	parents     []string
}

func (r *replacedModules) noteAbsent(dir string) {
	if r == nil {
		return
	}
	if _, err := os.Lstat(dir); os.IsNotExist(err) {
		r.steps = append(r.steps, moduleStep{dir: dir, parents: absentParents(dir)})
	}
}

func (r *replacedModules) replace(dir string) error {
	if _, err := os.Lstat(dir); os.IsNotExist(err) {
		r.noteAbsent(dir)
		return nil
	}
	if r.store == "" {
		store, err := os.MkdirTemp("apm_modules", ".apm-update-backup-")
		if err != nil {
			return err
		}
		r.store = store
	}
	backup := filepath.Join(r.store, strconv.Itoa(len(r.steps)))
	if err := os.Rename(dir, backup); err != nil {
		return err
	}
	r.steps = append(r.steps, moduleStep{dir: dir, backup: backup})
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
	for i := len(r.steps) - 1; i >= 0; i-- {
		step := r.steps[i]
		if err := step.undo(); err != nil {
			dir := filepath.ToSlash(step.dir)
			if step.backup == "" {
				ux.Warn(os.Stderr, "could not remove %s: %v", dir, err)
				continue
			}
			restored = false
			ux.Warn(os.Stderr, "could not restore %s: %v; what it held before this update is in %s", dir, err, filepath.ToSlash(step.backup))
		}
	}
	r.steps = nil
	if restored {
		r.dropStore()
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
	if s.backup != "" {
		return os.Rename(s.backup, s.dir)
	}
	removeEmpty(s.parents)
	return nil
}

func (r *replacedModules) dropStore() {
	if r.store == "" {
		return
	}
	if err := os.RemoveAll(r.store); err != nil {
		ux.Warn(os.Stderr, "could not remove %s: %v", filepath.ToSlash(r.store), err)
	}
	r.store = ""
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
