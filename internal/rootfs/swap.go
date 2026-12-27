package rootfs

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

type Swap struct {
	rw    *RootWriter
	dir   string
	built contents
	steps []swapStep
}

type swapStep struct {
	rel, spare   string
	old, written contents
}

func (rw *RootWriter) NewSwap(dir string) *Swap {
	return &Swap{rw: rw, dir: dir, built: contents{}}
}

func (s *Swap) Built(names []string) error {
	ours, folded := map[string]bool{}, map[string][]string{}
	for _, name := range names {
		for p := path.Join("/", name); p != "/" && !ours[p]; p = path.Dir(p) {
			ours[p] = true
			folded[strings.ToLower(p)] = append(folded[strings.ToLower(p)], p)
		}
	}
	found, err := s.rw.contents(s.dir, true)
	for name, e := range found {
		if ours[name] || slices.ContainsFunc(folded[strings.ToLower(name)], func(wrote string) bool {
			return s.rw.sameFile(s.dir+name, s.dir+wrote)
		}) {
			s.built[s.dir+name] = e
		}
	}
	return err
}

func (rw *RootWriter) sameFile(a, b string) bool {
	one, errOne := rw.Lstat(a)
	other, errOther := rw.Lstat(b)
	return errOne == nil && errOther == nil && os.SameFile(one, other)
}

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
	found, err := s.rw.contents(old, false)
	if err != nil {
		return "", fmt.Errorf("the old output %s cannot be replaced: %w", s.rw.Path(rel), err)
	}
	s.steps[len(s.steps)-1].old = found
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
	written := s.built.below(from)
	if len(written) == 0 {
		var err error
		if written, err = s.rw.contents(from, true); err != nil {
			return err
		}
	}
	err := s.rw.Place(from, rel)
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
	var kept []string
	keep := func(spare, format string, args ...any) {
		kept = append(kept, spare)
		failed = append(failed, fmt.Errorf(format, args...))
	}
	doomed := maps.Clone(s.built)
	hadOld, stuck := map[string]bool{}, map[string]bool{}
	var away []swapStep
	for i := len(s.steps) - 1; i >= 0; i-- {
		step := s.steps[i]
		if step.written == nil {
			hadOld[step.rel] = true
			if err := s.rw.PutBack(step.spare, step.rel); err != nil {
				stuck[step.rel] = true
				keep(step.spare, "%w", err)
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
			failed = append(failed, fmt.Errorf("the new output %s could not be moved away and stays there: %w", s.rw.Path(step.rel), err))
		}
	}
	for _, step := range away {
		at, spare := s.rw.Path(step.rel), s.rw.Path(step.spare)
		now, err := s.rw.contents(step.spare, true)
		same := err == nil && maps.EqualFunc(now, step.written, entry.equal)
		switch {
		case same && stuck[step.rel]:
			keep(step.spare, "the new output %s is in %s", at, spare)
		case same:
			doomed.add(step.spare, now)
		case hadOld[step.rel]:
			keep(step.spare, "%s changed after pack wrote it, and the changed one is in %s", at, spare)
		default:
			if err := s.rw.moveToFree(step.spare, step.rel); err != nil {
				keep(step.spare, "%s changed after pack wrote it, and the changed one is in %s: %w", at, spare, err)
			} else {
				failed = append(failed, fmt.Errorf("%s changed after pack wrote it, and stays there", at))
			}
		}
	}
	s.steps = nil
	return errors.Join(append(failed, s.discard(doomed, kept))...)
}

func (s *Swap) Finish() error {
	doomed := maps.Clone(s.built)
	for _, step := range s.steps {
		doomed.add(step.spare, step.old)
	}
	return s.discard(doomed, nil)
}

func (s *Swap) discard(doomed contents, kept []string) error {
	if s.dir != "" {
		doomed[s.dir] = entry{kind: fs.ModeDir}
	}
	return s.rw.deleteListed(doomed, kept)
}
