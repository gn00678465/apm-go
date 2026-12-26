package bundle

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"

	"github.com/apm-go/apm/internal/rootfs"
)

type swap struct {
	rw     *rootfs.RootWriter
	outRel string
	stage  string
	undo   []func() error
}

func (b *Bundle) replace(s *swap) error {
	if err := b.takeOver(s, b.rel, b.judgeDirectory); err != nil {
		return err
	}
	if !b.opts.Archive {
		return b.place(s, b.rel)
	}
	if err := b.takeOver(s, b.archiveRel(), b.judgeArchive); err != nil {
		return err
	}
	return b.place(s, b.archiveRel())
}

func (b *Bundle) takeOver(s *swap, rel string, judge judge) error {
	old, err := s.setAside(rel)
	if err != nil || old == "" || b.opts.Force {
		return err
	}
	if b.absent[rel] {
		return s.occupied(rel, ReasonAppeared, nil)
	}
	info, err := s.rw.Lstat(old)
	if err != nil {
		return err
	}
	reason, entries, err := judge(s.rw, old, info)
	if err != nil || reason == "" {
		return err
	}
	return s.occupied(rel, reason, entries)
}

func (b *Bundle) place(s *swap, rel string) error {
	err := s.rw.Place(s.stage+"/"+rel, rel)
	if errors.Is(err, fs.ErrExist) {
		if !b.opts.Force {
			return s.occupied(rel, ReasonAppeared, nil)
		}
		if _, err := s.setAside(rel); err != nil {
			return err
		}
		err = s.rw.Place(s.stage+"/"+rel, rel)
	}
	if err != nil {
		return err
	}
	s.undo = append(s.undo, func() error { return s.rw.Rename(rel, s.stage+"/new") })
	return nil
}

func (s *swap) occupied(rel, reason string, entries []string) error {
	return &OccupiedError{Places: []Occupied{{Path: filepath.Join(s.outRel, rel), Reason: reason, Entries: entries}}}
}

func (s *swap) setAside(rel string) (old string, err error) {
	old = fmt.Sprintf("%s/old-%d", s.stage, len(s.undo))
	moved, err := s.rw.MoveAside(rel, old)
	if !moved {
		return "", err
	}
	s.undo = append(s.undo, func() error { return s.rw.PutBack(old, rel) })
	return old, nil
}

func (s *swap) putBack() error {
	var failed []error
	for i := len(s.undo) - 1; i >= 0; i-- {
		failed = append(failed, s.undo[i]())
	}
	s.undo = nil
	if err := errors.Join(failed...); err != nil {
		return err
	}
	return s.rw.RemoveAll(s.stage)
}

func (s *swap) abort(cause error) error {
	if err := s.putBack(); err != nil {
		return fmt.Errorf("%w; %w", cause, err)
	}
	return cause
}
