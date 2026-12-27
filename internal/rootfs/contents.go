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
	"slices"
	"strings"
	"time"
)

type entry struct {
	kind     fs.FileMode
	size     int64
	modified time.Time
	sum      string
}

func entryOf(info fs.FileInfo) entry {
	if info.IsDir() {
		return entry{kind: fs.ModeDir}
	}
	return entry{kind: info.Mode().Type(), size: info.Size(), modified: info.ModTime()}
}

func (e entry) equal(o entry) bool { return e.kind == o.kind && e.sum == o.sum }

func (e entry) untouched(now entry) bool {
	return e.kind == now.kind && e.size == now.size && e.modified.Equal(now.modified)
}

type contents map[string]entry

func (c contents) add(base string, below contents) {
	for name, e := range below {
		c[base+name] = e
	}
}

func (c contents) below(base string) contents {
	found := contents{}
	for name, e := range c {
		if name == base || strings.HasPrefix(name, base+"/") {
			found[name[len(base):]] = e
		}
	}
	return found
}

func (rw *RootWriter) contents(rel string, sums bool) (contents, error) {
	found := contents{}
	info, err := rw.Lstat(rel)
	if err != nil {
		return found, err
	}
	if !info.IsDir() {
		found[""], err = rw.entry(rel, sums)
		return found, err
	}
	err = fs.WalkDir(rw.FS(), rel, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		found[p[len(rel):]], err = rw.entry(p, sums)
		return err
	})
	return found, err
}

func (rw *RootWriter) entry(rel string, sum bool) (entry, error) {
	info, err := rw.Lstat(rel)
	if err != nil {
		return entry{}, err
	}
	e := entryOf(info)
	if !sum || !info.Mode().IsRegular() {
		return e, nil
	}
	f, err := rw.root.Open(filepath.FromSlash(rel))
	if err != nil {
		return e, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return e, err
	}
	e.sum = hex.EncodeToString(h.Sum(nil))
	return e, nil
}

var errTouched = errors.New("it was added or changed while pack was running")

func (rw *RootWriter) deleteListed(listed contents, kept []string) error {
	names := slices.Sorted(maps.Keys(listed))
	reasons := map[string]error{}
	for _, name := range slices.Backward(names) {
		replaceHook("delete", rw.Path(name))
		reasons[name] = rw.deleteUntouched(name, listed)
	}
	var left []error
	for _, name := range names {
		if _, inside := listed[parentOf(name)]; !inside {
			left = append(left, rw.nameLeft(name, kept, reasons)...)
		}
	}
	return errors.Join(left...)
}

func (rw *RootWriter) deleteUntouched(name string, listed contents) error {
	for dir := parentOf(name); dir != ""; dir = parentOf(dir) {
		if _, ok := listed[dir]; !ok {
			break
		}
		info, err := rw.Lstat(dir)
		if err == nil && !info.IsDir() {
			return errTouched
		}
		if err != nil {
			return present(err)
		}
	}
	info, err := rw.Lstat(name)
	if err != nil {
		return present(err)
	}
	if !listed[name].untouched(entryOf(info)) {
		return errTouched
	}
	return present(rw.root.Remove(filepath.FromSlash(name)))
}

func present(err error) error {
	if IsAbsent(err) {
		return nil
	}
	return err
}

func (rw *RootWriter) nameLeft(base string, kept []string, reasons map[string]error) []error {
	found, err := rw.contents(base, false)
	if err = present(err); err != nil {
		return []error{fmt.Errorf("%s could not be read and may still be there: %w", rw.Path(base), err)}
	}
	var left []error
	for _, name := range slices.Sorted(maps.Keys(found)) {
		full := base + name
		isKept := slices.ContainsFunc(kept, func(k string) bool { return full == k || strings.HasPrefix(full, k+"/") })
		if isKept || len(found.below(name)) > 1 {
			continue
		}
		if reason := reasons[full]; reason != nil && !errors.Is(reason, errTouched) {
			left = append(left, fmt.Errorf("%s could not be deleted: %w", rw.Path(full), reason))
		} else {
			left = append(left, fmt.Errorf("%s stays there, because %w", rw.Path(full), errTouched))
		}
	}
	return left
}
