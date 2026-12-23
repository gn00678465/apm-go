package globalskill

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
)

type storedObjects struct {
	objects []string
	parents []string
}

func (u *storedObjects) add(object string, did Stored) {
	u.parents = append(u.parents, did.Dirs...)
	if did.New {
		u.objects = append(u.objects, object)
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
