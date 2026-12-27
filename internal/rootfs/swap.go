package rootfs

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"path/filepath"
)

type Swap struct {
	rw    *RootWriter
	dir   string
	steps []swapStep
}

type swapStep struct {
	rel, spare string
	written    contents
}

type contents map[string]string

func (rw *RootWriter) NewSwap(dir string) *Swap { return &Swap{rw: rw, dir: dir} }

func (s *Swap) spare(rel, kind string, n int) (string, error) {
	if s.dir != "" {
		return fmt.Sprintf("%s/%s-%d", s.dir, kind, n), nil
	}
	name, err := tempName()
	return filepath.ToSlash(filepath.Join(parentOf(rel), name)), err
}

func (s *Swap) SetAside(rel string, replacedByRename bool) (old string, err error) {
	old, err = s.spare(rel, "old", len(s.steps))
	if err != nil {
		return "", err
	}
	if moved, err := s.rw.MoveAside(rel, old); !moved {
		return "", err
	}
	s.steps = append(s.steps, swapStep{rel: rel, spare: old})
	if err := s.rw.checkReplaceable(old, replacedByRename); err != nil {
		return "", fmt.Errorf("the old output %s cannot be replaced: %w", s.rw.Path(rel), err)
	}
	return old, nil
}

func (rw *RootWriter) checkReplaceable(old string, replacedByRename bool) error {
	info, err := rw.Lstat(old)
	switch {
	case err != nil:
		return err
	case info.IsDir():
		return rw.checkRemovable(old)
	case replacedByRename && renameKeeps(info):
		return errors.New("it is read-only")
	}
	return nil
}

func (s *Swap) Place(from, rel string, force bool) error {
	written, err := s.rw.contents(from)
	if err != nil {
		return err
	}
	err = s.rw.Place(from, rel)
	if force && errors.Is(err, fs.ErrExist) {
		if _, err := s.SetAside(rel, true); err != nil {
			return err
		}
		err = s.rw.Place(from, rel)
	}
	if err != nil {
		return err
	}
	s.steps = append(s.steps, swapStep{rel: rel, written: written})
	return nil
}

func (s *Swap) Undo() error {
	var failed []error
	kept := false
	keep := func(format string, args ...any) {
		kept = true
		failed = append(failed, fmt.Errorf(format, args...))
	}
	hadOld, stuck := map[string]bool{}, map[string]bool{}
	var away []swapStep
	for i := len(s.steps) - 1; i >= 0; i-- {
		step := s.steps[i]
		if step.written == nil {
			hadOld[step.rel] = true
			if err := s.rw.PutBack(step.spare, step.rel); err != nil {
				stuck[step.rel] = true
				keep("%w", err)
			}
			continue
		}
		spare, err := s.spare(step.rel, "new", i)
		if err == nil {
			err = s.rw.Rename(step.rel, spare)
		}
		switch {
		case err == nil:
			step.spare = spare
			away = append(away, step)
		case !errors.Is(err, fs.ErrNotExist):
			keep("the new output %s could not be moved away and stays there: %w", s.rw.Path(step.rel), err)
		}
	}
	for _, step := range away {
		at, spare := s.rw.Path(step.rel), s.rw.Path(step.spare)
		now, err := s.rw.contents(step.spare)
		same := err == nil && maps.Equal(now, step.written)
		switch {
		case same && stuck[step.rel]:
			keep("the new output %s is in %s", at, spare)
		case same:
			if err := s.rw.DropOld(step.spare); err != nil {
				keep("%w", err)
			}
		case hadOld[step.rel]:
			keep("%s changed after pack wrote it, and the changed one is in %s", at, spare)
		default:
			if err := s.rw.moveToFree(step.spare, step.rel); err != nil {
				keep("%s changed after pack wrote it, and the changed one is in %s: %w", at, spare, err)
			} else {
				failed = append(failed, fmt.Errorf("%s changed after pack wrote it, and stays there", at))
			}
		}
	}
	if s.dir != "" && !kept {
		failed = append(failed, s.rw.RemoveAll(s.dir))
	}
	s.steps = nil
	return errors.Join(failed...)
}

func (s *Swap) Finish() error {
	if s.dir != "" {
		return s.rw.DropOld(s.dir)
	}
	var failed []error
	for _, step := range s.steps {
		if step.written == nil {
			failed = append(failed, s.rw.DropOld(step.spare))
		}
	}
	return errors.Join(failed...)
}

func (rw *RootWriter) contents(rel string) (contents, error) {
	info, err := rw.Lstat(rel)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return contents{"": info.Mode().Type().String()}, nil
	}
	found := contents{}
	err = fs.WalkDir(rw.FS(), rel, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := p[len(rel):]
		if !d.Type().IsRegular() {
			found[name] = d.Type().String()
			return nil
		}
		f, err := rw.root.Open(filepath.FromSlash(p))
		if err != nil {
			return err
		}
		defer f.Close()
		sum := sha256.New()
		if _, err := io.Copy(sum, f); err != nil {
			return err
		}
		found[name] = hex.EncodeToString(sum.Sum(nil))
		return nil
	})
	return found, err
}
