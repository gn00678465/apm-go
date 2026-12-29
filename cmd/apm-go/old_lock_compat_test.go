package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
)

func setupSharedCodexV040Fixture(t *testing.T, hookState string) (project, home string) {
	t.Helper()
	base := t.TempDir()
	project = filepath.Join(base, "p")
	home = filepath.Join(base, "h")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	fxDir := filepath.Join("testdata", "oldlocks", "shared-codex-hook-v0.4.0")
	for _, pkg := range []string{"one", "two"} {
		writeTestFile(t, filepath.Join(project, "lib", pkg, "apm.yml"), "name: "+pkg+"\nversion: 1.0.0\n")
		writeTestFile(t, filepath.Join(project, "lib", pkg, ".apm", "hooks", pkg+".json"), readTestFile(t, filepath.Join(fxDir, pkg+".json")))
	}
	writeTestFile(t, filepath.Join(project, "apm.yml"), readTestFile(t, filepath.Join(fxDir, "apm.yml")))
	writeTestFile(t, filepath.Join(project, "apm.lock.yaml"), readTestFile(t, filepath.Join(fxDir, "apm.lock.yaml")))
	switch hookState {
	case "present":
		writeTestFile(t, filepath.Join(project, ".codex", "hooks.json"), readTestFile(t, filepath.Join(fxDir, "codex-hooks.json")))
	case "modified":
		writeTestFile(t, filepath.Join(project, ".codex", "hooks.json"), "{}\n")
	case "missing":
	default:
		t.Fatalf("unknown hookState %q", hookState)
	}
	return project, home
}

func TestOldLock_SharedCodexHookV040_FrozenAndAuditExplainRepair(t *testing.T) {
	t.Parallel()
	const hint = "old lock format with conflicting hashes for a shared hook config; run 'apm-go install' once to repair it"

	for _, state := range []string{"present", "modified", "missing"} {
		t.Run("non-ci/"+state, func(t *testing.T) {
			t.Parallel()
			project, home := setupSharedCodexV040Fixture(t, state)
			res, err := runChild(project, home, nil, "install", "--frozen")
			if err != nil {
				t.Fatal(err)
			}
			if res.code != 1 {
				t.Fatalf("install --frozen exit %d, want 1\n%s", res.code, res.text())
			}
			if !strings.Contains(res.text(), "content-integrity violation: .codex/hooks.json") || !strings.Contains(res.text(), hint) {
				t.Errorf("install --frozen missing expected message:\n%s", res.text())
			}
			if strings.Contains(res.text(), "where the environment variable CI is not set") {
				t.Errorf("install --frozen unexpectedly printed CI note:\n%s", res.text())
			}

			aud, err := runChild(project, home, nil, "audit")
			if err != nil {
				t.Fatal(err)
			}
			if aud.code != 1 {
				t.Fatalf("audit exit %d, want 1\n%s", aud.code, aud.text())
			}
			if !strings.Contains(aud.text(), "content-integrity violation: .codex/hooks.json") || !strings.Contains(aud.text(), hint) {
				t.Errorf("audit missing expected message:\n%s", aud.text())
			}
			if strings.Contains(aud.text(), "where the environment variable CI is not set") {
				t.Errorf("audit unexpectedly printed CI note:\n%s", aud.text())
			}
		})
	}

	t.Run("ci-note", func(t *testing.T) {
		t.Parallel()
		project, home := setupSharedCodexV040Fixture(t, "present")
		env := []string{"CI=1"}
		res, err := runChild(project, home, env, "install", "--frozen")
		if err != nil {
			t.Fatal(err)
		}
		if res.code != 1 || !strings.Contains(res.text(), hint) || !strings.Contains(res.text(), "where the environment variable CI is not set") {
			t.Errorf("CI install --frozen exit %d:\n%s", res.code, res.text())
		}
		aud, err := runChild(project, home, env, "audit")
		if err != nil {
			t.Fatal(err)
		}
		if aud.code != 1 || !strings.Contains(aud.text(), hint) || !strings.Contains(aud.text(), "where the environment variable CI is not set") {
			t.Errorf("CI audit exit %d:\n%s", aud.code, aud.text())
		}
	})

	t.Run("install-repairs-lock", func(t *testing.T) {
		t.Parallel()
		project, home := setupSharedCodexV040Fixture(t, "present")
		res, err := runChild(project, home, nil, "install")
		if err != nil {
			t.Fatal(err)
		}
		if res.code != 0 {
			t.Fatalf("install exit %d\n%s", res.code, res.text())
		}
		frozen, err := runChild(project, home, nil, "install", "--frozen")
		if err != nil {
			t.Fatal(err)
		}
		if frozen.code != 0 {
			t.Fatalf("install --frozen after repair exit %d\n%s", frozen.code, frozen.text())
		}
		aud, err := runChild(project, home, nil, "audit")
		if err != nil {
			t.Fatal(err)
		}
		if aud.code != 0 {
			t.Fatalf("audit after repair exit %d\n%s", aud.code, aud.text())
		}
	})
}

func TestOldLock_SharedHookHint_AllSharedTargetsAndNegativeCases(t *testing.T) {
	t.Parallel()
	const hint = "old lock format with conflicting hashes for a shared hook config; run 'apm-go install' once to repair it"
	hashA := lockfile.HashBytes([]byte("a"))
	hashB := lockfile.HashBytes([]byte("b"))

	for _, rel := range []string{".codex/hooks.json", ".claude/settings.json", ".agents/hooks.json"} {
		t.Run("dep-and-local/"+rel, func(t *testing.T) {
			t.Parallel()
			base := t.TempDir()
			project, home := filepath.Join(base, "p"), filepath.Join(base, "h")
			if err := os.MkdirAll(home, 0o755); err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, filepath.Join(project, rel), "b")
			writeTestFile(t, filepath.Join(project, "apm.yml"), "name: p\nversion: 1.0.0\ntargets: [codex, claude, antigravity]\n")
			writeTestFile(t, filepath.Join(project, "apm.lock.yaml"),
				"lockfile_version: '1'\n"+
					"dependencies:\n"+
					"- repo_url: _local/one\n"+
					"  source: local\n"+
					"  deployed_file_hashes:\n"+
					"    "+rel+": "+hashA+"\n"+
					"local_deployed_file_hashes:\n"+
					"  "+rel+": "+hashB+"\n",
			)
			for _, args := range [][]string{{"install", "--frozen"}, {"audit"}} {
				res, err := runChild(project, home, nil, args...)
				if err != nil {
					t.Fatal(err)
				}
				if res.code != 1 || !strings.Contains(res.text(), hint) {
					t.Errorf("%v on %s: exit %d\n%s", args, rel, res.code, res.text())
				}
			}
		})
	}

	t.Run("single-entry-tampered-shared-hook-no-hint", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		project, home := filepath.Join(base, "p"), filepath.Join(base, "h")
		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(project, ".codex", "hooks.json"), "tampered")
		writeTestFile(t, filepath.Join(project, "apm.yml"), "name: p\nversion: 1.0.0\ntargets: [codex]\n")
		writeTestFile(t, filepath.Join(project, "apm.lock.yaml"),
			"lockfile_version: '1'\n"+
				"dependencies:\n"+
				"- repo_url: _local/one\n"+
				"  source: local\n"+
				"  deployed_file_hashes:\n"+
				"    .codex/hooks.json: "+hashA+"\n",
		)
		for _, args := range [][]string{{"install", "--frozen"}, {"audit"}} {
			res, err := runChild(project, home, nil, args...)
			if err != nil {
				t.Fatal(err)
			}
			if res.code != 1 || strings.Contains(res.text(), hint) {
				t.Errorf("%v unexpectedly included old lock hint: exit %d\n%s", args, res.code, res.text())
			}
		}
	})

	t.Run("non-shared-file-conflict-no-hint", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		project, home := filepath.Join(base, "p"), filepath.Join(base, "h")
		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(project, ".claude", "agents", "a.md"), "b")
		writeTestFile(t, filepath.Join(project, "apm.yml"), "name: p\nversion: 1.0.0\ntargets: [claude]\n")
		writeTestFile(t, filepath.Join(project, "apm.lock.yaml"),
			"lockfile_version: '1'\n"+
				"dependencies:\n"+
				"- repo_url: _local/one\n"+
				"  source: local\n"+
				"  deployed_file_hashes:\n"+
				"    .claude/agents/a.md: "+hashA+"\n"+
				"- repo_url: _local/two\n"+
				"  source: local\n"+
				"  deployed_file_hashes:\n"+
				"    .claude/agents/a.md: "+hashB+"\n",
		)
		for _, args := range [][]string{{"install", "--frozen"}, {"audit"}} {
			res, err := runChild(project, home, nil, args...)
			if err != nil {
				t.Fatal(err)
			}
			if res.code != 1 || strings.Contains(res.text(), hint) {
				t.Errorf("%v unexpectedly included old lock hint: exit %d\n%s", args, res.code, res.text())
			}
		}
	})
}

func TestLockfileV4_RejectionMessageAcrossCommands(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	project, home := filepath.Join(base, "p"), filepath.Join(base, "h")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(project, "lib", "ga", "apm.yml"), "name: ga\nversion: 1.0.0\n")
	writeTestFile(t, filepath.Join(project, "lib", "ga", ".apm", "agents", "rev.agent.md"), "---\nname: rev\ndescription: d\n---\nx\n")
	writeTestFile(t, filepath.Join(project, "apm.yml"), "name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - ./lib/ga\n")
	writeTestFile(t, filepath.Join(project, "apm.lock.yaml"), "lockfile_version: '4'\ndependencies: []\n")

	for _, tc := range []struct {
		args []string
		code int
	}{
		{[]string{"install"}, 1},
		{[]string{"install", "--frozen"}, 1},
		{[]string{"update"}, 1},
		{[]string{"update", "--dry-run"}, 1},
		{[]string{"uninstall", "./lib/ga"}, 1},
		{[]string{"audit"}, 1},
		{[]string{"deps", "list"}, 0},
		{[]string{"deps", "tree"}, 0},
		{[]string{"compile"}, 1},
	} {
		res, err := runChild(project, home, nil, tc.args...)
		if err != nil {
			t.Fatal(err)
		}
		if res.code != tc.code {
			t.Errorf("%v: exit %d, want %d\n%s", tc.args, res.code, tc.code, res.text())
		}
		out := res.text()
		for _, want := range []string{
			`unsupported lockfile_version "4"`,
			"supported versions: 1, 2",
			"delete apm.lock.yaml",
			"apm-go install",
			"pinned commits are lost",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("%v: output missing %q:\n%s", tc.args, want, out)
			}
		}
		if strings.Contains(out, "upgrade your tool") {
			t.Errorf("%v: output still contains misleading upgrade hint:\n%s", tc.args, out)
		}
	}

	res, err := runChild(project, home, []string{"CI=1"}, "audit")
	if err != nil {
		t.Fatal(err)
	}
	if res.code != 1 || !strings.Contains(res.text(), "where the environment variable CI is not set") {
		t.Errorf("CI audit missing CI note: exit %d\n%s", res.code, res.text())
	}
}
