package gitops

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/apm-go/apm/internal/archive"
)

const (
	localCopyStagePrefix    = ".apm-copy-"
	localCopyStageSuffix    = ".tmp"
	localCopyStageOwnerFile = ".apm-stage-owner"
	localCopyStageOwnerText = "apm-go:local-copy-stage:v1\n"
)

func isRemovableLocalCopyStage(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	if len(entries) == 0 {
		return true
	}
	ownerPath := filepath.Join(dir, localCopyStageOwnerFile)
	info, err := os.Lstat(ownerPath)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	data, err := os.ReadFile(ownerPath)
	if err != nil {
		return false
	}
	return string(data) == localCopyStageOwnerText
}

func isLocalCopyStageName(name string) bool {
	mid, ok := strings.CutPrefix(name, localCopyStagePrefix)
	if !ok {
		return false
	}
	mid, ok = strings.CutSuffix(mid, localCopyStageSuffix)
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

func CleanStaleLocalCopyStages(modulesDir string) error {
	return CleanStaleLocalCopyStagesIn(modulesDir, filepath.Join(modulesDir, "_local"))
}

func CleanStaleLocalCopyStagesIn(modulesDir, dir string) error {
	if err := archive.CheckWithin(modulesDir, dir); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	removed := cleanStaleLocalCopyStagesInDir(dir)
	if removed > 0 && filepath.Clean(dir) != filepath.Clean(modulesDir) {
		entries, err := os.ReadDir(dir)
		if err == nil && len(entries) == 0 {
			_ = os.Remove(dir)
		}
	}
	return nil
}

func cleanStaleLocalCopyStagesInDir(parent string) int {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return 0
	}
	removed := 0
	for _, e := range entries {
		if !isLocalCopyStageName(e.Name()) {
			continue
		}
		target := filepath.Join(parent, e.Name())
		info, err := os.Lstat(target)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if !isRemovableLocalCopyStage(target) {
			continue
		}
		if RemoveTemp(target) == nil {
			removed++
		}
	}
	return removed
}

func renameRetry(from, to string) error {
	for try := 1; ; try++ {
		err := os.Rename(from, to)
		if err == nil || os.IsNotExist(err) || try == removeRetries {
			return err
		}
		time.Sleep(removeRetryWait)
	}
}

func removeCreatedDirs(dirs []string) {
	for _, dir := range dirs {
		_ = os.Remove(dir)
	}
}

func stageLocalCopy(installDir string, write, finishOwner func(into string) error) error {
	parent := filepath.Dir(installDir)
	created := absentDirs(parent)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	cleanStaleLocalCopyStagesInDir(parent)
	if _, err := os.Lstat(installDir); err == nil {
		if rmErr := RemoveTemp(installDir); rmErr != nil {
			removeCreatedDirs(created)
			return fmt.Errorf("remove stale %s: %w", installDir, rmErr)
		}
	}
	stage, err := os.MkdirTemp(parent, localCopyStagePrefix+"*"+localCopyStageSuffix)
	if err != nil {
		removeCreatedDirs(created)
		return err
	}
	if err := os.Chmod(stage, 0o755); err != nil {
		_ = RemoveTemp(stage)
		removeCreatedDirs(created)
		return err
	}
	ownerPath := filepath.Join(stage, localCopyStageOwnerFile)
	if err := os.WriteFile(ownerPath, []byte(localCopyStageOwnerText), 0o600); err != nil {
		_ = RemoveTemp(stage)
		removeCreatedDirs(created)
		return err
	}
	if err := write(stage); err != nil {
		_ = RemoveTemp(stage)
		removeCreatedDirs(created)
		return err
	}
	if err := os.Remove(ownerPath); err != nil && !os.IsNotExist(err) {
		_ = RemoveTemp(stage)
		removeCreatedDirs(created)
		return err
	}
	if finishOwner != nil {
		if err := finishOwner(stage); err != nil {
			_ = RemoveTemp(stage)
			removeCreatedDirs(created)
			return err
		}
	}
	if err := renameRetry(stage, installDir); err != nil {
		_ = RemoveTemp(stage)
		removeCreatedDirs(created)
		return err
	}
	return nil
}
