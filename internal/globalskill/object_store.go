package globalskill

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/apm-go/apm/internal/archive"
	"github.com/apm-go/apm/internal/globalskill/projector"
)

type ObjectStore struct {
	paths     Paths
	removeAll func(string) error
}

func NewObjectStore(p Paths) ObjectStore { return ObjectStore{paths: p, removeAll: os.RemoveAll} }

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
	staging, _, err := s.realDir(true, "staging")
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(staging, "stage-")
	if err != nil {
		return "", fmt.Errorf("create staging directory: %w", err)
	}
	return dir, nil
}

func (s ObjectStore) realDir(create bool, parts ...string) (string, bool, error) {
	dir := s.paths.Root()
	if create {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", false, fmt.Errorf("create %s: %w", dir, err)
		}
	}
	for _, part := range parts {
		dir = filepath.Join(dir, part)
		info, err := os.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			if !create {
				return dir, false, nil
			}
			if err := os.Mkdir(dir, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
				return "", false, fmt.Errorf("create %s: %w", dir, err)
			}
			info, err = os.Lstat(dir)
		}
		if err != nil {
			return "", false, fmt.Errorf("inspect %s: %w", dir, err)
		}
		if info.Mode().Type() != fs.ModeDir {
			return "", false, &StoreDirError{Path: dir, Type: info.Mode().Type()}
		}
	}
	return dir, true, nil
}

func (s ObjectStore) Ingest(id SkillID, src string) (rev projector.Digest, err error) {
	if _, err := ParseSkillID(string(id)); err != nil {
		return "", err
	}
	real, err := s.checkSource(src, true)
	if err != nil {
		return "", err
	}
	entries, err := projector.ListTree(real)
	if err != nil {
		return "", fmt.Errorf("read skill source %s: %w", src, err)
	}
	stage, err := s.CreateStaging()
	if err != nil {
		return "", err
	}
	defer func() {
		if rmErr := s.removeAll(stage); rmErr != nil {
			err = errors.Join(err, &StagingCleanupError{Dir: stage, Err: rmErr})
		}
	}()
	tree := filepath.Join(stage, "tree")
	if err := os.Mkdir(tree, 0o755); err != nil {
		return "", err
	}
	if err := projector.CopyTree(entries, tree); err != nil {
		return "", fmt.Errorf("stage skill source %s: %w", src, err)
	}
	rev, err = projector.HashTree(tree)
	if err != nil {
		return "", fmt.Errorf("hash staged skill %s: %w", src, err)
	}
	if err := s.commit(id, rev, tree); err != nil {
		return "", err
	}
	return rev, nil
}

func (s ObjectStore) commit(id SkillID, rev projector.Digest, tree string) error {
	parent, _, err := s.realDir(true, "objects", string(id))
	if err != nil {
		return err
	}
	dest := filepath.Join(parent, string(rev))
	if ok, err := isObjectDir(dest); ok || err != nil {
		return err
	}
	renameErr := os.Rename(tree, dest)
	if renameErr == nil {
		return nil
	}
	if ok, err := isObjectDir(dest); ok || err != nil {
		return err
	}
	return fmt.Errorf("store %s: %w", dest, renameErr)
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
	parent, ok, err := s.realDir(false, "objects", string(id))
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
