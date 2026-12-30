package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/globalskill"
	"github.com/apm-go/apm/internal/globalskill/projector"
)

func allGlobalTargets() []projector.TargetKey {
	return []projector.TargetKey{projector.TargetClaude, projector.TargetCodex, projector.TargetAntigravity}
}

func TestGlobalInstall_LocalCopyToDetectedTargets(t *testing.T) {
	e := newGlobalEnv(t)
	src := writeSkillPackage(t, filepath.Join(t.TempDir(), "demo"), map[string]string{"SKILL.md": skillDoc("demo", "v1")})

	out := e.mustRun("global", "install", src)

	if !strings.Contains(out, "Installed demo") {
		t.Errorf("stdout = %q, want the Installed line", out)
	}
	for _, target := range allGlobalTargets() {
		e.assertSkill(target, "demo", skillDoc("demo", "v1"))
	}
	sk := e.config().Skills["demo"]
	if sk.Source.Type != globalskill.SourceLocalCopy || sk.Source.Ref != src {
		t.Errorf("config source = %+v, want local-copy %s", sk.Source, src)
	}
	st := e.state().Skills["demo"]
	if st.ActiveRev == "" || len(st.Revisions) != 1 {
		t.Errorf("state = %+v, want one active revision", st)
	}
	e.assertNoJunctionOnAntigravity()
}

func TestGlobalInstall_NameTagTarget(t *testing.T) {
	e := newGlobalEnv(t)
	src := writeSkillPackage(t, filepath.Join(t.TempDir(), "demo"), map[string]string{"SKILL.md": skillDoc("demo", "v1")})

	e.mustRun("global", "install", src, "--name", "mine", "--tag", "work, docs", "--target", "claude")

	e.assertSkill(projector.TargetClaude, "mine", skillDoc("demo", "v1"))
	e.assertNoSkill(projector.TargetCodex, "mine")
	e.assertNoSkill(projector.TargetAntigravity, "mine")
	cfg := e.config()
	if got := cfg.Skills["mine"].Tags; !slices.Equal(got, []string{"work", "docs"}) {
		t.Errorf("tags = %v, want [work docs]", got)
	}
	if got := cfg.Targets[projector.TargetClaude].Skills; !slices.Equal(got, []globalskill.SkillID{"mine"}) {
		t.Errorf("claude skills = %v, want [mine]", got)
	}
	if _, ok := cfg.Targets[projector.TargetCodex]; ok && slices.Contains(cfg.Targets[projector.TargetCodex].Skills, "mine") {
		t.Errorf("codex enables mine, want only claude")
	}
}

func TestGlobalInstall_LinkRecordsLocalLink(t *testing.T) {
	e := newGlobalEnv(t)
	src := writeSkillPackage(t, filepath.Join(t.TempDir(), "demo"), map[string]string{"SKILL.md": skillDoc("demo", "v1")})

	out := e.mustRun("global", "install", src, "--link", "--target", "claude")

	if !strings.Contains(out, "local-link") {
		t.Errorf("stdout = %q, want local-link", out)
	}
	if got := e.config().Skills["demo"].Source.Type; got != globalskill.SourceLocalLink {
		t.Errorf("source type = %s, want local-link", got)
	}
	if entries, _ := os.ReadDir(e.paths().ObjectsDir()); len(entries) != 0 {
		t.Errorf("objects/ holds %d entries, want none for local-link", len(entries))
	}
	e.assertSkill(projector.TargetClaude, "demo", skillDoc("demo", "v1"))
}

func TestGlobalInstall_ForceTakesOverUserDirectory(t *testing.T) {
	e := newGlobalEnv(t)
	src := writeSkillPackage(t, filepath.Join(t.TempDir(), "demo"), map[string]string{"SKILL.md": skillDoc("demo", "v1")})
	user := filepath.Join(e.skillPath(projector.TargetClaude, "demo"), "SKILL.md")
	writeTestFile(t, user, "user's own\n")

	e.runCode(1, "global", "install", src, "--target", "claude")
	if got := readTestFile(t, user); got != "user's own\n" {
		t.Fatalf("user file = %q, want it kept without --force", got)
	}

	e.mustRun("global", "install", src, "--target", "claude", "--force")
	e.assertSkill(projector.TargetClaude, "demo", skillDoc("demo", "v1"))
}

func TestGlobalInstall_RegistryVersion(t *testing.T) {
	e := newGlobalEnv(t)
	reg := newTestRegistry(t)
	reg.publish(t, "1.0.0", map[string]string{"SKILL.md": skillDoc("demo", "one")})
	reg.publish(t, "2.0.0", map[string]string{"SKILL.md": skillDoc("demo", "two")})

	e.mustRun("global", "install", "--registry", reg.ref(), "--version", "^1.0.0", "--target", "claude")

	sk := e.config().Skills["demo"]
	if sk.Source.Type != globalskill.SourceRegistry || sk.Source.Version != "^1.0.0" {
		t.Errorf("source = %+v, want registry with version ^1.0.0", sk.Source)
	}
	e.assertSkill(projector.TargetClaude, "demo", skillDoc("demo", "one"))
}

func TestGlobalDoctor_VersionMismatchNeedsTheUser(t *testing.T) {
	e := newGlobalEnv(t)
	reg := newTestRegistry(t)
	reg.publish(t, "1.0.0", map[string]string{"SKILL.md": skillDoc("demo", "one")})
	e.mustRun("global", "install", "--registry", reg.ref(), "--version", "^1.0.0", "--target", "claude")

	cfg := e.config()
	sk := cfg.Skills["demo"]
	sk.Source.Version = "^2.0.0"
	cfg.Skills["demo"] = sk
	if err := globalskill.NewConfigStore(e.paths()).Save(cfg); err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{{"global", "doctor"}, {"global", "doctor", "--fix"}} {
		out := e.runCode(1, args...)
		if !strings.Contains(out, " ! version-mismatch: claude:demo") {
			t.Errorf("%v stdout = %q, want a version-mismatch warning", args, out)
		}
	}
	e.assertSkill(projector.TargetClaude, "demo", skillDoc("demo", "one"))
}

func TestGlobalInstall_UsageErrorsChangeNothing(t *testing.T) {
	src := writeSkillPackage(t, filepath.Join(t.TempDir(), "demo"), map[string]string{"SKILL.md": skillDoc("demo", "v1")})
	for name, args := range map[string][]string{
		"no source":              {"global", "install"},
		"two sources":            {"global", "install", src, src},
		"version needs registry": {"global", "install", src, "--version", "1.0.0"},
		"link and registry":      {"global", "install", "https://r.example/acme/demo", "--registry", "--link"},
		"registry not a url":     {"global", "install", "acme/demo", "--registry"},
		"unknown target":         {"global", "install", src, "--target", "cursor"},
		"bad name":               {"global", "install", src, "--name", "a/b"},
		"link not local":         {"global", "install", "acme/demo", "--link"},
		"unknown flag":           {"global", "install", src, "--dev"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newGlobalEnv(t)
			e.runCode(2, args...)
			e.assertNoGlobalStore()
		})
	}
}

func TestGlobalInstall_RefusedPackagesChangeNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		files map[string]string
		arg   string
		want  string
	}{
		"no skill": {
			files: map[string]string{"apm.yml": "name: p\nversion: 1.0.0\n", ".apm/agents/a.agent.md": "agent\n"},
			want:  "has no skill",
		},
		"several skills": {
			files: map[string]string{".apm/skills/a/SKILL.md": skillDoc("a", "a"), "skills/b/SKILL.md": skillDoc("b", "b")},
			want:  "the package has 2 skills: a, b; pick one or more with --skill (for example --skill a)",
		},
		"marketplace reference": {
			arg:  "plugin@market",
			want: "marketplace reference",
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newGlobalEnv(t)
			arg := tc.arg
			if arg == "" {
				arg = writeSkillPackage(t, filepath.Join(t.TempDir(), "pkg"), tc.files)
			}
			out := e.runCode(1, "global", "install", arg)
			if !strings.Contains(out, tc.want) || !strings.Contains(out, "nothing was changed") {
				t.Errorf("output = %q, want %q and nothing was changed", out, tc.want)
			}
			e.assertNoGlobalStore()
		})
	}
}

func TestGlobalInstall_SkipsWhatIsNotASkill(t *testing.T) {
	e := newGlobalEnv(t)
	src := writeSkillPackage(t, filepath.Join(t.TempDir(), "pkg"), map[string]string{
		"apm.yml":                "name: pkg\nversion: 1.0.0\ndependencies:\n  mcp:\n    - name: srv\n      transport: stdio\n      command: x\n",
		".apm/skills/s/SKILL.md": skillDoc("s", "body"),
		".apm/agents/a.agent.md": "---\ndescription: a\n---\nagent\n",
	})

	out := e.mustRun("global", "install", src, "--target", "claude")

	if !strings.Contains(out, "skipped what is not a skill: 1 agents, 1 mcp") || !strings.Contains(out, "planned for Phase 2") {
		t.Errorf("stdout = %q, want the skipped warning with the phase 2 hint", out)
	}
	e.assertSkill(projector.TargetClaude, "s", skillDoc("s", "body"))
	if sp := e.config().Skills["s"].Source.Subpath; sp != ".apm/skills/s" {
		t.Errorf("subpath = %q, want .apm/skills/s", sp)
	}
	if _, err := os.Lstat(filepath.Join(e.home, ".claude", "agents")); !os.IsNotExist(err) {
		t.Errorf("~/.claude/agents was written (err %v)", err)
	}
}

func TestGlobalUpgradeRollbackGC_LocalCopy(t *testing.T) {
	e := newGlobalEnv(t)
	src := writeSkillPackage(t, filepath.Join(t.TempDir(), "demo"), map[string]string{"SKILL.md": skillDoc("demo", "v1")})
	e.mustRun("global", "install", src, "--target", "claude,codex")
	first := e.state().Skills["demo"].ActiveRev

	writeTestFile(t, filepath.Join(src, "SKILL.md"), skillDoc("demo", "v2"))
	out := e.mustRun("global", "upgrade", "--check", "demo")
	if !strings.Contains(out, "update available") {
		t.Errorf("--check stdout = %q, want update available", out)
	}
	if got := e.state().Skills["demo"]; got.ActiveRev != first || got.UpdateStatus != globalskill.UpdateAvailable {
		t.Errorf("after --check state = %+v, want active %s and update available", got, first)
	}
	e.assertSkill(projector.TargetClaude, "demo", skillDoc("demo", "v1"))

	e.mustRun("global", "upgrade", "demo")
	second := e.state().Skills["demo"].ActiveRev
	if second == first {
		t.Fatal("upgrade kept the active revision")
	}
	e.assertSkill(projector.TargetClaude, "demo", skillDoc("demo", "v2"))
	e.assertSkill(projector.TargetCodex, "demo", skillDoc("demo", "v2"))
	if _, err := os.Stat(e.paths().ObjectDir("demo", first)); err != nil {
		t.Errorf("old object: %v, want it kept", err)
	}

	e.mustRun("global", "rollback", "demo")
	if got := e.state().Skills["demo"].ActiveRev; got != first {
		t.Errorf("after rollback active = %s, want %s", got, first)
	}
	e.assertSkill(projector.TargetClaude, "demo", skillDoc("demo", "v1"))

	e.mustRun("global", "rollback", "demo", "--rev", string(second))
	e.assertSkill(projector.TargetCodex, "demo", skillDoc("demo", "v2"))

	e.mustRun("global", "upgrade", "--all")

	out = e.mustRun("global", "gc", "--keep", "0", "--dry-run")
	if !strings.Contains(out, "Would remove demo revision "+shortRev(first)) {
		t.Errorf("gc --dry-run stdout = %q, want the first revision listed", out)
	}
	if _, err := os.Stat(e.paths().ObjectDir("demo", first)); err != nil {
		t.Errorf("--dry-run removed the object: %v", err)
	}
	e.mustRun("global", "gc", "--keep", "0")
	if _, err := os.Stat(e.paths().ObjectDir("demo", first)); !os.IsNotExist(err) {
		t.Errorf("gc kept the first object (err %v)", err)
	}
	if _, err := os.Stat(e.paths().ObjectDir("demo", second)); err != nil {
		t.Errorf("gc removed the active object: %v", err)
	}
	e.assertSkill(projector.TargetClaude, "demo", skillDoc("demo", "v2"))
}

func TestGlobalEnableDisable(t *testing.T) {
	e := newGlobalEnv(t)
	src := writeSkillPackage(t, filepath.Join(t.TempDir(), "demo"), map[string]string{"SKILL.md": skillDoc("demo", "v1")})
	e.mustRun("global", "install", src)
	rev := e.state().Skills["demo"].ActiveRev

	e.mustRun("global", "disable", "demo", "--target", "codex")
	e.assertNoSkill(projector.TargetCodex, "demo")
	e.assertSkill(projector.TargetClaude, "demo", skillDoc("demo", "v1"))
	if _, err := os.Stat(e.paths().ObjectDir("demo", rev)); err != nil {
		t.Errorf("disable removed the object: %v", err)
	}

	e.mustRun("global", "enable", "demo", "--target", "codex")
	e.assertSkill(projector.TargetCodex, "demo", skillDoc("demo", "v1"))

	user := filepath.Join(e.skillPath(projector.TargetAntigravity, "other"), "SKILL.md")
	writeTestFile(t, user, "user\n")
	e.mustRun("global", "install", src, "--name", "other", "--target", "claude")
	e.runCode(1, "global", "enable", "other", "--target", "antigravity")
	if got := readTestFile(t, user); got != "user\n" {
		t.Errorf("enable without --force replaced the user's file: %q", got)
	}
	e.mustRun("global", "enable", "other", "--target", "antigravity", "--force")
	e.assertSkill(projector.TargetAntigravity, "other", skillDoc("demo", "v1"))
	e.assertNoJunctionOnAntigravity()
}

func TestGlobalUninstall(t *testing.T) {
	e := newGlobalEnv(t)
	src := writeSkillPackage(t, filepath.Join(t.TempDir(), "demo"), map[string]string{"SKILL.md": skillDoc("demo", "v1")})
	e.mustRun("global", "install", src)

	e.mustRun("global", "uninstall", "demo")

	for _, target := range allGlobalTargets() {
		e.assertNoSkill(target, "demo")
	}
	if _, ok := e.config().Skills["demo"]; ok {
		t.Error("config still has demo")
	}
	if _, err := os.Stat(e.paths().SkillObjectsDir("demo")); !os.IsNotExist(err) {
		t.Errorf("objects of demo kept (err %v)", err)
	}
}

func TestGlobalUninstall_ForceRemovesAnUnprovenEntry(t *testing.T) {
	e := newGlobalEnv(t)
	src := writeSkillPackage(t, filepath.Join(t.TempDir(), "demo"), map[string]string{"SKILL.md": skillDoc("demo", "v1")})
	e.mustRun("global", "install", src, "--target", "claude")
	dest := e.skillPath(projector.TargetClaude, "demo")
	if err := os.RemoveAll(dest); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dest, "SKILL.md"), "changed by the user\n")

	e.mustRun("global", "uninstall", "demo")
	if got := readTestFile(t, filepath.Join(dest, "SKILL.md")); got != "changed by the user\n" {
		t.Fatalf("uninstall without --force removed the user's file: %q", got)
	}

	e.mustRun("global", "install", src, "--target", "claude", "--force")
	if err := os.RemoveAll(dest); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dest, "SKILL.md"), "changed again\n")
	e.mustRun("global", "uninstall", "demo", "--force")
	e.assertNoSkill(projector.TargetClaude, "demo")
}

func TestGlobalList(t *testing.T) {
	e := newGlobalEnv(t)
	src := writeSkillPackage(t, filepath.Join(t.TempDir(), "demo"), map[string]string{"SKILL.md": skillDoc("demo", "v1")})

	if out := e.mustRun("global", "list"); !strings.Contains(out, "No global skills installed") {
		t.Errorf("empty list = %q", out)
	}
	if _, err := os.Stat(e.paths().Root()); !os.IsNotExist(err) {
		t.Errorf("list created the store (err %v)", err)
	}
	e.mustRun("global", "install", src, "--tag", "work")
	e.mustRun("global", "install", src, "--name", "second", "--target", "claude")

	out := e.mustRun("global", "list")
	for _, want := range []string{"demo", "second", "local-copy", "claude:"} {
		if !strings.Contains(out, want) {
			t.Errorf("list = %q, want %q", out, want)
		}
	}

	var listed globalListOutput
	if err := json.Unmarshal([]byte(e.mustRun("global", "list", "--json")), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Skills) != 2 || listed.Skills[0].ID != "demo" || len(listed.Skills[0].Targets) != 3 {
		t.Errorf("--json = %+v, want demo on three targets and second", listed)
	}
	for _, tg := range listed.Skills[0].Targets {
		if !tg.Enabled || tg.Path == "" || tg.Mode == "" {
			t.Errorf("target row %+v, want enabled with a path and a mode", tg)
		}
	}

	if err := json.Unmarshal([]byte(e.mustRun("global", "list", "--json", "--tag", "work")), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Skills) != 1 || listed.Skills[0].ID != "demo" {
		t.Errorf("--tag work = %+v, want demo alone", listed)
	}
	if err := json.Unmarshal([]byte(e.mustRun("global", "list", "--json", "--target", "codex")), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Skills) != 1 || listed.Skills[0].ID != "demo" || len(listed.Skills[0].Targets) != 1 || listed.Skills[0].Targets[0].Target != projector.TargetCodex {
		t.Errorf("--target codex = %+v, want demo on codex alone", listed)
	}
	e.runCode(2, "global", "list", "--target", "cursor")
}

func TestGlobalDoctor_FindsAndFixes(t *testing.T) {
	e := newGlobalEnv(t)
	src := writeSkillPackage(t, filepath.Join(t.TempDir(), "demo"), map[string]string{"SKILL.md": skillDoc("demo", "v1")})
	if out := e.mustRun("global", "doctor"); !strings.Contains(out, "No problems found") {
		t.Errorf("doctor on nothing = %q", out)
	}
	e.mustRun("global", "install", src, "--target", "claude")
	if err := os.RemoveAll(e.skillPath(projector.TargetClaude, "demo")); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(e.skillPath(projector.TargetCodex, "mine"), "SKILL.md"), skillDoc("mine", "user"))

	out := e.runCode(1, "global", "doctor")
	if !strings.Contains(out, "missing-projection: claude:demo") || !strings.Contains(out, "discovered-unmanaged") {
		t.Errorf("doctor = %q, want missing-projection and discovered-unmanaged", out)
	}

	var rep globalDoctorOutput
	stdout, _, code := e.run("global", "doctor", "--json")
	if code != 1 {
		t.Errorf("doctor --json exit %d, want 1", code)
	}
	if err := json.Unmarshal([]byte(stdout), &rep); err != nil {
		t.Fatalf("doctor --json: %v\n%s", err, stdout)
	}
	kinds := map[globalskill.FindingKind]bool{}
	for _, f := range rep.Findings {
		kinds[f.Kind] = true
	}
	if !kinds[globalskill.FindingMissingProjection] || !kinds[globalskill.FindingDiscoveredUnmanaged] {
		t.Errorf("--json findings = %+v", rep.Findings)
	}

	e.mustRun("global", "doctor", "--fix")
	e.assertSkill(projector.TargetClaude, "demo", skillDoc("demo", "v1"))
	if got := readTestFile(t, filepath.Join(e.skillPath(projector.TargetCodex, "mine"), "SKILL.md")); got != skillDoc("mine", "user") {
		t.Errorf("--fix touched the user's skill: %q", got)
	}
	e.mustRun("global", "doctor")
}

func TestGlobalDamagedObject_NoMessageHoldsTheCredentialsOfTheSource(t *testing.T) {
	const plain = "https://127.0.0.1:2/foo/demo"
	secret := "https://u:" + urlSecret + "@127.0.0.1:2/foo/demo?token=" + urlSecretTail
	e := newGlobalEnv(t)
	e.repos[secret] = e.gitRepo(plain, map[string]string{"SKILL.md": skillDoc("demo", "one")})
	e.mustRun("global", "install", plain, "--target", "claude")
	for _, name := range []string{"config.yaml", "state.json"} {
		p := filepath.Join(e.paths().Root(), name)
		before := readTestFile(t, p)
		after := strings.ReplaceAll(before, plain, secret)
		if after == before {
			t.Fatalf("%s does not hold the source, so it proves nothing:\n%s", name, before)
		}
		writeTestFile(t, p, after)
	}
	object := e.paths().ObjectDir("demo", e.state().Skills["demo"].ActiveRev)
	broken := map[string]func(){
		"modified": func() { writeTestFile(t, filepath.Join(object, "SKILL.md"), "edited") },
		"missing": func() {
			if err := os.RemoveAll(object); err != nil {
				t.Fatal(err)
			}
		},
	}
	for fault, breakIt := range broken {
		for _, c := range []struct {
			argv []string
			says string
		}{
			{args("global", "doctor"), fault + "-object"},
			{args("global", "doctor", "--fix"), fault + "-object"},
			{args("global", "doctor", "--json"), fault + "-object"},
			{args("global", "enable", "demo", "--target", "codex"), "apm-go global upgrade demo"},
			{args("global", "rollback", "demo"), "no earlier revision"},
			{args("global", "install", secret), ""},
			{args("global", "upgrade", "demo"), "demo: "},
		} {
			breakIt()
			stdout, stderr, _ := e.run(c.argv...)
			noSecretIn(t, c.argv, stdout+stderr)
			if !strings.Contains(stdout+stderr, c.says) {
				t.Errorf("%s: %q prints %q, want %q", fault, c.argv, stdout+stderr, c.says)
			}
		}
	}
}

func TestGlobalDoctor_NotesLegacyGlobalLeftover(t *testing.T) {
	e := newGlobalEnv(t)
	legacyYML := filepath.Join(e.home, ".apm", "apm.yml")
	writeTestFile(t, legacyYML, "name: global\nversion: 0.0.0\ndependencies:\n  apm:\n    - acme/old\n")
	legacySkill := filepath.Join(e.home, ".apm", "apm_modules", "acme", "old", "skills", "old")
	writeTestFile(t, filepath.Join(legacySkill, "SKILL.md"), skillDoc("old", "legacy"))
	link := e.skillPath(projector.TargetClaude, "old")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(legacySkill, link); err != nil {
		t.Skipf("cannot make a symlink here: %v", err)
	}

	out := e.mustRun("global", "doctor")
	if !strings.Contains(out, "discovered-unmanaged") || !strings.Contains(out, "a leftover of apm-go's earlier --global install (it links into ~/.apm/apm_modules); check it and remove it by hand, or take it over with 'apm-go global install --force'") {
		t.Errorf("doctor = %q, want the legacy note", out)
	}
	var rep globalDoctorOutput
	if err := json.Unmarshal([]byte(e.mustRun("global", "doctor", "--json")), &rep); err != nil {
		t.Fatal(err)
	}
	legacy := 0
	for _, f := range rep.Findings {
		if f.Legacy {
			legacy++
		}
	}
	if legacy != 1 {
		t.Errorf("legacy findings = %d, want 1: %+v", legacy, rep.Findings)
	}
	e.mustRun("global", "doctor", "--fix")
	assertLinkTarget(t, link, legacySkill)
	if got := readTestFile(t, legacyYML); !strings.Contains(got, "acme/old") {
		t.Errorf("~/.apm/apm.yml changed: %q", got)
	}
}

func TestGlobalSubcommandUsageErrors(t *testing.T) {
	for name, args := range map[string][]string{
		"upgrade without skill":       {"global", "upgrade"},
		"upgrade all with skill":      {"global", "upgrade", "--all", "demo"},
		"rollback without skill":      {"global", "rollback"},
		"rollback bad rev":            {"global", "rollback", "demo", "--rev", "abc"},
		"enable without target":       {"global", "enable", "demo"},
		"enable bad target":           {"global", "enable", "demo", "--target", "cursor"},
		"disable without target":      {"global", "disable", "demo"},
		"uninstall without skill":     {"global", "uninstall"},
		"gc negative keep":            {"global", "gc", "--keep", "-1"},
		"gc with an argument":         {"global", "gc", "demo"},
		"doctor with an argument":     {"global", "doctor", "x"},
		"list with an argument":       {"global", "list", "x"},
		"global with an argument":     {"global", "x"},
		"upgrade bad skill id":        {"global", "upgrade", "a/b"},
		"uninstall unknown flag":      {"global", "uninstall", "demo", "--dry-run"},
		"disable takes no force flag": {"global", "disable", "demo", "--target", "claude", "--force"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newGlobalEnv(t)
			e.runCode(2, args...)
			e.assertNoGlobalStore()
		})
	}
}

func TestGlobalSkillNotInstalled(t *testing.T) {
	for name, args := range map[string][]string{
		"upgrade":   {"global", "upgrade", "demo"},
		"rollback":  {"global", "rollback", "demo"},
		"enable":    {"global", "enable", "demo", "--target", "claude"},
		"disable":   {"global", "disable", "demo", "--target", "claude"},
		"uninstall": {"global", "uninstall", "demo"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newGlobalEnv(t)
			e.runCode(1, args...)
			for _, target := range allGlobalTargets() {
				e.assertNoSkill(target, "demo")
			}
		})
	}
}

func TestGlobalGCWarnsBeforeDiscardingEdits(t *testing.T) {
	for _, op := range []string{"gc", "uninstall"} {
		t.Run(op, func(t *testing.T) {
			e := newGlobalEnv(t)
			src := writeSkillPackage(t, filepath.Join(t.TempDir(), "demo"), map[string]string{"SKILL.md": skillDoc("demo", "v1")})
			e.mustRun("global", "install", src, "--target", "claude")
			rev := e.state().Skills["demo"].ActiveRev
			dir := e.paths().ObjectDir("demo", rev)
			writeTestFile(t, filepath.Join(src, "SKILL.md"), skillDoc("demo", "v2"))
			e.mustRun("global", "upgrade", "demo")
			writeTestFile(t, filepath.Join(dir, "notes"), "mine")
			check := func(out string) {
				t.Log(out)
				if !strings.Contains(out, "modified") || !strings.Contains(out, dir) || !strings.Contains(out, "demo") {
					t.Errorf("missing warning: %q", out)
				}
			}
			if op == "gc" {
				check(e.mustRun("global", "gc", "--keep", "0", "--dry-run"))
				if _, err := os.Stat(dir); err != nil {
					t.Fatal(err)
				}
				check(e.mustRun("global", "gc", "--keep", "0"))
			} else {
				check(e.mustRun("global", "uninstall", "demo"))
			}
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Fatalf("object remains: %v", err)
			}
		})
	}
}
