package deploy

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestDeploySkillTo_PreservesSourcePermBitsWithOwnerRW(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows has no unix permission bits")
	}
	cases := []struct {
		srcMode  fs.FileMode
		wantMode fs.FileMode
	}{
		{0o400, 0o600},
		{0o444, 0o644},
		{0o555, 0o755},
		{0o600, 0o600},
		{0o640, 0o640},
		{0o644, 0o644},
		{0o700, 0o700},
		{0o750, 0o750},
		{0o755, 0o755},
		{0o775, 0o775},
		{0o777, 0o777},
		{fs.ModeSetuid | 0o755, 0o755},
		{fs.ModeSetgid | 0o755, 0o755},
		{fs.ModeSticky | 0o755, 0o755},
	}
	for _, tc := range cases {
		t.Run(tc.srcMode.String(), func(t *testing.T) {
			srcDir := filepath.Join(t.TempDir(), "tool")
			if err := os.MkdirAll(filepath.Join(srcDir, "scripts"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(srcDir, "SKILL.md"), []byte("---\nname: tool\ndescription: d\n---\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			scriptSrc := filepath.Join(srcDir, "scripts", "run.sh")
			if err := os.WriteFile(scriptSrc, []byte("#!/bin/sh\necho ok\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(scriptSrc, tc.srcMode); err != nil {
				t.Skipf("chmod %v: %v", tc.srcMode, err)
			}
			t.Cleanup(func() { _ = os.Chmod(scriptSrc, 0o600) })
			actualSrcInfo, err := os.Stat(scriptSrc)
			if err != nil {
				t.Fatal(err)
			}

			projectDir := t.TempDir()
			p := Primitive{Name: "tool", Type: TypeSkills, SrcPath: srcDir}
			if _, err := deploySkillTo(p, projectDir, ".claude/skills"); err != nil {
				t.Fatalf("deploySkillTo: %v", err)
			}
			gotInfo, err := os.Stat(filepath.Join(projectDir, ".claude", "skills", "tool", "scripts", "run.sh"))
			if err != nil {
				t.Fatal(err)
			}
			if gotInfo.Mode()&^fs.ModePerm != 0 {
				t.Errorf("special bits set: got %v", gotInfo.Mode())
			}
			if gotInfo.Mode().Perm() != tc.wantMode {
				t.Errorf("mode = %o, want %o (src %v)", gotInfo.Mode().Perm(), tc.wantMode, actualSrcInfo.Mode())
			}
		})
	}
}

func TestDeploySkillTo_UpdatesExistingModeOnReinstall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows has no unix permission bits")
	}
	srcDir := filepath.Join(t.TempDir(), "tool")
	if err := os.MkdirAll(filepath.Join(srcDir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "SKILL.md"), []byte("---\nname: tool\ndescription: d\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	scriptSrc := filepath.Join(srcDir, "scripts", "run.sh")
	if err := os.WriteFile(scriptSrc, []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(scriptSrc, 0o755); err != nil {
		t.Fatal(err)
	}

	projectDir := t.TempDir()
	dst := filepath.Join(projectDir, ".claude", "skills", "tool", "scripts", "run.sh")
	p := Primitive{Name: "tool", Type: TypeSkills, SrcPath: srcDir}
	if _, err := deploySkillTo(p, projectDir, ".claude/skills"); err != nil {
		t.Fatal(err)
	}
	for _, oldMode := range []fs.FileMode{0o644, 0o444} {
		if err := os.Chmod(dst, oldMode); err != nil {
			t.Fatal(err)
		}
		if _, err := deploySkillTo(p, projectDir, ".claude/skills"); err != nil {
			t.Fatalf("reinstall from %o: %v", oldMode, err)
		}
		info, err := os.Stat(dst)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o755 {
			t.Errorf("reinstall from %o: got mode %o, want 755", oldMode, info.Mode().Perm())
		}
	}
	if err := os.Chmod(scriptSrc, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := deploySkillTo(p, projectDir, ".claude/skills"); err != nil {
		t.Fatalf("reinstall after src chmod 644: %v", err)
	}
	info, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Errorf("after src chmod 644: got mode %o, want 644", info.Mode().Perm())
	}
}

func TestDeploySkillTo_SymlinkTargetModeNotChanged(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows has no unix permission bits")
	}
	root := t.TempDir()
	outside := filepath.Join(root, "outside.sh")
	if err := os.WriteFile(outside, []byte("#!/bin/sh\necho keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(outside, 0o644); err != nil {
		t.Fatal(err)
	}
	srcDir := filepath.Join(root, "src", "tool")
	if err := os.MkdirAll(filepath.Join(srcDir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "SKILL.md"), []byte("---\nname: tool\ndescription: d\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	srcScript := filepath.Join(srcDir, "scripts", "run.sh")
	if err := os.WriteFile(srcScript, []byte("#!/bin/sh\necho new\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(srcScript, 0o755); err != nil {
		t.Fatal(err)
	}
	projectDir := filepath.Join(root, "proj")
	dst := filepath.Join(projectDir, ".claude", "skills", "tool", "scripts", "run.sh")
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dst); err != nil {
		t.Fatal(err)
	}
	p := Primitive{Name: "tool", Type: TypeSkills, SrcPath: srcDir}
	if _, err := deploySkillTo(p, projectDir, ".claude/skills"); err != nil {
		t.Fatal(err)
	}
	dstInfo, err := os.Lstat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if dstInfo.Mode()&os.ModeSymlink != 0 {
		t.Fatal("destination stayed a symlink")
	}
	if dstInfo.Mode().Perm() != 0o755 {
		t.Errorf("dst mode = %o, want 755", dstInfo.Mode().Perm())
	}
	outInfo, err := os.Stat(outside)
	if err != nil {
		t.Fatal(err)
	}
	if outInfo.Mode().Perm() != 0o644 {
		t.Errorf("outside mode = %o, want 644", outInfo.Mode().Perm())
	}
}

func TestDeploySkillTo_FollowsInPackageSymlinkMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows has no unix permission bits")
	}
	srcDir := filepath.Join(t.TempDir(), "tool")
	if err := os.MkdirAll(filepath.Join(srcDir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "SKILL.md"), []byte("---\nname: tool\ndescription: d\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	realScript := filepath.Join(srcDir, "scripts", "real.sh")
	if err := os.WriteFile(realScript, []byte("#!/bin/sh\necho hi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(realScript, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real.sh", filepath.Join(srcDir, "scripts", "link.sh")); err != nil {
		t.Fatal(err)
	}
	projectDir := t.TempDir()
	p := Primitive{Name: "tool", Type: TypeSkills, SrcPath: srcDir, DepKey: "acme/tool"}
	if _, err := deploySkillTo(p, projectDir, ".claude/skills"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(projectDir, ".claude", "skills", "tool", "scripts", "link.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Errorf("linked script mode = %o, want 755", info.Mode().Perm())
	}
}

func TestRun_SkillScriptModeAcrossTargets(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows has no unix permission bits")
	}
	dir := t.TempDir()
	mod := filepath.Join(dir, "apm_modules", "_local", "ga")
	mkFile(t, mod, "apm.yml", "name: ga\nversion: 1.0.0\n")
	mkFile(t, mod, ".apm/skills/tool/SKILL.md", "---\nname: tool\ndescription: d\n---\n")
	script := filepath.Join(mod, ".apm", "skills", "tool", "scripts", "run.sh")
	if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho hi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	m, resolved := depManifest("_local/ga")
	targets := []string{"claude", "codex", "copilot", "antigravity", "opencode", "agent-skills"}
	res, err := Run(targets, dir, m, resolved, nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	var checked int
	for _, rel := range res.PerDep["_local/ga"].Files {
		if filepath.Base(rel) != "run.sh" {
			continue
		}
		checked++
		abs := filepath.Join(dir, filepath.FromSlash(rel))
		info, err := os.Stat(abs)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o755 {
			t.Errorf("%s: mode = %o, want 755", rel, info.Mode().Perm())
		}
		out, err := exec.Command(abs).CombinedOutput()
		if err != nil || string(out) != "hi\n" {
			t.Errorf("%s: exec = %q, %v", rel, out, err)
		}
	}
	if checked == 0 {
		t.Fatal("no deployed run.sh checked")
	}
}
