package deploy

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

const (
	skillStagePrefix    = ".apm-skill-"
	skillStageSuffix    = ".tmp"
	skillStageOwnerFile = ".apm-stage-owner"
	skillStageOwnerText = "apm-go:skill-stage:v1\n"
	stageRetries        = 40
	stageRetryWait      = 50 * time.Millisecond
)

func isRemovableSkillStage(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	if len(entries) == 0 {
		return true
	}
	ownerPath := filepath.Join(dir, skillStageOwnerFile)
	info, err := os.Lstat(ownerPath)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	data, err := os.ReadFile(ownerPath)
	if err != nil {
		return false
	}
	return string(data) == skillStageOwnerText
}

func isSkillStageName(name string) bool {
	if len(name) <= len(skillStagePrefix)+len(skillStageSuffix) {
		return false
	}
	if len(name) < len(skillStagePrefix) || name[:len(skillStagePrefix)] != skillStagePrefix {
		return false
	}
	if name[len(name)-len(skillStageSuffix):] != skillStageSuffix {
		return false
	}
	mid := name[len(skillStagePrefix) : len(name)-len(skillStageSuffix)]
	for i := 0; i < len(mid); i++ {
		if mid[i] < '0' || mid[i] > '9' {
			return false
		}
	}
	return true
}

func cleanStaleSkillStages(parentDir string) {
	entries, err := os.ReadDir(parentDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !isSkillStageName(e.Name()) {
			continue
		}
		target := filepath.Join(parentDir, e.Name())
		info, err := os.Lstat(target)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if !isRemovableSkillStage(target) {
			continue
		}
		if BeforeWrite() != nil {
			return
		}
		_ = removeRetry(target)
	}
}

func cleanTargetSkillStages(deployDir string, targets []string) {
	seen := make(map[string]bool)
	cleanRoot := func(rel string) {
		if seen[rel] {
			return
		}
		seen[rel] = true
		if CheckDeployPath(deployDir, rel) != nil {
			return
		}
		abs := filepath.Join(deployDir, filepath.FromSlash(rel))
		info, err := os.Lstat(abs)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return
		}
		cleanStaleSkillStages(abs)
	}
	for _, target := range targets {
		adapter, ok := Adapters[target]
		if !ok {
			continue
		}
		if sr, ok := adapter.(skillRooter); ok {
			cleanRoot(sr.skillRoot(Primitive{Type: TypeSkills}))
		}
		if target == "antigravity" {
			pluginsDir := filepath.Join(deployDir, ".agents", "plugins")
			entries, err := os.ReadDir(pluginsDir)
			if err != nil {
				continue
			}
			for _, e := range entries {
				if !e.IsDir() {
					continue
				}
				cleanRoot(path.Join(".agents/plugins", e.Name(), "skills"))
			}
		}
	}
}

func renameRetry(from, to string) error {
	for try := 1; ; try++ {
		err := os.Rename(from, to)
		if err == nil || os.IsNotExist(err) || try == stageRetries {
			return err
		}
		time.Sleep(stageRetryWait)
	}
}

func removeRetry(target string) error {
	for try := 1; ; try++ {
		err := os.RemoveAll(target)
		if err == nil || try == stageRetries {
			return err
		}
		time.Sleep(stageRetryWait)
	}
}

func absentDirs(dir string) []string {
	var absent []string
	for ; ; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(dir); !os.IsNotExist(err) || filepath.Dir(dir) == dir {
			return absent
		}
		absent = append(absent, dir)
	}
}

func removeCreatedDirs(dirs []string) {
	for _, dir := range dirs {
		_ = os.Remove(dir)
	}
}

func writeStageFile(dst string, data []byte, mode fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(dst, data, mode); err != nil {
		return err
	}
	if err := os.Chmod(dst, mode); err != nil {
		if info, statErr := os.Stat(dst); statErr != nil || info.Mode().Perm() != mode.Perm() {
			return err
		}
	}
	return nil
}

func deploySkillStaged(p Primitive, projectDir, root, destDir, absDestDir string, links skillLinks, filter skillCopyRules) ([]string, error) {
	if err := BeforeWrite(); err != nil {
		return nil, err
	}
	parentDir := filepath.Dir(absDestDir)
	created := absentDirs(parentDir)
	if err := makeDir(parentDir); err != nil {
		return nil, mkdirFailed(projectDir, root, err)
	}
	stage, err := os.MkdirTemp(parentDir, skillStagePrefix+"*"+skillStageSuffix)
	if err != nil {
		removeCreatedDirs(created)
		return nil, &WriteError{destDir, err}
	}
	if err := os.Chmod(stage, 0o755); err != nil {
		_ = removeRetry(stage)
		removeCreatedDirs(created)
		return nil, &WriteError{destDir, err}
	}
	ownerPath := filepath.Join(stage, skillStageOwnerFile)
	if err := os.WriteFile(ownerPath, []byte(skillStageOwnerText), 0o600); err != nil {
		_ = removeRetry(stage)
		removeCreatedDirs(created)
		return nil, &WriteError{destDir, err}
	}
	type ownerEntry struct {
		src   string
		rel   string
		isDir bool
	}
	var deployed []string
	var failed []error
	var ownerEntries []ownerEntry
	copySkillEntry := func(src, rel string, isDir bool) error {
		dst := filepath.Join(stage, filepath.FromSlash(rel))
		if isDir {
			if err := makeDir(dst); err != nil {
				failed = append(failed, mkdirFailed(projectDir, path.Join(destDir, rel), err))
				return fs.SkipDir
			}
			return nil
		}
		srcInfo, err := os.Stat(src)
		if err != nil {
			return err
		}
		mode := srcInfo.Mode().Perm() | 0o600
		data, err := skillFileBytes(p, destDir, rel, src)
		if err != nil {
			return err
		}
		if err := BeforeWrite(); err != nil {
			return err
		}
		if err := writeStageFile(dst, data, mode); err != nil {
			failed = append(failed, &WriteError{path.Join(destDir, rel), err})
			return nil
		}
		deployed = append(deployed, path.Join(destDir, rel))
		return nil
	}
	walkErr := walkSkillDir(p.SrcPath, links, filter, func(src, rel string, isDir bool) error {
		top, _, _ := strings.Cut(rel, "/")
		if strings.EqualFold(top, skillStageOwnerFile) {
			ownerEntries = append(ownerEntries, ownerEntry{src: src, rel: rel, isDir: isDir})
			return nil
		}
		return copySkillEntry(src, rel, isDir)
	})
	if walkErr != nil {
		_ = removeRetry(stage)
		removeCreatedDirs(created)
		if activeDeployMode.stopped != nil && errors.Is(walkErr, activeDeployMode.stopped) {
			return nil, walkErr
		}
		failed = append(failed, fmt.Errorf("deploy skill %s: %w", p.Name, walkErr))
		return nil, errors.Join(failed...)
	}
	if len(failed) > 0 {
		_ = removeRetry(stage)
		removeCreatedDirs(created)
		return nil, errors.Join(failed...)
	}
	if err := os.Remove(ownerPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		_ = removeRetry(stage)
		removeCreatedDirs(created)
		return nil, &WriteError{destDir, err}
	}
	for _, oe := range ownerEntries {
		err := copySkillEntry(oe.src, oe.rel, oe.isDir)
		if err != nil && !errors.Is(err, fs.SkipDir) {
			_ = removeRetry(stage)
			removeCreatedDirs(created)
			if activeDeployMode.stopped != nil && errors.Is(err, activeDeployMode.stopped) {
				return nil, err
			}
			failed = append(failed, fmt.Errorf("deploy skill %s: %w", p.Name, err))
			return nil, errors.Join(failed...)
		}
		if len(failed) > 0 {
			break
		}
	}
	if len(failed) > 0 {
		_ = removeRetry(stage)
		removeCreatedDirs(created)
		return nil, errors.Join(failed...)
	}
	if err := renameRetry(stage, absDestDir); err != nil {
		_ = removeRetry(stage)
		removeCreatedDirs(created)
		return nil, &WriteError{destDir, err}
	}
	return deployed, nil
}
