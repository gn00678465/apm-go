package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/apm-go/apm/internal/globalskill"
	"github.com/apm-go/apm/internal/globalskill/projector"
)

func (e *groupEnv) multiPackage(name string) string {
	e.t.Helper()
	return writeSkillPackage(e.t, filepath.Join(e.src, name), map[string]string{
		"apm.yml":                    "name: " + name + "\nversion: 1.0.0\n",
		".apm/skills/hello/SKILL.md": skillDoc("hello", "hello one"),
		"skills/notes/SKILL.md":      skillDoc("notes", "notes one"),
		"tools/SKILL.md":             skillDoc("tools", "tools one"),
		"docs/README.md":             "not a skill\n",
	})
}

func (e *groupEnv) collection(name string) string {
	e.t.Helper()
	return writeSkillPackage(e.t, filepath.Join(e.src, name), map[string]string{
		"hello/SKILL.md":   skillDoc("hello", "hello one"),
		"notes/SKILL.md":   skillDoc("notes", "notes one"),
		".hidden/SKILL.md": skillDoc("hidden", "hidden"),
	})
}

func (e *groupEnv) rev(skill string) string {
	e.t.Helper()
	return shortRev(e.state().Skills[globalskill.SkillID(skill)].ActiveRev)
}

func withoutFallbacks(out string, links bool) string {
	if links {
		return out
	}
	var b strings.Builder
	inNote := false
	for line := range strings.Lines(out) {
		inNote = strings.HasPrefix(line, "     i copy deploy: ") || inNote && !strings.HasPrefix(line, " ")
		if !inNote {
			b.WriteString(line)
		}
	}
	return b.String()
}

func TestGlobalInstallSkill_BatchFromAPackage(t *testing.T) {
	for _, links := range []bool{true, false} {
		t.Run(map[bool]string{true: "symlinks", false: "no symlinks"}[links], func(t *testing.T) {
			e := newGroupEnv(t, links)
			src := e.multiPackage("pkg")
			out, errOut, code := e.run("global", "install", src, "--skill", "notes", "--skill", "hello", "--skill", "notes", "--target", "codex,antigravity")
			if code != 0 || errOut != "" {
				t.Fatalf("exit %d\n%s\n%s", code, out, errOut)
			}
			var want strings.Builder
			want.WriteString(" + Installed notes (" + e.rev("notes") + ") for codex, antigravity\n")
			want.WriteString(" + Installed hello (" + e.rev("hello") + ") for codex, antigravity\n")
			for _, k := range []struct {
				t    projector.TargetKey
				s    string
				path string
			}{
				{tcCodex, "hello", ".codex/skills/hello"}, {tcCodex, "notes", ".codex/skills/notes"},
				{tcAntigravity, "hello", ".gemini/config/skills/hello"}, {tcAntigravity, "notes", ".gemini/config/skills/notes"},
			} {
				rec, _ := e.record(k.t, k.s)
				want.WriteString("   + " + string(k.t) + ":" + k.s + " -> <home>/" + k.path + " (" + string(rec.Mode) + ")\n")
				if links && rec.Mode != projector.ModeSymlink || !links && k.t == tcAntigravity && rec.Mode != projector.ModeCopy {
					t.Errorf("%s:%s mode = %s", k.t, k.s, rec.Mode)
				}
			}
			if got := withoutFallbacks(e.plain(out), links); got != want.String() {
				t.Errorf("printed\n%s\nwant\n%s", got, want.String())
			}
			cfg := e.config()
			for id, sub := range map[globalskill.SkillID]string{"notes": "skills/notes", "hello": ".apm/skills/hello"} {
				if got := cfg.Skills[id].Source; got != (globalskill.Source{Type: globalskill.SourceLocalCopy, Ref: src, Subpath: sub}) {
					t.Errorf("%s source = %+v, want subpath %s", id, got, sub)
				}
				for _, target := range []projector.TargetKey{tcCodex, tcAntigravity} {
					e.assertSkill(target, string(id), skillDoc(string(id), string(id)+" one"))
				}
				e.assertNoSkill(tcClaude, string(id))
			}
			if len(cfg.Skills) != 2 {
				t.Errorf("config holds %v, want notes and hello alone", slices.Sorted(func(yield func(globalskill.SkillID) bool) {
					for id := range cfg.Skills {
						if !yield(id) {
							return
						}
					}
				}))
			}
			e.assertNoJunctionOnAntigravity()
		})
	}
}

func TestGlobalInstallSkill_DefaultsAndSelectionErrors(t *testing.T) {
	e := newGroupEnv(t, false)
	pkg, coll := e.multiPackage("pkg"), e.collection("coll")
	same := writeSkillPackage(t, filepath.Join(e.src, "same"), map[string]string{
		".apm/skills/notes/SKILL.md": skillDoc("notes", "a"),
		"skills/notes/SKILL.md":      skillDoc("notes", "b"),
		"hello/SKILL.md":             skillDoc("hello", "c"),
	})
	rooted := writeSkillPackage(t, filepath.Join(e.src, "rooted"), map[string]string{
		"SKILL.md":               skillDoc("rooted", "root"),
		"skills/rooted/SKILL.md": skillDoc("rooted", "nested"),
		"skills/other/SKILL.md":  skillDoc("other", "other"),
	})
	twin := writeSkillPackage(t, filepath.Join(e.src, "twin"), map[string]string{
		"SKILL.md":      skillDoc("twin", "root"),
		"twin/SKILL.md": skillDoc("twin", "beside"),
	})
	twins := writeSkillPackage(t, filepath.Join(e.src, "three", "twin"), map[string]string{
		"SKILL.md":             skillDoc("twin", "root"),
		"twin/SKILL.md":        skillDoc("twin", "beside"),
		"skills/twin/SKILL.md": skillDoc("twin", "nested"),
	})
	empty := writeSkillPackage(t, filepath.Join(e.src, "empty"), map[string]string{"apm.yml": "name: e\nversion: 1.0.0\n", ".apm/agents/a.agent.md": "a\n"})
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"several skills", []string{pkg}, " x the package has 3 skills: hello, notes, tools; pick one or more with --skill (for example --skill hello); nothing was changed\n"},
		{"a skills collection", []string{coll}, " x the package has 2 skills: hello, notes; pick one or more with --skill (for example --skill hello); nothing was changed\n"},
		{"several skills with one name", []string{same}, " x the package has 3 skills: hello, .apm/skills/notes, skills/notes; pick one or more with --skill (for example --skill hello); nothing was changed\n"},
		{"no skill", []string{empty}, " x the package has no skill (no SKILL.md at its root, in .apm/skills/<name>/, in skills/<name>/, or in <name>/); global installs take skills only in Phase 1; agents, rules, prompts, hooks and MCP servers are planned for Phase 2; nothing was changed\n"},
		{"no skill with --skill", []string{empty, "--skill", "x"}, " x the package has no skill (no SKILL.md at its root, in .apm/skills/<name>/, in skills/<name>/, or in <name>/); global installs take skills only in Phase 1; agents, rules, prompts, hooks and MCP servers are planned for Phase 2; nothing was changed\n"},
		{"unknown", []string{pkg, "--skill", "zeta", "--skill", "hello", "--skill", "alpha"}, " x --skill: unknown skill(s): alpha, zeta; available in package: hello, notes, tools; nothing was changed\n"},
		{"unknown before ambiguous", []string{same, "--skill", "notes", "--skill", "nope"}, " x --skill: unknown skill(s): nope; available in package: .apm/skills/notes, hello, skills/notes; nothing was changed\n"},
		{"ambiguous", []string{same, "--skill", "hello", "--skill", "notes"}, " x --skill notes matches 2 skills in the package: .apm/skills/notes, skills/notes; name its subpath with --skill (for example --skill .apm/skills/notes); nothing was changed\n"},
		{"ambiguous with the root", []string{rooted, "--skill", "rooted"}, " x --skill rooted matches 2 skills in the package: rooted (the package root), skills/rooted; name its subpath with --skill (for example --skill skills/rooted); nothing was changed\n"},
		{"unknown with the root", []string{rooted, "--skill", "x"}, " x --skill: unknown skill(s): x; available in package: other, rooted (the package root), skills/rooted; nothing was changed\n"},
		{"one id twice", []string{same, "--skill", "skills/notes", "--skill", ".apm/skills/notes"}, " x --skill skills/notes and --skill .apm/skills/notes resolve to the same skill id \"notes\"; install one at a time with --name to give them different ids; nothing was changed\n"},
		{"the root and its namesake directory", []string{twin, "--skill", "twin"}, " x --skill twin matches 2 skills in the package: twin, twin (the package root); omit --skill to install the package root, or name the subpath in <source> (for example <source>/twin); nothing was changed\n"},
		{"the root, its namesake directory and skills/twin", []string{twins, "--skill", "twin"}, " x --skill twin matches 3 skills in the package: skills/twin, twin, twin (the package root); omit --skill to install the package root, or name the subpath in <source> (for example <source>/twin); nothing was changed\n"},
		{"one id twice with --name", []string{same, "--skill", "skills/notes", "--name", "x", "--skill", "hello"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := homeTree(e.globalEnv)
			out, errOut, code := e.run(append([]string{"global", "install"}, tc.args...)...)
			if tc.want == "" {
				if code != 2 {
					t.Errorf("exit %d, want 2", code)
				}
			} else if code != 1 || errOut != "" || e.plain(out) != e.plain(tc.want) {
				t.Errorf("exit %d\nstdout:\n%s\nstderr:\n%s\nwant\n%s", code, out, errOut, tc.want)
			}
			sameTree(t, tc.name, homeTree(e.globalEnv), before)
		})
	}
	e.assertNoGlobalStore()

	out := e.mustRun("global", "install", rooted, "--target", "claude")
	rec, _ := e.record(tcClaude, "rooted")
	want := ` ! the package root is a skill; its other skills are not installed: skills/other, skills/rooted; use --skill <name> to install them
 + Installed rooted (` + e.rev("rooted") + `) for claude
   + claude:rooted -> <home>/.claude/skills/rooted (` + string(rec.Mode) + `)
`
	if got := withoutFallbacks(e.plain(out), false); got != want {
		t.Errorf("printed\n%s\nwant\n%s", got, want)
	}
	e.assertSkill(tcClaude, "rooted", skillDoc("rooted", "root"))
	if got := e.config().Skills["rooted"].Source.Subpath; got != "" {
		t.Errorf("the root skill has subpath %q", got)
	}

	out = e.mustRun("global", "install", twin, "--target", "codex")
	rec, _ = e.record(tcCodex, "twin")
	want = ` ! the package root is a skill; its other skills are not installed: twin; use --skill <name> to install them
 + Installed twin (` + e.rev("twin") + `) for codex
   + codex:twin -> <home>/.codex/skills/twin (` + string(rec.Mode) + `)
`
	if got := withoutFallbacks(e.plain(out), false); got != want {
		t.Errorf("printed\n%s\nwant\n%s", got, want)
	}
	e.assertSkill(tcCodex, "twin", skillDoc("twin", "root"))
	if got := e.config().Skills["twin"].Source.Subpath; got != "" {
		t.Errorf("the root skill has subpath %q", got)
	}
}

func TestGlobalInstallSkill_UsageErrorsComeFirst(t *testing.T) {
	e := newGroupEnv(t, false)
	const url = "https://github.com/acme/skills"
	e.gitRepo(url, map[string]string{"skills/a/SKILL.md": skillDoc("a", "a"), "skills/b/SKILL.md": skillDoc("b", "b")})
	missing := filepath.Join(e.src, "missing")
	const nameLaw = "Law 12 (Batch Skill Selection Atomicity, Single-Fetch Consistency & Scoped Force): 12.1 --name with several --skill has to be a usage error before the fetch: "
	for _, tc := range []struct {
		args []string
		want string
		law  string
	}{
		{[]string{"--skill", ""}, "--skill: skill name must be a non-empty string", ""},
		{[]string{"--skill", "a", "--skill", "   "}, "--skill: skill name must be a non-empty string", ""},
		{[]string{"--skill", "a,b"}, "--skill takes one skill name per flag; repeat --skill for multiple skills (for example --skill a --skill b)", ""},
		{[]string{"--skill", "*"}, `invalid --skill value "*"`, ""},
		{[]string{"--skill", "../a"}, `invalid --skill value "../a"`, ""},
		{[]string{"--skill", "skills/./a"}, `invalid --skill value "skills/./a"`, ""},
		{[]string{"--skill", "skills//a"}, `invalid --skill value "skills//a"`, ""},
		{[]string{"--skill", "/a"}, `invalid --skill value "/a"`, ""},
		{[]string{"--skill", `\a`}, `invalid --skill value "\\a"`, ""},
		{[]string{"--skill", `skills\a`}, `invalid --skill value "skills\\a"`, ""},
		{[]string{"--skill", "c:a"}, `invalid --skill value "c:a"`, ""},
		{[]string{"--skill", "a?"}, `invalid --skill value "a?"`, ""},
		{[]string{"--skill", "a[1]"}, `invalid --skill value "a[1]"`, ""},
		{[]string{"--skill", "a|b"}, `invalid --skill value "a|b"`, ""},
		{[]string{"--skill", `a"b`}, `invalid --skill value "a\"b"`, ""},
		{[]string{"--skill", "a<b>"}, `invalid --skill value "a<b>"`, ""},
		{[]string{"--skill", "a\tb"}, `invalid --skill value "a\tb"`, ""},
		{[]string{"--skill", "a\x7fb"}, `invalid --skill value "a\x7fb"`, ""},
		{[]string{"--skill", "a", "--skill", "b", "--name", "x"}, "--name cannot be used when installing more than one --skill; omit --name to use each skill's own name", nameLaw},
		{[]string{"--skill", "a", "--skill", "skills/a", "--name", "x"}, "--name cannot be used when installing more than one --skill; omit --name to use each skill's own name", nameLaw},
		{[]string{"--skill", "a", "--group", "g", "--target", "claude"}, "--group and --target cannot be used together; the group's targets get the skill", ""},
		{[]string{"--name=", "--skill", "a", "--skill", "b", "--target", "claude"}, "--name cannot be used when installing more than one --skill; omit --name to use each skill's own name", nameLaw},
		{[]string{"--skill", "a", "--skill", "b", "--name", ""}, "--name cannot be used when installing more than one --skill; omit --name to use each skill's own name", nameLaw},
		{[]string{"--skill", "a", "--name="}, `invalid skill id "": empty`, ""},
		{[]string{"--skill", "a", "--group=", "--target=claude"}, "--group and --target cannot be used together; the group's targets get the skill", ""},
		{[]string{"--skill", "a", "--target=", "--group", "g"}, "--group and --target cannot be used together; the group's targets get the skill", ""},
		{[]string{"--skill", "a", "--group", "g", "--target="}, "--group and --target cannot be used together; the group's targets get the skill", ""},
	} {
		for _, source := range []string{"acme/skills", missing} {
			args := append([]string{"global", "install", source}, tc.args...)
			t.Run(strings.Join(args[2:], " "), func(t *testing.T) {
				before, fetches := homeTree(e.globalEnv), *e.fetches
				out, errOut, code := e.run(args...)
				if code != 2 || out != "" || !strings.Contains(errOut, "Error: "+tc.want+"\n") {
					t.Errorf("%sexit %d\nstdout:\n%s\nstderr:\n%s\nwant %q", tc.law, code, out, errOut, tc.want)
				}
				if *e.fetches != fetches {
					t.Errorf("%sfetched %d times, want none", tc.law, *e.fetches-fetches)
				}
				sameTree(t, "the usage error", homeTree(e.globalEnv), before)
			})
		}
	}
	e.assertNoGlobalStore()
	e.mustRun("global", "install", "acme/skills", "--skill", " a ", "--skill", "a", "--name", "solo", "--target", "claude")
	if got := e.config().Skills["solo"].Source; got.Subpath != "skills/a" {
		t.Errorf("--name with one --skill recorded %+v", got)
	}
}

func TestGlobalInstallSkill_FetchesOnce(t *testing.T) {
	t.Run("git", func(t *testing.T) {
		e := newGroupEnv(t, false)
		const url = "https://github.com/acme/skills"
		e.gitRepo(url, map[string]string{
			"skills/foo/SKILL.md": skillDoc("foo", "foo"),
			"skills/bar/SKILL.md": skillDoc("bar", "bar"),
			"baz/SKILL.md":        skillDoc("baz", "baz"),
		})
		e.mustRun("global", "install", "acme/skills", "--skill", "foo", "--skill", "bar", "--skill", "baz", "--target", "claude")
		if *e.fetches != 1 {
			t.Errorf("a batch of three fetched %d times, want 1", *e.fetches)
		}
		*e.fetches = 0
		e.mustRun("global", "install", "acme/skills/skills/foo", "--target", "codex")
		if *e.fetches != 1 {
			t.Errorf("an install without --skill fetched %d times, want 1", *e.fetches)
		}
		*e.fetches = 0
		e.runCode(1, "global", "install", "acme/skills", "--skill", "foo", "--skill", "nope")
		if *e.fetches != 1 {
			t.Errorf("a refused batch fetched %d times, want 1", *e.fetches)
		}
		cfg := e.config()
		for id, sub := range map[globalskill.SkillID]string{"foo": "skills/foo", "bar": "skills/bar", "baz": "baz"} {
			if got := cfg.Skills[id].Source; got != (globalskill.Source{Type: globalskill.SourceGit, Ref: url, Subpath: sub}) {
				t.Errorf("%s source = %+v", id, got)
			}
			e.assertSkill(tcClaude, string(id), skillDoc(string(id), string(id)))
		}
		st := e.state()
		if st.Skills["foo"].SourceRevision != st.Skills["bar"].SourceRevision || st.Skills["foo"].SourceRevision == "" {
			t.Errorf("foo and bar come from commits %q and %q, want one", st.Skills["foo"].SourceRevision, st.Skills["bar"].SourceRevision)
		}
	})
	t.Run("registry", func(t *testing.T) {
		e := newGroupEnv(t, false)
		reg := newTestRegistry(t)
		reg.publish(t, "1.0.0", map[string]string{"skills/a/SKILL.md": skillDoc("a", "a"), "skills/b/SKILL.md": skillDoc("b", "b")})
		e.mustRun("global", "install", "--registry", reg.ref(), "--version", "^1.0.0", "--skill", "a", "--skill", "b", "--target", "claude")
		if reg.downloads != 1 {
			t.Errorf("a batch of two downloaded %d times, want 1", reg.downloads)
		}
		cfg := e.config()
		for _, id := range []globalskill.SkillID{"a", "b"} {
			want := globalskill.Source{Type: globalskill.SourceRegistry, Ref: reg.ref(), Subpath: "skills/" + string(id), Version: "^1.0.0"}
			if got := cfg.Skills[id].Source; got != want {
				t.Errorf("%s source = %+v, want %+v", id, got, want)
			}
			e.assertSkill(tcClaude, string(id), skillDoc(string(id), string(id)))
		}
	})
}

func TestGlobalInstallSkill_ConflictAndForceRetry(t *testing.T) {
	for _, links := range []bool{true, false} {
		t.Run(map[bool]string{true: "symlinks", false: "no symlinks"}[links], func(t *testing.T) {
			e := newGroupEnv(t, links)
			src := e.multiPackage("pkg")
			other := e.source("other")
			e.mustRun("global", "install", other, "--target", "claude")
			e.mustRun("global", "install", src, "--skill", "tools", "--target", "codex")
			e.mustRun("global", "disable", "tools", "--target", "codex")
			mine := e.userDir(tcClaude, "notes")
			unnamed := e.userDir(tcClaude, "unnamed")
			outside := e.userDir(tcCodex, "tools")
			e.editTarget(tcCodex, func(c *globalskill.TargetConfig) { c.Exclude = []globalskill.SkillID{"tools"} })
			keep := e.watch(unnamed, outside, e.skillPath(tcClaude, "other")).files()
			out := e.runCode(1, "global", "install", src, "--skill", "hello", "--skill", "notes", "--target", "claude")
			plain := e.plain(out)
			for _, line := range []string{
				" + Installed hello (" + e.rev("hello") + ") for claude\n",
				" + Installed notes (" + e.rev("notes") + ") for claude\n",
				"   ! claude:notes conflict at <home>/.claude/skills/notes: ",
				"   i to replace what is there for claude:notes, losing any local changes in it, run:\n",
				" x 1 target(s) were not updated; follow the steps above\n",
			} {
				if !strings.Contains(plain, line) {
					t.Errorf("output lacks %q:\n%s", line, plain)
				}
			}
			if strings.Count(plain, "to replace what is there") != 1 {
				t.Errorf("the retry hint is printed more than once:\n%s", plain)
			}
			if got := readTestFile(t, filepath.Join(mine, "SKILL.md")); got != "private notes\n" {
				t.Errorf("the conflict replaced the user's notes: %q", got)
			}
			e.assertSkill(tcClaude, "hello", skillDoc("hello", "hello one"))
			cmds := hintedCommands(t, out)
			if len(cmds) != 1 || strings.Count(strings.Join(cmds[0], " "), "--skill") != 2 || !slices.Contains(cmds[0], "--force") {
				t.Fatalf("the retry is %q, want both --skill and --force", cmds)
			}
			e.mustRun(cmds[0]...)
			e.assertSkill(tcClaude, "notes", skillDoc("notes", "notes one"))
			e.assertSkill(tcClaude, "hello", skillDoc("hello", "hello one"))
			keep.unchanged("the retry with --force")
			settled := map[string]globalskill.SkillProjection{}
			for _, s := range []string{"hello", "notes"} {
				settled[s], _ = e.record(tcClaude, s)
			}
			again := e.mustRun(cmds[0]...)
			for s, was := range settled {
				rec, _ := e.record(tcClaude, s)
				rec.SyncedAt, was.SyncedAt = time.Time{}, time.Time{}
				if got, want := recordText(t, rec), recordText(t, was); got != want {
					t.Errorf("a second retry changed the record of claude:%s:\n%s\nwas\n%s", s, got, want)
				}
				e.assertSkill(tcClaude, s, skillDoc(s, s+" one"))
				if was.Mode != projector.ModeCopy && strings.Contains(again, "claude:"+s+" ->") {
					t.Errorf("a second retry projected the %s of claude:%s again:\n%s", was.Mode, s, again)
				}
			}
			keep.unchanged("a second retry with --force")

			e.mustRun("global", "install", src, "--skill", "tools", "--force")
			keep.unchanged("a forced install where the skill is excluded")
		})
	}
}

func TestGlobalInstallSkill_FlagMatrix(t *testing.T) {
	t.Run("name with one skill", func(t *testing.T) {
		e := newGroupEnv(t, false)
		src := e.multiPackage("pkg")
		e.mustRun("global", "install", src, "--skill", "notes", "--name", "mine", "--target", "claude")
		if got := e.config().Skills["mine"].Source.Subpath; got != "skills/notes" {
			t.Errorf("subpath = %q", got)
		}
		e.assertSkill(tcClaude, "mine", skillDoc("notes", "notes one"))
	})
	t.Run("group", func(t *testing.T) {
		e := newGroupEnv(t, false)
		src := e.multiPackage("pkg")
		e.mustRun("global", "group", "create", "g")
		e.mustRun("global", "enable", "--group", "g", "--target", "claude,codex")
		e.mustRun("global", "install", src, "--skill", "hello", "--group", "g")
		e.mustRun("global", "install", src, "--skill", "notes", "--skill", "tools", "--group", "g")
		if got := e.config().Groups["g"].Skills; !slices.Equal(got, []globalskill.SkillID{"hello", "notes", "tools"}) {
			t.Errorf("g holds %v", got)
		}
		for _, s := range []string{"hello", "notes", "tools"} {
			e.assertSkill(tcClaude, s, skillDoc(s, s+" one"))
			e.assertSkill(tcCodex, s, skillDoc(s, s+" one"))
			e.assertNoSkill(tcAntigravity, s)
		}
		e.runCode(1, "global", "install", src, "--skill", "hello", "--skill", "notes", "--group", "nope")
	})
	t.Run("target clears the exclusion of each", func(t *testing.T) {
		e := newGroupEnv(t, false)
		src := e.multiPackage("pkg")
		e.mustRun("global", "install", src, "--skill", "hello", "--skill", "notes", "--target", "claude")
		e.mustRun("global", "group", "create", "g", "hello", "notes")
		e.mustRun("global", "enable", "--group", "g", "--target", "claude")
		e.mustRun("global", "disable", "hello", "--target", "claude")
		e.mustRun("global", "disable", "notes", "--target", "claude")
		e.mustRun("global", "install", src, "--skill", "hello", "--skill", "notes", "--target", "claude")
		if got := e.config().Targets[tcClaude].Exclude; len(got) != 0 {
			t.Errorf("claude still excludes %v", got)
		}
		e.assertSkill(tcClaude, "hello", skillDoc("hello", "hello one"))
		e.assertSkill(tcClaude, "notes", skillDoc("notes", "notes one"))
	})
	t.Run("tag goes to new skills alone", func(t *testing.T) {
		e := newGroupEnv(t, false)
		src := e.multiPackage("pkg")
		e.mustRun("global", "install", src, "--skill", "hello", "--target", "claude", "--tag", "old")
		e.mustRun("global", "install", src, "--skill", "hello", "--skill", "notes", "--target", "claude", "--tag", "new")
		cfg := e.config()
		if got := cfg.Skills["hello"].Tags; !slices.Equal(got, []string{"old"}) {
			t.Errorf("hello tags = %v", got)
		}
		if got := cfg.Skills["notes"].Tags; !slices.Equal(got, []string{"new"}) {
			t.Errorf("notes tags = %v", got)
		}
	})
	t.Run("link gives each skill its own place", func(t *testing.T) {
		e := newGroupEnv(t, true)
		src := e.collection("coll")
		out := e.mustRun("global", "install", src, "--link", "--skill", "hello", "--skill", "notes", "--target", "claude")
		for _, s := range []string{"hello", "notes"} {
			if !strings.Contains(out, " + Installed "+s+" (local-link "+src+") for claude\n") {
				t.Errorf("output lacks the local-link line of %s:\n%s", s, out)
			}
			if got := e.config().Skills[globalskill.SkillID(s)].Source; got != (globalskill.Source{Type: globalskill.SourceLocalLink, Ref: src, Subpath: s}) {
				t.Errorf("%s source = %+v", s, got)
			}
			if got := e.state().Skills[globalskill.SkillID(s)].SourceRefResolved; got != filepath.Join(src, s) {
				t.Errorf("%s resolves to %s", s, got)
			}
			target, err := os.Readlink(e.skillPath(tcClaude, s))
			if err != nil || target != filepath.Join(src, s) {
				t.Errorf("%s links to %q (%v)", s, target, err)
			}
		}
		if entries, _ := os.ReadDir(e.paths().ObjectsDir()); len(entries) != 0 {
			t.Errorf("objects/ holds %d entries", len(entries))
		}
	})
}

func TestGlobalInstallSkill_SourcesAndFollowUps(t *testing.T) {
	e := newGroupEnv(t, false)
	const url = "https://github.com/acme/skills"
	repo := e.gitRepo(url, map[string]string{
		"skills/notes/SKILL.md":             skillDoc("notes", "notes one"),
		"skills/hello/SKILL.md":             skillDoc("hello", "hello one"),
		"packages/foo/skills/deep/SKILL.md": skillDoc("deep", "deep one"),
		"packages/foo/flat/SKILL.md":        skillDoc("flat", "flat one"),
	})
	e.mustRun("global", "install", "acme/skills", "--skill", "notes", "--skill", "hello", "--target", "claude")
	config, _ := e.ledgerBytes()
	e.mustRun("global", "install", "acme/skills/skills/notes", "--target", "claude")
	e.mustRun("global", "install", "acme/skills/skills/notes", "--skill", "notes", "--target", "claude")
	if gotConfig, _ := e.ledgerBytes(); gotConfig != config {
		t.Errorf("the other spelling changed config.yaml:\n%s\nwas\n%s", gotConfig, config)
	}
	out := e.runCode(1, "global", "install", "acme/skills/skills/notes", "--skill", "other")
	if want := " x --skill: unknown skill(s): other; available in package: notes; nothing was changed\n"; out != want {
		t.Errorf("unknown in a skill = %q, want %q", out, want)
	}
	e.mustRun("global", "install", "acme/skills/packages/foo", "--skill", "deep", "--skill", "flat", "--target", "claude")
	cfg := e.config()
	for id, sub := range map[globalskill.SkillID]string{"notes": "skills/notes", "hello": "skills/hello", "deep": "packages/foo/skills/deep", "flat": "packages/foo/flat"} {
		if got := cfg.Skills[id].Source; got != (globalskill.Source{Type: globalskill.SourceGit, Ref: url, Subpath: sub}) {
			t.Errorf("%s source = %+v, want subpath %s", id, got, sub)
		}
	}

	list := e.mustRun("global", "list")
	for _, id := range []string{"notes", "hello", "deep", "flat"} {
		if !strings.Contains(list, id) {
			t.Errorf("list lacks %s:\n%s", id, list)
		}
	}
	helloRev := e.state().Skills["hello"].ActiveRev
	e.commit(repo, map[string]string{"skills/notes/SKILL.md": skillDoc("notes", "notes two"), "skills/hello/SKILL.md": skillDoc("hello", "hello two")}, "second")
	e.mustRun("global", "upgrade", "notes")
	e.assertSkill(tcClaude, "notes", skillDoc("notes", "notes two"))
	e.assertSkill(tcClaude, "hello", skillDoc("hello", "hello one"))
	if got := e.state().Skills["hello"].ActiveRev; got != helloRev {
		t.Errorf("upgrade notes moved hello to %s", got)
	}
	e.mustRun("global", "uninstall", "notes")
	e.assertNoSkill(tcClaude, "notes")
	for _, id := range []string{"hello", "deep", "flat"} {
		if _, ok := e.config().Skills[globalskill.SkillID(id)]; !ok {
			t.Errorf("uninstall notes removed %s", id)
		}
	}
	e.assertSkill(tcClaude, "hello", skillDoc("hello", "hello one"))
}

func TestInstallGlobalBridge_SkillIsAUsageError(t *testing.T) {
	e := newGroupEnv(t, false)
	usage := "Usage: apm-go install [packages...] [flags]\nTry 'apm-go install --help' for help.\n\nError: --skill cannot be used with --global; --global/-g is deprecated, run '"
	for _, tc := range []struct {
		args []string
		hint string
	}{
		{[]string{"install", "-g", "acme/skills", "--skill", "notes"}, "apm-go global install acme/skills --skill notes"},
		{[]string{"install", "--skill", "notes", "--skill", "hello", "-g", "acme/skills", "--target", "claude", "--force"}, "apm-go global install acme/skills --skill notes --skill hello --target claude --force"},
		{[]string{"install", "-g", "my pkgs/x", "--skill", "notes"}, "apm-go global install 'my pkgs/x' --skill notes"},
		{[]string{"install", "-g", "acme/skills", "--skill", "-x.y"}, "apm-go global install acme/skills --skill '-x.y'"},
		{[]string{"install", "-g", "acme/skills", "acme/other", "--skill", "notes"}, "apm-go global install <source> --skill <name>"},
		{[]string{"install", "-g", `a"b`, "--skill", "notes"}, "apm-go global install <source> --skill <name>"},
		{[]string{"install", "-g", "acme/skills", "--skill", "notes", "--bogus"}, "apm-go global install acme/skills --skill notes"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			before := homeTree(e.globalEnv)
			out, errOut, code := e.run(tc.args...)
			if want := usage + tc.hint + "' instead\n"; code != 2 || out != "" || errOut != want {
				t.Errorf("exit %d\nstdout:\n%s\nstderr:\n%s\nwant\n%s", code, out, errOut, want)
			}
			sameTree(t, "the refusal", homeTree(e.globalEnv), before)
		})
	}
}
