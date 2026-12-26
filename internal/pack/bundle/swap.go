package bundle

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/apm-go/apm/internal/rootfs"
)

type swap struct {
	rw    *rootfs.RootWriter
	stage string
	undo  []func() error
}

func (b *Bundle) replace(s *swap) error {
	if err := s.setAside(b.rel); err != nil {
		return err
	}
	if !b.opts.Archive {
		return s.rw.Rename(s.stage+"/"+b.rel, b.rel)
	}
	archiveRel := b.archiveRel()
	if info, err := s.rw.Lstat(archiveRel); err == nil && !info.Mode().IsRegular() {
		if err := s.setAside(archiveRel); err != nil {
			return err
		}
	}
	return s.rw.Rename(s.stage+"/"+archiveRel, archiveRel)
}

func (s *swap) setAside(rel string) error {
	if _, err := s.rw.Lstat(rel); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	old := fmt.Sprintf("%s/old-%d", s.stage, len(s.undo))
	if err := s.rw.Rename(rel, old); err != nil {
		var link *os.LinkError
		if errors.As(err, &link) {
			err = link.Err
		}
		return fmt.Errorf("the old output %s cannot be replaced and stays as it was: %w", s.rw.Path(rel), err)
	}
	s.undo = append(s.undo, func() error { return s.rw.Rename(old, rel) })
	return nil
}

func (s *swap) abort(cause error) error {
	var failed []error
	for i := len(s.undo) - 1; i >= 0; i-- {
		failed = append(failed, s.undo[i]())
	}
	if err := errors.Join(failed...); err != nil {
		return fmt.Errorf("%w; the old output could not be put back and is in %s: %w", cause, s.rw.Path(s.stage), err)
	}
	return errors.Join(cause, s.rw.RemoveAll(s.stage))
}
