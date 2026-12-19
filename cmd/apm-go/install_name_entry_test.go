package main

import (
	"os"
	"testing"

	"github.com/apm-go/apm/internal/gitops"
)

func TestNameEntryWithAFieldItDoesNotTakeIsRefusedBeforeAnythingIsWritten(t *testing.T) {
	tests := []struct{ name, entry, want string }{
		{"alias with slash", "  - name: github/gh-stack\n    alias: other/pkg\n", "validate apm.yml: dependency entry 0: Invalid alias: other/pkg. Aliases can only contain letters, numbers, dots, underscores, and hyphens"},
		{"alias dotdot", "  - name: github/gh-stack\n    alias: \"..\"\n", "validate apm.yml: dependency entry 0: Invalid dependency alias '..': '.' and '..' are reserved directory names. Set alias to a name such as 'my-skill.v2' in apm.yml and rerun apm-go install."},
		{"ref", "  - name: github/gh-stack\n    ref: v0.2.0\n", "validate apm.yml: dependency entry 0: Unsupported field(s) for name dependency: 'ref'"},
	}
	deps := func() *installDeps {
		return &installDeps{tags: &mockInstallTagLister{}, loader: &gitops.RealPackageLoader{ModulesDir: "apm_modules"}}
	}
	steps := []struct {
		name string
		run  func() error
	}{
		{"install", func() error { return runInstall(deps(), false, false, "", nil, nil) }},
		{"install --frozen", func() error { return runInstall(deps(), true, false, "", nil, nil) }},
		{"update", func() error { return runUpdate(deps(), false, false, "", false) }},
		{"uninstall", func() error { return runUninstall([]string{"github/gh-stack"}, uninstallOptions{}) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			chdirTemp(t)
			yml := "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n" + tt.entry
			if err := os.WriteFile("apm.yml", []byte(yml), 0o644); err != nil {
				t.Fatal(err)
			}
			for _, step := range steps {
				var err error
				captureUninstallStdout(t, func() { err = step.run() })
				if err == nil || err.Error() != tt.want {
					t.Errorf("%s: error %v\nwant %s", step.name, err, tt.want)
				}
				if code := exitCodeOf(err); code != 1 {
					t.Errorf("%s: exit code %d, want 1", step.name, code)
				}
				if after, err := os.ReadFile("apm.yml"); err != nil || string(after) != yml {
					t.Errorf("%s: apm.yml changed (err %v):\n%s", step.name, err, after)
				}
				for _, p := range []string{"apm.lock.yaml", "apm_modules", ".claude", ".gitignore"} {
					if _, err := os.Lstat(p); !os.IsNotExist(err) {
						t.Errorf("%s: %s exists (err %v)", step.name, p, err)
					}
				}
			}
		})
	}
}
