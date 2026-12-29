package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/lockfile"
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
	staleRoot := filepath.Join(proj, "apm_modules", "_local", ".apm-copy-555555.tmp")
	stale := filepath.Join(staleRoot, ".apm", "skills", "big")
	if err := os.MkdirAll(stale, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staleRoot, ".apm-stage-owner"), []byte("apm-go:local-copy-stage:v1\n"), 0o600); err != nil {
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
		if err := os.WriteFile(journal, []byte(uninstallParentsHeader+"\n_local\n../escape\ntruncated-no-newline"), 0o644); err != nil {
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
		if err := os.WriteFile(journal, []byte(uninstallParentsHeader+"\n_local\n"), 0o644); err != nil {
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

func TestInstall_PreservesUserStageLookalikesAndCleansOwned(t *testing.T) {
	proj := t.TempDir()
	makeArenaDep(t, filepath.Join(proj, "dep"), 4)
	if err := os.WriteFile(filepath.Join(proj, "apm.yml"), []byte("name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - ./dep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	chdirRestore(t, proj)

	userSkillStage := filepath.Join(proj, ".claude", "skills", ".apm-skill-123.tmp")
	if err := os.MkdirAll(userSkillStage, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userSkillStage, "SKILL.md"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	userCopyStage := filepath.Join(proj, "apm_modules", "_local", ".apm-copy-123.tmp")
	if err := os.MkdirAll(userCopyStage, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userCopyStage, "mine"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}

	ownedSkillStage := filepath.Join(proj, ".claude", "skills", ".apm-skill-456.tmp")
	if err := os.MkdirAll(ownedSkillStage, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ownedSkillStage, ".apm-stage-owner"), []byte("apm-go:skill-stage:v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ownedSkillStage, "partial"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ownedCopyStage := filepath.Join(proj, "apm_modules", "_local", ".apm-copy-456.tmp")
	if err := os.MkdirAll(ownedCopyStage, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ownedCopyStage, ".apm-stage-owner"), []byte("apm-go:local-copy-stage:v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ownedCopyStage, "partial"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	emptySkillStage := filepath.Join(proj, ".claude", "skills", ".apm-skill-789.tmp")
	if err := os.MkdirAll(emptySkillStage, 0o755); err != nil {
		t.Fatal(err)
	}
	emptyCopyStage := filepath.Join(proj, "apm_modules", "_local", ".apm-copy-789.tmp")
	if err := os.MkdirAll(emptyCopyStage, 0o755); err != nil {
		t.Fatal(err)
	}

	deps := &installDeps{loader: &gitops.RealPackageLoader{ModulesDir: "apm_modules"}}
	if err := runInstall(deps, false, false, "", nil, nil); err != nil {
		t.Fatalf("install: %v", err)
	}

	gotSkill, err := os.ReadFile(filepath.Join(userSkillStage, "SKILL.md"))
	if err != nil || string(gotSkill) != "mine" {
		t.Fatalf("user skill stage = %q err=%v, want mine", gotSkill, err)
	}
	gotCopy, err := os.ReadFile(filepath.Join(userCopyStage, "mine"))
	if err != nil || string(gotCopy) != "mine" {
		t.Fatalf("user copy stage = %q err=%v, want mine", gotCopy, err)
	}
	for _, gone := range []string{ownedSkillStage, ownedCopyStage, emptySkillStage, emptyCopyStage} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected %s removed, err=%v", gone, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(proj, ".claude", "skills", "big", ".apm-stage-owner")); !os.IsNotExist(err) {
		t.Fatalf("deployed skill must not leak owner marker: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(proj, "apm_modules", "_local", "dep", ".apm-stage-owner")); !os.IsNotExist(err) {
		t.Fatalf("local copy must not leak owner marker: %v", err)
	}
}

func TestInstallFrozen_PreservesUserLocalCopyStageLookalikeWhenDepIntact(t *testing.T) {
	proj := t.TempDir()
	makeArenaDep(t, filepath.Join(proj, "dep"), 4)
	if err := os.WriteFile(filepath.Join(proj, "apm.yml"), []byte("name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - ./dep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	chdirRestore(t, proj)

	deps := &installDeps{loader: &gitops.RealPackageLoader{ModulesDir: "apm_modules"}}
	if err := runInstall(deps, false, false, "", nil, nil); err != nil {
		t.Fatalf("initial install: %v", err)
	}
	userCopyStage := filepath.Join(proj, "apm_modules", "_local", ".apm-copy-321.tmp")
	if err := os.MkdirAll(userCopyStage, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userCopyStage, "mine"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}

	d2 := &installDeps{loader: &gitops.RealPackageLoader{ModulesDir: "apm_modules"}}
	if err := runInstall(d2, true, false, "", nil, nil); err != nil {
		t.Fatalf("frozen install: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(userCopyStage, "mine"))
	if err != nil || string(got) != "mine" {
		t.Fatalf("user copy stage = %q err=%v, want mine", got, err)
	}
}

func TestUninstallParentsJournal_HeaderValidationAndNoUpwardRecursion(t *testing.T) {
	t.Run("headerless file and dirs survive install", func(t *testing.T) {
		proj := t.TempDir()
		makeArenaDep(t, filepath.Join(proj, "dep"), 2)
		if err := os.WriteFile(filepath.Join(proj, "apm.yml"), []byte("name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - ./dep\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		notesEmpty := filepath.Join(proj, "apm_modules", "notes", "empty")
		if err := os.MkdirAll(notesEmpty, 0o755); err != nil {
			t.Fatal(err)
		}
		journal := filepath.Join(proj, "apm_modules", ".apm-uninstall-parents-12.tmp")
		if err := os.WriteFile(journal, []byte("notes/empty\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		chdirRestore(t, proj)
		deps := &installDeps{loader: &gitops.RealPackageLoader{ModulesDir: "apm_modules"}}
		if err := runInstall(deps, false, false, "", nil, nil); err != nil {
			t.Fatalf("install: %v", err)
		}
		got, err := os.ReadFile(journal)
		if err != nil || string(got) != "notes/empty\n" {
			t.Fatalf("headerless journal = %q err=%v, want preserved", got, err)
		}
		if _, err := os.Stat(notesEmpty); err != nil {
			t.Fatalf("notes/empty must survive: %v", err)
		}
		if _, err := os.Stat(filepath.Join(proj, "apm_modules", "notes")); err != nil {
			t.Fatalf("notes must survive: %v", err)
		}
	})

	t.Run("valid header prunes only listed dir without upward recursion", func(t *testing.T) {
		proj := t.TempDir()
		notesDir := filepath.Join(proj, "apm_modules", "notes")
		notesEmpty := filepath.Join(notesDir, "empty")
		if err := os.MkdirAll(notesEmpty, 0o755); err != nil {
			t.Fatal(err)
		}
		journal := filepath.Join(proj, "apm_modules", ".apm-uninstall-parents-34.tmp")
		if err := os.WriteFile(journal, []byte(uninstallParentsHeader+"\nnotes/empty\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		chdirRestore(t, proj)
		cleanUninstallParents()
		if _, err := os.Stat(notesEmpty); !os.IsNotExist(err) {
			t.Fatalf("listed empty dir must be removed, err=%v", err)
		}
		if _, err := os.Stat(notesDir); err != nil {
			t.Fatalf("unlisted ancestor notes/ must survive: %v", err)
		}
		if _, err := os.Stat(journal); !os.IsNotExist(err) {
			t.Fatalf("valid journal must be removed, err=%v", err)
		}
	})

	t.Run("wrong header and symlink journal ignored", func(t *testing.T) {
		proj := t.TempDir()
		notesEmpty := filepath.Join(proj, "apm_modules", "notes", "empty")
		if err := os.MkdirAll(notesEmpty, 0o755); err != nil {
			t.Fatal(err)
		}
		wrong := filepath.Join(proj, "apm_modules", ".apm-uninstall-parents-56.tmp")
		if err := os.WriteFile(wrong, []byte("apm-go:uninstall-parents:v99\nnotes/empty\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		var link string
		if runtime.GOOS != "windows" {
			target := filepath.Join(t.TempDir(), "real-journal")
			if err := os.WriteFile(target, []byte(uninstallParentsHeader+"\nnotes/empty\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			link = filepath.Join(proj, "apm_modules", ".apm-uninstall-parents-78.tmp")
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
		}
		chdirRestore(t, proj)
		cleanUninstallParents()
		if _, err := os.Stat(notesEmpty); err != nil {
			t.Fatalf("notes/empty must survive: %v", err)
		}
		if _, err := os.Stat(wrong); err != nil {
			t.Fatalf("wrong-header file must survive: %v", err)
		}
		if link != "" {
			if _, err := os.Lstat(link); err != nil {
				t.Fatalf("symlink journal must survive: %v", err)
			}
		}
	})

	t.Run("writer emits header and all ancestors deep to shallow", func(t *testing.T) {
		proj := t.TempDir()
		if err := os.MkdirAll(filepath.Join(proj, "apm_modules"), 0o755); err != nil {
			t.Fatal(err)
		}
		chdirRestore(t, proj)
		name, err := writeUninstallParentsJournal([]moduleRemoval{
			{key: "k1", dir: "a/b/pkg"},
			{key: "k2", dir: "a/b/other"},
			{key: "k3", dir: "c/pkg"},
		})
		if err != nil {
			t.Fatalf("writeUninstallParentsJournal: %v", err)
		}
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		want := uninstallParentsHeader + "\na/b\na\nc\n"
		if string(data) != want {
			t.Fatalf("journal = %q, want %q", string(data), want)
		}
		emptyName, err := writeUninstallParentsJournal([]moduleRemoval{{key: "top", dir: "pkg"}})
		if err != nil || emptyName != "" {
			t.Fatalf("top-level removal journal = (%q, %v), want (\"\", nil)", emptyName, err)
		}
	})
}

func TestRemoveUninstallModuleDirs_JournalWriteFailureAbortsRemoval(t *testing.T) {
	setupPkg := func(t *testing.T) (string, string) {
		t.Helper()
		proj := t.TempDir()
		pkgFile := filepath.Join(proj, "apm_modules", "acme", "pkg", "file.txt")
		if err := os.MkdirAll(filepath.Dir(pkgFile), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(pkgFile, []byte("keep"), 0o644); err != nil {
			t.Fatal(err)
		}
		return proj, pkgFile
	}

	t.Run("create error aborts without removing package", func(t *testing.T) {
		proj, pkgFile := setupPkg(t)
		chdirRestore(t, proj)
		orig := createUninstallParentsTemp
		createUninstallParentsTemp = func() (*os.File, error) {
			return nil, errors.New("injected create failure")
		}
		defer func() { createUninstallParentsTemp = orig }()

		_, _, err := removeUninstallModuleDirs([]moduleRemoval{{key: "acme/pkg", dir: "acme/pkg"}})
		if err == nil {
			t.Fatal("expected error when journal creation fails")
		}
		if _, statErr := os.Stat(pkgFile); statErr != nil {
			t.Fatalf("package must survive journal create failure: %v", statErr)
		}
	})

	t.Run("write error removes partial file and aborts", func(t *testing.T) {
		proj, pkgFile := setupPkg(t)
		chdirRestore(t, proj)
		orig := createUninstallParentsTemp
		var partial string
		createUninstallParentsTemp = func() (*os.File, error) {
			f, err := os.CreateTemp("apm_modules", uninstallParentsPrefix+"*"+uninstallParentsSuffix)
			if err != nil {
				return nil, err
			}
			partial = f.Name()
			_ = f.Close()
			return f, nil
		}
		defer func() { createUninstallParentsTemp = orig }()

		_, _, err := removeUninstallModuleDirs([]moduleRemoval{{key: "acme/pkg", dir: "acme/pkg"}})
		if err == nil {
			t.Fatal("expected error when journal write fails")
		}
		if partial != "" {
			if _, statErr := os.Stat(partial); !os.IsNotExist(statErr) {
				t.Fatalf("partial journal must be removed, err=%v", statErr)
			}
		}
		if _, statErr := os.Stat(pkgFile); statErr != nil {
			t.Fatalf("package must survive journal write failure: %v", statErr)
		}
	})

	t.Run("read-only apm_modules aborts on non-root unix", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("chmod 0555 does not block writes for root or on windows")
		}
		proj, pkgFile := setupPkg(t)
		modulesDir := filepath.Join(proj, "apm_modules")
		if err := os.Chmod(modulesDir, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(modulesDir, 0o755) })
		chdirRestore(t, proj)

		_, _, err := removeUninstallModuleDirs([]moduleRemoval{{key: "acme/pkg", dir: "acme/pkg"}})
		if err == nil {
			t.Fatal("expected error when apm_modules is read-only")
		}
		if _, statErr := os.Stat(pkgFile); statErr != nil {
			t.Fatalf("package must survive read-only apm_modules: %v", statErr)
		}
	})
}

func TestStageOwner_InstallPreservesUppercaseAndLocksHash(t *testing.T) {
	const upperName = ".APM-STAGE-OWNER"
	proj := t.TempDir()
	skillDir := filepath.Join(proj, "dep", ".apm", "skills", "big")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "apm.yml"), []byte("name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - ./dep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "dep", "apm.yml"), []byte("name: dep\nversion: 1.0.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: big\ndescription: d\n---\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, upperName), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	chdirRestore(t, proj)

	deps := &installDeps{loader: &gitops.RealPackageLoader{ModulesDir: "apm_modules"}}
	if err := runInstall(deps, false, false, "", nil, nil); err != nil {
		t.Fatalf("install: %v", err)
	}

	destDir := filepath.Join(proj, ".claude", "skills", "big")
	entries, err := os.ReadDir(destDir)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range entries {
		if e.Name() == upperName {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected exact entry %s in %s, got %v", upperName, destDir, entries)
	}
	got, err := os.ReadFile(filepath.Join(destDir, upperName))
	if err != nil || string(got) != "mine\n" {
		t.Fatalf("deployed %s = %q err=%v, want mine\\n", upperName, got, err)
	}

	wantHash, err := lockfile.HashDeployedFile(filepath.Join(destDir, upperName))
	if err != nil {
		t.Fatalf("HashDeployedFile: %v", err)
	}
	lockData, err := os.ReadFile(filepath.Join(proj, "apm.lock.yaml"))
	if err != nil {
		t.Fatalf("read apm.lock.yaml: %v", err)
	}
	relPath := ".claude/skills/big/" + upperName
	if !strings.Contains(string(lockData), relPath) {
		t.Fatalf("apm.lock.yaml missing %s:\n%s", relPath, string(lockData))
	}
	if !strings.Contains(string(lockData), wantHash) {
		t.Fatalf("apm.lock.yaml missing hash %s for %s:\n%s", wantHash, relPath, string(lockData))
	}
}
