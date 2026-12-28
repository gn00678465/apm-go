package rootfs

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

var replaceHook = func(step, path string) {}

func (rw *RootWriter) MoveAside(rel, to string) (moved bool, err error) {
	replaceHook("move", rw.Path(rel))
	if _, err := rw.Lstat(rel); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if err := rw.Rename(rel, to); err != nil {
		var link *os.LinkError
		if errors.As(err, &link) {
			err = link.Err
		}
		return false, fmt.Errorf("the old output %s cannot be replaced and stays as it was: %w", rw.Path(rel), err)
	}
	return true, nil
}

func (rw *RootWriter) PutBack(from, rel string) error {
	replaceHook("put back", rw.Path(rel))
	if err := rw.moveToFree(from, rel); err != nil {
		return fmt.Errorf("the old output %s could not be put back and is in %s: %w", rw.Path(rel), rw.Path(from), err)
	}
	return nil
}

func (rw *RootWriter) Place(from, rel string) error {
	replaceHook("place", rw.Path(rel))
	return rw.moveToFree(from, rel)
}

func (rw *RootWriter) moveToFree(from, rel string) error {
	info, err := rw.Lstat(from)
	if err != nil {
		return err
	}
	if info.Mode().IsRegular() {
		err := rw.root.Link(filepath.FromSlash(from), filepath.FromSlash(rel))
		if err == nil {
			return rw.root.Remove(filepath.FromSlash(from))
		}
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("%s: %w", rw.Path(rel), fs.ErrExist)
		}
	}
	if _, err := rw.Lstat(rel); err == nil {
		return fmt.Errorf("%s: %w", rw.Path(rel), fs.ErrExist)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return rw.Rename(from, rel)
}

func IsAbsent(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

func (rw *RootWriter) CheckWritable(rel string) error {
	rel, err := rw.Rel(rel)
	if err != nil {
		return err
	}
	segments := strings.Split(filepath.ToSlash(rel), "/")
	for i := 1; i < len(segments); i++ {
		parent := strings.Join(segments[:i], "/")
		if _, err := rw.Lstat(parent); errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		info, err := rw.Stat(parent)
		if err != nil {
			return fmt.Errorf("%s cannot be used as a directory: %w", filepath.FromSlash(parent), err)
		}
		if !info.IsDir() {
			return fmt.Errorf("%s is not a directory", filepath.FromSlash(parent))
		}
	}
	info, err := rw.Lstat(rel)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case info.IsDir():
		return errors.New("it is a directory")
	}
	return nil
}

type Batch struct {
	BeforeReplace func() error
	Stopped       func() error
	rw            *RootWriter
	steps         []batchStep
	wrote         map[string][]byte
}

func (b *Batch) Begin() error {
	if b.BeforeReplace == nil {
		return nil
	}
	return b.BeforeReplace()
}

func (b *Batch) Halted() error {
	if b.Stopped == nil {
		return nil
	}
	return b.Stopped()
}

type batchStep struct{ undo, finish func() error }

func OpenBatch(dir string) (*Batch, error) {
	rw, err := OpenRootWriter(dir)
	if err != nil {
		return nil, err
	}
	return &Batch{rw: rw, wrote: map[string][]byte{}}, nil
}

func (b *Batch) Root() *RootWriter { return b.rw }

func (b *Batch) Close() error { return b.rw.Close() }

func (b *Batch) Add(undo, finish func() error) {
	b.steps = append(b.steps, batchStep{undo, finish})
}

func (b *Batch) Undo() error {
	var failed []error
	for i := len(b.steps) - 1; i >= 0; i-- {
		failed = append(failed, b.steps[i].undo())
	}
	b.steps = nil
	return errors.Join(failed...)
}

func (b *Batch) Finish() []error {
	var failed []error
	for _, s := range b.steps {
		if err := s.finish(); err != nil {
			failed = append(failed, err)
		}
	}
	b.steps = nil
	return failed
}

func (b *Batch) MakeDirs(rel string) error {
	var made []string
	segments := strings.Split(filepath.ToSlash(filepath.Clean(rel)), "/")
	for i := range segments {
		dir := strings.Join(segments[:i+1], "/")
		if _, err := b.rw.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
			made = append(made, dir)
		}
	}
	b.Add(func() error {
		for i := len(made) - 1; i >= 0; i-- {
			if info, err := b.rw.Lstat(made[i]); err == nil && info.IsDir() {
				_ = b.rw.root.Remove(filepath.FromSlash(made[i]))
			}
		}
		return nil
	}, func() error { return nil })
	return b.rw.MkdirAll(rel)
}

func (b *Batch) ReplaceFile(rel string, data []byte, check func(old []byte, exists bool) error) error {
	rw := b.rw
	rel, err := rw.Rel(rel)
	if err != nil {
		return err
	}
	rel = filepath.ToSlash(rel)
	if err := b.MakeDirs(parentOf(rel)); err != nil {
		return err
	}
	tmp, err := rw.writeTemp(rel, data)
	if err != nil {
		return err
	}
	tmp = filepath.ToSlash(tmp)
	swap := rw.NewSwap("")
	b.Add(swap.Undo, swap.Finish)
	written, err := rw.contents(tmp, true)
	swap.built.add(tmp, written)
	if err != nil {
		return err
	}
	if err := b.Begin(); err != nil {
		return err
	}
	old, err := swap.SetAside(rel, true)
	if err == nil && check != nil {
		err = b.checkOld(rel, old, check)
	}
	if err == nil {
		err = swap.Place(tmp, rel, check == nil)
	}
	if err != nil {
		return err
	}
	b.wrote[rel] = data
	return nil
}

func (b *Batch) checkOld(rel, old string, check func(old []byte, exists bool) error) error {
	if old == "" {
		return check(nil, false)
	}
	content, err := b.rw.ReadFile(old)
	if errors.Is(err, fs.ErrNotExist) {
		return check(nil, false)
	}
	if err != nil {
		return err
	}
	if wrote, twice := b.wrote[rel]; twice && bytes.Equal(content, wrote) {
		return nil
	}
	return check(content, true)
}
