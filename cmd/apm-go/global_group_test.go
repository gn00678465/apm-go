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

func TestGlobalGroup_UsageErrorsExitTwoAndChangeNothing(t *testing.T) {
	e := newGroupEnv(t, false)
	e.register("x")
	e.mustRun("global", "group", "create", "g", "x")
	e.mustRun("global", "enable", "--group", "g", "--target", "antigravity")
	for _, tc := range []struct {
		want string
		args []string
	}{
		{"name a skill or --group, not both", []string{"enable", "x", "--group", "g", "--target", "claude"}},
		{"name a skill or use --group", []string{"enable", "--target", "claude"}},
		{"name a skill or --group, not both", []string{"disable", "x", "--group", "g", "--target", "claude"}},
		{"name a skill or use --group", []string{"disable", "--target", "claude"}},
		{"name a skill or --group, not both", []string{"enable", "x", "--group", "", "--target", "claude"}},
		{"--target is required", []string{"enable", "--group", "g"}},
		{"--target is required", []string{"disable", "--group", "g"}},
		{"invalid group name", []string{"enable", "--group", "", "--target", "claude"}},
		{"invalid group name", []string{"enable", "--group", "g,h", "--target", "claude"}},
		{"invalid group name", []string{"disable", "--group", "../g", "--target", "claude"}},
		{"cursor", []string{"enable", "--group", "g", "--target", "cursor"}},
		{"unknown flag: --force", []string{"disable", "--group", "g", "--target", "claude", "--force"}},
		{"--group and --target cannot be used together", []string{"install", "./missing", "--group", "g", "--target", "claude"}},
		{"invalid group name", []string{"install", "./missing", "--group", "g,h"}},
		{"invalid group name", []string{"install", "./missing", "--group", ""}},
		{"requires at least 1 arg", []string{"group", "create"}},
		{"invalid group name", []string{"group", "create", "a b"}},
		{"invalid", []string{"group", "create", "h", "a/b"}},
		{"unknown flag: --force", []string{"group", "delete", "g", "--force"}},
		{"accepts 1 arg", []string{"group", "delete", "g", "h"}},
		{"requires at least 2 arg", []string{"group", "add", "g"}},
		{"requires at least 2 arg", []string{"group", "remove", "g"}},
		{"unknown flag: --force", []string{"group", "remove", "g", "x", "--force"}},
		{"unknown command", []string{"group", "list", "g"}},
		{"unknown command", []string{"group", "rename", "g", "h"}},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			before := homeTree(e.globalEnv)
			out, errOut, code := e.run(append([]string{"global"}, tc.args...)...)
			if code != 2 || out != "" || !strings.Contains(errOut, tc.want) {
				t.Errorf("exit %d, want 2 with %q\nstdout:\n%s\nstderr:\n%s", code, tc.want, out, errOut)
			}
			sameTree(t, "the command", homeTree(e.globalEnv), before)
		})
	}
	t.Run("bridge", func(t *testing.T) {
		src, before := e.source("x"), homeTree(e.globalEnv)
		for _, args := range [][]string{{"install", "-g", src, "--group", "g"}, {"install", "--group", "g", "-g", src}} {
			_, errOut, code := e.run(args...)
			hint, _ := strings.CutPrefix(errOut, "Usage: apm-go install [packages...] [flags]\nTry 'apm-go install --help' for help.\n\nError: --group cannot be used with --global; use 'apm-go global install ")
			hint, _ = strings.CutSuffix(hint, " --group g' instead\n")
			if code != 2 || strings.Trim(hint, "'") != src {
				t.Errorf("%v: exit %d, stderr %q", args, code, errOut)
			}
		}
		sameTree(t, "the command", homeTree(e.globalEnv), before)
	})
}

func TestGlobalGroup_RefusalsExitOneAndChangeNothing(t *testing.T) {
	e := newGroupEnv(t, false)
	e.gitRepo("https://github.com/acme/skills", map[string]string{"SKILL.md": skillDoc("skills", "one")})
	if out := e.runCode(1, "global", "install", "acme/skills", "--group", "g"); out != " x group g does not exist\n" {
		t.Errorf("install into a group with no store = %q", out)
	}
	e.assertNoGlobalStore()
	if _, err := os.Lstat(e.paths().Root()); !os.IsNotExist(err) {
		t.Errorf("the refusal made %s (err %v)", e.paths().Root(), err)
	}
	e.register("x")
	e.mustRun("global", "group", "create", "g", "x")
	for _, tc := range []struct {
		want string
		args []string
	}{
		{"group g already exists", []string{"group", "create", "g"}},
		{"group g already exists", []string{"group", "create", "G"}},
		{`"x" is listed twice`, []string{"group", "create", "h", "x", "x"}},
		{"skill y is not installed", []string{"group", "create", "h", "x", "y"}},
		{"group h does not exist", []string{"group", "delete", "h"}},
		{"group h does not exist", []string{"group", "add", "h", "x"}},
		{"skill y is not installed", []string{"group", "add", "g", "x", "y"}},
		{"group h does not exist", []string{"group", "remove", "h", "x"}},
		{"skill y is not installed", []string{"group", "remove", "g", "y"}},
		{"group h does not exist", []string{"enable", "--group", "h", "--target", "claude"}},
		{"group h does not exist", []string{"disable", "--group", "h", "--target", "claude"}},
		{"group h does not exist", []string{"install", "acme/skills", "--group", "h"}},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			before := homeTree(e.globalEnv)
			out, errOut, code := e.run(append([]string{"global"}, tc.args...)...)
			if code != 1 || errOut != "" || !strings.Contains(out, tc.want) {
				t.Errorf("exit %d, want 1 with %q\nstdout:\n%s\nstderr:\n%s", code, tc.want, out, errOut)
			}
			sameTree(t, "the command", homeTree(e.globalEnv), before)
		})
	}
	if *e.fetches != 0 {
		t.Errorf("a source was fetched %d times for a group that does not exist", *e.fetches)
	}
	e.mustRun("global", "install", "acme/skills", "--group", "g")
	if *e.fetches == 0 {
		t.Error("the fetch counter does not see an install into a group that exists")
	}
}

func TestGlobalGroup_ListReadsOnly(t *testing.T) {
	e := newGroupEnv(t, false)
	e.wantOut(0, " i No skill groups\n", "global", "group", "list")
	e.wantOut(0, "{\n  \"groups\": []\n}\n", "global", "group", "list", "--json")
	if _, err := os.Lstat(filepath.Join(e.home, ".apm")); !os.IsNotExist(err) {
		t.Errorf("group list made ~/.apm (err %v)", err)
	}
	e.register("x", "y")
	e.mustRun("global", "group", "create", "writing", "y", "x")
	e.mustRun("global", "group", "create", "empty")
	e.mustRun("global", "enable", "--group", "writing", "--target", "antigravity,claude")
	e.editTarget(tcAntigravity, func(c *globalskill.TargetConfig) { c.Enabled = false })
	before := homeTree(e.globalEnv)
	e.wantOut(0, `
╭─────────┬────────┬────────────────────────────────╮
│ Group   │ Skills │ Targets                        │
├─────────┼────────┼────────────────────────────────┤
│ empty   │ -      │ -                              │
│ writing │ y, x   │ claude, antigravity (disabled) │
╰─────────┴────────┴────────────────────────────────╯
`, "global", "group", "list")
	e.wantOut(0, `
{
  "groups": [
    {
      "name": "empty",
      "skills": [],
      "targets": []
    },
    {
      "name": "writing",
      "skills": [
        "y",
        "x"
      ],
      "targets": [
        {
          "target": "claude",
          "enabled": true
        },
        {
          "target": "antigravity",
          "enabled": false
        }
      ]
    }
  ]
}
`, "global", "group", "list", "--json")
	sameTree(t, "the command", homeTree(e.globalEnv), before)
}

func TestGlobalGroup_OutputContract(t *testing.T) {
	e := newGroupEnv(t, true)
	e.register("x", "y", "z")
	e.mustRun("global", "enable", "x", "--target", "claude,codex")
	e.wantOut(0, " + Created group g with x, y\n", "global", "group", "create", "g", "x", "y")
	e.wantOut(0, " + Created group h (empty)\n", "global", "group", "create", "h")

	deployed := e.watch(e.skillPath(tcClaude, "x"), e.skillPath(tcCodex, "x"))
	e.wantOut(0, `
 + Enabled group g for claude, codex
   i group g now gives x to claude, codex in place of the target's own entry; 'apm-go global disable --group g --target claude,codex' removes it there too, unless another group gives it
   i claude:x unchanged (<home>/.claude/skills/x)
   + claude:y -> <home>/.claude/skills/y (symlink)
   i codex:x unchanged (<home>/.codex/skills/x)
   + codex:y -> <home>/.codex/skills/y (symlink)
`, "global", "enable", "--group", "g", "--target", "codex,claude")
	deployed.unchanged("the handover")

	out := e.wantOut(1, `
 x group g is enabled on claude, codex, so it was not deleted; disable it there first:
    apm-go global disable --group g --target claude,codex
`, "global", "group", "delete", "g")
	e.hints(out, "global disable --group g --target claude,codex")

	e.wantOut(0, `
 + Disabled x for codex
   i group g gives x, so it is now excluded on codex
   + codex:x removed <home>/.codex/skills/x
`, "global", "disable", "x", "--target", "codex")
	out = e.wantOut(0, `
 + Enabled group g for claude, codex
   i x is excluded on codex and was skipped there; to end the exclusion, run:
      apm-go global enable x --target codex
   i claude:x unchanged (<home>/.claude/skills/x)
   i claude:y unchanged (<home>/.claude/skills/y)
   i codex:y unchanged (<home>/.codex/skills/y)
`, "global", "enable", "--group", "g", "--target", "claude,codex")
	e.follow(out, "global enable x --target codex")
	e.assertSkill(tcCodex, "x", skillDoc("x", "x one"))
	e.mustRun("global", "disable", "x", "--target", "claude,codex")
	e.wantOut(0, `
 + Enabled x for claude, codex
   i x is no longer excluded on claude, codex; group g gives it
   + claude:x -> <home>/.claude/skills/x (symlink)
   + codex:x -> <home>/.codex/skills/x (symlink)
`, "global", "enable", "x", "--target", "claude,codex")

	e.wantOut(0, " + Added z, x to group h (enabled on no target)\n", "global", "group", "add", "h", "z", "x")
	e.mustRun("global", "enable", "y", "--target", "antigravity")
	e.wantOut(0, `
 + Enabled group h for codex
   i codex:x unchanged (<home>/.codex/skills/x)
   + codex:z -> <home>/.codex/skills/z (symlink)
`, "global", "enable", "--group", "h", "--target", "codex")
	e.wantOut(0, `
 + Disabled group g for claude, codex, antigravity
   i x keeps another source on codex (group:h), so it is not removed there
   i y keeps another source on antigravity (direct), so it is not removed there
   + claude:x removed <home>/.claude/skills/x
   + claude:y removed <home>/.claude/skills/y
   + codex:y removed <home>/.codex/skills/y
   i codex:x unchanged (<home>/.codex/skills/x)
   i antigravity:y unchanged (<home>/.gemini/config/skills/y)
`, "global", "disable", "--group", "g", "--target", "claude,codex,antigravity")
	e.wantOut(0, `
 + Removed z, x from group h (enabled on codex)
   + codex:x removed <home>/.codex/skills/x
   + codex:z removed <home>/.codex/skills/z
`, "global", "group", "remove", "h", "z", "x")
	e.wantOut(0, " + Deleted group g\n", "global", "group", "delete", "g")
	e.wantOut(0, `
 + Enabled group h for claude
   i the group is empty; a skill added to it is deployed there
`, "global", "enable", "--group", "h", "--target", "claude")
	e.editTarget(tcCodex, func(c *globalskill.TargetConfig) { c.Enabled = false })
	e.wantOut(0, `
 + Added z to group h (enabled on claude, codex)
   i disabled in config.yaml: codex; the change is recorded there, but nothing is deployed and the target is not enabled for you
   + claude:z -> <home>/.claude/skills/z (symlink)
`, "global", "group", "add", "h", "z")
	if e.config().Targets[tcCodex].Enabled {
		t.Error("group add enabled codex")
	}
}

func TestGlobalGroup_DeleteHintIsRunnable(t *testing.T) {
	e := newGroupEnv(t, false)
	e.register("x", "y")
	e.mustRun("global", "group", "create", "g", "x")
	e.mustRun("global", "enable", "y", "--target", "antigravity")
	e.mustRun("global", "enable", "--group", "g", "--target", "codex,antigravity")
	other := e.watch(e.skillPath(tcAntigravity, "y"))
	out := e.runCode(1, "global", "group", "delete", "g")
	e.follow(out, "global disable --group g --target codex,antigravity")
	e.mustRun("global", "group", "delete", "g")
	e.assertNoSkill(tcCodex, "x")
	e.assertNoSkill(tcAntigravity, "x")
	other.unchanged("the hinted disable")
	if len(e.config().Groups) != 0 {
		t.Errorf("groups = %v, want none", e.config().Groups)
	}
}

func TestGlobalInstallIntoAGroup(t *testing.T) {
	e := newGroupEnv(t, true)
	e.mustRun("global", "group", "create", "g")
	src := e.source("x")
	out := e.mustRun("global", "install", src, "--group", "g")
	rev := shortRev(e.state().Skills["x"].ActiveRev)
	if want := " + Installed x (" + rev + ") into group g; no target has the group enabled yet\n"; out != want {
		t.Errorf("install into a group no target has = %q, want %q", out, want)
	}
	for _, target := range allGlobalTargets() {
		e.assertNoSkill(target, "x")
	}
	e.mustRun("global", "enable", "--group", "g", "--target", "claude,codex")
	e.mustRun("global", "disable", "x", "--target", "codex")
	e.wantOut(0, `
 + Installed x (`+rev+`) into group g for claude, codex
   i x is excluded on codex and was skipped there; to end the exclusion, run:
      apm-go global enable x --target codex
   i claude:x unchanged (<home>/.claude/skills/x)
`, "global", "install", src, "--group", "g")
	e.assertNoSkill(tcCodex, "x")

	y := e.source("y")
	e.mustRun("global", "install", y, "--target", "claude")
	if out := e.mustRun("global", "install", y, "--group", "g"); !strings.Contains(out, "group g now gives y to claude in place of the target's own entry") {
		t.Errorf("install --group = %q, want the handover", out)
	}
	if got := e.config().Targets[tcClaude].Skills; len(got) != 0 {
		t.Errorf("claude skills = %v, want none", got)
	}
}

func TestGlobalInstall_EveryDefaultTargetExcluded(t *testing.T) {
	e := newGroupEnv(t, true)
	src := e.source("x")
	e.mustRun("global", "install", src)
	e.mustRun("global", "group", "create", "g", "x")
	e.mustRun("global", "enable", "--group", "g", "--target", "claude,codex,antigravity")
	e.mustRun("global", "disable", "x", "--target", "claude,codex,antigravity")
	rev := shortRev(e.state().Skills["x"].ActiveRev)
	out := e.wantOut(0, `
 + Installed x (`+rev+`) in the store only; it is excluded on every target
   i x is excluded on claude, codex, antigravity and was skipped there; to end the exclusion, run:
      apm-go global enable x --target claude,codex,antigravity
`, "global", "install", src)
	e.follow(out, "global enable x --target claude,codex,antigravity")
	for _, target := range allGlobalTargets() {
		e.assertSkill(target, "x", skillDoc("x", "x one"))
	}
	e.mustRun("global", "disable", "x", "--target", "codex")
	e.wantOut(0, `
 + Installed x (`+rev+`) for codex
   i x is no longer excluded on codex; group g gives it
   + codex:x -> <home>/.codex/skills/x (symlink)
`, "global", "install", src, "--target", "codex")
}

func TestGlobalList_ShowsWhereEachSkillComesFrom(t *testing.T) {
	e := newGroupEnv(t, false)
	e.register("x", "y", "z")
	e.mustRun("global", "group", "create", "zeta", "x")
	e.mustRun("global", "group", "create", "alpha", "x", "y")
	e.mustRun("global", "enable", "--group", "zeta", "--target", "antigravity")
	e.mustRun("global", "enable", "--group", "alpha", "--target", "antigravity,codex")
	e.editTarget(tcAntigravity, func(c *globalskill.TargetConfig) { c.Skills = []globalskill.SkillID{"x"} })
	e.editTarget(tcClaude, func(c *globalskill.TargetConfig) { c.Exclude = []globalskill.SkillID{"x"} })
	e.editTarget(tcCodex, func(c *globalskill.TargetConfig) {
		c.Enabled, c.Exclude = false, []globalskill.SkillID{"x"}
	})
	e.edit(func(c *globalskill.Config) {
		sk := c.Skills["y"]
		sk.Enabled = false
		c.Skills["y"] = sk
		c.Targets[tcClaude] = globalskill.TargetConfig{Enabled: true, Skills: []globalskill.SkillID{"z"}, Exclude: []globalskill.SkillID{"x"}}
	})
	out := e.mustRun("global", "list")
	for skill, want := range map[string]string{
		"x": "claude:excluded, codex:excluded (group:alpha), antigravity:copy (direct, group:alpha, group:zeta)",
		"y": "codex:disabled (group:alpha), antigravity:disabled (group:alpha)",
		"z": "claude:missing (direct)",
	} {
		row := ""
		for line := range strings.Lines(out) {
			if strings.HasPrefix(line, "│ "+skill+" ") {
				cells := strings.Split(line, "│")
				row = strings.TrimSpace(cells[len(cells)-2])
			}
		}
		if row != want {
			t.Errorf("%s: targets %q, want %q\n%s", skill, row, want, out)
		}
	}

	var listed struct {
		Skills []struct {
			ID      string
			Targets []map[string]any
		}
	}
	if err := json.Unmarshal([]byte(e.mustRun("global", "list", "--json")), &listed); err != nil {
		t.Fatal(err)
	}
	desired := globalskill.TargetListPolicy{}.Desired(e.config())
	got := map[string][]string{}
	for _, s := range listed.Skills {
		for _, tg := range s.Targets {
			key := globalskill.ProjectionKey{Target: projector.TargetKey(tg["target"].(string)), Skill: globalskill.SkillID(s.ID)}
			if tg["enabled"] != desired[key] {
				t.Errorf("%s enabled = %v, want %v", key, tg["enabled"], desired[key])
			}
			row, err := json.Marshal([]any{tg["target"], tg["enabled"], tg["state"], tg["mode"], tg["sources"], tg["excluded"]})
			if err != nil {
				t.Fatal(err)
			}
			got[s.ID] = append(got[s.ID], string(row))
			_, recorded := e.record(key.Target, s.ID)
			if _, path := tg["path"]; path != recorded {
				t.Errorf("%s has a path: %v, recorded: %v", key, path, recorded)
			}
		}
	}
	codexMode := e.state().Projections[globalskill.ProjectionKey{Target: tcCodex, Skill: "x"}].Mode
	for id, want := range map[string][]string{
		"x": {
			`["claude",false,"missing",null,[],true]`,
			`["codex",false,"` + string(codexMode) + `","` + string(codexMode) + `",["group:alpha"],true]`,
			`["antigravity",true,"copy","copy",["direct","group:alpha","group:zeta"],false]`,
		},
		"y": {
			`["codex",false,"` + string(codexMode) + `","` + string(codexMode) + `",["group:alpha"],false]`,
			`["antigravity",false,"copy","copy",["group:alpha"],false]`,
		},
		"z": {`["claude",true,"missing",null,["direct"],false]`},
	} {
		if !slices.Equal(got[id], want) {
			t.Errorf("%s --json targets = %v, want %v", id, got[id], want)
		}
	}
	if err := json.Unmarshal([]byte(e.mustRun("global", "list", "--json", "--target", "claude")), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Skills) != 2 || listed.Skills[0].ID != "x" || listed.Skills[1].ID != "z" {
		t.Errorf("--target claude = %+v, want x and z", listed.Skills)
	}
}

func TestGlobalGroup_MainFlow(t *testing.T) {
	for name, links := range map[string]bool{"symlinks": true, "no symlinks": false} {
		t.Run(name, func(t *testing.T) {
			e := newGroupEnv(t, links)
			e.register("x", "y")
			e.mustRun("global", "group", "create", "g", "x")
			e.mustRun("global", "enable", "--group", "g", "--target", "claude,codex,antigravity")
			e.mustRun("global", "group", "add", "g", "y")
			e.mustRun("global", "install", e.source("w"), "--group", "g")
			has := func(step string, want map[projector.TargetKey]string) {
				t.Helper()
				for _, target := range allGlobalTargets() {
					for _, skill := range []string{"w", "x", "y"} {
						rec, recorded := e.record(target, skill)
						if !strings.Contains(want[target], skill) {
							e.assertNoSkill(target, skill)
							if recorded {
								t.Errorf("%s: %s:%s is recorded", step, target, skill)
							}
							continue
						}
						e.assertSkill(target, skill, skillDoc(skill, skill+" one"))
						if rec.Status != globalskill.ProjectionOK || (rec.Mode == projector.ModeSymlink) != links {
							t.Errorf("%s: %s:%s = %+v", step, target, skill, rec)
						}
					}
				}
				e.assertNoJunctionOnAntigravity()
			}
			has("install --group", map[projector.TargetKey]string{tcClaude: "wxy", tcCodex: "wxy", tcAntigravity: "wxy"})
			e.mustRun("global", "disable", "x", "--target", "codex")
			e.mustRun("global", "group", "remove", "g", "w")
			has("disable and remove", map[projector.TargetKey]string{tcClaude: "xy", tcCodex: "y", tcAntigravity: "xy"})
			config, _ := e.ledgerBytes()
			e.mustRun("global", "enable", "--group", "g", "--target", "claude,codex,antigravity")
			e.mustRun("global", "group", "add", "g", "y")
			e.mustRun("global", "group", "remove", "g", "w")
			if got, _ := e.ledgerBytes(); got != config {
				t.Errorf("the same commands again changed config.yaml:\n%s\nwas\n%s", got, config)
			}
			e.mustRun("global", "enable", "x", "--target", "codex")
			if got := e.config().Targets[tcCodex]; len(got.Skills) != 0 || len(got.Exclude) != 0 {
				t.Errorf("codex = %+v, want the group alone", got)
			}
			e.mustRun("global", "disable", "--group", "g", "--target", "codex,antigravity")
			has("disable --group", map[projector.TargetKey]string{tcClaude: "xy"})
			e.mustRun("global", "uninstall", "x")
			has("uninstall", map[projector.TargetKey]string{tcClaude: "y"})
			e.mustRun("global", "disable", "--group", "g", "--target", "claude")
			e.mustRun("global", "group", "delete", "g")
			has("delete", nil)
		})
	}
}

func TestGlobalGroup_AVersionThatDoesNotMatchRefusesTheWholeBatch(t *testing.T) {
	e := newGroupEnv(t, false)
	reg := newTestRegistry(t)
	reg.publish(t, "1.0.0", map[string]string{"SKILL.md": skillDoc("demo", "one")})
	for _, name := range []string{"a", "b"} {
		e.mustRun("global", "install", reg.ref(), "--registry", "--name", name, "--target", "claude")
	}
	e.register("x")
	e.edit(func(c *globalskill.Config) {
		for _, id := range []globalskill.SkillID{"a", "b"} {
			sk := c.Skills[id]
			sk.Source.Version = "^2.0.0"
			c.Skills[id] = sk
		}
	})
	e.mustRun("global", "group", "create", "g", "a", "x", "b")
	before := homeTree(e.globalEnv)
	want := `
 x revision 1.0.0 of skill a does not match its source.version "^2.0.0"; run upgrade or install to fetch a version that matches
 x revision 1.0.0 of skill b does not match its source.version "^2.0.0"; run upgrade or install to fetch a version that matches
 i nothing was changed
`
	e.wantOut(1, want, "global", "enable", "--group", "g", "--target", "antigravity")
	sameTree(t, "the command", homeTree(e.globalEnv), before)
	e.mustRun("global", "group", "create", "h")
	e.mustRun("global", "enable", "--group", "h", "--target", "antigravity")
	before = homeTree(e.globalEnv)
	e.wantOut(1, want, "global", "group", "add", "h", "a", "x", "b")
	sameTree(t, "the command", homeTree(e.globalEnv), before)
}
