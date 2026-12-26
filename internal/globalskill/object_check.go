package globalskill

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

type ObjectFault string

const (
	ObjectMissing    ObjectFault = "missing"
	ObjectModified   ObjectFault = "modified"
	ObjectUnreadable ObjectFault = "unreadable"
)

type ObjectError struct {
	Skill SkillID
	Rev   projector.Digest
	Path  string
	Fault ObjectFault
	Err   error
}

func (e *ObjectError) Error() string {
	if e.Fault == ObjectMissing {
		return e.what()
	}
	return fmt.Sprintf("%s: %v", e.what(), e.Err)
}

func (e *ObjectError) what() string {
	switch e.Fault {
	case ObjectMissing:
		return fmt.Sprintf("revision %s of skill %s is no longer in the object store", e.Rev, e.Skill)
	case ObjectModified:
		return fmt.Sprintf("the stored content of revision %s of skill %s changed since apm-go stored it in %s", e.Rev, e.Skill, e.Path)
	}
	return fmt.Sprintf("cannot read the stored content of revision %s of skill %s in %s, so apm-go cannot check it", e.Rev, e.Skill, e.Path)
}

func (e *ObjectError) Unwrap() error { return e.Err }

func objectFault(err error) ObjectFault {
	var oe *ObjectError
	if errors.As(err, &oe) {
		return oe.Fault
	}
	return ""
}

func (s ObjectStore) Check(id SkillID, rev projector.Digest) error {
	dir := s.paths.ObjectDir(id, rev)
	fault := func(f ObjectFault, err error) error {
		return &ObjectError{Skill: id, Rev: rev, Path: dir, Fault: f, Err: err}
	}
	has, err := s.Has(id, rev)
	switch {
	case err != nil:
		return fault(ObjectUnreadable, err)
	case !has:
		return fault(ObjectMissing, nil)
	}
	whole, link, err := projector.MatchStoredTree(dir, rev, leftByUse)
	switch {
	case err != nil:
		return fault(ObjectUnreadable, err)
	case link != "":
		return fault(ObjectModified, fmt.Errorf("%s is a link, and apm-go stores none", link))
	case whole:
		return nil
	}
	if _, err := os.Lstat(filepath.Join(dir, "SKILL.md")); errors.Is(err, fs.ErrNotExist) {
		return fault(ObjectModified, errors.New("SKILL.md is missing"))
	}
	return fault(ObjectModified, errors.New("a file was added, removed or changed"))
}

func (s ObjectStore) revAt(id SkillID, path string) (projector.Digest, bool) {
	rev, err := projector.ParseDigest(filepath.Base(path))
	return rev, err == nil && samePath(path, s.paths.ObjectDir(id, rev))
}

func leftByUse(path string) bool {
	info, err := os.Lstat(path)
	if err != nil {
		return false
	}
	switch filepath.Base(path) {
	case "__pycache__":
		return info.Mode().Type() == fs.ModeDir
	case ".DS_Store":
		return info.Mode().IsRegular()
	}
	return false
}
