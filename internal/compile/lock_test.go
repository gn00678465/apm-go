package compile

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
)

func writes() error { return nil }

func lockOf(dir string) *lockfile.Lockfile {
	lock, _ := ReadLockfile(dir)
	return lock
}

func TestCompileUsesTheLockItIsGivenAndReadsNoOther(t *testing.T) {
	dir := t.TempDir()
	mkFile(t, dir, "apm_modules/acme/a/apm.yml", "name: a\nversion: 1.0.0\n")
	mkFile(t, dir, "apm_modules/acme/a/.apm/instructions/a.instructions.md", "From the dependency.\n")
	mkFile(t, dir, "apm.lock.yaml", "lockfile_version: '1'\ndependencies:\n- repo_url: acme/a\n  resolved_commit: 0123456789012345678901234567890123456789\n")
	lock, err := ReadLockfile(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "apm.lock.yaml"), []byte("dependencies: ["), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := Run(dir, &manifest.Manifest{}, lock, writes)
	if err != nil {
		t.Fatal(err)
	}
	if result.InstructionCount != 1 {
		t.Errorf("compiled %d instructions, want the one of the package in the lock that was read", result.InstructionCount)
	}

	staged := &lockfile.Lockfile{LocalStagedFiles: []string{"apm_modules/b/.apm/instructions/b.instructions.md"}}
	empty := t.TempDir()
	if !HasCompilableContent(empty, staged) || HasCompilableContent(empty, &lockfile.Lockfile{}) {
		t.Error("the staged instructions of the given lock do not decide whether there is content")
	}
}
