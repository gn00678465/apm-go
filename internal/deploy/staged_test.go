package deploy

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestStagedInstruction_NotOnDisk(t *testing.T) {
	const staged = "apm_modules/b/.apm/instructions/sub/a.instructions.md"
	for _, file := range []string{"", "apm_modules/b/.apm/instructions/sub", "apm_modules/b", "apm_modules"} {
		t.Run(file, func(t *testing.T) {
			project := t.TempDir()
			if file != "" {
				f := filepath.Join(project, filepath.FromSlash(file))
				if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if _, ok, err := StagedInstruction(project, staged); ok || !errors.Is(err, ErrStagedMissing) {
				t.Errorf("ok = %v, err = %v, want %v", ok, err, ErrStagedMissing)
			}
		})
	}
}
