package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/manifest"
)

// Issue #45: a frozen install verifies deployed files under the deploy root
// and never sends a local-path lock entry to the package loader.

const (
	frozenRootAgent    = "---\nname: a\ndescription: d\n---\nbody\n"
	frozenRootTampered = "---\nname: a\ndescription: d\n---\ntampered\n"
	frozenRootSuccess  = "Frozen install: all dependencies pinned and verified"
)

var frozenRootPackage = map[string]string{
	".apm/agents/a.md":        frozenRootAgent,
	".apm/skills/s1/SKILL.md": "---\nname: s1\ndescription: d\n---\nskill\n",
	".apm/skills/s2/SKILL.md": "---\nname: s2\ndescription: d\n---\nskill\n",
}

// frozenRootLoader fails the test when a frozen install asks it for a package:
// the real loader would delete the local copy and then clone from the network.
type frozenRootLoader struct{ t *testing.T }

func (l frozenRootLoader) LoadPackage(ref *manifest.DependencyReference, _ string) (*manifest.Manifest, error) {
	l.t.Errorf("frozen install sent %s to the package loader", ref.RepoURL)
	return nil, errors.New("loader must not run")
}

func frozenRootLocalModule(t *testing.T, projectDir string) string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(projectDir, "apm_modules", "_local"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("apm_modules/_local has %d entries, want 1", len(entries))
	}
	return filepath.Join(projectDir, "apm_modules", "_local", entries[0].Name())
}

func TestInstall_Frozen_ProjectScopeKeepsLocalModule(t *testing.T) {
	t.Setenv("APM_CONFIG_DIR", t.TempDir())
	project := chdirTemp(t)
	writeTestFile(t, filepath.Join(project, "apm.yml"), "name: proj\nversion: 0.0.0\n")
	src := filepath.Join(t.TempDir(), "dep")
	writeTestFile(t, filepath.Join(src, "apm.yml"), "name: dep\nversion: 1.0.0\n")
	for rel, content := range frozenRootPackage {
		writeTestFile(t, filepath.Join(src, filepath.FromSlash(rel)), content)
	}
	install := &installDeps{tags: &mockInstallTagLister{}, loader: &gitops.RealPackageLoader{ModulesDir: "apm_modules"}}
	captureUninstallStdout(t, func() {
		if err := runInstall(install, false, true, "claude", nil, []string{src}); err != nil {
			t.Fatalf("install: %v", err)
		}
	})

	frozen := &installDeps{tags: &mockInstallTagLister{}, loader: frozenRootLoader{t}}
	var err error
	out := captureUninstallStdout(t, func() {
		err = runInstall(frozen, true, true, "claude", nil, nil)
	})

	if err != nil {
		t.Fatalf("frozen install: %v", err)
	}
	if !strings.Contains(out, frozenRootSuccess) {
		t.Errorf("missing success line:\n%s", out)
	}
	module := frozenRootLocalModule(t, project)
	if got := readTestFile(t, filepath.Join(module, ".apm", "agents", "a.md")); got != frozenRootAgent {
		t.Errorf("module copy of a.md = %q, want %q", got, frozenRootAgent)
	}
}
