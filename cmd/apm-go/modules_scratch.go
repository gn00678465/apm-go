package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
)

const (
	installBackupPrefix    = ".apm-install-backup-"
	updateBackupPrefix     = ".apm-update-backup-"
	backupDone             = ".done"
	scratchDone            = ".apm-go-done"
	uninstallBackupPrefix  = ".apm-uninstall-backup-"
	uninstallRefreshPrefix = ".apm-uninstall-refresh-"
	scratchMarker          = ".apm-go-scratch"
	scratchMarkerText      = "This directory belongs to apm-go, which removes it\n"
)

func newScratch(prefix string) (string, error) {
	dir, err := os.MkdirTemp("apm_modules", prefix)
	if err != nil {
		return "", err
	}
	if err := markScratch(dir); err != nil {
		return "", errors.Join(err, os.Remove(dir))
	}
	return dir, nil
}

func markScratch(dir string) error {
	return os.WriteFile(filepath.Join(dir, scratchMarker), []byte(scratchMarkerText), 0o644)
}

func dropScratch(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if isScratchEntry(filepath.Base(dir), e.Name()) {
			if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
				return err
			}
			afterModuleStep()
		}
	}
	for _, name := range []string{scratchDone, scratchMarker} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if err := os.Remove(dir); err != nil {
		return errors.Join(err, markScratch(dir))
	}
	return nil
}

func isScratchName(name string) bool {
	number, ok := strings.CutPrefix(name, uninstallRefreshPrefix)
	for _, prefix := range []string{installBackupPrefix, updateBackupPrefix, uninstallBackupPrefix} {
		if !ok {
			number, ok = strings.CutPrefix(strings.TrimSuffix(name, backupDone), prefix)
		}
	}
	n, err := strconv.ParseUint(number, 10, 32)
	return ok && err == nil && strconv.FormatUint(n, 10) == number
}

func isBackup(scratch string) bool {
	return strings.HasPrefix(scratch, installBackupPrefix) || strings.HasPrefix(scratch, updateBackupPrefix) || strings.HasPrefix(scratch, uninstallBackupPrefix)
}

func stoppedCommand(scratch string) string {
	switch {
	case strings.HasPrefix(scratch, installBackupPrefix):
		return "install"
	case strings.HasPrefix(scratch, updateBackupPrefix):
		return "update"
	default:
		return "uninstall"
	}
}

func isScratchEntry(scratch, name string) bool {
	if isBackup(scratch) {
		_, ok := entryNumber(name)
		return ok
	}
	return name == "_local"
}

func entryNumber(name string) (int, bool) {
	n, _ := strconv.Atoi(name)
	return n, n >= 0 && strconv.Itoa(n) == name
}

func leftScratch(modules string, declared map[string]bool) ([]string, error) {
	entries, err := os.ReadDir(modules)
	if err != nil && !deploy.IsAbsent(err) {
		return nil, err
	}
	var left []string
	for _, e := range entries {
		own, err := isOwnScratch(modules, e, declared)
		if err != nil {
			return nil, leftError(filepath.Join(modules, e.Name()), err)
		}
		if own {
			left = append(left, filepath.Join(modules, e.Name()))
		}
	}
	return left, nil
}

func leftError(scratch string, err error) error {
	return fmt.Errorf("read what a stopped %s left in %s: %w", stoppedCommand(filepath.Base(scratch)), filepath.ToSlash(scratch), err)
}

func isOwnScratch(modules string, e fs.DirEntry, declared map[string]bool) (bool, error) {
	name := e.Name()
	backup := isBackup(name)
	if !e.IsDir() || !isScratchName(name) || holdsPackage(declared, name) {
		return false, nil
	}
	dir := filepath.Join(modules, name)
	marker, err := os.Lstat(filepath.Join(dir, scratchMarker))
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil || !marker.Mode().IsRegular() {
		return false, err
	}
	if text, err := os.ReadFile(filepath.Join(dir, scratchMarker)); err != nil || string(text) != scratchMarkerText {
		return false, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if entry.Name() == scratchMarker || backup && entry.Name() == scratchDone && entry.Type().IsRegular() {
			continue
		}
		if !entry.IsDir() || !isScratchEntry(name, entry.Name()) {
			return false, nil
		}
		inside, err := os.ReadDir(filepath.Join(dir, entry.Name()))
		if err != nil {
			return false, err
		}
		if !backup && len(inside) > 1 || slices.ContainsFunc(inside, func(f fs.DirEntry) bool {
			return backup && !isBackupFile(f) || !backup && !f.IsDir()
		}) {
			return false, nil
		}
	}
	return true, nil
}

func isBackupFile(f fs.DirEntry) bool {
	switch f.Name() {
	case "replaced", "created", "written":
		return f.Type().IsRegular()
	case "new", "new.apmtmp", "aside":
		return f.IsDir()
	}
	return f.Name() == "content"
}

func holdsPackage(declared map[string]bool, name string) bool {
	for dir := range declared {
		if first, _, _ := strings.Cut(dir, "/"); strings.EqualFold(first, name) {
			return true
		}
	}
	return false
}

func declaredModuleDirs(m *manifest.Manifest, lock *lockfile.Lockfile) map[string]bool {
	dirs := map[string]bool{}
	for _, d := range allDirectDeps(m) {
		ref := *d
		normalizeLocalDep(&ref)
		dirs[deploy.DepRefDir(&ref)] = true
	}
	if lock != nil {
		for i := range lock.Dependencies {
			dirs[lock.Dependencies[i].ModuleDir()] = true
		}
	}
	return dirs
}
