package projector

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/apm-go/apm/internal/archive"
)

type TreeEntry struct {
	Rel  string
	Abs  string
	Dir  bool
	Exec bool
	Size int64
}

func ListTree(root string) ([]TreeEntry, error) { return listTree(root, nil) }

func listTree(root string, skip func(path string) bool) ([]TreeEntry, error) {
	var out []TreeEntry
	if err := listDir(root, "", skip, &out); err != nil {
		return nil, err
	}
	slices.SortFunc(out, func(a, b TreeEntry) int { return strings.Compare(a.Rel, b.Rel) })
	return out, nil
}

func listDir(dir, rel string, skip func(string) bool, out *[]TreeEntry) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		abs := filepath.Join(dir, e.Name())
		if skip != nil && skip(abs) {
			continue
		}
		name := path.Join(rel, e.Name())
		info, err := os.Stat(abs)
		if err != nil {
			return err
		}
		switch {
		case info.IsDir():
			*out = append(*out, TreeEntry{Rel: name, Abs: abs, Dir: true})
			if err := listDir(abs, name, skip, out); err != nil {
				return err
			}
		case info.Mode().IsRegular():
			*out = append(*out, TreeEntry{Rel: name, Abs: abs, Exec: info.Mode().Perm()&0o111 != 0, Size: info.Size()})
		default:
			return fmt.Errorf("%s: %s is not a regular file or directory", name, info.Mode().Type())
		}
	}
	return nil
}

func HashTree(root string) (Digest, error) { return HashTreeWithout(root, nil) }

func HashTreeWithout(root string, skip func(path string) bool) (Digest, error) {
	if err := archive.CheckTree(root, "."); err != nil {
		return "", err
	}
	entries, err := listTree(root, skip)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	for _, e := range entries {
		switch {
		case e.Dir:
			fmt.Fprintf(h, "d\x00%s\x00", e.Rel)
			continue
		case e.Exec:
			fmt.Fprintf(h, "x\x00%s\x00", e.Rel)
		default:
			fmt.Fprintf(h, "f\x00%s\x00", e.Rel)
		}
		if err := hashFile(h, e); err != nil {
			return "", err
		}
	}
	return Digest(digestPrefix + hex.EncodeToString(h.Sum(nil))), nil
}

func hashFile(w io.Writer, e TreeEntry) error {
	f, err := os.Open(e.Abs)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := w.Write(append(strconv.AppendInt(nil, e.Size, 10), 0)); err != nil {
		return err
	}
	n, err := io.Copy(w, f)
	if err != nil {
		return fmt.Errorf("read %s: %w", e.Rel, err)
	}
	if n != e.Size {
		return fmt.Errorf("%s changed size while it was read", e.Rel)
	}
	return nil
}

func CopyTree(entries []TreeEntry, dst string) error {
	for _, e := range entries {
		target := filepath.Join(dst, filepath.FromSlash(e.Rel))
		if e.Dir {
			if err := os.Mkdir(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := copyFile(e, target); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(e TreeEntry, target string) error {
	mode := os.FileMode(0o644)
	if e.Exec {
		mode = 0o755
	}
	in, err := os.Open(e.Abs)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	err = out.Chmod(mode)
	var n int64
	if err == nil {
		n, err = io.Copy(out, in)
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("copy %s: %w", e.Rel, err)
	}
	if n != e.Size {
		return fmt.Errorf("%s changed size while it was copied", e.Rel)
	}
	return nil
}
