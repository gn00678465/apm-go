package main

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/archive"
)

const (
	uninstallParentsPrefix = ".apm-uninstall-parents-"
	uninstallParentsSuffix = ".tmp"
	uninstallParentsHeader = "apm-go:uninstall-parents:v1"
)

var createUninstallParentsTemp = func() (*os.File, error) {
	return os.CreateTemp("apm_modules", uninstallParentsPrefix+"*"+uninstallParentsSuffix)
}

func isUninstallParentsName(name string) bool {
	mid, ok := strings.CutPrefix(name, uninstallParentsPrefix)
	if !ok {
		return false
	}
	mid, ok = strings.CutSuffix(mid, uninstallParentsSuffix)
	if !ok || len(mid) == 0 {
		return false
	}
	for i := 0; i < len(mid); i++ {
		if mid[i] < '0' || mid[i] > '9' {
			return false
		}
	}
	return true
}

func writeUninstallParentsJournal(removals []moduleRemoval) (string, error) {
	seen := make(map[string]bool)
	var parents []string
	for _, r := range removals {
		for dir := path.Dir(filepath.ToSlash(r.dir)); dir != "." && dir != "/" && dir != ""; dir = path.Dir(dir) {
			if !archive.ContainedKey("apm_modules", dir) || seen[dir] {
				continue
			}
			seen[dir] = true
			parents = append(parents, dir)
		}
	}
	if len(parents) == 0 {
		return "", nil
	}
	slices.SortFunc(parents, func(a, b string) int {
		if c := cmp.Compare(strings.Count(b, "/"), strings.Count(a, "/")); c != 0 {
			return c
		}
		return cmp.Compare(a, b)
	})
	f, err := createUninstallParentsTemp()
	if err != nil {
		return "", fmt.Errorf("create uninstall parents journal: %w", err)
	}
	name := f.Name()
	var buf strings.Builder
	buf.WriteString(uninstallParentsHeader)
	buf.WriteByte('\n')
	for _, p := range parents {
		buf.WriteString(p)
		buf.WriteByte('\n')
	}
	_, writeErr := f.WriteString(buf.String())
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(name)
		return "", fmt.Errorf("write uninstall parents journal: %w", errors.Join(writeErr, closeErr))
	}
	return name, nil
}

func cleanUninstallParents() {
	info, err := os.Lstat("apm_modules")
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return
	}
	entries, err := os.ReadDir("apm_modules")
	if err != nil {
		return
	}
	modulesRoot := filepath.Clean("apm_modules")
	for _, e := range entries {
		if !isUninstallParentsName(e.Name()) || !e.Type().IsRegular() {
			continue
		}
		journalPath := filepath.Join(modulesRoot, e.Name())
		jinfo, err := os.Lstat(journalPath)
		if err != nil || !jinfo.Mode().IsRegular() {
			continue
		}
		data, err := os.ReadFile(journalPath)
		if err != nil {
			continue
		}
		header, rest, ok := strings.Cut(string(data), "\n")
		if !ok || header != uninstallParentsHeader {
			continue
		}
		for {
			line, tail, ok := strings.Cut(rest, "\n")
			if !ok {
				break
			}
			rest = tail
			parent := line
			if parent == "" || parent == "." || strings.Contains(parent, "\\") || path.IsAbs(parent) || !archive.ContainedKey(modulesRoot, parent) {
				continue
			}
			target := filepath.Join(modulesRoot, filepath.FromSlash(parent))
			if archive.CheckWithin(modulesRoot, target) != nil {
				continue
			}
			removeEmptyModuleDir(modulesRoot, target)
		}
		_ = os.Remove(journalPath)
	}
}

func removeEmptyModuleDir(modulesRoot, dir string) {
	root := filepath.Clean(modulesRoot)
	dir = filepath.Clean(dir)
	if dir == root || !archive.Contained(root, dir) {
		return
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) > 0 {
		return
	}
	_ = os.Remove(dir)
}
