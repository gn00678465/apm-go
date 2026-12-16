package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// bootstrapProject makes root/<proj> the working directory, next to a local
// package root/pkg with one skill, and pins git's user.name lookup so the
// author of a created apm.yml is the Oracle's fallback, Developer.
func bootstrapProject(t *testing.T, proj string) string {
	t.Helper()
	root := t.TempDir()
	writeCompileFile(t, root, "pkg/apm.yml", "name: pkg\nversion: 1.0.0\n")
	writeCompileFile(t, root, "pkg/.apm/skills/sk/SKILL.md", "---\nname: sk\ndescription: d\n---\nx\n")
	writeCompileFile(t, root, "gitconfig", "")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(root, "gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	setTestHome(t, filepath.Join(root, "home"))
	if err := os.MkdirAll(filepath.Join(root, proj), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Join(root, proj))
	return root
}

func readFileString(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func assertNoFile(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Errorf("%s exists after the run (err %v), want it absent", path, err)
	}
}

// oracleBootstrapTargets is the apm.yml Oracle 0.33.0 writes for
// `install ../pkg --target codex,claude` in a directory named projA with no
// apm.yml (or-p/projA/apm.yml).
const oracleBootstrapTargets = "name: projA\n" +
	"version: 1.0.0\n" +
	"description: APM project for projA\n" +
	"author: Developer\n" +
	"# Which agent platforms to deploy to.\n" +
	"# Resolution order: --target flag > this field > auto-detect from filesystem.\n" +
	"# Accepted values: agent-skills, antigravity, claude, codex, copilot, cursor, gemini, grok-build, hermes, kiro, opencode, vscode, windsurf\n" +
	"targets:\n" +
	"  - claude\n" +
	"  - codex\n" +
	"dependencies:\n" +
	"  apm:\n" +
	"    - ../pkg\n" +
	"  mcp: []\n" +
	"includes: auto\n" +
	"scripts: {}\n"

// TestInstall_NoManifest_CreatesItWithTargets: the issue's adjacent case. As
// in Oracle 0.33.0 (or-p.out, projA) the install creates apm.yml with the
// --target value, says so before validating, and a later install with no
// flag deploys to those targets.
func TestInstall_NoManifest_CreatesItWithTargets(t *testing.T) {
	root := bootstrapProject(t, "projA")

	stdout, _, code := runCompileCLI(t, "install", "../pkg", "--target", "codex,claude")
	if code != 0 {
		t.Fatalf("exit %d, stdout:\n%s", code, stdout)
	}
	wantHead := " + Created apm.yml\n i Targets set: claude, codex (persisted to apm.yml)\n + Validating 1 package...\n"
	if !strings.HasPrefix(stdout, wantHead) {
		t.Errorf("stdout:\n%s\nwant it to start with:\n%s", stdout, wantHead)
	}
	proj := filepath.Join(root, "projA")
	if got := readFileString(t, filepath.Join(proj, "apm.yml")); got != oracleBootstrapTargets {
		t.Errorf("apm.yml:\n%s\nwant:\n%s", got, oracleBootstrapTargets)
	}

	for _, dir := range []string{".claude", ".agents"} {
		if err := os.RemoveAll(filepath.Join(proj, dir)); err != nil {
			t.Fatal(err)
		}
	}
	stdout, _, code = runCompileCLI(t, "install")
	if code != 0 {
		t.Fatalf("second install: exit %d, stdout:\n%s", code, stdout)
	}
	for _, f := range []string{".claude/skills/sk/SKILL.md", ".agents/skills/sk/SKILL.md"} {
		if _, err := os.Stat(filepath.Join(proj, f)); err != nil {
			t.Errorf("second install did not deploy %s: %v", f, err)
		}
	}
}

// TestManifestTargetsFromTargetFlag: what an install that creates apm.yml
// writes under targets: for a --target value, measured with Oracle 0.33.0's
// manifest_targets_from_target_option (core/target_detection.py:481-499).
func TestManifestTargetsFromTargetFlag(t *testing.T) {
	all := []string{"claude", "codex", "copilot", "cursor", "gemini", "grok-build", "kiro", "opencode", "windsurf"}
	for _, tt := range []struct {
		flag string
		want []string
	}{
		{"", nil},
		{"claude", []string{"claude"}},
		{"codex,claude", []string{"claude", "codex"}},
		{"claude, codex", []string{"claude", "codex"}},
		{"vscode", []string{"copilot"}},
		{"agents", []string{"copilot"}},
		{"copilot,vscode", []string{"copilot"}},
		{"agy", nil},
		{"antigravity", []string{"antigravity"}},
		{"agent-skills", []string{"agent-skills"}},
		{"cursor", []string{"cursor"}},
		{"gemini", []string{"gemini"}},
		{"windsurf", []string{"windsurf"}},
		{"kiro", []string{"kiro"}},
		{"opencode", []string{"opencode"}},
		{"grok-build", []string{"grok-build"}},
		{"all", all},
		{"x-acme-foo", nil},
	} {
		if got := manifestTargetsFromTargetFlag(tt.flag); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("manifestTargetsFromTargetFlag(%q) = %v, want %v", tt.flag, got, tt.want)
		}
	}
}

// TestInstall_NoManifest_AutoDetect_CommentedSkeleton: with no --target the
// created apm.yml has the commented targets skeleton and no Targets set
// line (Oracle 0.33.0, or-p/projC/apm.yml).
func TestInstall_NoManifest_AutoDetect_CommentedSkeleton(t *testing.T) {
	root := bootstrapProject(t, "projC")
	writeCompileFile(t, root, "projC/.claude/keep", "")

	stdout, _, code := runCompileCLI(t, "install", "../pkg")
	if code != 0 {
		t.Fatalf("exit %d, stdout:\n%s", code, stdout)
	}
	wantHead := " + Created apm.yml\n + Validating 1 package...\n"
	if !strings.HasPrefix(stdout, wantHead) {
		t.Errorf("stdout:\n%s\nwant it to start with:\n%s", stdout, wantHead)
	}
	const want = "name: projC\n" +
		"version: 1.0.0\n" +
		"description: APM project for projC\n" +
		"author: Developer\n" +
		"# Which agent platforms to deploy to (uncomment to pin):\n" +
		"# targets:\n" +
		"#   - copilot\n" +
		"#   - claude\n" +
		"\n" +
		"dependencies:\n" +
		"  apm:\n" +
		"    - ../pkg\n" +
		"  mcp: []\n" +
		"includes: auto\n" +
		"scripts: {}\n"
	if got := readFileString(t, filepath.Join(root, "projC", "apm.yml")); got != want {
		t.Errorf("apm.yml:\n%s\nwant:\n%s", got, want)
	}
}

// TestInstall_NoManifest_FailureRemovesIt: an install that created apm.yml
// and then fails removes it and says so, as Oracle 0.33.0 does: after the
// failed validation of a path that does not exist (measured, c47-3/nope1),
// before the error of no target (or-p.out, projB).
func TestInstall_NoManifest_FailureRemovesIt(t *testing.T) {
	for _, tt := range []struct {
		name     string
		args     []string
		wantCode int
		want     string
	}{
		{"missing package path", []string{"install", "../nope", "--target", "claude"}, 1,
			" x ../nope -- path does not exist\nAll packages failed validation. Nothing to install.\n i Removed apm.yml created by the failed install.\n"},
		{"no deployment target", []string{"install", "../pkg"}, 2,
			" i Removed apm.yml created by the failed install.\n x no deployment target detected"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := bootstrapProject(t, "proj")

			stdout, _, code := runCompileCLI(t, tt.args...)
			if code != tt.wantCode {
				t.Errorf("exit %d, want %d; stdout:\n%s", code, tt.wantCode, stdout)
			}
			if !strings.Contains(stdout, tt.want) {
				t.Errorf("stdout:\n%s\nwant it to hold:\n%s", stdout, tt.want)
			}
			assertNoFile(t, filepath.Join(root, "proj", "apm.yml"))
		})
	}
}

// TestInstall_ExistingManifest_TargetFlagNotPersisted: an apm.yml that
// exists, with no targets:, gets none from --target (Oracle 0.33.0,
// or-p/projD/apm.yml).
func TestInstall_ExistingManifest_TargetFlagNotPersisted(t *testing.T) {
	root := bootstrapProject(t, "projD")
	writeCompileFile(t, root, "projD/apm.yml", "name: d\nversion: 1.0.0\n")

	stdout, _, code := runCompileCLI(t, "install", "../pkg", "--target", "claude")
	if code != 0 {
		t.Fatalf("exit %d, stdout:\n%s", code, stdout)
	}
	if strings.Contains(stdout, "Created") || strings.Contains(stdout, "Targets set") {
		t.Errorf("stdout:\n%s\nwant no Created or Targets set line", stdout)
	}
	const want = "name: d\nversion: 1.0.0\ndependencies:\n  apm:\n    - ../pkg\n"
	if got := readFileString(t, filepath.Join(root, "projD", "apm.yml")); got != want {
		t.Errorf("apm.yml:\n%s\nwant:\n%s", got, want)
	}
}

// TestInstall_NoManifest_LockKept_ManifestGetsPackage: the lock of an earlier
// install is left and apm.yml removed; the apm.yml the next install creates
// still declares the package (Oracle 0.33.0, or-e/l1/apm.yml), though the
// lock does not change.
func TestInstall_NoManifest_LockKept_ManifestGetsPackage(t *testing.T) {
	root := bootstrapProject(t, "l1")
	if _, _, code := runCompileCLI(t, "install", "../pkg", "--target", "claude"); code != 0 {
		t.Fatalf("first install: exit %d", code)
	}
	if err := os.Remove("apm.yml"); err != nil {
		t.Fatal(err)
	}

	stdout, _, code := runCompileCLI(t, "install", "../pkg", "--target", "claude")
	if code != 0 {
		t.Fatalf("exit %d, stdout:\n%s", code, stdout)
	}
	const want = "name: l1\n" +
		"version: 1.0.0\n" +
		"description: APM project for l1\n" +
		"author: Developer\n" +
		"# Which agent platforms to deploy to.\n" +
		"# Resolution order: --target flag > this field > auto-detect from filesystem.\n" +
		"# Accepted values: agent-skills, antigravity, claude, codex, copilot, cursor, gemini, grok-build, hermes, kiro, opencode, vscode, windsurf\n" +
		"targets:\n" +
		"  - claude\n" +
		"dependencies:\n" +
		"  apm:\n" +
		"    - ../pkg\n" +
		"  mcp: []\n" +
		"includes: auto\n" +
		"scripts: {}\n"
	if got := readFileString(t, filepath.Join(root, "l1", "apm.yml")); got != want {
		t.Errorf("apm.yml:\n%s\nwant:\n%s", got, want)
	}
}

// TestInstall_NoManifestNoPackage_Refused: with neither apm.yml nor a
// package the install creates nothing and prints the Oracle's lines once
// (Oracle 0.33.0: or-p.out projG, or-e.out g0), apm-go in the hints.
func TestInstall_NoManifestNoPackage_Refused(t *testing.T) {
	t.Run("project", func(t *testing.T) {
		root := bootstrapProject(t, "projG")
		stdout, stderr, code := runCompileCLI(t, "install")
		const want = " x No apm.yml found\n" +
			" i Run 'apm-go init' to create one, or:\n" +
			" i   apm-go install <org/repo> to auto-create + install\n"
		if code != 1 || stdout != want || stderr != "" {
			t.Errorf("exit %d, stdout:\n%s\nstderr:\n%s\nwant exit 1, stdout:\n%s", code, stdout, stderr, want)
		}
		assertNoFile(t, filepath.Join(root, "projG", "apm.yml"))
	})
}

// TestInstallHelp_TargetRepeatKeepsLast: the --target help says what the
// Oracle's says (commands/install.py:923-924): a repeated flag keeps only
// its last value.
func TestInstallHelp_TargetRepeatKeepsLast(t *testing.T) {
	stdout, _, code := runCompileCLI(t, "install", "--help")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	const want = "repeating the flag keeps only the last value (use commas instead)"
	if !strings.Contains(stdout, want) {
		t.Errorf("install --help:\n%s\nwant it to contain %q", stdout, want)
	}
}

// TestRemoveCreatedManifest_FailureWarns: an apm.yml the failed install
// cannot remove is the Oracle's warning (install/transaction.py:57-60).
func TestRemoveCreatedManifest_FailureWarns(t *testing.T) {
	dir := chdirTemp(t)
	writeCompileFile(t, dir, "apm.yml/keep", "")

	stdout := captureStdout(t, removeCreatedManifest)

	const want = " ! Failed to remove apm.yml created by this install. Delete apm.yml manually before retrying.\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
}
