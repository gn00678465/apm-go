package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/globalskill"
	"github.com/apm-go/apm/internal/globalskill/projector"
)

const (
	deprecationPrefix = " ! --global/-g is deprecated; use '"
	deprecationSuffix = "' instead. It will be removed in a future release."
)

func deprecationLine(hint string) string {
	return deprecationPrefix + hint + deprecationSuffix + "\n"
}

func contentTree(t *testing.T, home string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(home, p)
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			tree[rel] = "link " + target
		case d.IsDir():
			tree[rel] = "dir"
		default:
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			tree[rel] = string(b)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func splitHint(t *testing.T, hint string) []string {
	t.Helper()
	var out []string
	var cur strings.Builder
	inWord := false
	for i := 0; i < len(hint); i++ {
		switch c := hint[i]; c {
		case ' ':
			if inWord {
				out = append(out, cur.String())
				cur.Reset()
				inWord = false
			}
		case '\'', '"':
			end := strings.IndexByte(hint[i+1:], c)
			if end < 0 {
				t.Fatalf("unbalanced %c in %q", c, hint)
			}
			cur.WriteString(hint[i+1 : i+1+end])
			i += end + 1
			inWord = true
		default:
			cur.WriteByte(c)
			inWord = true
		}
	}
	if inWord {
		out = append(out, cur.String())
	}
	if len(out) == 0 || out[0] != "apm-go" {
		t.Fatalf("hint %q does not start with apm-go", hint)
	}
	return out[1:]
}

func hintOf(t *testing.T, out string) string {
	t.Helper()
	first, _, _ := strings.Cut(out, "\n")
	hint, ok := strings.CutPrefix(first, deprecationPrefix)
	if !ok {
		t.Fatalf("first line %q is not the deprecation notice\noutput:\n%s", first, out)
	}
	hint, ok = strings.CutSuffix(hint, deprecationSuffix)
	if !ok {
		t.Fatalf("first line %q is not the deprecation notice", first)
	}
	return hint
}

func (e *globalEnv) normalized(s string) string {
	s = strings.ReplaceAll(s, strings.ReplaceAll(e.home, `\`, `\\`), "<HOME>")
	return strings.ReplaceAll(s, e.home, "<HOME>")
}

type bridgeCase struct {
	name  string
	setup func(e *globalEnv, base string)
	args  []string
	code  int
	hint  string
}

func runBridgeCase(t *testing.T, tc bridgeCase) {
	t.Helper()
	base := t.TempDir()
	writeSkillPackage(t, filepath.Join(base, "my pkgs", "demo"), map[string]string{"SKILL.md": skillDoc("demo", "v1")})
	writeSkillPackage(t, filepath.Join(base, "other"), map[string]string{"SKILL.md": skillDoc("other", "v1")})
	t.Chdir(base)

	bridge := newGlobalEnv(t)
	tc.setup(bridge, base)
	out, errOut, code := bridge.run(tc.args...)
	if code != tc.code || errOut != "" {
		t.Fatalf("%v: exit %d, want %d\nstdout:\n%s\nstderr:\n%s", tc.args, code, tc.code, out, errOut)
	}
	hint := hintOf(t, out)
	if hint != tc.hint {
		t.Fatalf("hint = %q, want %q", hint, tc.hint)
	}

	direct := newGlobalEnv(t)
	tc.setup(direct, base)
	dout, derr, dcode := direct.run(splitHint(t, hint)...)
	if dcode == 2 {
		t.Fatalf("the hint %q is a usage error\nstdout:\n%s\nstderr:\n%s", hint, dout, derr)
	}
	if dcode != code {
		t.Errorf("the hint exits %d, the bridge %d", dcode, code)
	}
	if got, want := bridge.normalized(out), deprecationLine(hint)+direct.normalized(dout+derr); got != want {
		t.Errorf("output differs from the hint's\nbridge:\n%s\nhint:\n%s", got, want)
	}
	if got, want := bridge.normalizedTree(), direct.normalizedTree(); !mapsEqual(got, want) {
		t.Errorf("home differs from the hint's\nbridge: %v\nhint:   %v", got, want)
	}
}

func (e *globalEnv) normalizedTree() map[string]string {
	out := map[string]string{}
	for k, v := range contentTree(e.t, e.home) {
		out[k] = timestamps.ReplaceAllString(e.normalized(v), "$1<T>")
	}
	return out
}

var timestamps = regexp.MustCompile(`("[a-z_]+_at": ?|[a-z_]+_at: )"?[0-9][0-9TZ:.+-]*"?`)

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

func installed(names ...string) func(e *globalEnv, base string) {
	return func(e *globalEnv, base string) {
		for _, n := range names {
			id, dir, _ := strings.Cut(n, "=")
			src := filepath.Join(base, filepath.FromSlash(dir))
			writeSkillPackage(e.t, src, map[string]string{"SKILL.md": skillDoc(filepath.Base(src), "v1")})
			e.mustRun("global", "install", src, "--name="+id)
		}
	}
}

func changed(setup func(e *globalEnv, base string)) func(e *globalEnv, base string) {
	return func(e *globalEnv, base string) {
		setup(e, base)
		writeTestFile(e.t, filepath.Join(base, "my pkgs", "demo", "SKILL.md"), skillDoc("demo", "v2"))
	}
}

func TestGlobalDeprecation_InstallNotice(t *testing.T) {
	none := func(*globalEnv, string) {}
	for _, tc := range []bridgeCase{
		{"path with a space", none, []string{"install", "-g", "./my pkgs/demo"}, 0, "apm-go global install './my pkgs/demo'"},
		{"--global", none, []string{"install", "--global", "./other"}, 0, "apm-go global install ./other"},
		{"no skill there", none, []string{"install", "-g", "./missing dir"}, 1, "apm-go global install './missing dir'"},
		{"marketplace reference", none, []string{"install", "-g", "plugin@market"}, 1, "apm-go global install plugin@market"},
		{"leading dash", none, []string{"install", "-g", "--", "-x"}, 1, "apm-go global install -- -x"},
		{"leading dash and a colon", none, []string{"install", "-g", "--", "-a:b"}, 1, "apm-go global install -- '-a:b'"},
		{"a quote cannot be pasted", none, []string{"install", "-g", `a"b`}, 1, "apm-go global install <pkg>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.hint == "apm-go global install <pkg>" {
				assertGenericNotice(t, tc)
				return
			}
			runBridgeCase(t, tc)
		})
	}
}

func assertGenericNotice(t *testing.T, tc bridgeCase) {
	t.Helper()
	base := t.TempDir()
	t.Chdir(base)
	e := newGlobalEnv(t)
	tc.setup(e, base)
	cfg, st := e.ledgerBytes()
	out, errOut, code := e.run(tc.args...)
	if code != tc.code || errOut != "" {
		t.Fatalf("%v: exit %d, want %d\nstdout:\n%s\nstderr:\n%s", tc.args, code, tc.code, out, errOut)
	}
	if hint := hintOf(t, out); hint != tc.hint {
		t.Errorf("hint = %q, want the generic %q", hint, tc.hint)
	}
	e.assertLedgerUnchanged(tc.name, cfg, st)
}

func TestGlobalDeprecation_UpdateNotice(t *testing.T) {
	two := installed("demo=my pkgs/demo", "other=other")
	dash := installed("-dash=my pkgs/demo")
	for _, tc := range []bridgeCase{
		{"no argument", changed(two), []string{"update", "-g"}, 0, "apm-go global upgrade --all"},
		{"no skill installed", func(*globalEnv, string) {}, []string{"update", "--global"}, 0, "apm-go global upgrade --all"},
		{"an id", changed(two), []string{"update", "-g", "demo"}, 0, "apm-go global upgrade demo"},
		{"a source", changed(two), []string{"update", "-g", "./my pkgs/demo"}, 0, "apm-go global upgrade demo"},
		{"an id with a leading dash", changed(dash), []string{"update", "-g", "--", "-dash"}, 0, "apm-go global upgrade -- -dash"},
		{"the source is gone", func(e *globalEnv, base string) {
			two(e, base)
			if err := os.RemoveAll(filepath.Join(base, "my pkgs")); err != nil {
				e.t.Fatal(err)
			}
		}, []string{"update", "-g", "demo"}, 1, "apm-go global upgrade demo"},
	} {
		t.Run(tc.name, func(t *testing.T) { runBridgeCase(t, tc) })
	}
}

func TestGlobalDeprecation_UninstallNotice(t *testing.T) {
	two := installed("demo=my pkgs/demo", "other=other")
	for _, tc := range []bridgeCase{
		{"an id", two, []string{"uninstall", "-g", "demo"}, 0, "apm-go global uninstall demo"},
		{"a source", two, []string{"uninstall", "--global", "./my pkgs/demo"}, 0, "apm-go global uninstall demo"},
		{"an id with a leading dash", installed("-dash=my pkgs/demo"), []string{"uninstall", "-g", "--", "-dash"}, 0, "apm-go global uninstall -- -dash"},
	} {
		t.Run(tc.name, func(t *testing.T) { runBridgeCase(t, tc) })
	}
}

func TestGlobalDeprecation_UnresolvedArgsGetTheGenericNotice(t *testing.T) {
	for _, tc := range []struct {
		args []string
		hint string
		want string
	}{
		{[]string{"update", "-g", "nothing-like-this"}, "apm-go global upgrade <skill...>", " x nothing-like-this is not an installed global skill; run 'apm-go global list' to see them\n"},
		{[]string{"update", "-g", "./demo"}, "apm-go global upgrade <skill...>", " x ./demo matches 2 global skills: demo, demo-copy; name one of them by its skill id\n"},
		{[]string{"uninstall", "-g", "nothing-like-this"}, "apm-go global uninstall <skill>", " x nothing-like-this is not an installed global skill; run 'apm-go global list' to see them\n"},
		{[]string{"uninstall", "-g", "./demo"}, "apm-go global uninstall <skill>", " x ./demo matches 2 global skills: demo, demo-copy; name one of them by its skill id\n"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			e := newGlobalEnv(t)
			base := t.TempDir()
			writeSkillPackage(t, filepath.Join(base, "demo"), map[string]string{"SKILL.md": skillDoc("demo", "v1")})
			t.Chdir(base)
			e.mustRun("global", "install", "./demo", "--target", "claude")
			e.mustRun("global", "install", "./demo", "--name", "demo-copy", "--target", "claude")
			before := homeTree(e)
			out, errOut, code := e.run(tc.args...)
			if code != 1 || errOut != "" {
				t.Fatalf("exit %d, want 1\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
			}
			if want := deprecationLine(tc.hint) + tc.want; out != want {
				t.Errorf("output =\n%s\nwant\n%s", out, want)
			}
			sameTree(t, strings.Join(tc.args, " "), homeTree(e), before)
		})
	}
}

func TestGlobalDeprecation_UsageErrorsPrintNoNotice(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"install", "-g"}, "Error: install --global takes exactly one package, got 0\n"},
		{[]string{"install", "-g", "./demo", "./demo"}, "Error: install --global takes exactly one package, got 2\n"},
		{[]string{"install", "-g", "./demo", "--dev"}, "Error: --dev cannot be used with --global\n"},
		{[]string{"install", "-g", "./demo", "--target", "bogus"}, "Error: --target: unknown target \"bogus\": want one of claude, codex, antigravity\n"},
		{[]string{"install", "-g", "  "}, "Error: name a source\n"},
		{[]string{"install", "-g", "--mcp", "srv"}, "Error: --mcp cannot be used with --global: global installs take skills only in Phase 1; agents, rules, prompts, hooks and MCP servers are planned for Phase 2; nothing was changed\n"},
		{[]string{"update", "-g", "demo", "demo"}, "Error: update --global takes at most one skill or source, got 2\n"},
		{[]string{"update", "-g", "--dry-run"}, "Error: --dry-run cannot be used with --global; to check for updates without installing them, run 'apm-go global upgrade --check --all'\n"},
		{[]string{"update", "--global", "--xyz"}, "Error: unknown flag: --xyz\n"},
		{[]string{"update", "--xyz", "-g", "demo"}, "Error: unknown flag: --xyz\n"},
		{[]string{"update", "--group", "-g", "demo"}, "Error: unknown flag: --group\n"},
		{[]string{"update", "--group", "g", "-g", "demo"}, "Error: unknown flag: --group\n"},
		{[]string{"update", "-g", "demo", "--group", "g"}, "Error: unknown flag: --group\n"},
		{[]string{"update", "-g", "demo", "--group"}, "Error: unknown flag: --group\n"},
		{[]string{"update", "--group", "g", "-g", "--dry-run", "demo"}, "Error: --dry-run cannot be used with --global; to check for updates without installing them, run 'apm-go global upgrade --check <id>' with an id 'apm-go global list' prints, or 'apm-go global upgrade --check --all'\n"},
		{[]string{"uninstall", "--xyz", "-g", "demo"}, "Error: unknown flag: --xyz\n"},
		{[]string{"uninstall", "-g", "demo", "--xyz"}, "Error: unknown flag: --xyz\n"},
		{[]string{"uninstall", "--group", "-g", "demo"}, "Error: unknown flag: --group\n"},
		{[]string{"uninstall", "--group", "g", "-g", "demo"}, "Error: unknown flag: --group\n"},
		{[]string{"uninstall", "-g", "demo", "--group", "g"}, "Error: unknown flag: --group\n"},
		{[]string{"install", "--xyz", "-g", "./demo"}, "Error: unknown flag: --xyz\n"},
		{[]string{"install", "-g", "./demo", "--xyz"}, "Error: unknown flag: --xyz\n"},
		{[]string{"install", "--group", "-g", "./demo"}, "Error: --group cannot be used with --global; use 'apm-go global install <pkg> --group <g>' instead\n"},
		{[]string{"install", "--group", "g", "-g", "./demo"}, "Error: --group cannot be used with --global; use 'apm-go global install ./demo --group g' instead\n"},
		{[]string{"install", "-g", "./demo", "--group", "g"}, "Error: --group cannot be used with --global; use 'apm-go global install ./demo --group g' instead\n"},
		{[]string{"uninstall", "-g"}, "Error: uninstall --global takes exactly one skill or source, got 0\n"},
		{[]string{"uninstall", "-g", "demo", "--dry-run"}, "Error: --dry-run cannot be used with --global\n"},
		{[]string{"uninstall", "-g", "demo", "demo"}, "Error: uninstall --global takes exactly one skill or source, got 2\n"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			e := newGlobalEnv(t)
			base := t.TempDir()
			writeSkillPackage(t, filepath.Join(base, "demo"), map[string]string{"SKILL.md": skillDoc("demo", "v1")})
			t.Chdir(base)
			e.mustRun("global", "install", "./demo")
			before := homeTree(e)
			out, errOut, code := e.run(tc.args...)
			if code != 2 {
				t.Fatalf("exit %d, want 2\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
			}
			if strings.Contains(out+errOut, "--global/-g is deprecated") {
				t.Errorf("a usage error printed the notice\nstdout:\n%s\nstderr:\n%s", out, errOut)
			}
			if !strings.HasSuffix(errOut, tc.want) {
				t.Errorf("stderr =\n%s\nwant it to end with\n%s", errOut, tc.want)
			}
			sameTree(t, strings.Join(tc.args, " "), homeTree(e), before)
		})
	}
}

func TestGlobalDeprecation_InstallGroupNamesTheGlobalCommand(t *testing.T) {
	for _, tc := range []struct {
		args []string
		hint string
	}{
		{[]string{"install", "-g", "./my pkgs/demo", "--group", "g"}, "apm-go global install './my pkgs/demo' --group g"},
		{[]string{"install", "--group=g", "--global", "./my pkgs/demo"}, "apm-go global install './my pkgs/demo' --group g"},
		{[]string{"install", "-g", "--group", "g", "--", "-x"}, "apm-go global install --group g -- -x"},
		{[]string{"install", "-g", "--group", "g", "--", "-a:b"}, "apm-go global install --group g -- '-a:b'"},
		{[]string{"install", "-g", "./a", "./b", "--group", "g"}, "apm-go global install <pkg> --group <g>"},
		{[]string{"install", "-g", "./my pkgs/demo", "--group"}, "apm-go global install <pkg> --group <g>"},
		{[]string{"install", "-g", `a"b`, "--group", "g"}, "apm-go global install <pkg> --group <g>"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			base := t.TempDir()
			writeSkillPackage(t, filepath.Join(base, "my pkgs", "demo"), map[string]string{"SKILL.md": skillDoc("demo", "v1")})
			t.Chdir(base)
			e := newGlobalEnv(t)
			e.mustRun("global", "group", "create", "g")
			e.mustRun("global", "enable", "--group", "g", "--target", "claude")
			before := homeTree(e)
			out, errOut, code := e.run(tc.args...)
			if code != 2 || out != "" {
				t.Fatalf("exit %d, want 2\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
			}
			want := "Usage: apm-go install [packages...] [flags]\nTry 'apm-go install --help' for help.\n\nError: --group cannot be used with --global; use '" + tc.hint + "' instead\n"
			if errOut != want {
				t.Errorf("stderr =\n%s\nwant\n%s", errOut, want)
			}
			sameTree(t, strings.Join(tc.args, " "), homeTree(e), before)
			if tc.hint == "apm-go global install <pkg> --group <g>" {
				return
			}
			if strings.Contains(tc.hint, " -- ") {
				if out, errOut, code := e.run(splitHint(t, tc.hint)...); code != 1 {
					t.Errorf("the hint %q exits %d, want 1: it names a source that is not one\nstdout:\n%s\nstderr:\n%s", tc.hint, code, out, errOut)
				}
				return
			}
			e.mustRun(splitHint(t, tc.hint)...)
			e.assertSkill(projector.TargetClaude, "demo", skillDoc("demo", "v1"))
			if got := e.config().Groups["g"].Skills; !slices.Equal(got, []globalskill.SkillID{"demo"}) {
				t.Errorf("group g = %v, want [demo]", got)
			}
		})
	}
}

func TestGlobalDeprecation_HintsQuoteOrFallBack(t *testing.T) {
	for _, tc := range []struct {
		got, want string
	}{
		{installHint("./my pkgs/demo"), "apm-go global install './my pkgs/demo'"},
		{installHint("-x"), "apm-go global install -- -x"},
		{installHint("-x.y"), "apm-go global install -- '-x.y'"},
		{installHint("-a:b"), "apm-go global install -- '-a:b'"},
		{installHint(`a"b`), "apm-go global install <pkg>"},
		{installHint("--%"), "apm-go global install <pkg>"},
		{upgradeHint(nil), "apm-go global upgrade <skill...>"},
		{upgradeHint([]globalskill.SkillID{"b", "a"}), "apm-go global upgrade b a"},
		{upgradeHint([]globalskill.SkillID{"a", "-b"}), "apm-go global upgrade -- a -b"},
		{uninstallHint([]globalskill.SkillID{"demo"}), "apm-go global uninstall demo"},
		{uninstallHint([]globalskill.SkillID{"-d.x"}), "apm-go global uninstall -- '-d.x'"},
		{uninstallHint([]globalskill.SkillID{"a", "b"}), "apm-go global uninstall <skill>"},
		{uninstallHint(nil), "apm-go global uninstall <skill>"},
		{groupHint([]string{"./a b"}, "my g"), "apm-go global install './a b' --group 'my g'"},
		{groupHint([]string{"-a:b"}, "g"), "apm-go global install --group g -- '-a:b'"},
		{groupHint([]string{"./x"}, "-g.x"), "apm-go global install ./x --group '-g.x'"},
		{groupHint([]string{"x"}, ""), "apm-go global install <pkg> --group <g>"},
		{groupHint(nil, "g"), "apm-go global install <pkg> --group <g>"},
	} {
		if tc.got != tc.want {
			t.Errorf("hint = %q, want %q", tc.got, tc.want)
		}
	}
}

func TestGlobalDeprecation_HelpMarksTheFlag(t *testing.T) {
	for cmd, usage := range map[string]string{
		"install":   "install one skill for every project, as apm-go global install does (takes only --target and --force) (deprecated: use 'apm-go global ...')",
		"update":    "upgrade global skills, as apm-go global upgrade does (every one when no skill is named) (deprecated: use 'apm-go global ...')",
		"uninstall": "uninstall global skills, as apm-go global uninstall does (deprecated: use 'apm-go global ...')",
	} {
		t.Run(cmd, func(t *testing.T) {
			e := newGlobalEnv(t)
			out := e.mustRun(cmd, "--help")
			line := regexp.MustCompile(`(?m)^  -g, --global +` + regexp.QuoteMeta(usage) + `$`)
			if !line.MatchString(out) {
				t.Errorf("%s --help has no line for -g ending in the deprecation\n%s", cmd, out)
			}
		})
	}
}

func TestGlobalDeprecation_DryRunHintRunsAsPrinted(t *testing.T) {
	const prefix = "Error: --dry-run cannot be used with --global; to check for updates without installing them, run '"
	for _, tc := range []struct {
		args []string
		hint string
	}{
		{[]string{"update", "-g", "--dry-run", "--", "-dash"}, "apm-go global upgrade --check -- -dash"},
		{[]string{"update", "--xyz", "-g", "--dry-run", "--", "-dash"}, "apm-go global upgrade --check -- -dash"},
		{[]string{"update", "-g", "--dry-run", "demo"}, "apm-go global upgrade --check demo"},
		{[]string{"update", "--xyz", "-g", "--dry-run", "demo"}, "apm-go global upgrade --check demo"},
		{[]string{"update", "--xyz", "-g", "--dry-run"}, "apm-go global upgrade --check --all"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			base := t.TempDir()
			t.Chdir(base)
			e := newGlobalEnv(t)
			installed("-dash=dash", "demo=demo")(e, base)
			before := homeTree(e)
			out, errOut, code := e.run(tc.args...)
			if code != 2 || out != "" {
				t.Fatalf("exit %d, want 2\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
			}
			if want := prefix + tc.hint + "'\n"; !strings.HasSuffix(errOut, want) {
				t.Fatalf("stderr =\n%s\nwant it to end with\n%s", errOut, want)
			}
			sameTree(t, strings.Join(tc.args, " "), homeTree(e), before)
			if hout, herr, hcode := e.run(splitHint(t, tc.hint)...); hcode != 0 {
				t.Errorf("the hint %q exits %d, want 0\nstdout:\n%s\nstderr:\n%s", tc.hint, hcode, hout, herr)
			}
		})
	}
}
