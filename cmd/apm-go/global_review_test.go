package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/globalskill"
)

func TestGlobalFlags_AOneValueFlagGivenTwiceOrAnEmptyTargetIsAUsageError(t *testing.T) {
	e := newGroupEnv(t, false)
	e.register("x")
	e.mustRun("global", "group", "create", "g", "x")
	e.mustRun("global", "group", "create", "h")
	y := e.source("y")
	cfg, st := e.ledgerBytes()
	for _, args := range [][]string{
		{"global", "enable", "--group", "g", "--group", "h", "-t", "claude"},
		{"global", "enable", "--group=g", "--group=h", "-t", "claude"},
		{"global", "disable", "--group", "g", "--group", "h", "-t", "claude"},
		{"global", "install", y, "--group", "g", "--group", "h"},
		{"global", "enable", "x", "-t", "claude", "-t", "codex"},
		{"global", "disable", "x", "-t", "claude", "--target", "codex"},
		{"global", "install", y, "-t", "claude", "-t", "codex"},
		{"global", "install", y, "--name", "a", "--name", "b", "-t", "claude"},
		{"global", "install", y, "--tag", "a", "--tag", "b", "-t", "claude"},
		{"global", "enable", "--group", "g", "--target="},
		{"global", "enable", "--group", "g", "--target=  "},
		{"global", "disable", "--group", "g", "--target="},
		{"global", "enable", "x", "--target= "},
		{"global", "disable", "x", "--target="},
	} {
		e.runCode(2, args...)
		e.assertLedgerUnchanged(strings.Join(args, " "), cfg, st)
	}
	e.assertNoSkill(tcClaude, "y")
}

func TestGlobalConflict_ASkillNamedWithADashGetsCommandsThatRun(t *testing.T) {
	e := newGroupEnv(t, false)
	e.mustRun("global", "install", e.source("x"), "--name=-x", "--target", "antigravity")
	e.dropHash(tcAntigravity, "-x", true, false)
	out := e.runCode(1, "global", "disable", "--target", "antigravity", "--", "-x")
	e.follow(out, "global enable --target antigravity --force -- -x", "global disable --target antigravity -- -x")
	e.assertNoSkill(tcAntigravity, "-x")

	e.mustRun("global", "enable", "--target", "antigravity", "--", "-x")
	e.dropHash(tcAntigravity, "-x", true, false)
	e.editTarget(tcAntigravity, func(c *globalskill.TargetConfig) { c.Enabled = false })
	out = e.runCode(1, "global", "enable", "--target", "antigravity", "--", "-x")
	cmds := e.hints(out, "global enable --target antigravity --force -- -x", "global uninstall --force -- -x")
	e.mustRun(cmds[1]...)
	e.assertNoSkill(tcAntigravity, "-x")
}

func TestGlobalConflict_TheEqualsFormKeepsTheTargets(t *testing.T) {
	e := newGroupEnv(t, false)
	src := e.source("x")
	w := e.watch(e.userDir(tcCodex, "x"))
	e.userDir(tcAntigravity, "x")
	out := e.runCode(1, "global", "install", src, "--target=antigravity")
	e.follow(out, "global install "+src+" --target=antigravity --force")
	w.unchanged("the hinted --force")
	e.assertSkill(tcAntigravity, "x", skillDoc("x", "x one"))
}

func TestPasteable_RefusesWhatPowerShellReadsAsSyntax(t *testing.T) {
	if got := pasteable([]string{"global", "install", "./x", "--tag", "--%"}); got != "" {
		t.Errorf("pasteable(..., \"--%%\") = %s, want none: PowerShell stops parsing there, quoted or not", got)
	}
	for in, want := range map[string]string{
		"-x.y":       "'-x.y'",
		"-a,b":       "'-a,b'",
		"-x=a.b":     "'-x=a.b'",
		"-x/y.z":     "'-x/y.z'",
		"-x:y":       "'-x:y'",
		"-a:":        "'-a:'",
		"--x.y":      "--x.y",
		"--tag=a,b":  "--tag=a,b",
		"--target=x": "--target=x",
	} {
		if got := pasteable([]string{in}); got != "apm-go "+want {
			t.Errorf("pasteable(%q) = %s, want apm-go %s", in, got, want)
		}
	}
}

func TestGlobalConflict_TheHintNamesTheMovedPlaceItWouldReplace(t *testing.T) {
	for _, verb := range []string{"disable", "enable"} {
		t.Run(verb, func(t *testing.T) {
			e := newGroupEnv(t, false)
			e.mustRun("global", "install", e.source("x"), "--target", "antigravity")
			e.dropHash(tcAntigravity, "x", true, false)
			other := filepath.Join(e.home, "other")
			e.editTarget(tcAntigravity, func(c *globalskill.TargetConfig) { c.OverrideSkillsDir = other })
			writeTestFile(t, filepath.Join(other, "x", "mine"), "mine\n")
			out := e.runCode(1, "global", verb, "x", "--target", "antigravity")
			if !strings.Contains(out, filepath.Join(other, "x")) {
				t.Fatalf("the hint names a --force that replaces %s, but does not name it:\n%s", filepath.Join(other, "x"), out)
			}
			if _, err := os.Stat(filepath.Join(other, "x", "mine")); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func (e *groupEnv) pasteHints(out string, want ...string) {
	e.t.Helper()
	var got []string
	for line := range strings.Lines(out) {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "apm-go ") {
			got = append(got, line)
		}
	}
	if !slices.Equal(got, want) {
		e.t.Fatalf("the output hints at %q, want %q:\n%s", got, want, out)
	}
	for _, line := range got {
		e.mustRun(shellWords(e.t, strings.TrimPrefix(line, "apm-go "))...)
	}
}

func TestGlobalConflict_ASkillNamedWithADashAndADotGetsCommandsPowerShellPassesWhole(t *testing.T) {
	e := newGroupEnv(t, false)
	e.mustRun("global", "install", e.source("-x.y"), "--target", "antigravity")
	e.dropHash(tcAntigravity, "-x.y", true, false)
	out := e.runCode(1, "global", "disable", "--target", "antigravity", "--", "-x.y")
	e.pasteHints(out, "apm-go global enable --target antigravity --force -- '-x.y'", "apm-go global disable --target antigravity -- '-x.y'")
	e.assertNoSkill(tcAntigravity, "-x.y")

	e.mustRun("global", "enable", "--target", "antigravity", "--", "-x.y")
	e.dropHash(tcAntigravity, "-x.y", true, false)
	e.editTarget(tcAntigravity, func(c *globalskill.TargetConfig) { c.Enabled = false })
	out = e.runCode(1, "global", "enable", "--target", "antigravity", "--", "-x.y")
	cmds := e.hints(out, "global enable --target antigravity --force -- -x.y", "global uninstall --force -- -x.y")
	if !strings.Contains(out, "    apm-go global uninstall --force -- '-x.y'\n") || !strings.Contains(out, "    apm-go global enable --target antigravity --force -- '-x.y'\n") {
		t.Fatalf("the hints do not quote -x.y, which PowerShell splits into -x and .y:\n%s", out)
	}
	e.mustRun(cmds[1]...)
	e.assertNoSkill(tcAntigravity, "-x.y")
	if _, ok := e.config().Skills["-x.y"]; ok {
		t.Error("the hinted uninstall left -x.y in config.yaml")
	}
}

func TestGlobalGroup_TheExclusionHintQuotesADashSkill(t *testing.T) {
	e := newGroupEnv(t, false)
	e.mustRun("global", "install", e.source("-x.y"), "--target", "claude")
	e.mustRun("global", "group", "create", "--", "g", "-x.y")
	e.mustRun("global", "enable", "--group", "g", "--target", "codex")
	e.mustRun("global", "disable", "--target", "codex", "--", "-x.y")
	e.mustRun("global", "disable", "--group", "g", "--target", "codex")
	out := e.mustRun("global", "enable", "--group", "g", "--target", "codex")
	e.pasteHints(out, "apm-go global enable --target codex -- '-x.y'")
	e.assertSkill(tcCodex, "-x.y", skillDoc("-x.y", "-x.y one"))
}

func TestPasteable_SkillHintsQuoteWhatPowerShellSplits(t *testing.T) {
	for in, want := range map[string]string{
		"-x.y": "apm-go global enable --target codex --force -- '-x.y'",
		"-x,y": "apm-go global enable --target codex --force -- '-x,y'",
		"-x":   "apm-go global enable --target codex --force -- -x",
		"-x_y": "apm-go global enable --target codex --force -- -x_y",
		"--x":  "apm-go global enable --target codex --force -- --x",
		"x.y":  "apm-go global enable x.y --target codex --force",
	} {
		if got := enableForce(globalskill.ProjectionKey{Target: tcCodex, Skill: globalskill.SkillID(in)}); got != want {
			t.Errorf("enableForce(%q) = %s, want %s", in, got, want)
		}
	}
	chars := "aZ09._-"
	for _, a := range chars {
		for _, b := range chars {
			for _, c := range chars {
				name := string([]rune{a, b, c})
				if _, err := globalskill.ParseSkillID(name); err != nil {
					continue
				}
				if _, ok := quoteArg(name); !ok {
					t.Errorf("quoteArg(%q) has no pasteable form, but %q is a valid skill id", name, name)
				}
			}
		}
	}
}
