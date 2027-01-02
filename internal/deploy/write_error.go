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
	"github.com/apm-go/apm/internal/rootfs"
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
	return writeDeployment(root, rel, data, mode, false)
}

func writeDeployedMode(root, rel string, data []byte, mode fs.FileMode) error {
	return writeDeployment(root, rel, data, mode, true)
}

func writeDeployment(root, rel string, data []byte, mode fs.FileMode, sourceMode bool) error {
	if err := BeforeWrite(); err != nil {
		return err
	}
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return writeFailed(root, rel, err)
	}
	err := replaceDeployed(abs, data, mode, sourceMode)
	if err == nil {
		return nil
	}
	if there, readErr := os.ReadFile(abs); readErr == nil && bytes.Equal(there, data) {
		if sourceMode {
			if err := os.Chmod(abs, mode); err != nil {
				return writeFailed(root, rel, err)
			}
		}
		return nil
	}
	return writeFailed(root, rel, err)
}

func replaceDeployed(abs string, data []byte, mode fs.FileMode, sourceMode bool) error {
	info, err := os.Lstat(abs)
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		abs, err = archive.RealPath(abs)
		if err != nil {
			return err
		}
		info, err = os.Stat(abs)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	rw, err := rootfs.OpenRootWriter(filepath.Dir(abs))
	if err != nil {
		return err
	}
	defer rw.Close()
	name := filepath.Base(abs)
	if info == nil {
		if sourceMode {
			return rw.WriteFileAtomicMode(name, data, mode)
		}
		return rw.WriteFileAtomic(name, data)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o222 == 0 {
		return fs.ErrPermission
	}
	if !sourceMode {
		mode = info.Mode().Perm()
	}
	return rw.WriteReplacement(name, data, mode)
}
