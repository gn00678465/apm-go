package deploy

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/apm-go/apm/internal/archive"
)

type WriteError struct {
	Path string
	Err  error
}

func (e *WriteError) Error() string { return fmt.Sprintf("write %s: %s", e.Path, e.Reason()) }
func (e *WriteError) Unwrap() error { return e.Err }

func (e *WriteError) Reason() string {
	var errno syscall.Errno
	if errors.As(e.Err, &errno) {
		return errno.Error()
	}
	return e.Err.Error()
}

func SplitWriteErrors(err error) (writes []*WriteError, rest error) {
	var write *WriteError
	switch e := err.(type) {
	case nil:
		return nil, nil
	case *WriteError:
		return []*WriteError{e}, nil
	case interface{ Unwrap() []error }:
		var others []error
		for _, one := range e.Unwrap() {
			w, r := SplitWriteErrors(one)
			writes, others = append(writes, w...), append(others, r)
		}
		return writes, errors.Join(others...)
	}
	if errors.As(err, &write) {
		return []*WriteError{write}, nil
	}
	return nil, err
}

func (r *DeployResult) deployFailed(p Primitive, target string, err error) {
	writes, rest := SplitWriteErrors(err)
	r.WriteErrors = append(r.WriteErrors, writes...)
	if rest != nil {
		r.Diags = append(r.Diags, fmt.Sprintf("deploy %s to %s failed: %v", p.Name, target, rest))
	}
	r.failed(p.DepKey)
}

func writeFailed(root, rel string, err error) error {
	if place := inTheWay(root, rel); place != "" {
		return fmt.Errorf("%s: %s is in the way", rel, place)
	}
	return &WriteError{rel, err}
}

func mcpFileFailed(root, rel string, err error) error {
	if archive.CheckWithin(root, filepath.Join(root, filepath.FromSlash(rel))) != nil {
		return err
	}
	return writeFailed(root, rel, err)
}

func mkdirFailed(root, dir string, err error) error {
	if place := inTheWay(root, dir+"/"); place != "" {
		return fmt.Errorf("%s: %s is in the way", dir, place)
	}
	return &WriteError{dir, err}
}

func inTheWay(root, rel string) string {
	segs := strings.Split(rel, "/")
	for i := range segs {
		at := strings.Join(segs[:i+1], "/")
		info, err := os.Stat(filepath.Join(root, filepath.FromSlash(at)))
		if err != nil {
			return ""
		}
		if last := i == len(segs)-1; last && info.IsDir() {
			return "the directory " + at
		} else if !last && !info.IsDir() {
			return "the file " + at
		}
	}
	return ""
}

func writeDeployed(root, rel string, data []byte, mode fs.FileMode) error {
	if err := BeforeWrite(); err != nil {
		return err
	}
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return writeFailed(root, rel, err)
	}
	_, statErr := os.Lstat(abs)
	err := os.WriteFile(abs, data, mode)
	if err == nil {
		return nil
	}
	if errors.Is(statErr, fs.ErrNotExist) {
		os.Remove(abs)
	} else if there, readErr := os.ReadFile(abs); readErr == nil && bytes.Equal(there, data) {
		return nil
	}
	return writeFailed(root, rel, err)
}

func writeDeployedMode(root, rel string, data []byte, mode fs.FileMode) error {
	if err := writeDeployed(root, rel, data, mode); err != nil {
		return err
	}
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.Chmod(abs, mode); err != nil {
		if info, statErr := os.Stat(abs); statErr != nil || info.Mode().Perm() != mode.Perm() {
			return &WriteError{rel, err}
		}
	}
	return nil
}
