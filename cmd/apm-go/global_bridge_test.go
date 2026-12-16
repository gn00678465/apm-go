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
		"mcp":                   {[]string{"install", "-g", "--mcp", "srv", "--", "npx", "srv"}, 2, "planned for Phase 2"},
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
	for _, target := range allGlobalTargets() {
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
	first := e.state().Skills["foo"].ActiveRev
	e.assertStep("install", "foo", first, onTargets(skillDoc("foo", "one")))

	e.commit(repo, map[string]string{"skills/foo/SKILL.md": skillDoc("foo", "two")}, "second")
	if out := e.mustRun("global", "upgrade", "foo", "--check"); !strings.Contains(out, "update available") {
		t.Errorf("--check = %q", out)
	}
	e.assertStep("upgrade --check", "foo", first, onTargets(skillDoc("foo", "one")))

	e.mustRun("update", "-g", "foo")
	second := e.state().Skills["foo"].ActiveRev
	e.assertStep("update -g foo", "foo", second, onTargets(skillDoc("foo", "two")))
	if _, err := os.Stat(e.paths().ObjectDir("foo", first)); err != nil {
		t.Errorf("first object: %v", err)
	}

	before := *e.fetches
	e.mustRun("global", "rollback", "foo")
	if *e.fetches != before {
		t.Errorf("rollback fetched %d times, want none", *e.fetches-before)
	}
	e.assertStep("rollback", "foo", first, onTargets(skillDoc("foo", "one")))
	e.mustRun("global", "rollback", "foo", "--rev", string(second))
	if *e.fetches != before {
		t.Errorf("rollback --rev fetched %d times, want none", *e.fetches-before)
	}
	e.assertStep("rollback --rev", "foo", second, onTargets(skillDoc("foo", "two")))
	e.mustRun("global", "rollback", "foo", "--rev", string(first))
	e.assertStep("rollback --rev to the first", "foo", first, onTargets(skillDoc("foo", "one")))

	e.mustRun("global", "disable", "foo", "--target", "antigravity")
	e.assertStep("disable antigravity", "foo", first, onTargets(skillDoc("foo", "one"), projector.TargetClaude, projector.TargetCodex))
	e.mustRun("global", "enable", "foo", "--target", "antigravity")
	e.assertStep("enable antigravity", "foo", first, onTargets(skillDoc("foo", "one")))
	e.assertNoJunctionOnAntigravity()

	if err := os.RemoveAll(e.skillPath(projector.TargetCodex, "foo")); err != nil {
		t.Fatal(err)
	}
	e.runCode(1, "global", "doctor")
	e.mustRun("global", "doctor", "--fix")
	e.assertStep("doctor --fix", "foo", first, onTargets(skillDoc("foo", "one")))

	e.mustRun("global", "gc", "--keep", "0")
	if _, err := os.Stat(e.paths().ObjectDir("foo", first)); err != nil {
		t.Errorf("gc removed the active object: %v", err)
	}
	e.assertStep("gc", "foo", first, onTargets(skillDoc("foo", "one")))

	e.mustRun("uninstall", "-g", "acme/skills/skills/foo")
	e.assertStep("uninstall -g", "foo", "", nil)
}

func TestGlobalBridge_LocalSourceDotGitIsAnotherDirectory(t *testing.T) {
	e := newGlobalEnv(t)
	base := t.TempDir()
	writeSkillPackage(t, filepath.Join(base, "demo"), map[string]string{"SKILL.md": skillDoc("demo", "v1")})
	writeSkillPackage(t, filepath.Join(base, "demo.git"), map[string]string{"SKILL.md": skillDoc("demo", "mirror")})
	t.Chdir(base)
	e.mustRun("global", "install", "./demo")

	out := e.runCode(1, "uninstall", "-g", "./demo.git")
	if !strings.Contains(out, "is not an installed global skill") {
		t.Errorf("uninstall -g ./demo.git = %q, want not installed", out)
	}
	for _, target := range allGlobalTargets() {
		e.assertSkill(target, "demo", skillDoc("demo", "v1"))
	}
	if _, ok := e.config().Skills["demo"]; !ok {
		t.Fatal("demo left config.yaml")
	}

	e.mustRun("global", "install", "./demo.git", "--name", "mirror")
	e.mustRun("update", "-g", "./demo")
	e.mustRun("uninstall", "-g", "./demo.git")
	for _, target := range allGlobalTargets() {
		e.assertSkill(target, "demo", skillDoc("demo", "v1"))
		e.assertNoSkill(target, "mirror")
	}
	if _, ok := e.config().Skills["mirror"]; ok {
		t.Error("mirror is still in config.yaml")
	}
}

func TestMatchGlobalSkill_SourceKinds(t *testing.T) {
	home := t.TempDir()
	local := filepath.Join(t.TempDir(), "demo")
	cfg := globalskill.Config{Skills: map[globalskill.SkillID]globalskill.SkillConfig{
		"repo":  {Source: globalskill.Source{Type: globalskill.SourceGit, Ref: "https://github.com/acme/pkg"}},
		"local": {Source: globalskill.Source{Type: globalskill.SourceLocalCopy, Ref: local}},
	}}
	for arg, want := range map[string]globalskill.SkillID{
		"acme/pkg":                         "repo",
		"https://github.com/acme/pkg.git":  "repo",
		local:                              "local",
		local + string(filepath.Separator): "local",
	} {
		if got, err := matchGlobalSkill(cfg, home, arg); err != nil || got != want {
			t.Errorf("matchGlobalSkill(%q) = %q, %v, want %q", arg, got, err, want)
		}
	}
	for _, arg := range []string{local + ".git", filepath.Join(filepath.Dir(local), "acme", "pkg")} {
		if got, err := matchGlobalSkill(cfg, home, arg); err == nil {
			t.Errorf("matchGlobalSkill(%q) = %q, want no match", arg, got)
		}
	}
}

func TestGlobalBridge_UsageErrorsExitTwo(t *testing.T) {
	for _, args := range [][]string{
		{"install", "-g", "--dry-run", "./demo"},
		{"install", "-g", "--mcp"},
		{"install", "-g", "--target"},
		{"update", "-g", "a", "b"},
		{"update", "-g", "--frozen", "--no-frozen"},
		{"uninstall", "-g"},
		{"uninstall", "-g", "--xyz"},
		{"uninstall", "-g", "demo", "mirror"},
		{"update", "--global", "--xyz"},
		{"install", "--global", "--target"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			e := newGlobalEnv(t)
			base := t.TempDir()
			writeSkillPackage(t, filepath.Join(base, "demo"), map[string]string{"SKILL.md": skillDoc("demo", "v1")})
			writeSkillPackage(t, filepath.Join(base, "mirror"), map[string]string{"SKILL.md": skillDoc("mirror", "v1")})
			t.Chdir(base)
			e.mustRun("global", "install", "./demo")
			e.mustRun("global", "install", "./mirror")
			before := e.config()
			out, errOut, code := e.run(args...)
			if code != 2 {
				t.Fatalf("exit %d, want 2\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
			}
			if strings.Contains(out+errOut, "Flags:") {
				t.Errorf("output holds cobra's flag list:\n%s%s", out, errOut)
			}
			if got := e.config(); len(got.Skills) != len(before.Skills) {
				t.Errorf("skills %d, want %d: the usage error changed the store", len(got.Skills), len(before.Skills))
			}
			for _, name := range []string{"demo", "mirror"} {
				for _, target := range allGlobalTargets() {
					e.assertSkill(target, name, skillDoc(name, "v1"))
				}
			}
		})
	}
}

func TestProjectMode_ArgRulesUnchanged(t *testing.T) {
	s := newI125Scope(t)
	s.manifest(t, "")
	stdout, stderr, code := run125(t, "uninstall", "acme/a", "acme/b")
	if code != 0 || !strings.Contains(stdout, `"acme/a": not found in apm.yml`) || !strings.Contains(stdout, `"acme/b": not found in apm.yml`) {
		t.Errorf("uninstall of two packages: exit %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"uninstall"}, "requires at least 1 arg(s), only received 0"},
		{[]string{"update", "a", "b"}, "accepts at most 1 arg(s), received 2"},
		{[]string{"uninstall", "--xyz"}, "unknown flag: --xyz"},
	} {
		stdout, stderr, code := run125(t, tc.args...)
		if code != 1 || !strings.Contains(stdout+stderr, tc.want) {
			t.Errorf("%v: exit %d, want 1 and %q\nstdout:\n%s\nstderr:\n%s", tc.args, code, tc.want, stdout, stderr)
		}
	}
}

func TestUpdateGlobalBridge_DryRunHintRuns(t *testing.T) {
	e := newGlobalEnv(t)
	src := writeSkillPackage(t, filepath.Join(t.TempDir(), "demo"), map[string]string{"SKILL.md": skillDoc("demo", "v1")})
	e.mustRun("global", "install", src, "--target", "claude")
	for _, tc := range []struct {
		args []string
		hint string
	}{
		{[]string{"update", "-g", "--dry-run"}, "apm-go global upgrade --check --all"},
		{[]string{"update", "-g", "--dry-run", "demo"}, "apm-go global upgrade --check demo"},
	} {
		out := e.runCode(2, tc.args...)
		if !strings.Contains(out, "'"+tc.hint+"'") {
			t.Errorf("%v = %q, want the hint %q", tc.args, out, tc.hint)
			continue
		}
		e.mustRun(strings.Fields(strings.TrimPrefix(tc.hint, "apm-go "))...)
	}
}

func TestGlobalBridge_FlagErrorsExitTwoInAnyOrder(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"install", "--dry-run", "-g", "./demo"}, "unknown flag: --dry-run"},
		{[]string{"install", "--dry-run", "--global", "./demo"}, "unknown flag: --dry-run"},
		{[]string{"install", "-g", "--dry-run", "./demo"}, "unknown flag: --dry-run"},
		{[]string{"update", "--xyz", "-g"}, "unknown flag: --xyz"},
		{[]string{"update", "-g", "--xyz"}, "unknown flag: --xyz"},
		{[]string{"uninstall", "--xyz", "--global", "demo"}, "unknown flag: --xyz"},
		{[]string{"uninstall", "-g", "--xyz", "demo"}, "unknown flag: --xyz"},
		{[]string{"install", "-g", "--mcp"}, "planned for Phase 2"},
		{[]string{"install", "-g", "--mcp", "srv"}, "planned for Phase 2"},
		{[]string{"install", "--mcp", "srv", "--xyz", "-g"}, "planned for Phase 2"},
		{[]string{"update", "--dry-run", "--xyz", "-g", "demo"}, "apm-go global upgrade --check demo"},
		{[]string{"install", "--xyz", "-gt", "claude", "./demo"}, "unknown flag: --xyz"},
		{[]string{"install", "-g", "--target"}, "flag needs an argument: --target"},
		{[]string{"install", "--target", "-g", "--global", "--xyz"}, "unknown flag: --xyz"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			e := newGlobalEnv(t)
			base := t.TempDir()
			writeSkillPackage(t, filepath.Join(base, "demo"), map[string]string{"SKILL.md": skillDoc("demo", "v1")})
			t.Chdir(base)
			e.mustRun("global", "install", "./demo")
			cfg, st := readGlobalFiles(t, e)
			out, errOut, code := e.run(tc.args...)
			if code != 2 || !strings.Contains(out+errOut, tc.want) {
				t.Fatalf("exit %d, want 2 and %q\nstdout:\n%s\nstderr:\n%s", code, tc.want, out, errOut)
			}
			if strings.Contains(out+errOut, "Flags:") {
				t.Errorf("output holds cobra's flag list:\n%s%s", out, errOut)
			}
			if gotCfg, gotSt := readGlobalFiles(t, e); gotCfg != cfg || gotSt != st {
				t.Errorf("the usage error changed config.yaml or state.json")
			}
			if _, err := os.Lstat(filepath.Join(base, "apm.yml")); !os.IsNotExist(err) {
				t.Errorf("apm.yml was written (err %v)", err)
			}
		})
	}
}

func TestProjectMode_FlagErrorsWithoutGlobalExitOne(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"install", "--dry-run", "./demo"}, "unknown flag: --dry-run"},
		{[]string{"update", "--xyz"}, "unknown flag: --xyz"},
		{[]string{"uninstall", "--xyz", "demo"}, "unknown flag: --xyz"},
		{[]string{"install", "--mcp"}, "flag needs an argument: --mcp"},
		{[]string{"install", "--target", "-g", "--xyz"}, "unknown flag: --xyz"},
		{[]string{"install", "-tg", "--xyz"}, "unknown flag: --xyz"},
		{[]string{"install", "--global=false", "--xyz"}, "unknown flag: --xyz"},
		{[]string{"install", "-g=false", "--xyz"}, "unknown flag: --xyz"},
		{[]string{"uninstall", "--xyz", "--", "-g"}, "unknown flag: --xyz"},
		{[]string{"install", "--mcp", "-g", "--xyz"}, "unknown flag: --xyz"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			e := newGlobalEnv(t)
			t.Chdir(t.TempDir())
			out, errOut, code := e.run(tc.args...)
			if code != 1 || !strings.Contains(out+errOut, tc.want) || strings.Contains(out+errOut, "Phase 2") {
				t.Fatalf("exit %d, want 1 and %q\nstdout:\n%s\nstderr:\n%s", code, tc.want, out, errOut)
			}
			if _, err := os.Lstat(e.paths().Root()); !os.IsNotExist(err) {
				t.Errorf("the project error made %s (err %v)", e.paths().Root(), err)
			}
		})
	}
}

func readGlobalFiles(t *testing.T, e *globalEnv) (config, state string) {
	t.Helper()
	read := func(p string) string {
		b, err := os.ReadFile(p)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return string(b)
	}
	return read(filepath.Join(e.paths().Root(), "config.yaml")), read(e.paths().StateFile())
}
