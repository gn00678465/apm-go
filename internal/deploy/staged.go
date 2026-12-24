package deploy

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"syscall"

	"github.com/apm-go/apm/internal/archive"
)

var stagedInstructionRe = regexp.MustCompile(`^apm_modules/([^/]+)/(\.apm/instructions/.+\.instructions\.md)$`)

var ErrStagedMissing = errors.New("apm.lock.yaml records it for an installed bundle, but it is missing; install the bundle again to have it in AGENTS.md")

func IsAbsent(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

func StagedInstruction(projectDir, staged string) (p Primitive, ok bool, err error) {
	m := stagedInstructionRe.FindStringSubmatch(staged)
	if m == nil {
		return Primitive{}, false, nil
	}
	slug, rel := m[1], m[2]
	if _, err := os.Lstat(filepath.Join(projectDir, filepath.FromSlash(staged))); IsAbsent(err) {
		return Primitive{}, false, ErrStagedMissing
	}
	root := filepath.Join(projectDir, "apm_modules", slug)
	resolved, err := archive.ResolveIn(root, rel)
	if err != nil {
		return Primitive{}, false, fmt.Errorf("bundle %s: %w", slug, err)
	}
	return Primitive{
		Name: extractInstructionName(path.Base(rel)), Type: TypeInstructions,
		Source: "dependency:" + slug, DepKey: slug, PackageDir: slug,
		SrcPath: filepath.Join(root, filepath.FromSlash(resolved)),
	}, true, nil
}
