package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/globalskill"
)

func handoverCommand(t *testing.T, out string) []string {
	t.Helper()
	for line := range strings.Lines(out) {
		_, rest, ok := strings.Cut(line, "in place of the target's own entry; '")
		if !ok {
			continue
		}
		cmd, _, ok := strings.Cut(rest, "' removes it there too")
		if !ok {
			t.Fatalf("the handover line has no end: %q", line)
		}
		return shellWords(t, strings.TrimPrefix(cmd, "apm-go "))
	}
	t.Fatalf("no handover line in\n%s", out)
	return nil
}

func TestGlobalGroup_ADashGroupGetsCommandsPowerShellPassesWhole(t *testing.T) {
	e := newGroupEnv(t, false)
	e.register("x")
	e.mustRun("global", "enable", "x", "--target", "claude")
	e.mustRun("global", "group", "create", "--", "-g.x", "x")

	out := e.wantOut(0, `
 + Enabled group -g.x for claude
   i group -g.x now gives x to claude in place of the target's own entry; 'apm-go global disable --group '-g.x' --target claude' removes it there too, unless another group gives it
   i claude:x unchanged (<home>/.claude/skills/x)
`, "global", "enable", "--group", "-g.x", "--target", "claude")
	cmd := handoverCommand(t, out)
	if want := []string{"global", "disable", "--group", "-g.x", "--target", "claude"}; !slices.Equal(cmd, want) {
		t.Fatalf("the handover names %q, want %q", cmd, want)
	}
	e.mustRun(cmd...)
	e.assertNoSkill(tcClaude, "x")
	if got := e.config().Targets[tcClaude].Groups; len(got) != 0 {
		t.Errorf("claude groups = %v after the hinted disable, want none", got)
	}

	e.mustRun("global", "enable", "--group", "-g.x", "--target", "claude,codex")
	out = e.wantOut(1, `
 x group -g.x is enabled on claude, codex, so it was not deleted; disable it there first:
    apm-go global disable --group '-g.x' --target claude,codex
`, "global", "group", "delete", "--", "-g.x")
	e.pasteHints(out, "apm-go global disable --group '-g.x' --target claude,codex")
	e.mustRun("global", "group", "delete", "--", "-g.x")
	if _, ok := e.config().Groups[globalskill.GroupID("-g.x")]; ok {
		t.Error("group -g.x is still in config.yaml after the hinted disable and the delete")
	}
}

func TestGlobalConflict_TheRetryQuotesADashValueWithAColon(t *testing.T) {
	e := newGroupEnv(t, false)
	e.source("x")
	t.Chdir(e.src)
	e.userDir(tcCodex, "x")
	out := e.runCode(1, "global", "install", "./x", "--target", "codex", "--tag", "-a:b")
	e.pasteHints(out, "apm-go global install ./x --target codex --tag '-a:b' --force")
	e.assertSkill(tcCodex, "x", skillDoc("x", "x one"))
	if got := e.config().Skills["x"].Tags; !slices.Equal(got, []string{"-a:b"}) {
		t.Errorf("tags = %q, want [-a:b]", got)
	}
}

func TestGlobalQuoting_ADashValueWithAQuoteADollarAndAColonKeepsItsCommands(t *testing.T) {
	for _, tc := range []struct {
		args    []string
		code    int
		hint    string
		errLine string
	}{
		{[]string{"install", "-g", "--", `-a'$:b`}, 1, `apm-go global install -- -a"'"'$:b'`, ""},
		{[]string{"install", "-g", "--group", "g", "--", `-a'$:b`}, 2, `apm-go global install --group g -- -a"'"'$:b'`, "Error: --group cannot be used with --global; use 'apm-go global install --group g -- -a\"'\"'$:b'' instead\n"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			t.Chdir(t.TempDir())
			e := newGlobalEnv(t)
			e.mustRun("global", "group", "create", "g")
			out, errOut, code := e.run(tc.args...)
			if code != tc.code {
				t.Fatalf("exit %d, want %d\nstdout:\n%s\nstderr:\n%s", code, tc.code, out, errOut)
			}
			if tc.errLine == "" {
				want := " ! --global/-g is deprecated; use '" + tc.hint + "' instead. It will be removed in a future release.\n"
				if !strings.HasPrefix(out, want) {
					t.Errorf("stdout =\n%s\nwant it to start with\n%s", out, want)
				}
			} else if !strings.HasSuffix(errOut, tc.errLine) {
				t.Errorf("stderr =\n%s\nwant it to end with\n%s", errOut, tc.errLine)
			}
			out, errOut, code = e.run(splitHint(t, tc.hint)...)
			if code != 1 || !strings.Contains(out+errOut, `dependency "-a'$:b" does not match`) {
				t.Errorf("the hint %q exits %d, want 1 naming the source -a'$:b whole\nstdout:\n%s\nstderr:\n%s", tc.hint, code, out, errOut)
			}
		})
	}
}

func TestGlobalConflict_TheRetryQuotesADashValueWithAQuoteADollarAndAColon(t *testing.T) {
	e := newGroupEnv(t, false)
	e.source("x")
	t.Chdir(e.src)
	e.userDir(tcCodex, "x")
	out := e.runCode(1, "global", "install", "./x", "--target", "codex", "--tag", `-a'$:b`)
	e.pasteHints(out, `apm-go global install ./x --target codex --tag -a"'"'$:b' --force`)
	e.assertSkill(tcCodex, "x", skillDoc("x", "x one"))
	if got := e.config().Skills["x"].Tags; !slices.Equal(got, []string{`-a'$:b`}) {
		t.Errorf("tags = %q, want [-a'$:b]", got)
	}
}
