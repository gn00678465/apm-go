package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestInstall_RootPromptZeroTarget: with no dependency and no target, a
// *.prompt.md beside a project's .apm/ is content to integrate, so the
// install exits 2 as Oracle 0.33.0 does (No harness detected). A --global
// install does not deploy ~/.apm/*.prompt.md, so there it is nothing to
// integrate and the install exits 0 with nothing changed.
func TestInstall_RootPromptZeroTarget(t *testing.T) {
	t.Run("project", func(t *testing.T) {
		root := bootstrapProject(t, "proj")
		writeCompileFile(t, root, "proj/apm.yml", "name: p\nversion: 1.0.0\n")
		writeCompileFile(t, root, "proj/top.prompt.md", "---\ndescription: t\n---\nt\n")
		if err := os.Mkdir(filepath.Join(root, "proj", ".apm"), 0o755); err != nil {
			t.Fatal(err)
		}
		stdout, stderr, code := runCompileCLI(t, "install")
		if code != 2 || !strings.Contains(stdout, " x no deployment target detected") {
			t.Errorf("exit %d, stdout:\n%s\nstderr:\n%s\nwant exit 2 and the no-target error", code, stdout, stderr)
		}
		assertNoFile(t, filepath.Join(root, "proj", "apm.lock.yaml"))
		assertNoFile(t, filepath.Join(root, "proj", ".claude"))
	})
}
