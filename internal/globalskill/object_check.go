package globalskill

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/apm-go/apm/internal/archive"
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
	switch e.Fault {
	case ObjectMissing:
		return fmt.Sprintf("revision %s of skill %s is no longer in the object store", e.Rev, e.Skill)
	case ObjectModified:
		return fmt.Sprintf("the stored content of revision %s of skill %s changed since apm-go stored it in %s: %v", e.Rev, e.Skill, e.Path, e.Err)
	}
	return fmt.Sprintf("cannot read the stored content of revision %s of skill %s in %s, so apm-go cannot check it: %v", e.Rev, e.Skill, e.Path, e.Err)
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
	has, err := s.Has(id, rev)
	if err != nil {
		return err
	}
	dir := s.paths.ObjectDir(id, rev)
	fault := func(f ObjectFault, err error) error {
		return &ObjectError{Skill: id, Rev: rev, Path: dir, Fault: f, Err: err}
	}
	if !has {
		return fault(ObjectMissing, nil)
	}
	whole, err := projector.HashTree(dir)
	if err == nil && whole == rev {
		return nil
	}
	if left, leftErr := projector.HashTreeWithout(dir, leftByUse); leftErr == nil && left == rev {
		return nil
	}
	var link *archive.SymlinkError
	switch {
	case errors.As(err, &link):
		return fault(ObjectModified, err)
	case err != nil:
		return fault(ObjectUnreadable, err)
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
