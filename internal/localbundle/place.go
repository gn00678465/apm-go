package localbundle

import (
	"bytes"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/lockfile"
)

type placement int

const (
	placeWrite placement = iota
	placeAdopt
	placeKeep
)

func (o Options) place(projectDir, record string, content []byte) (placement, string) {
	if dir := deploy.SkillDirOf(record); dir != "" && path.Dir(record) != dir {
		if err := deploy.CheckDeployWrite(projectDir, path.Dir(record)); err != nil {
			return placeKeep, fmt.Sprintf("keeping %q: %v", path.Dir(record), err)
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
			bundled := recordedAs(dest, record, o.Recorded)
			if bytes.Equal(current, content) || (bundled || recordedAs(dest, record, o.Deployed)) && sameText(current, content) {
				return placeAdopt, ""
			}
			if bundled {
				return placeWrite, ""
			}
		}
	}
	if o.Force {
		return placeWrite, ""
	}
	return placeKeep, fmt.Sprintf("keeping %q: a file with other content is there; run again with --force to overwrite it", record)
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
	dir := deploy.SkillDirOf(record)
	if dir == "" {
		return ""
	}
	if info, err := os.Lstat(inProject(projectDir, dir)); err != nil || info.Mode()&os.ModeSymlink == 0 {
		return ""
	}
	return fmt.Sprintf("keeping %q: it is a symlink, so the bundle's skill is not written there", dir)
}

func recordedAs(dest, record string, hashes map[string]string) bool {
	hash, ok := hashes[record]
	if !ok {
		return false
	}
	same, err := lockfile.DeployedFileMatches(dest, hash)
	return err == nil && same
}

func sameText(a, b []byte) bool {
	return bytes.Equal(lockfile.CanonicalDeployedBytes(a), lockfile.CanonicalDeployedBytes(b))
}

func inProject(projectDir, rel string) string {
	return filepath.Join(projectDir, filepath.FromSlash(rel))
}

func (r *IntegrateResult) keep(record, diag string) {
	r.Kept = append(r.Kept, record)
	if !slices.Contains(r.Diags, diag) {
		r.Diags = append(r.Diags, diag)
	}
}
