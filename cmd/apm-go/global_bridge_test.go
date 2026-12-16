package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/globalskill"
	"github.com/apm-go/apm/internal/globalskill/projector"
)

func writeLegacyGlobal(t *testing.T, home string) map[string]string {
	t.Helper()
	files := map[string]string{
		".apm/apm.yml":       "name: global\nversion: 0.0.0\ndependencies:\n  apm:\n    - acme/old\n",
		".apm/apm.lock.yaml": "lockfile_version: '1'\ndependencies: []\n",
	}
	for rel, content := range files {
		writeTestFile(t, filepath.Join(home, filepath.FromSlash(rel)), content)
	}
	return files
}

func assertLegacyGlobalIntact(t *testing.T, home string, files map[string]string) {
	t.Helper()
	for rel, want := range files {
		if got := readTestFile(t, filepath.Join(home, filepath.FromSlash(rel))); got != want {
			t.Errorf("%s = %q, want it unchanged", rel, got)
		}
	}
	if _, err := os.Lstat(filepath.Join(home, ".apm", "apm_modules")); !os.IsNotExist(err) {
		t.Errorf("~/.apm/apm_modules was written (err %v)", err)
	}
}

func TestInstallGlobalBridge_RoutesToTheGlobalEngine(t *testing.T) {
	e := newGlobalEnv(t)
	legacy := writeLegacyGlobal(t, e.home)
	src := writeSkillPackage(t, filepath.Join(t.TempDir(), "demo"), map[string]string{"SKILL.md": skillDoc("demo", "v1")})

	e.mustRun("install", "-g", src, "-t", "claude,codex")

	e.assertSkill(projector.TargetClaude, "demo", skillDoc("demo", "v1"))
	e.assertSkill(projector.TargetCodex, "demo", skillDoc("demo", "v1"))
	e.assertNoSkill(projector.TargetAntigravity, "demo")
	if got := e.config().Skills["demo"].Source.Type; got != globalskill.SourceLocalCopy {
		t.Errorf("source type = %s, want local-copy", got)
	}
	assertLegacyGlobalIntact(t, e.home, legacy)

	user := filepath.Join(e.skillPath(projector.TargetAntigravity, "demo"), "SKILL.md")
	writeTestFile(t, user, "user\n")
	e.runCode(1, "install", "--global", src, "--target", "antigravity")
	if got := readTestFile(t, user); got != "user\n" {
		t.Fatalf("install -g without --force replaced the user's file: %q", got)
	}
	e.mustRun("install", "--global", src, "--target", "antigravity", "--force")
	e.assertSkill(projector.TargetAntigravity, "demo", skillDoc("demo", "v1"))
	e.assertNoJunctionOnAntigravity()
}

func TestInstallGlobalBridge_Refusals(t *testing.T) {
	src := writeSkillPackage(t, filepath.Join(t.TempDir(), "demo"), map[string]string{"SKILL.md": skillDoc("demo", "v1")})
	noSkill := writeSkillPackage(t, filepath.Join(t.TempDir(), "agents"), map[string]string{"apm.yml": "name: p\nversion: 1.0.0\n", ".apm/agents/a.agent.md": "a\n"})
	for name, tc := range map[string]struct {
		args []string
		code int
		want string
	}{
		"no package":            {[]string{"install", "-g"}, 2, "exactly one package"},
		"two packages":          {[]string{"install", "-g", src, src}, 2, "exactly one package"},
		"dev flag":              {[]string{"install", "-g", src, "--dev"}, 2, "--dev cannot be used with --global"},
		"frozen flag":           {[]string{"install", "-g", src, "--frozen"}, 2, "--frozen cannot be used with --global"},
		"skill flag":            {[]string{"install", "-g", src, "--skill", "x"}, 2, "--skill cannot be used with --global"},
		"mcp":                   {[]string{"install", "-g", "--mcp", "srv", "--", "npx", "srv"}, 2, phase2Hint},
		"zero skills":           {[]string{"install", "-g", noSkill}, 1, "has no skill"},
		"marketplace reference": {[]string{"install", "-g", "plugin@market"}, 1, "marketplace reference"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newGlobalEnv(t)
			legacy := writeLegacyGlobal(t, e.home)
			out := e.runCode(tc.code, tc.args...)
			if !strings.Contains(out, tc.want) {
				t.Errorf("output = %q, want %q", out, tc.want)
			}
			e.assertNoGlobalStore()
			assertLegacyGlobalIntact(t, e.home, legacy)
		})
	}
}

func TestUpdateGlobalBridge(t *testing.T) {
	e := newGlobalEnv(t)
	legacy := writeLegacyGlobal(t, e.home)
	src := writeSkillPackage(t, filepath.Join(t.TempDir(), "demo"), map[string]string{"SKILL.md": skillDoc("demo", "v1")})
	other := writeSkillPackage(t, filepath.Join(t.TempDir(), "other"), map[string]string{"SKILL.md": skillDoc("other", "v1")})
	e.mustRun("global", "install", src, "--target", "claude")
	e.mustRun("global", "install", other, "--target", "claude")

	writeTestFile(t, filepath.Join(src, "SKILL.md"), skillDoc("demo", "v2"))
	writeTestFile(t, filepath.Join(other, "SKILL.md"), skillDoc("other", "v2"))
	e.mustRun("update", "-g", "demo")
	e.assertSkill(projector.TargetClaude, "demo", skillDoc("demo", "v2"))
	e.assertSkill(projector.TargetClaude, "other", skillDoc("other", "v1"))

	e.mustRun("update", "--global")
	e.assertSkill(projector.TargetClaude, "other", skillDoc("other", "v2"))

	writeTestFile(t, filepath.Join(src, "SKILL.md"), skillDoc("demo", "v3"))
	e.mustRun("update", "-g", src)
	e.assertSkill(projector.TargetClaude, "demo", skillDoc("demo", "v3"))

	out := e.runCode(2, "update", "-g", "--dry-run")
	if !strings.Contains(out, "apm-go global upgrade --check") {
		t.Errorf("update -g --dry-run = %q, want the hint", out)
	}
	e.runCode(2, "update", "-g", "--frozen")

	e.mustRun("global", "install", src, "--name", "demo-copy", "--target", "claude")
	out = e.runCode(1, "update", "-g", src)
	if !strings.Contains(out, "matches 2 global skills: demo, demo-copy") {
		t.Errorf("ambiguous update = %q, want both ids", out)
	}
	e.runCode(1, "update", "-g", "nothing-like-this")
	assertLegacyGlobalIntact(t, e.home, legacy)
}

func TestUninstallGlobalBridge(t *testing.T) {
	e := newGlobalEnv(t)
	legacy := writeLegacyGlobal(t, e.home)
	src := writeSkillPackage(t, filepath.Join(t.TempDir(), "demo"), map[string]string{"SKILL.md": skillDoc("demo", "v1")})
	e.mustRun("global", "install", src)
	e.mustRun("global", "install", src, "--name", "demo-copy", "--target", "claude")

	out := e.runCode(1, "uninstall", "-g", src)
	if !strings.Contains(out, "matches 2 global skills: demo, demo-copy") {
		t.Errorf("ambiguous uninstall = %q, want both ids", out)
	}
	e.assertSkill(projector.TargetClaude, "demo", skillDoc("demo", "v1"))

	e.mustRun("uninstall", "--global", "demo-copy")
	e.assertNoSkill(projector.TargetClaude, "demo-copy")

	e.mustRun("uninstall", "-g", src)
	for _, target := range allGlobalTargets {
		e.assertNoSkill(target, "demo")
	}
	e.runCode(1, "uninstall", "-g", "demo")
	e.runCode(2, "uninstall", "-g", "demo", "--dry-run")
	assertLegacyGlobalIntact(t, e.home, legacy)
}

func TestGlobalE2E_GitInProcess(t *testing.T) {
	e := newGlobalEnv(t)
	const url = "https://github.com/acme/skills"
	repo := e.gitRepo(url, map[string]string{
		"skills/foo/SKILL.md": skillDoc("foo", "one"),
		"skills/bar/SKILL.md": skillDoc("bar", "one"),
	})

	out := e.runCode(1, "global", "install", "acme/skills")
	if !strings.Contains(out, "skills/bar, skills/foo") {
		t.Errorf("several skills = %q, want the subpaths listed", out)
	}
	e.assertNoGlobalStore()

	e.mustRun("global", "install", "acme/skills/skills/foo#main")
	sk := e.config().Skills["foo"]
	if want := (globalskill.Source{Type: globalskill.SourceGit, Ref: url, Subpath: "skills/foo", Branch: "main"}); sk.Source != want {
		t.Errorf("source = %+v, want %+v", sk.Source, want)
	}
	for _, target := range allGlobalTargets {
		e.assertSkill(target, "foo", skillDoc("foo", "one"))
	}
	first := e.state().Skills["foo"].ActiveRev

	e.commit(repo, map[string]string{"skills/foo/SKILL.md": skillDoc("foo", "two")}, "second")
	if out := e.mustRun("global", "upgrade", "foo", "--check"); !strings.Contains(out, "update available") {
		t.Errorf("--check = %q", out)
	}
	e.assertSkill(projector.TargetClaude, "foo", skillDoc("foo", "one"))

	e.mustRun("update", "-g", "foo")
	for _, target := range allGlobalTargets {
		e.assertSkill(target, "foo", skillDoc("foo", "two"))
	}
	if _, err := os.Stat(e.paths().ObjectDir("foo", first)); err != nil {
		t.Errorf("first object: %v", err)
	}

	before := *e.fetches
	e.mustRun("global", "rollback", "foo")
	if *e.fetches != before {
		t.Errorf("rollback fetched %d times, want none", *e.fetches-before)
	}
	e.assertSkill(projector.TargetCodex, "foo", skillDoc("foo", "one"))

	e.mustRun("global", "disable", "foo", "--target", "antigravity")
	e.assertNoSkill(projector.TargetAntigravity, "foo")
	e.mustRun("global", "enable", "foo", "--target", "antigravity")
	e.assertSkill(projector.TargetAntigravity, "foo", skillDoc("foo", "one"))
	e.assertNoJunctionOnAntigravity()

	if err := os.RemoveAll(e.skillPath(projector.TargetCodex, "foo")); err != nil {
		t.Fatal(err)
	}
	e.runCode(1, "global", "doctor")
	e.mustRun("global", "doctor", "--fix")
	e.assertSkill(projector.TargetCodex, "foo", skillDoc("foo", "one"))

	e.mustRun("global", "gc", "--keep", "0")
	if _, err := os.Stat(e.paths().ObjectDir("foo", first)); err != nil {
		t.Errorf("gc removed the active object: %v", err)
	}

	e.mustRun("uninstall", "-g", "acme/skills/skills/foo")
	for _, target := range allGlobalTargets {
		e.assertNoSkill(target, "foo")
	}
	if _, ok := e.config().Skills["foo"]; ok {
		t.Error("config still has foo")
	}
}
