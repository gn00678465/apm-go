package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/globalskill"
)

const (
	enableXForce = "global enable x --target antigravity --force"
	disableX     = "global disable x --target antigravity"
	uninstallX   = "global uninstall x --force"
	noHashAt     = "apm-go's record of this copy has no source_hash, so apm-go cannot prove it made it"
	followSteps  = " x 1 target(s) were not updated; follow the steps above\n"
	antigravityX = "<home>/.gemini/config/skills/x"
	movedX       = "<home>/other/x"
)

type conflictEnv struct {
	*groupEnv
	others watched
	places []string
}

type conflictState struct {
	main, pending, moved      bool
	excluded, target, skill   bool
	direct, userDirInItsPlace bool
	alsoInH                   bool
}

func newConflictEnv(t *testing.T, s conflictState) conflictEnv {
	t.Helper()
	e := conflictEnv{groupEnv: newGroupEnv(t, false)}
	e.register("x")
	e.mustRun("global", "enable", "x", "--target", "codex")
	if s.direct {
		e.mustRun("global", "enable", "x", "--target", "antigravity")
		e.mustRun("global", "group", "create", "g")
	} else {
		e.mustRun("global", "group", "create", "g", "x")
		e.mustRun("global", "enable", "--group", "g", "--target", "antigravity")
	}
	if s.alsoInH {
		e.mustRun("global", "group", "create", "h", "x")
		e.mustRun("global", "enable", "--group", "h", "--target", "antigravity")
	}
	old := e.skillPath(tcAntigravity, "x")
	e.places = []string{old}
	mine := []string{filepath.Join(filepath.Dir(old), "mine")}
	if s.moved {
		moved := filepath.Join(e.home, "other", "x")
		e.places = append(e.places, moved)
		mine = append(mine, filepath.Join(e.home, "other", "mine"))
		e.editTarget(tcAntigravity, func(c *globalskill.TargetConfig) { c.OverrideSkillsDir = filepath.Dir(moved) })
		e.stuck = true
		e.runCode(1, "global", "enable", "x", "--target", "antigravity")
		e.stuck = false
		if rec, _ := e.record(tcAntigravity, "x"); rec.Pending == nil || rec.TargetPath != old || rec.Pending.TargetPath != moved {
			t.Fatalf("record = %+v, want a move from %s to %s left half done", rec, old, moved)
		}
	}
	if s.main || s.pending {
		e.dropHash(tcAntigravity, "x", s.main, s.pending)
		for _, p := range e.places {
			writeTestFile(t, filepath.Join(p, "notes", "keep.txt"), "mine\n")
		}
	}
	if s.userDirInItsPlace {
		e.userDir(tcAntigravity, "x")
	}
	if s.excluded {
		e.editTarget(tcAntigravity, func(c *globalskill.TargetConfig) {
			c.Skills, c.Exclude = nil, []globalskill.SkillID{"x"}
		})
	}
	e.enabled(!s.target, !s.skill)
	for _, m := range mine {
		writeTestFile(t, filepath.Join(m, "SKILL.md"), "private\n")
	}
	e.others = e.watch(append(mine, e.skillPath(tcCodex, "x"))...)
	return e
}

func (e conflictEnv) enabled(target, skill bool) {
	e.t.Helper()
	e.edit(func(c *globalskill.Config) {
		tc, sk := c.Targets[tcAntigravity], c.Skills["x"]
		tc.Enabled, sk.Enabled = target, skill
		c.Targets[tcAntigravity], c.Skills["x"] = tc, sk
	})
}

func (e conflictEnv) wantDeployed(after string) {
	e.t.Helper()
	rec, _ := e.record(tcAntigravity, "x")
	if rec.Status != globalskill.ProjectionOK || rec.SourceHash == "" || rec.Pending != nil || rec.TargetPath != e.places[len(e.places)-1] {
		e.t.Errorf("after %s the record is %+v", after, rec)
	}
	for _, p := range e.places[:len(e.places)-1] {
		e.wantGone(after, p)
	}
	if got := treeOf(e.t, e.places[len(e.places)-1]); len(got) != 2 {
		e.t.Errorf("after %s the skill holds %d entries, want a fresh copy", after, len(got))
	}
	e.others.unchanged(after)
}

func (e conflictEnv) wantGone(after string, places ...string) {
	e.t.Helper()
	for _, p := range places {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			e.t.Errorf("after %s %s is there (err %v)", after, p, err)
		}
	}
}

func (e conflictEnv) wantCleaned(after string) {
	e.t.Helper()
	if rec, ok := e.record(tcAntigravity, "x"); ok {
		e.t.Errorf("after %s the record stays: %+v", after, rec)
	}
	e.wantGone(after, e.places...)
	e.others.unchanged(after)
}

func noForceCommands() map[string][]string {
	return map[string][]string{
		"disable <skill>": {"global", "disable", "x", "--target", "antigravity"},
		"disable --group": {"global", "disable", "--group", "g", "--target", "antigravity"},
		"group remove":    {"global", "group", "remove", "g", "x"},
	}
}

func TestGlobalConflict_TwoStepsCleanUpOneTarget(t *testing.T) {
	for where, s := range map[string]conflictState{
		"the record":             {main: true},
		"a pending move":         {pending: true, moved: true},
		"the record and pending": {main: true, pending: true, moved: true},
	} {
		for name, args := range noForceCommands() {
			t.Run(name+": "+where+" lacks its hash", func(t *testing.T) {
				e := newConflictEnv(t, s)
				before := e.watch(e.places...)
				out := e.runCode(1, args...)
				before.unchanged(name)
				at := map[string]string{
					"the record":             antigravityX,
					"a pending move":         movedX,
					"the record and pending": antigravityX + " and " + movedX,
				}[where]
				want := `   ! antigravity:x conflict at ` + at + `: ` + noHashAt + `
     i to remove it, losing any local changes in it, run both; they change only antigravity:
        apm-go global enable x --target antigravity --force
        apm-go global disable x --target antigravity
` + followSteps
				if got := e.plain(out); !strings.HasSuffix(got, want) {
					t.Errorf("printed\n%s\nwant it to end with\n%s", got, want)
				}
				cmds := e.hints(out, enableXForce, disableX)
				e.mustRun(cmds[0]...)
				e.wantDeployed("the first step")
				e.mustRun(cmds[1]...)
				e.wantCleaned("the second step")
				if doctor, _, _ := e.run("global", "doctor"); strings.Contains(doctor, "antigravity:x") {
					t.Errorf("doctor still reports antigravity:x:\n%s", doctor)
				}
				e.mustRun(args...)
			})
		}
	}
}

func TestGlobalConflict_WaysOutWhenSomethingIsDisabled(t *testing.T) {
	for why, c := range map[string]struct {
		state conflictState
		set   string
	}{
		"target disabled":          {conflictState{main: true, target: true}, "targets.antigravity.enabled"},
		"skill disabled":           {conflictState{main: true, skill: true}, "skills.x.enabled"},
		"both disabled, in a move": {conflictState{main: true, pending: true, moved: true, target: true, skill: true}, "targets.antigravity.enabled and skills.x.enabled"},
	} {
		for name, args := range noForceCommands() {
			run := func(t *testing.T) (conflictEnv, [][]string) {
				e := newConflictEnv(t, c.state)
				out := e.runCode(1, args...)
				want := `     i to remove it, losing any local changes in it, set ` + c.set + ` to true in <home>/.apm/global/config.yaml, then run both; they change only antigravity:
        apm-go global enable x --target antigravity --force
        apm-go global disable x --target antigravity
     i or remove x from every target, losing any local changes in it:
        apm-go global uninstall x --force
` + followSteps
				if got := e.plain(out); !strings.HasSuffix(got, want) {
					t.Errorf("printed\n%s\nwant it to end with\n%s", got, want)
				}
				return e, e.hints(out, enableXForce, disableX, uninstallX)
			}
			t.Run(name+", "+why+": the two steps", func(t *testing.T) {
				e, cmds := run(t)
				e.enabled(true, true)
				e.mustRun(cmds[0]...)
				e.wantDeployed("the first step")
				e.mustRun(cmds[1]...)
				e.wantCleaned("the second step")
			})
			t.Run(name+", "+why+": the uninstall", func(t *testing.T) {
				e, cmds := run(t)
				delete(e.others.trees, e.skillPath(tcCodex, "x"))
				clear(e.others.recs)
				e.mustRun(cmds[2]...)
				e.wantCleaned("the uninstall")
				e.assertNoSkill(tcCodex, "x")
			})
		}
	}
}

func deployCommands(e conflictEnv) map[string][]string {
	src := filepath.Join(e.src, "x")
	return map[string][]string{
		"enable --group":   {"global", "enable", "--group", "g", "--target", "antigravity"},
		"group add":        {"global", "group", "add", "g", "x"},
		"install --group":  {"global", "install", src, "--group", "g"},
		"enable <skill>":   {"global", "enable", "x", "--target", "antigravity"},
		"install --target": {"global", "install", src, "--target", "antigravity"},
	}
}

func TestGlobalConflict_DeployingAnExcludedCopyWithoutItsHash(t *testing.T) {
	for _, name := range []string{"enable --group", "group add", "install --group"} {
		for _, force := range []bool{false, true} {
			t.Run(name+map[bool]string{true: " --force"}[force], func(t *testing.T) {
				e := newConflictEnv(t, conflictState{main: true, excluded: true})
				before := e.watch(e.places...)
				args := deployCommands(e)[name]
				if force {
					args = append(args, "--force")
				}
				out := e.runCode(1, args...)
				before.unchanged(name)
				want := `   ! antigravity:x conflict at ` + antigravityX + `: ` + noHashAt + `
     i x is excluded on antigravity; to replace it, losing any local changes in it, run this; it changes only antigravity:
        apm-go global enable x --target antigravity --force
     i to keep it excluded, then run:
        apm-go global disable x --target antigravity
` + followSteps
				if got := e.plain(out); !strings.HasSuffix(got, want) || strings.Contains(got, "was skipped there") || strings.Contains(got, "uninstall") {
					t.Errorf("printed\n%s\nwant it to end with\n%s", got, want)
				}
				cmds := e.hints(out, enableXForce, disableX)
				e.mustRun(cmds[0]...)
				e.wantDeployed("the enable")
				e.mustRun(cmds[1]...)
				e.wantCleaned("the disable")
				if got := e.config().Targets[tcAntigravity].Exclude; !slices.Equal(got, []globalskill.SkillID{"x"}) {
					t.Errorf("exclude = %v, want x excluded again", got)
				}
			})
		}
	}
}

func TestGlobalConflict_DeployingWhereSomethingIsDisabled(t *testing.T) {
	for why, c := range map[string]struct {
		state conflictState
		set   string
	}{
		"target disabled":           {conflictState{main: true, target: true}, "targets.antigravity.enabled"},
		"skill disabled":            {conflictState{main: true, skill: true}, "skills.x.enabled"},
		"target disabled, excluded": {conflictState{main: true, target: true, excluded: true}, "targets.antigravity.enabled"},
	} {
		for _, name := range []string{"enable --group", "group add", "install --group", "enable <skill>", "install --target"} {
			t.Run(name+", "+why, func(t *testing.T) {
				e := newConflictEnv(t, c.state)
				before := e.watch(e.places...)
				out := e.runCode(1, append(deployCommands(e)[name], "--force")...)
				before.unchanged(name)
				excluded := c.state.excluded && name != "enable <skill>" && name != "install --target"
				lead, keep, hints := "", "", []string{enableXForce, uninstallX}
				if excluded {
					lead = "x is excluded on antigravity; "
					keep = "     i to keep it excluded, then run:\n        apm-go global disable x --target antigravity\n"
					hints = []string{enableXForce, disableX, uninstallX}
				}
				want := `     i ` + lead + `to replace it, losing any local changes in it, set ` + c.set + ` to true in <home>/.apm/global/config.yaml, then run this; it changes only antigravity:
        apm-go global enable x --target antigravity --force
` + keep + `     i or remove x from every target, losing any local changes in it:
        apm-go global uninstall x --force
` + followSteps
				if got := e.plain(out); !strings.HasSuffix(got, want) {
					t.Errorf("printed\n%s\nwant it to end with\n%s", got, want)
				}
				cmds := e.hints(out, hints...)
				e.enabled(true, true)
				e.mustRun(cmds[0]...)
				e.wantDeployed("the enable")
				if excluded {
					e.mustRun(cmds[1]...)
					e.wantCleaned("the disable")
				}
			})
		}
	}
}

func TestGlobalConflict_AUserDirectoryWhereTheSkillIsWanted(t *testing.T) {
	for name := range deployCommands(conflictEnv{groupEnv: &groupEnv{}}) {
		t.Run(name, func(t *testing.T) {
			e := newConflictEnv(t, conflictState{userDirInItsPlace: true})
			before := e.watch(e.places...).files()
			args := deployCommands(e)[name]
			out := e.runCode(1, args...)
			before.unchanged(name)
			want := `   ! antigravity:x conflict at ` + antigravityX + `: ` + antigravityX + ` is a real directory; recorded copy projection refuses to replace it: `
			if got := e.plain(out); !strings.Contains(got, want) || !strings.Contains(got, "   i to replace what is there for antigravity:x, losing any local changes in it, run:\n") || !strings.HasSuffix(got, followSteps) {
				t.Errorf("printed\n%s", got)
			}
			e.follow(out, strings.Join(args, " ")+" --force")
			e.wantDeployed("the same command with --force")
		})
	}
	for _, name := range []string{"disable --group", "group remove"} {
		t.Run(name+" keeps another group", func(t *testing.T) {
			e := newConflictEnv(t, conflictState{alsoInH: true, userDirInItsPlace: true})
			before := e.watch(e.places...).files()
			out := e.runCode(1, noForceCommands()[name]...)
			before.unchanged(name)
			got := e.plain(out)
			for _, want := range []string{
				"   i x keeps another source on antigravity (group:h), so it is not removed there\n",
				"     i to replace what is there, losing any local changes in it, run:\n        apm-go global enable x --target antigravity --force\n" + followSteps,
			} {
				if !strings.Contains(got, want) {
					t.Errorf("printed\n%s\nwant\n%s", got, want)
				}
			}
			e.follow(out, enableXForce)
			e.wantDeployed("the hinted enable")
		})
	}
}

func TestGlobalConflict_ADeployedCopyWithoutItsHashNamesItsPlaces(t *testing.T) {
	e := newConflictEnv(t, conflictState{main: true, pending: true, moved: true})
	out := e.runCode(1, "global", "enable", "--group", "g", "--target", "antigravity")
	if got, want := e.plain(out), "   ! antigravity:x conflict at "+antigravityX+" and "+movedX+": "; !strings.Contains(got, want) {
		t.Errorf("printed\n%s\nwant %q", got, want)
	}
	e.follow(out, "global enable --group g --target antigravity --force")
	e.wantDeployed("the same command with --force")
}

func TestGlobalConflict_AUserDirectoryThatIsNotWantedIsReleased(t *testing.T) {
	for name, args := range noForceCommands() {
		t.Run(name, func(t *testing.T) {
			e := newConflictEnv(t, conflictState{userDirInItsPlace: true})
			before := treeOf(t, e.places[0])
			out := e.mustRun(args...)
			if got := e.plain(out); !strings.Contains(got, "   ! antigravity:x left "+antigravityX+" to the user: ") {
				t.Errorf("printed\n%s", got)
			}
			e.hints(out)
			sameTree(t, name, treeOf(t, e.places[0]), before)
			if _, ok := e.record(tcAntigravity, "x"); ok {
				t.Error("the record of the released directory stays")
			}
			e.others.unchanged(name)
		})
	}
}

func TestGlobalConflict_AFailureGivesNoWayOutButDoctor(t *testing.T) {
	noSteps := " x 1 target(s) were not updated; run 'apm-go global doctor' for details\n"
	for name, args := range noForceCommands() {
		t.Run(name, func(t *testing.T) {
			e := newConflictEnv(t, conflictState{})
			e.stuck = true
			out := e.runCode(1, args...)
			if got := e.plain(out); !strings.HasSuffix(got, "   x antigravity:x failed at "+antigravityX+": injected: the old entry cannot be removed\n"+noSteps) {
				t.Errorf("printed\n%s", got)
			}
			e.hints(out)
		})
	}
	for name := range deployCommands(conflictEnv{groupEnv: &groupEnv{}}) {
		t.Run(name+" --force", func(t *testing.T) {
			e := newConflictEnv(t, conflictState{userDirInItsPlace: true})
			e.broken = true
			out := e.runCode(1, append(deployCommands(e)[name], "--force")...)
			if got := e.plain(out); !strings.HasSuffix(got, "   x antigravity:x failed at "+antigravityX+": injected: nothing can be written\n"+noSteps) {
				t.Errorf("printed\n%s", got)
			}
			e.hints(out)
		})
	}
}

func TestGlobalConflict_AConflictBesideAFailureNamesTheStepsAndDoctor(t *testing.T) {
	e := newGroupEnv(t, false)
	e.register("x", "y")
	e.mustRun("global", "group", "create", "g", "x", "y")
	e.mustRun("global", "enable", "--group", "g", "--target", "antigravity")
	e.dropHash(tcAntigravity, "x", true, false)
	e.stuck = true
	out := e.wantOut(1, `
 + Disabled group g for antigravity
   ! antigravity:x conflict at <home>/.gemini/config/skills/x: `+noHashAt+`
     i to remove it, losing any local changes in it, run both; they change only antigravity:
        apm-go global enable x --target antigravity --force
        apm-go global disable x --target antigravity
   x antigravity:y failed at <home>/.gemini/config/skills/y: injected: the old entry cannot be removed
 x 2 target(s) were not updated; follow the steps above, or run 'apm-go global doctor' for details
`, "global", "disable", "--group", "g", "--target", "antigravity")
	e.hints(out, enableXForce, disableX)
}

func TestGlobalConflict_ForceChangesOnlyWhatIsNamedAndWanted(t *testing.T) {
	for _, name := range []string{"enable --group", "group add"} {
		t.Run(name, func(t *testing.T) {
			e := newGroupEnv(t, false)
			e.register("wanted", "excluded", "nohash", "unnamed")
			e.mustRun("global", "group", "create", "g", "wanted", "excluded", "nohash")
			e.mustRun("global", "enable", "--group", "g", "--target", "codex")
			e.mustRun("global", "enable", "nohash", "--target", "antigravity")
			e.mustRun("global", "enable", "unnamed", "--target", "antigravity")
			e.dropHash(tcAntigravity, "nohash", true, false)
			e.editTarget(tcAntigravity, func(c *globalskill.TargetConfig) {
				c.Skills = []globalskill.SkillID{"unnamed"}
				c.Exclude = []globalskill.SkillID{"excluded", "nohash"}
			})
			args := []string{"global", "enable", "--group", "g", "--target", "antigravity"}
			if name == "group add" {
				e.editTarget(tcAntigravity, func(c *globalskill.TargetConfig) { c.Groups = []globalskill.GroupID{"g"} })
				args = []string{"global", "group", "add", "g", "wanted", "excluded", "nohash"}
			}
			var kept []string
			for _, skill := range []string{"excluded", "unnamed"} {
				kept = append(kept, e.userDir(tcAntigravity, skill))
			}
			kept = append(kept, e.skillPath(tcAntigravity, "nohash"))
			if name == "enable --group" {
				kept = append(kept, e.skillPath(tcCodex, "wanted"))
			}
			wanted := e.userDir(tcAntigravity, "wanted")
			all := e.watch(append(slices.Clone(kept), wanted)...).files()
			out := e.runCode(1, args...)
			all.unchanged(name)
			config, _ := e.ledgerBytes()
			if !slices.Contains(e.config().Targets[tcAntigravity].Groups, "g") {
				t.Fatal("the conflict kept the group out of config.yaml")
			}
			again := strings.Join(args, " ") + " --force"
			cmds := hintedCommands(t, out)
			at := slices.IndexFunc(cmds, func(c []string) bool { return strings.Join(c, " ") == again })
			if at < 0 {
				t.Fatalf("no hint %q in\n%s", again, out)
			}
			if got := e.plain(out); !strings.Contains(got, "i to replace what is there for antigravity:wanted, losing any local changes in it, run:\n") {
				t.Errorf("printed\n%s\nwant --force for antigravity:wanted alone", got)
			}
			rest := e.watch(kept...).files()
			out = e.runCode(1, cmds[at]...)
			rest.unchanged("--force")
			if strings.Contains(out, again) {
				t.Errorf("the run with --force hints at --force again:\n%s", out)
			}
			if got := treeOf(t, wanted); len(got) != 2 {
				t.Errorf("wanted holds %v, want a fresh copy", got)
			}
			e.assertSkill(tcAntigravity, "wanted", skillDoc("wanted", "wanted one"))
			e.assertSkill(tcCodex, "wanted", skillDoc("wanted", "wanted one"))
			if got, _ := e.ledgerBytes(); got != config {
				t.Errorf("--force changed config.yaml:\n%s\nwas\n%s", got, config)
			}
			e.mustRun("global", "enable", "nohash", "--target", "antigravity", "--force")
			e.mustRun("global", "disable", "nohash", "--target", "antigravity")
			e.mustRun(cmds[at]...)
		})
	}
}

func TestGlobalConflict_TheRetryKeepsTheArguments(t *testing.T) {
	e := newGroupEnv(t, false)
	base := filepath.Join(e.src, "it's a skill")
	writeSkillPackage(t, base, map[string]string{"SKILL.md": skillDoc("x", "x one")})
	e.mustRun("global", "group", "create", "g")
	e.mustRun("global", "enable", "--group", "g", "--target", "antigravity")
	e.userDir(tcAntigravity, "x")
	t.Chdir(e.src)
	out := e.runCode(1, "global", "install", "./it's a skill", "--group=g", "--name", "x", "--tag", "a b,c")
	if want := `      apm-go global install "./it's a skill" --group=g --name x --tag 'a b,c' --force` + "\n"; !strings.Contains(out, want) {
		t.Errorf("printed\n%s\nwant %s", out, want)
	}
	e.follow(out, "global install ./it's a skill --group=g --name x --tag a b,c --force")
	e.assertSkill(tcAntigravity, "x", skillDoc("x", "x one"))

	e.userDir(tcCodex, "x2")
	out = e.runCode(1, "global", "install", "--name", "x2", "--target", "codex", "--", base)
	e.follow(out, "global install --name x2 --target codex --force -- "+base)
	e.assertSkill(tcCodex, "x2", skillDoc("x", "x one"))
}

func TestGlobalConflict_TheBridgeRetryIsABridgeCommand(t *testing.T) {
	e := newGroupEnv(t, false)
	src := e.source("x")
	e.userDir(tcCodex, "x")
	out := e.runCode(1, "install", src, "-t", "codex", "--global")
	e.follow(out, "install -g "+src+" --target codex --force")
	e.assertSkill(tcCodex, "x", skillDoc("x", "x one"))
}

func TestGlobalConflict_PasteableInEveryShell(t *testing.T) {
	for in, want := range map[string]string{
		"claude,codex":        "claude,codex",
		"owner/repo/sub#main": "owner/repo/sub#main",
		"--target=claude":     "--target=claude",
		`C:\a b`:              `'C:\a b'`,
		`.\demo`:              `'.\demo'`,
		"it's here":           `"it's here"`,
		`/home/u/it's $x`:     `/home/u/it"'"'s $x'`,
		"D:/\u2019x`":         "D:/\"\u2019\"'x`'",
		"^1.0.0":              "'^1.0.0'",
		">=1 <2":              "'>=1 <2'",
		"~/x":                 "'~/x'",
		"$x":                  "'$x'",
	} {
		if got := pasteable([]string{in}); got != "apm-go "+want {
			t.Errorf("pasteable(%q) = %s, want apm-go %s", in, got, want)
		}
	}
	for _, in := range []string{"", "a\nb", `say "hi"`, `C:\a b\`, "'$x"} {
		if got := pasteable([]string{in}); got != "" {
			t.Errorf("pasteable(%q) = %s, want none: no one spelling works in every shell", in, got)
		}
	}
}
