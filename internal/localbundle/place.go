package localbundle

import (
	"bytes"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/lockfile"
)

type placement int

const (
	placeWrite placement = iota
	placeAdopt
	placeKeep
)

func (o Options) place(projectDir, record string, recorded map[string]string, content []byte) (placement, string) {
	onDisk := skillPath(projectDir, record)
	if dir := deploy.SkillDirOf(onDisk); dir != "" && path.Dir(onDisk) != dir {
		if err := deploy.CheckDeployWrite(projectDir, path.Dir(onDisk)); err != nil {
			return placeKeep, fmt.Sprintf("keeping %q: %v", path.Dir(onDisk), err)
		}
	}

	dest := inProject(projectDir, record)
	if info, err := os.Stat(dest); err == nil && info.IsDir() {
		return placeKeep, fmt.Sprintf("keeping %q: a directory is there; move it away and run again to install the bundle's file", record)
	}
	info, err := os.Lstat(dest)
	if os.IsNotExist(err) {
		return placeWrite, ""
	}
	if err == nil && info.Mode().IsRegular() {
		if current, err := os.ReadFile(dest); err == nil {
			bundled := recordedAs(projectDir, record, recorded)
			if bytes.Equal(current, content) || (bundled || recordedAs(projectDir, record, o.Deployed)) && sameText(current, content) {
				return placeAdopt, ""
			}
			if bundled {
				return placeWrite, ""
			}
		}
	}
	if o.Force || err == nil && o.ownsSkillFile(projectDir, onDisk, info.Mode()) {
		return placeWrite, ""
	}
	return placeKeep, fmt.Sprintf("keeping %q: a file with other content is there; run again with --force to overwrite it", record)
}

func skillPath(projectDir, record string) string {
	segs := strings.Split(record, "/")
	if len(segs) > 2 && deploy.SameFile(projectDir, path.Join(segs[:2]...), segs[0]+"/skills") {
		segs[1] = "skills"
	}
	return strings.Join(segs, "/")
}

func (o Options) ownsSkillFile(projectDir, file string, mode os.FileMode) bool {
	segs := strings.Split(file, "/")
	if len(segs) < 4 || segs[0] == modulesDir || segs[1] != "skills" {
		return false
	}
	if _, others := hashOf(projectDir, file, o.Deployed); others {
		return false
	}
	return mode.IsRegular() || mode&os.ModeSymlink != 0 && deploy.CheckDeployWrite(projectDir, file) == nil
}

func fileInTheWayDiag(projectDir, record string) string {
	for dir := path.Dir(record); dir != "."; dir = path.Dir(dir) {
		if info, err := os.Stat(inProject(projectDir, dir)); err == nil {
			if !info.IsDir() {
				return fmt.Sprintf("keeping %q: a file is there, so the bundle's files below it are not installed; move it away and run again", dir)
			}
			break
		}
	}
	return ""
}

func linkedSkillDiag(projectDir, record string) string {
	dir := deploy.SkillDirOf(skillPath(projectDir, record))
	if dir == "" {
		return ""
	}
	if info, err := os.Lstat(inProject(projectDir, dir)); err != nil || info.Mode()&os.ModeSymlink == 0 {
		return ""
	}
	return fmt.Sprintf("keeping %q: it is a symlink, so the bundle's skill is not written there", dir)
}

func hashOf(projectDir, record string, hashes map[string]string) (string, bool) {
	if hash, ok := hashes[record]; ok {
		return hash, true
	}
	for f, hash := range hashes {
		if deploy.SameFile(projectDir, f, record) {
			return hash, true
		}
	}
	return "", false
}

func recordedAs(projectDir, record string, hashes map[string]string) bool {
	hash, ok := hashOf(projectDir, record, hashes)
	if !ok {
		return false
	}
	same, err := lockfile.DeployedFileMatches(inProject(projectDir, record), hash)
	return err == nil && same
}

func (o Options) packageIn(projectDir, slug string) string {
	folds := foldsCase(projectDir)
	for _, dir := range slices.Sorted(maps.Keys(o.ModuleDirs)) {
		if first, _, _ := strings.Cut(dir, "/"); first == slug || folds && strings.EqualFold(first, slug) {
			return dir
		}
	}
	return ""
}

func foldsCase(projectDir string) bool {
	return slices.ContainsFunc([]string{"apm.yml", "apm.lock.yaml"}, func(f string) bool {
		return deploy.SameFile(projectDir, f, strings.ToUpper(f))
	})
}

func takenDirDiag(slug, taken string, targets []string) string {
	return fmt.Sprintf("the bundle's instructions for %s are not installed: apm.yml or apm.lock.yaml declares a package at %s/%s, and they would go to %s/%s; give the package an alias or pack the bundle under another name",
		strings.Join(targets, ", "), modulesDir, taken, modulesDir, slug)
}

func sameText(a, b []byte) bool {
	return bytes.Equal(lockfile.CanonicalDeployedBytes(a), lockfile.CanonicalDeployedBytes(b))
}

func inProject(projectDir, rel string) string {
	return filepath.Join(projectDir, filepath.FromSlash(rel))
}

func (r *IntegrateResult) keep(record, diag string) {
	r.Kept = append(r.Kept, record)
	r.diag(diag)
}

func (r *IntegrateResult) diag(diag string) {
	if !slices.Contains(r.Diags, diag) {
		r.Diags = append(r.Diags, diag)
	}
}
