package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Issue #86, second half: a deployed path whose directory leads out of its
// target root (.claude) through a symlink is neither removed nor written.

var elapsed86 = regexp.MustCompile(`in [0-9.]+s\.`)

func runCLI86(t *testing.T, args ...string) (string, int) {
	t.Helper()
	stdout, _, code := runCompileCLI(t, args...)
	return elapsed86.ReplaceAllString(stdout, "in <t>s."), code
}

// linkOutside86 moves dir (relative to the working directory) to
// outside/<name> and links it back.
func linkOutside86(t *testing.T, root, dir, name string) string {
	t.Helper()
	outside := filepath.Join(root, "outside", name)
	if err := os.Rename(dir, outside); err != nil {
		t.Fatal(err)
	}
	link86(t, outside, dir)
	return outside
}

func uninstallTargetRefused86(paths ...string) string {
	out := " x Uninstall could not remove tracked target files; manifest and lockfile ownership were preserved. Package directories may already have been removed.\n"
	for _, p := range paths {
		out += " x   - " + p + "\n"
	}
	return out + " x Resolve or remove the listed files, then retry uninstall.\n"
}

func keepOutside86(link, resolved, root string) string {
	return ` ! keeping "` + link + `": it is a symlink to ` + resolved + `, outside ` + root + `, so nothing below it is removed` + "\n"
}

// Feedback test 2: deploy-uninstall and deploy-nested-uninstall. Every path
// is checked before the first write, so nothing changes, apm_modules/
// included, where the Oracle has removed the package directory by then.
func TestUninstall_DeployedPathOutsideTargetRoot_Refused(t *testing.T) {
	tests := []struct {
		name, dir string
		listed    []string
	}{
		{name: "rules directory", dir: ".claude/rules", listed: []string{".claude/rules/r.md"}},
		{name: "directory inside a skill", dir: ".claude/skills/sk/data", listed: []string{".claude/skills/sk", ".claude/skills/sk/data/precious.txt"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := installedLocal86(t)
			writeCompileFile(t, root, "outside/keep.txt", "unrelated\n")
			linkOutside86(t, root, filepath.FromSlash(tt.dir), "moved")
			before := tree86(t, root)

			stdout, code := runCLI86(t, "uninstall", "../dep")

			want := " > Uninstalling 1 package(s)...\n + _local/dep - found in apm.yml\n" + uninstallTargetRefused86(tt.listed...)
			if code != 1 || stdout != want {
				t.Errorf("exit %d, stdout:\n%s\nwant exit 1, stdout:\n%s", code, stdout, want)
			}
			assertTree86(t, root, before)
		})
	}
}

// Feedback test 2: deploy-stale-install and its update twin. The rule's
// source is gone, so its old path is stale; it is the user's now: kept, one
// warning, dropped from the lock, and the next run says nothing of it.
func TestInstall_StaleDeployedPathOutsideTargetRoot_Kept(t *testing.T) {
	for _, cmd := range []string{"install", "update"} {
		t.Run(cmd, func(t *testing.T) {
			root := installedLocal86(t)
			outside := linkOutside86(t, root, filepath.Join(".claude", "rules"), "rules")
			if err := os.Remove(filepath.Join(root, "dep", ".apm", "instructions", "r.instructions.md")); err != nil {
				t.Fatal(err)
			}
			outsideBefore := tree86(t, filepath.Join(root, "outside"))

			stdout, code := runCLI86(t, cmd)

			real := realDir86(t, root)
			warning := keepOutside86(".claude/rules", filepath.Join(real, "outside", "rules"), filepath.Join(real, "proj", ".claude"))
			if code != 0 || strings.Count(stdout, warning) != 1 {
				t.Errorf("exit %d, stdout:\n%s\nwant exit 0 and once:\n%s", code, stdout, warning)
			}
			assertTree86(t, filepath.Join(root, "outside"), outsideBefore)
			if got := readText(t, filepath.Join(outside, "r.md")); got == "" {
				t.Errorf("outside/rules/r.md is empty")
			}
			if lock := readText(t, "apm.lock.yaml"); strings.Contains(lock, ".claude/rules/r.md") {
				t.Errorf("apm.lock.yaml still records .claude/rules/r.md:\n%s", lock)
			}

			again, code := runCLI86(t, cmd)
			if code != 0 || strings.Contains(again, "keeping") {
				t.Errorf("second %s: exit %d, stdout:\n%s\nwant exit 0 and no warning", cmd, code, again)
			}
			assertTree86(t, filepath.Join(root, "outside"), outsideBefore)
		})
	}
}

// Feedback test 2, in full: the warning comes after the install block, and
// nothing else changes in the transcript.
func TestInstall_StaleDeployedPathOutsideTargetRoot_Transcript(t *testing.T) {
	tests := map[string]func(warning string) string{
		"install": func(warning string) string {
			return " > Installing dependencies from apm.yml...\n" +
				" i Targets: claude  (source: apm.yml)\n" +
				"   + ../dep (local)\n" +
				"  |-- 1 skill(s) integrated -> .claude/skills/\n" +
				warning +
				" + Installed 1 APM dependency in <t>s.\n"
		},
		"update": func(warning string) string {
			return " i Targets: claude  (source: apm.yml)\n" +
				"_local/dep\n" +
				"└── 1 skill -> .claude/skills/\n" +
				warning +
				"\n + Installed 1 dependency\n" +
				"  - _local/dep (depth 1)\n"
		},
	}
	for cmd, want := range tests {
		t.Run(cmd, func(t *testing.T) {
			root := installedLocal86(t)
			linkOutside86(t, root, filepath.Join(".claude", "rules"), "rules")
			if err := os.Remove(filepath.Join(root, "dep", ".apm", "instructions", "r.instructions.md")); err != nil {
				t.Fatal(err)
			}

			stdout, code := runCLI86(t, cmd)

			real := realDir86(t, root)
			want := want(keepOutside86(".claude/rules", filepath.Join(real, "outside", "rules"), filepath.Join(real, "proj", ".claude")))
			if code != 0 || stdout != want {
				t.Errorf("exit %d, stdout:\n%s\nwant exit 0, stdout:\n%s", code, stdout, want)
			}
		})
	}
}

// Feedback test 4: the project's .claude itself linked elsewhere is the
// user's choice and is compared resolved, so install and uninstall run as
// they do without the link, and the link stays.
func TestProjectTargetRootSymlink_InstallAndUninstall(t *testing.T) {
	root := upDepProject(t, "  apm:\n    - ../dep\n")
	writeCompileFile(t, root, "dep/.apm/instructions/r.instructions.md", issue86Rule)
	if err := os.MkdirAll(filepath.Join(root, "dotfiles", "claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	link86(t, filepath.Join(root, "dotfiles", "claude"), ".claude")

	mustRunCLI(t, "install")
	assertIssue50Exists(t, true, filepath.Join(root, "dotfiles", "claude", "rules", "r.md"), filepath.Join(root, "dotfiles", "claude", "skills", "sk", "SKILL.md"))

	stdout, code := runCLI86(t, "uninstall", "../dep")

	if code != 0 || strings.Contains(stdout, "keeping") {
		t.Errorf("exit %d, stdout:\n%s\nwant exit 0 and no warning", code, stdout)
	}
	if got := tree86(t, filepath.Join(root, "dotfiles")); len(got) != 2 || got["claude"] != "dir" {
		t.Errorf("dotfiles = %v, want only the empty dotfiles/claude", got)
	}
	if info, err := os.Lstat(".claude"); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf(".claude is no longer the user's symlink (lstat %v, %v)", info, err)
	}
}

// Feedback item 5, for a copy deploy: a destination whose directory leads
// outside is not written, and the old lock record of the bucket stays, as
// for any failed deploy.
func TestInstall_DestinationParentOutside_NotWritten(t *testing.T) {
	tests := []struct {
		name, dir, prim, dest string
	}{
		{name: "rules directory", dir: ".claude/rules", prim: "r", dest: ".claude/rules/r.md"},
		{name: "directory inside a skill", dir: ".claude/skills/sk/data", prim: "sk", dest: ".claude/skills/sk/data/precious.txt"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := installedLocal86(t)
			lockBefore := readText(t, "apm.lock.yaml")
			outside := linkOutside86(t, root, filepath.FromSlash(tt.dir), "moved")
			for _, f := range []string{"r.md", "precious.txt"} {
				if _, err := os.Stat(filepath.Join(outside, f)); err == nil {
					writeCompileFile(t, outside, f, "the user's own\n")
				}
			}
			outsideBefore := tree86(t, filepath.Join(root, "outside"))

			stdout, code := runCLI86(t, "install")

			real := realDir86(t, root)
			warning := " ! deploy " + tt.prim + " to claude failed: " + tt.dest + ": symlink " + tt.dir + " resolves to " +
				filepath.Join(real, "outside", "moved") + ", outside " + filepath.Join(real, "proj", ".claude") + "\n"
			if code != 0 || !strings.Contains(stdout, warning) {
				t.Errorf("exit %d, stdout:\n%s\nwant exit 0 and:\n%s", code, stdout, warning)
			}
			assertTree86(t, filepath.Join(root, "outside"), outsideBefore)
			if got := readText(t, "apm.lock.yaml"); got != lockBefore {
				t.Errorf("apm.lock.yaml changed:\n%s\nwant:\n%s", got, lockBefore)
			}
		})
	}
}

// Step 22 feedback test 2: leaf-rule and leaf-skill, install and update. The
// deployed file is a symlink out of .claude, so nothing outside changes. A
// rule refused that way fails the command before anything is written, with
// the Oracle's text and exit 1 (measured for install, also for a rule linked
// into the project outside .claude); a file of a skill is replaced by the
// package's file, as the Oracle replaces the skill's directory.
func TestInstall_DestinationLinksOutside_NotWritten(t *testing.T) {
	tests := []struct {
		name, dest string
		code       int
		transcript map[string]func(reason string) string
	}{
		{name: "rule", dest: ".claude/rules/r.md", code: 1, transcript: map[string]func(string) string{
			"install": func(reason string) string {
				return " > Installing dependencies from apm.yml...\n" +
					" i Targets: claude  (source: apm.yml)\n" +
					"   + ../dep (local)\n" +
					"   x 1 package failed:\n" +
					"    +- ../dep -- Failed to integrate primitives from local package: " + reason + "\n" +
					" x Installation failed with 1 error(s) in <t>s. No install transaction changes were committed.\n"
			},
			"update": func(reason string) string {
				return " i Targets: claude  (source: apm.yml)\n" +
					" x deploy: " + reason + "\n"
			},
		}},
		{name: "file in a skill", dest: ".claude/skills/sk/data/precious.txt", transcript: map[string]func(string) string{
			"install": func(string) string {
				return " > Installing dependencies from apm.yml...\n" +
					" i Targets: claude  (source: apm.yml)\n" +
					"   + ../dep (local)\n" +
					"  |-- 1 rule(s) adopted -> .claude/rules/\n" +
					"  |-- 1 skill(s) integrated -> .claude/skills/\n" +
					" + Installed 1 APM dependency in <t>s.\n"
			},
			"update": func(string) string {
				return " i Targets: claude  (source: apm.yml)\n" +
					"_local/dep\n" +
					"├── 1 instruction -> .claude/rules/\n" +
					"└── 1 skill -> .claude/skills/\n" +
					" i Already up to date\n"
			},
		}},
	}
	for _, tt := range tests {
		for _, cmd := range []string{"install", "update"} {
			t.Run(tt.name+" "+cmd, func(t *testing.T) {
				root := installedLocal86(t)
				lockBefore := readText(t, "apm.lock.yaml")
				writeCompileFile(t, root, "outside/precious.txt", "precious unrelated user content\n")
				dest := filepath.FromSlash(tt.dest)
				if err := os.Remove(dest); err != nil {
					t.Fatal(err)
				}
				link86(t, filepath.Join(root, "outside", "precious.txt"), dest)
				before := tree86(t, root)

				stdout, code := runCLI86(t, cmd)

				real := realDir86(t, root)
				reason := containment86(filepath.Join(cwd86(t), dest), filepath.Join(real, "proj", filepath.Dir(dest)), filepath.Join(real, "outside", "precious.txt"))
				if want := tt.transcript[cmd](reason); code != tt.code || stdout != want {
					t.Errorf("exit %d, stdout:\n%s\nwant exit %d, stdout:\n%s", code, stdout, tt.code, want)
				}
				if tt.code == 0 {
					before[filepath.ToSlash(filepath.Join("proj", dest))] = "precious\n"
				}
				assertTree86(t, root, before)
				if got := readText(t, "apm.lock.yaml"); got != lockBefore {
					t.Errorf("apm.lock.yaml changed:\n%s\nwant:\n%s", got, lockBefore)
				}
			})
		}
	}
}
