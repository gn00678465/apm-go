package globalskill

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

type storedObjects struct {
	objects []string
	parents []string
}

func (u *storedObjects) before(p Paths, id SkillID) map[string]bool {
	if !u.absent(p.ObjectsDir()) && !isRealDir(p.ObjectsDir()) {
		return nil
	}
	parent := p.SkillObjectsDir(id)
	if u.absent(parent) {
		return map[string]bool{}
	}
	if !isRealDir(parent) {
		return nil
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		return nil
	}
	had := map[string]bool{}
	for _, e := range entries {
		had[e.Name()] = true
	}
	return had
}

func (u *storedObjects) absent(dir string) bool {
	if slices.Contains(u.parents, dir) {
		return true
	}
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	u.parents = append(u.parents, dir)
	return true
}

func isRealDir(dir string) bool {
	info, err := os.Lstat(dir)
	return err == nil && info.Mode().Type() == fs.ModeDir
}

func (u *storedObjects) after(p Paths, id SkillID, rev projector.Digest, had map[string]bool) {
	if rev != "" && had != nil && !had[string(rev)] {
		u.objects = append(u.objects, p.ObjectDir(id, rev))
	}
}

func (ss *session) undo(u storedObjects) []error {
	var warnings []error
	store := NewObjectStore(ss.svc.Paths)
	for i := len(u.objects) - 1; i >= 0; i-- {
		dir := u.objects[i]
		left, err := ss.deleteObject(store, dir)
		switch {
		case err != nil:
			warnings = append(warnings, fmt.Errorf("the failed install stored %s and could not remove it: %w", dir, err))
		case left != "":
			warnings = append(warnings, fmt.Errorf("the failed install stored %s; it was moved to %s, which could not be removed", dir, left))
		}
	}
	for i := len(u.parents) - 1; i >= 0; i-- {
		dir := u.parents[i]
		if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
			continue
		}
		if err := os.Remove(dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
			warnings = append(warnings, fmt.Errorf("the failed install made %s and could not remove it: %w", dir, err))
		}
	}
	return warnings
}
