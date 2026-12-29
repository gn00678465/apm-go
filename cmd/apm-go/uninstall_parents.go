package main

import (
	"cmp"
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
)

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

func writeUninstallParentsJournal(removals []moduleRemoval) string {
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
		return ""
	}
	slices.SortFunc(parents, func(a, b string) int {
		if c := cmp.Compare(strings.Count(b, "/"), strings.Count(a, "/")); c != 0 {
			return c
		}
		return cmp.Compare(a, b)
	})
	f, err := os.CreateTemp("apm_modules", uninstallParentsPrefix+"*"+uninstallParentsSuffix)
	if err != nil {
		return ""
	}
	name := f.Name()
	var buf strings.Builder
	for _, p := range parents {
		buf.WriteString(p)
		buf.WriteByte('\n')
	}
	_, writeErr := f.WriteString(buf.String())
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(name)
		return ""
	}
	return name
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
		data, err := os.ReadFile(journalPath)
		if err != nil {
			continue
		}
		text := string(data)
		for {
			line, rest, ok := strings.Cut(text, "\n")
			if !ok {
				break
			}
			text = rest
			parent := strings.TrimSpace(line)
			if parent == "" || parent == "." || !archive.ContainedKey(modulesRoot, parent) {
				continue
			}
			target := filepath.Join(modulesRoot, filepath.FromSlash(parent))
			if archive.CheckWithin(modulesRoot, target) != nil {
				continue
			}
			cleanupEmptyModuleParents(modulesRoot, target)
		}
		_ = os.Remove(journalPath)
	}
}

func cleanupEmptyModuleParents(modulesRoot, dir string) {
	root := filepath.Clean(modulesRoot)
	for {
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
		if err := os.Remove(dir); err != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}
