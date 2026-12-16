package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Issue #50 follow-up (owner ruling of 2026-10-13): a skill directory the
// user replaced by a symlink to a directory of their own is not the deploy's
// any more. Nothing is deleted through it, also a file with the same bytes
// as the package's, and the symlink stays.

// userSkillDir makes a directory with a copy of the deployed SKILL.md and a
// file of the user's own, and puts a symlink to it at link.
func userSkillDir(t *testing.T, link, skillMD string) (own string) {
	t.Helper()
	own = filepath.Join(t.TempDir(), "own")
	writeTestFile(t, filepath.Join(own, "SKILL.md"), skillMD)
	writeTestFile(t, filepath.Join(own, "notes.md"), "mine\n")
	if err := os.RemoveAll(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(own, link); err != nil {
		t.Fatal(err)
	}
	return own
}

func assertUserSkillDirIntact(t *testing.T, link, own, skillMD string) {
	t.Helper()
	assertLinkTarget(t, link, own)
	if got := readTestFile(t, filepath.Join(own, "SKILL.md")); got != skillMD {
		t.Errorf("the user's SKILL.md = %q, want %q", got, skillMD)
	}
	if got := readTestFile(t, filepath.Join(own, "notes.md")); got != "mine\n" {
		t.Errorf("the user's notes.md = %q", got)
	}
}

const localSkillMD = "---\nname: sk\ndescription: d\n---\nskill\n"

func TestUninstall_KeepsFilesBehindUserSkillSymlink(t *testing.T) {
	localSkillProject(t)
	mustRunCLI(t, "install")
	link := filepath.Join(".claude", "skills", "sk")
	own := userSkillDir(t, link, localSkillMD)

	out := mustRunCLI(t, "uninstall", "./dep")

	assertUserSkillDirIntact(t, link, own, localSkillMD)
	if strings.Count(out, `keeping ".claude/skills/sk": it is a symlink`) != 1 {
		t.Errorf("want one warning that names the symlink:\n%s", out)
	}
	if _, err := os.Lstat(filepath.Join(".claude", "rules", "dep.md")); !os.IsNotExist(err) {
		t.Errorf("uninstall did not run: .claude/rules/dep.md still present (Lstat err = %v)", err)
	}
}

func TestInstall_StaleCleanup_KeepsFilesBehindUserSkillSymlink(t *testing.T) {
	localSkillProject(t)
	mustRunCLI(t, "install")
	link := filepath.Join(".claude", "skills", "sk")
	own := userSkillDir(t, link, localSkillMD)
	if err := os.RemoveAll(filepath.Join("dep", ".apm", "skills")); err != nil {
		t.Fatal(err)
	}

	out := mustRunCLI(t, "install")

	assertUserSkillDirIntact(t, link, own, localSkillMD)
	if strings.Count(out, `keeping ".claude/skills/sk": it is a symlink`) != 1 {
		t.Errorf("want one warning that names the symlink:\n%s", out)
	}
	// The user's entry leaves the lock: the warning is not repeated, and a
	// frozen install does not check a file that is the user's.
	if lock := lockOnDisk(t); strings.Contains(lock, ".claude/skills/sk") {
		t.Errorf("the lock still records the user's entry:\n%s", lock)
	}
	if again := mustRunCLI(t, "install"); strings.Contains(again, "keeping") {
		t.Errorf("second install: want no warning:\n%s", again)
	}
	writeTestFile(t, filepath.Join(own, "SKILL.md"), "edited by the user\n")
	if _, _, exitCode := runCompileCLI(t, "install", "--frozen"); exitCode != 0 {
		t.Errorf("install --frozen fails on the user's edited file: exit %d", exitCode)
	}
}

// The package still has the skill: the place is the deploy's. The user's
// symlink is replaced by the skill's own directory and nothing is written
// into the directory it led to.
func TestInstall_ReplacesUserSkillSymlinkWithoutWritingThroughIt(t *testing.T) {
	localSkillProject(t)
	mustRunCLI(t, "install")
	link := filepath.Join(".claude", "skills", "sk")
	own := filepath.Join(t.TempDir(), "own")
	writeTestFile(t, filepath.Join(own, "SKILL.md"), "MY OWN SKILL\n")
	if err := os.RemoveAll(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(own, link); err != nil {
		t.Fatal(err)
	}

	mustRunCLI(t, "install")

	if isSymlinkForTest(t, link) {
		t.Error(".claude/skills/sk is still a symlink")
	}
	if got := readTestFile(t, filepath.Join(link, "SKILL.md")); got != localSkillMD {
		t.Errorf("deployed SKILL.md = %q, want the package's", got)
	}
	if got := readTestFile(t, filepath.Join(own, "SKILL.md")); got != "MY OWN SKILL\n" {
		t.Errorf("the user's SKILL.md = %q, want it untouched", got)
	}
	if _, err := os.Lstat(filepath.Join(own, "extra.txt")); !os.IsNotExist(err) {
		t.Errorf("the package's extra.txt was written into the user's directory (Lstat err = %v)", err)
	}
}

// The user's directory has one of the two files the lock records.
func TestUninstall_KeptCountsOnlyFilesThatExistBehindUserSkillSymlink(t *testing.T) {
	localSkillProject(t)
	mustRunCLI(t, "install")
	userSkillDir(t, filepath.Join(".claude", "skills", "sk"), localSkillMD)

	out := mustRunCLI(t, "uninstall", "./dep")

	if !strings.Contains(out, "Kept 1 deployed file(s)") {
		t.Errorf("want one kept file:\n%s", out)
	}
}

// codex, opencode and copilot share .agents/skills/<name>: the first deploy
// replaces the user's symlink, the others find the directory.
func TestInstall_ReplacesUserSkillSymlinkSharedByThreeTargets(t *testing.T) {
	localSkillProject(t)
	mustRunCLI(t, "install", "--target", "codex,opencode,copilot")
	link := filepath.Join(".agents", "skills", "sk")
	before := lockOnDisk(t)
	own := filepath.Join(t.TempDir(), "own")
	writeTestFile(t, filepath.Join(own, "SKILL.md"), "MY OWN SKILL\n")
	if err := os.RemoveAll(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(own, link); err != nil {
		t.Fatal(err)
	}

	mustRunCLI(t, "install", "--target", "codex,opencode,copilot")

	if isSymlinkForTest(t, link) {
		t.Error(".agents/skills/sk is still a symlink")
	}
	if got := readTestFile(t, filepath.Join(own, "SKILL.md")); got != "MY OWN SKILL\n" {
		t.Errorf("the user's SKILL.md = %q, want it untouched", got)
	}
	if got := lockOnDisk(t); got != before {
		t.Errorf("the lock changed:\n%s\nwant\n%s", got, before)
	}
}
