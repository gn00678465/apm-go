package bundle

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"

	"github.com/apm-go/apm/internal/rootfs"
)

type swap struct {
	*rootfs.Swap
	rw     *rootfs.RootWriter
	outRel string
	stage  string
}

func (b *Bundle) replace(s *swap) error {
	if err := b.takeOver(s, b.rel, false, b.judgeDirectory); err != nil {
		return err
	}
	if !b.opts.Archive {
		return b.place(s, b.rel)
	}
	if err := b.takeOver(s, b.archiveRel(), true, b.sameArchive); err != nil {
		return err
	}
	return b.place(s, b.archiveRel())
}

func (b *Bundle) takeOver(s *swap, rel string, replacedByRename bool, judge judge) error {
	old, err := s.SetAside(rel, replacedByRename)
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
	err := s.Place(s.stage+"/"+rel, rel, b.opts.Force)
	if errors.Is(err, fs.ErrExist) {
		return s.occupied(rel, ReasonAppeared, nil)
	}
	return err
}

func (s *swap) occupied(rel, reason string, entries []string) error {
	return &OccupiedError{Places: []Occupied{{Path: filepath.Join(s.outRel, rel), Reason: reason, Entries: entries}}}
}

func AfterUndo(cause, undo error) error {
	if undo == nil {
		return cause
	}
	var occupied *OccupiedError
	if errors.As(cause, &occupied) {
		occupied.Kept = true
	}
	return fmt.Errorf("%w\n%w", cause, undo)
}
