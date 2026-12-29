package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/gitops"
)

func arenaProjectTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil || rel == "." {
			return err
		}
		slash := filepath.ToSlash(rel)
		if strings.HasPrefix(slash, "dep") || strings.HasPrefix(slash, "lib") {
			return nil
		}
		if d.IsDir() {
			out[slash] = "DIR"
			return nil
		}
		data, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		if slash == "apm.lock.yaml" {
			var lines []string
			for _, line := range strings.Split(string(data), "\n") {
				if strings.HasPrefix(line, "generated_at:") || strings.HasPrefix(line, "apm_version:") {
					continue
				}
				lines = append(lines, line)
			}
			out[slash] = "FILE:" + strings.Join(lines, "\n")
			return nil
		}
		out[slash] = "FILE:" + string(data)
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return out
}

func makeArenaDep(t *testing.T, dir string, count int) {
	t.Helper()
	dataDir := filepath.Join(dir, ".apm", "skills", "big", "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "apm.yml"), []byte("name: dep\nversion: 1.0.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".apm", "skills", "big", "SKILL.md"), []byte("---\nname: big\ndescription: d\n---\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < count; i++ {
		if err := os.WriteFile(filepath.Join(dataDir, fmt.Sprintf("%d.txt", i)), []byte(fmt.Sprintf("file %d\n", i)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func chdirRestore(t *testing.T, dir string) {
	t.Helper()
	orig, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(orig) })
}

func TestInstall_Property_KilledSkillDeployRerunMatchesOracle(t *testing.T) {
	oracle := t.TempDir()
	makeArenaDep(t, filepath.Join(oracle, "dep"), 8)
	if err := os.WriteFile(filepath.Join(oracle, "apm.yml"), []byte("name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - ./dep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	chdirRestore(t, oracle)
	deps := &installDeps{loader: &gitops.RealPackageLoader{ModulesDir: "apm_modules"}}
	if err := runInstall(deps, false, false, "", nil, nil); err != nil {
		t.Fatalf("oracle install: %v", err)
	}
	oracleTree := arenaProjectTree(t, oracle)

	sentinel := errors.New("simulated kill")
	for stopAt := 0; stopAt <= 12; stopAt++ {
		proj := t.TempDir()
		makeArenaDep(t, filepath.Join(proj, "dep"), 8)
		if err := os.WriteFile(filepath.Join(proj, "apm.yml"), []byte("name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - ./dep\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		chdirRestore(t, proj)
		n := 0
		restore := deploy.SetBeforeWrite(func() error {
			n++
			if n > stopAt {
				return sentinel
			}
			return nil
		})
		d := &installDeps{loader: &gitops.RealPackageLoader{ModulesDir: "apm_modules"}}
		_ = runInstall(d, false, false, "", nil, nil)
		restore()

		skillDir := filepath.Join(proj, ".claude", "skills", "big")
		if _, err := os.Stat(skillDir); err == nil {
			if _, statErr := os.Stat(filepath.Join(skillDir, "data", "7.txt")); statErr != nil {
				t.Fatalf("stopAt=%d left partial skill dir", stopAt)
			}
		}

		d2 := &installDeps{loader: &gitops.RealPackageLoader{ModulesDir: "apm_modules"}}
		if err := runInstall(d2, false, false, "", nil, nil); err != nil {
			t.Fatalf("stopAt=%d rerun failed: %v", stopAt, err)
		}
		gotTree := arenaProjectTree(t, proj)
		if !reflect.DeepEqual(gotTree, oracleTree) {
			t.Fatalf("stopAt=%d rerun tree differs from oracle", stopAt)
		}
	}
}

func TestInstallFrozen_CleansStaleLocalCopyStageAndRestoresFullCopy(t *testing.T) {
	proj := t.TempDir()
	makeArenaDep(t, filepath.Join(proj, "dep"), 8)
	if err := os.WriteFile(filepath.Join(proj, "apm.yml"), []byte("name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - ./dep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	chdirRestore(t, proj)

	deps := &installDeps{loader: &gitops.RealPackageLoader{ModulesDir: "apm_modules"}}
	if err := runInstall(deps, false, false, "", nil, nil); err != nil {
		t.Fatalf("initial install: %v", err)
	}
	oracleLocal := arenaProjectTree(t, filepath.Join(proj, "apm_modules", "_local", "dep"))

	if err := os.RemoveAll(filepath.Join(proj, "apm_modules")); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(proj, "apm_modules", "_local", ".apm-copy-555555.tmp", ".apm", "skills", "big")
	if err := os.MkdirAll(stale, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stale, "partial.txt"), []byte("partial"), 0o644); err != nil {
		t.Fatal(err)
	}
	lookalike := filepath.Join(proj, "apm_modules", "_local", ".apm-copy-user.tmp")
	if err := os.MkdirAll(lookalike, 0o755); err != nil {
		t.Fatal(err)
	}

	d2 := &installDeps{loader: &gitops.RealPackageLoader{ModulesDir: "apm_modules"}}
	if err := runInstall(d2, true, false, "", nil, nil); err != nil {
		t.Fatalf("frozen rerun: %v", err)
	}

	gotLocal := arenaProjectTree(t, filepath.Join(proj, "apm_modules", "_local", "dep"))
	if !reflect.DeepEqual(gotLocal, oracleLocal) {
		t.Fatalf("frozen local copy mismatch: got %d entries, want %d", len(gotLocal), len(oracleLocal))
	}
	if _, err := os.Stat(filepath.Join(proj, "apm_modules", "_local", ".apm-copy-555555.tmp")); !os.IsNotExist(err) {
		t.Fatalf("expected stale stage removed, stat err=%v", err)
	}
	if _, err := os.Stat(lookalike); err != nil {
		t.Fatalf("user lookalike dir must survive: %v", err)
	}
}

func TestUninstall_CleansEmptyRecordedParentsAndPreservesUserEmptyDirs(t *testing.T) {
	setup := func(t *testing.T) string {
		t.Helper()
		proj := t.TempDir()
		if err := os.MkdirAll(filepath.Join(proj, "lib", "a", ".apm", "agents"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(proj, "lib", "a", ".apm", "skills", "a"), 0o755); err != nil {
			t.Fatal(err)
		}
		content := []byte("---\nname: a\ndescription: d\n---\none\n")
		if err := os.WriteFile(filepath.Join(proj, "lib", "a", ".apm", "agents", "a.agent.md"), content, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(proj, "lib", "a", ".apm", "skills", "a", "SKILL.md"), content, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(proj, "lib", "a", "apm.yml"), []byte("name: a\nversion: 1.0.0\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(proj, "apm.yml"), []byte("name: p\nversion: 1.0.0\ntargets: [claude, codex]\ndependencies:\n  apm:\n    - ./lib/a\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		chdirRestore(t, proj)
		deps := &installDeps{loader: &gitops.RealPackageLoader{ModulesDir: "apm_modules"}}
		if err := runInstall(deps, false, false, "", nil, nil); err != nil {
			t.Fatalf("install: %v", err)
		}
		return proj
	}

	oracle := setup(t)
	chdirRestore(t, oracle)
	if err := runUninstall([]string{"./lib/a"}, uninstallOptions{}); err != nil {
		t.Fatalf("oracle uninstall: %v", err)
	}
	oracleTree := arenaProjectTree(t, oracle)

	t.Run("window1 empty .agents after killed deploy cleanup", func(t *testing.T) {
		proj := setup(t)
		chdirRestore(t, proj)
		if err := os.RemoveAll(filepath.Join(proj, ".agents", "skills")); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(filepath.Join(proj, ".agents", "agents")); err != nil {
			t.Fatal(err)
		}
		if err := runUninstall([]string{"./lib/a"}, uninstallOptions{}); err != nil {
			t.Fatalf("rerun uninstall: %v", err)
		}
		if got := arenaProjectTree(t, proj); !reflect.DeepEqual(got, oracleTree) {
			t.Fatalf("got tree = %v, want %v", got, oracleTree)
		}
	})

	t.Run("window2 empty apm_modules/_local with journal after lock removed", func(t *testing.T) {
		proj := setup(t)
		chdirRestore(t, proj)
		if err := runUninstall([]string{"./lib/a"}, uninstallOptions{}); err != nil {
			t.Fatalf("uninstall: %v", err)
		}
		if err := os.MkdirAll(filepath.Join(proj, "apm_modules", "_local"), 0o755); err != nil {
			t.Fatal(err)
		}
		journal := filepath.Join(proj, "apm_modules", ".apm-uninstall-parents-12345.tmp")
		if err := os.WriteFile(journal, []byte("_local\n../escape\ntruncated-no-newline"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := runUninstall([]string{"./lib/a"}, uninstallOptions{}); err != nil {
			t.Fatalf("rerun uninstall: %v", err)
		}
		if got := arenaProjectTree(t, proj); !reflect.DeepEqual(got, oracleTree) {
			t.Fatalf("got tree = %v, want %v", got, oracleTree)
		}
	})

	t.Run("user empty dirs preserved without journal", func(t *testing.T) {
		proj := setup(t)
		chdirRestore(t, proj)
		if err := runUninstall([]string{"./lib/a"}, uninstallOptions{}); err != nil {
			t.Fatalf("uninstall: %v", err)
		}
		userLocal := filepath.Join(proj, "apm_modules", "_local")
		userAgents := filepath.Join(proj, ".agents")
		if err := os.MkdirAll(userLocal, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(userAgents, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := runUninstall([]string{"./lib/a"}, uninstallOptions{}); err != nil {
			t.Fatalf("rerun uninstall: %v", err)
		}
		if _, err := os.Stat(userLocal); err != nil {
			t.Fatalf("user empty apm_modules/_local must survive: %v", err)
		}
		if _, err := os.Stat(userAgents); err != nil {
			t.Fatalf("user empty .agents must survive: %v", err)
		}
	})

	t.Run("non-empty _local survives even with journal", func(t *testing.T) {
		proj := setup(t)
		chdirRestore(t, proj)
		if err := runUninstall([]string{"./lib/a"}, uninstallOptions{}); err != nil {
			t.Fatalf("uninstall: %v", err)
		}
		userFile := filepath.Join(proj, "apm_modules", "_local", "mine.txt")
		if err := os.MkdirAll(filepath.Dir(userFile), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(userFile, []byte("keep"), 0o644); err != nil {
			t.Fatal(err)
		}
		journal := filepath.Join(proj, "apm_modules", ".apm-uninstall-parents-99999.tmp")
		if err := os.WriteFile(journal, []byte("_local\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := runUninstall([]string{"./lib/a"}, uninstallOptions{}); err != nil {
			t.Fatalf("rerun uninstall: %v", err)
		}
		if _, err := os.Stat(userFile); err != nil {
			t.Fatalf("user file in _local must survive: %v", err)
		}
		if _, err := os.Stat(journal); !os.IsNotExist(err) {
			t.Fatalf("journal should be removed, stat err=%v", err)
		}
	})
}
