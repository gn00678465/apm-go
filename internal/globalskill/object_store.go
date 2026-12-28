package globalskill

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/archive"
	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/globalskill/projector"
)

type ObjectStore struct {
	paths     Paths
	rename    func(from, to string) error
	removeAll func(string) error
}

func NewObjectStore(p Paths) ObjectStore {
	return ObjectStore{paths: p, rename: os.Rename, removeAll: gitops.RemoveTemp}
}

type Stored struct {
	New      bool
	Replaced bool
	Dirs     []string
}

type StrandedObjectError struct {
	Object string
	Kept   string
	Err    error
}

func (e *StrandedObjectError) Error() string {
	return fmt.Sprintf("replace the content of %s: %v; the old content is in %s", e.Object, e.Err, e.Kept)
}

func (e *StrandedObjectError) Unwrap() error { return e.Err }

const replacedDir = "old"

type StoreDirError struct {
	Path string
	Type fs.FileMode
}

func (e *StoreDirError) Error() string {
	what := "is not a directory"
	if e.Type&fs.ModeSymlink != 0 {
		what = "is a symbolic link or junction"
	}
	return fmt.Sprintf("%s %s; the global skill store writes only into real directories below its root", e.Path, what)
}

type StagingCleanupError struct {
	Dir string
	Err error
}

func (e *StagingCleanupError) Error() string {
	return fmt.Sprintf("remove staging directory %s: %v", e.Dir, e.Err)
}

func (e *StagingCleanupError) Unwrap() error { return e.Err }

func (s ObjectStore) CreateStaging() (string, error) {
	dir, _, err := s.createStaging()
	return dir, err
}

func (s ObjectStore) createStaging() (dir string, made []string, err error) {
	staging, made, _, err := s.realDir(true, "staging")
	if err != nil {
		return "", made, err
	}
	dir, err = os.MkdirTemp(staging, "stage-")
	if err != nil {
		return "", made, fmt.Errorf("create staging directory: %w", err)
	}
	return dir, made, nil
}

func removeWhenStopped(made []string) {
	if gitops.Stopped() == nil {
		return
	}
	for _, dir := range slices.Backward(made) {
		_ = os.Remove(dir)
	}
}

func (s ObjectStore) realDir(create bool, parts ...string) (dir string, made []string, ok bool, err error) {
	dir = s.paths.Root()
	if create {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", nil, false, fmt.Errorf("create %s: %w", dir, err)
		}
	}
	for _, part := range parts {
		dir = filepath.Join(dir, part)
		if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
			if !create {
				return dir, nil, false, nil
			}
			err := os.Mkdir(dir, 0o755)
			if err != nil && !errors.Is(err, fs.ErrExist) {
				return "", made, false, fmt.Errorf("create %s: %w", dir, err)
			}
			if err == nil {
				made = append(made, dir)
			}
		}
		info, err := os.Lstat(dir)
		if err != nil {
			return "", made, false, fmt.Errorf("inspect %s: %w", dir, err)
		}
		if info.Mode().Type() != fs.ModeDir {
			return "", made, false, &StoreDirError{Path: dir, Type: info.Mode().Type()}
		}
	}
	return dir, made, true, nil
}

func (s ObjectStore) Ingest(id SkillID, src string) (rev projector.Digest, did Stored, err error) {
	if _, err := ParseSkillID(string(id)); err != nil {
		return "", did, err
	}
	real, err := s.checkSource(src, true)
	if err != nil {
		return "", did, err
	}
	entries, err := projector.ListTree(real)
	if err != nil {
		return "", did, fmt.Errorf("read skill source %s: %w", src, err)
	}
	stage, made, err := s.createStaging()
	if err != nil {
		return "", did, err
	}
	defer func() {
		var stranded *StrandedObjectError
		if errors.As(err, &stranded) {
			return
		}
		if rmErr := s.removeAll(stage); rmErr != nil {
			err = errors.Join(err, &StagingCleanupError{Dir: stage, Err: rmErr})
		}
		removeWhenStopped(made)
	}()
	tree := filepath.Join(stage, "tree")
	if err := os.Mkdir(tree, 0o755); err != nil {
		return "", did, err
	}
	if err := projector.CopyTree(entries, tree); err != nil {
		return "", did, fmt.Errorf("stage skill source %s: %w", src, err)
	}
	rev, err = projector.HashTree(tree)
	if err != nil {
		return "", did, fmt.Errorf("hash staged skill %s: %w", src, err)
	}
	if did, err = s.commit(id, rev, tree); err != nil {
		return "", did, err
	}
	return rev, did, nil
}

func (s ObjectStore) commit(id SkillID, rev projector.Digest, tree string) (did Stored, err error) {
	if _, _, _, err := s.realDir(false, "objects", string(id)); err != nil {
		return did, err
	}
	err = s.Check(id, rev)
	fault := objectFault(err)
	if fault != ObjectMissing && fault != ObjectModified {
		return did, err
	}
	if err := gitops.BeginWrite(); err != nil {
		return did, err
	}
	parent, made, _, err := s.realDir(true, "objects", string(id))
	did.Dirs = made
	if err != nil {
		return did, err
	}
	dest := filepath.Join(parent, string(rev))
	if fault == ObjectMissing {
		if err := s.rename(tree, dest); err != nil {
			return did, fmt.Errorf("store %s: %w", dest, err)
		}
		did.New = true
		return did, nil
	}
	if err := s.replace(dest, tree); err != nil {
		return did, err
	}
	did.Replaced = true
	return did, nil
}

func (s ObjectStore) replace(dest, tree string) error {
	stage := filepath.Dir(tree)
	old := filepath.Join(stage, replacedDir)
	if err := s.rename(dest, old); err != nil {
		return fmt.Errorf("replace the content of %s: %w", dest, err)
	}
	err := s.rename(tree, dest)
	if err == nil {
		_ = os.Rename(old, filepath.Join(stage, "discard"))
		return nil
	}
	if back := s.rename(old, dest); back != nil {
		return &StrandedObjectError{Object: dest, Kept: old, Err: errors.Join(err, back)}
	}
	return fmt.Errorf("replace the content of %s: %w", dest, err)
}

func isObjectDir(dest string) (bool, error) {
	info, err := os.Lstat(dest)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("inspect %s: %w", dest, err)
	case info.Mode()&os.ModeSymlink != 0 || !info.IsDir():
		return false, fmt.Errorf("%s is in the object store but is not a directory; remove it and retry", dest)
	}
	return true, nil
}

func (s ObjectStore) Has(id SkillID, rev projector.Digest) (bool, error) {
	if _, err := ParseSkillID(string(id)); err != nil {
		return false, err
	}
	if _, err := projector.ParseDigest(string(rev)); err != nil {
		return false, err
	}
	parent, _, ok, err := s.realDir(false, "objects", string(id))
	if !ok || err != nil {
		return false, err
	}
	return isObjectDir(filepath.Join(parent, string(rev)))
}

func (s ObjectStore) ResolveLink(home, ref string) (string, error) {
	p, err := expandHome(home, ref)
	if err != nil {
		return "", err
	}
	if _, err := s.checkSource(p, false); err != nil {
		return "", err
	}
	return p, nil
}

func expandHome(home, ref string) (string, error) {
	p := ref
	if rest, ok := strings.CutPrefix(ref, "~"); ok && (rest == "" || rest[0] == '/' || rest[0] == filepath.Separator) {
		if !filepath.IsAbs(home) {
			return "", fmt.Errorf("local-link %q: home directory %q is not absolute", ref, home)
		}
		p = filepath.Join(home, rest)
	}
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("local-link %q is not an absolute path", ref)
	}
	return filepath.Clean(p), nil
}

func (s ObjectStore) checkSource(src string, copying bool) (string, error) {
	if !filepath.IsAbs(src) {
		return "", fmt.Errorf("skill source %q is not an absolute path", src)
	}
	real, err := projector.Resolve(src)
	if err != nil {
		return "", fmt.Errorf("skill source %s: %w", src, err)
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", fmt.Errorf("skill source %s: %w", src, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("skill source %s is not a directory", src)
	}
	root, err := projector.Resolve(s.paths.Root())
	if err != nil {
		return "", fmt.Errorf("global skill root %s: %w", s.paths.Root(), err)
	}
	if projector.Inside(real, root) {
		return "", fmt.Errorf("skill source %s holds the global skill root %s", src, s.paths.Root())
	}
	if !copying && projector.Inside(root, real) {
		return "", fmt.Errorf("local-link %s is inside the global skill root %s", src, s.paths.Root())
	}
	if err := archive.CheckTree(real, "."); err != nil {
		return "", fmt.Errorf("skill source %s: %w", src, err)
	}
	marker, err := archive.ResolveIn(real, "SKILL.md")
	if err != nil {
		return "", fmt.Errorf("skill source %s: %w", src, err)
	}
	if info, err := os.Stat(filepath.Join(real, filepath.FromSlash(marker))); err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("skill source %s has no SKILL.md file", src)
	}
	return real, nil
}
