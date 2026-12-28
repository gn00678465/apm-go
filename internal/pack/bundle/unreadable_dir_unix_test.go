//go:build !windows

package bundle

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrepareStopsAtADirectoryItCannotRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every directory")
	}
	for _, dir := range []string{".apm", ".apm/agents", ".apm/skills/s", ".apm/hooks", "commands/deep", "hooks"} {
		t.Run(dir, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, filepath.FromSlash(dir))
			mustWriteFile(t, filepath.Join(path, "a.md"), "a")
			if err := os.Chmod(path, 0); err != nil {
				t.Fatal(err)
			}
			defer os.Chmod(path, 0o755)
			_, err := Prepare(&bytes.Buffer{}, baseOpts(t, root, filepath.Join(root, "build")))
			if err == nil || !strings.Contains(err.Error(), filepath.Base(path)) {
				t.Errorf("err = %v, want one that names %s", err, dir)
			}
		})
	}
}
