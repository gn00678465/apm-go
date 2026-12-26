package projector

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

type storedTree struct {
	optional         func(path string) bool
	all, required    []TreeEntry
	links            []string
	err, requiredErr error
}

func MatchStoredTree(root string, want Digest, optional func(path string) bool) (ok bool, link string, err error) {
	t := storedTree{optional: optional}
	t.read(root, "", true)
	byRel := func(a, b TreeEntry) int { return strings.Compare(a.Rel, b.Rel) }
	slices.SortFunc(t.all, byRel)
	slices.SortFunc(t.required, byRel)
	all, err := hashEntries(t.all)
	if t.err != nil {
		err = t.err
	}
	if len(t.links) > 0 {
		return false, slices.Min(t.links), err
	}
	if err == nil && all == want {
		return true, "", nil
	}
	if t.requiredErr == nil && len(t.required) < len(t.all) {
		if required, requiredErr := hashEntries(t.required); requiredErr == nil && required == want {
			return true, "", nil
		}
	}
	return false, "", err
}

func (t *storedTree) read(dir, rel string, required bool) {
	fail := func(err error) {
		if t.err == nil {
			t.err = err
		}
		if required && t.requiredErr == nil {
			t.requiredErr = err
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		fail(err)
	}
	for _, e := range entries {
		name, abs := path.Join(rel, e.Name()), filepath.Join(dir, e.Name())
		info, err := os.Lstat(abs)
		if err != nil {
			fail(err)
			continue
		}
		entry := TreeEntry{Rel: name, Abs: abs}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			t.links = append(t.links, name)
			continue
		case info.IsDir():
			entry.Dir = true
		case info.Mode().IsRegular():
			entry.Exec, entry.Size = info.Mode().Perm()&0o111 != 0, info.Size()
		default:
			fail(notInTree(name, info))
			continue
		}
		needed := required && !t.optional(abs)
		t.all = append(t.all, entry)
		if needed {
			t.required = append(t.required, entry)
		}
		if entry.Dir {
			t.read(abs, name, needed)
		}
	}
}
