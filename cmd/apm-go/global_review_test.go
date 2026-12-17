package main

import (
	"os"
	"path/filepath"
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
		"-x:y":       "-x:y",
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
