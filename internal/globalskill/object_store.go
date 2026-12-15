package globalskill

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/apm-go/apm/internal/archive"
)

type ObjectStore struct {
	paths Paths
}

func NewObjectStore(p Paths) ObjectStore { return ObjectStore{paths: p} }

func (s ObjectStore) CreateStaging() (string, error) {
	if err := os.MkdirAll(s.paths.StagingDir(), 0o755); err != nil {
		return "", fmt.Errorf("create %s: %w", s.paths.StagingDir(), err)
	}
	if err := archive.CheckWithin(s.paths.Root(), s.paths.StagingDir()); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(s.paths.StagingDir(), "stage-")
	if err != nil {
		return "", fmt.Errorf("create staging directory: %w", err)
	}
	return dir, nil
}

func (s ObjectStore) Ingest(id SkillID, src string) (Digest, error) {
	if _, err := ParseSkillID(string(id)); err != nil {
		return "", err
	}
	real, err := s.checkSource(src, true)
	if err != nil {
		return "", err
	}
	entries, err := listTree(real)
	if err != nil {
		return "", fmt.Errorf("read skill source %s: %w", src, err)
	}
	stage, err := s.CreateStaging()
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	tree := filepath.Join(stage, "tree")
	if err := os.Mkdir(tree, 0o755); err != nil {
		return "", err
	}
	if err := copyTree(entries, tree); err != nil {
		return "", fmt.Errorf("stage skill source %s: %w", src, err)
	}
	rev, err := HashTree(tree)
	if err != nil {
		return "", fmt.Errorf("hash staged skill %s: %w", src, err)
	}
	if err := s.commit(id, rev, tree); err != nil {
		return "", err
	}
	return rev, nil
}

func (s ObjectStore) commit(id SkillID, rev Digest, tree string) error {
	parent := s.paths.SkillObjectsDir(id)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", parent, err)
	}
	if err := archive.CheckWithin(s.paths.ObjectsDir(), parent); err != nil {
		return err
	}
	dest := s.paths.ObjectDir(id, rev)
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

func (s ObjectStore) Has(id SkillID, rev Digest) (bool, error) {
	return isObjectDir(s.paths.ObjectDir(id, rev))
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
	real, err := archive.RealPath(src)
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
	root, err := archive.RealPath(s.paths.Root())
	if err != nil {
		return "", fmt.Errorf("global skill root %s: %w", s.paths.Root(), err)
	}
	if archive.Within(real, root) {
		return "", fmt.Errorf("skill source %s holds the global skill root %s", src, s.paths.Root())
	}
	if !copying && archive.Within(root, real) {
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
