package globalskill

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestDiscoverPackageSkills_TheFourPlaces(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"SKILL.md":                    "root",
		".apm/skills/a/SKILL.md":      "a",
		".apm/skills/b/notes.txt":     "not a skill",
		"skills/a/SKILL.md":           "a again",
		"skills/c/SKILL.md":           "c",
		"d/SKILL.md":                  "d",
		".hidden/SKILL.md":            "hidden",
		"skills/deep/inner/SKILL.md":  "too deep",
		"e/SKILL.md/x":                "a directory named SKILL.md",
		"plain.txt":                   "file",
		"apm.yml":                     "name: p\n",
		".apm/skills/f/SKILL.md/keep": "a directory named SKILL.md",
	})
	got := DiscoverPackageSkills(root, Source{Type: SourceLocalCopy, Ref: filepath.Join(root, "..", "pkg")})
	want := []SkillCandidate{
		{Name: "a", Subpath: ".apm/skills/a"},
		{Name: "a", Subpath: "skills/a"},
		{Name: "c", Subpath: "skills/c"},
		{Name: "d", Subpath: "d"},
		{Name: "pkg", IsRoot: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("candidates = %+v, want %+v", got, want)
	}
	if got := DiscoverPackageSkills(filepath.Join(root, "nope"), Source{Ref: "x"}); len(got) != 0 {
		t.Errorf("a missing root gives %+v", got)
	}
}

func TestDiscoverPackageSkills_ASkillThatLeavesTheRootIsNone(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	root := filepath.Join(base, "pkg")
	writeTree(t, root, map[string]string{"skills/in/SKILL.md": "in"})
	writeTree(t, filepath.Join(base, "outside"), map[string]string{"SKILL.md": "out"})
	if err := os.Symlink(filepath.Join(base, "outside"), filepath.Join(root, "skills", "out")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("this account cannot make symbolic links")
		}
		t.Fatal(err)
	}
	got := DiscoverPackageSkills(root, Source{Ref: root})
	if want := []SkillCandidate{{Name: "in", Subpath: "skills/in"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("candidates = %+v, want %+v", got, want)
	}
}

func TestParseSkillSelection(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		in   []string
		want []string
		err  string
	}{
		{nil, nil, ""},
		{[]string{" a ", "a", "skills/b", "a"}, []string{"a", "skills/b"}, ""},
		{[]string{"a", ""}, nil, "--skill: skill name must be a non-empty string"},
		{[]string{"\t "}, nil, "--skill: skill name must be a non-empty string"},
		{[]string{"a,b"}, nil, "--skill takes one skill name per flag; repeat --skill for multiple skills (for example --skill a --skill b)"},
		{[]string{",*"}, nil, "--skill takes one skill name per flag; repeat --skill for multiple skills (for example --skill a --skill b)"},
		{[]string{"*"}, nil, `invalid --skill value "*"`},
		{[]string{"a/../b"}, nil, `invalid --skill value "a/../b"`},
		{[]string{"./a"}, nil, `invalid --skill value "./a"`},
		{[]string{"a/"}, nil, `invalid --skill value "a/"`},
		{[]string{"/a"}, nil, `invalid --skill value "/a"`},
		{[]string{` \a`}, nil, `invalid --skill value " \\a"`},
		{[]string{"a\x1fb"}, nil, `invalid --skill value "a\x1fb"`},
		{[]string{"a\x7f"}, nil, `invalid --skill value "a\x7f"`},
		{[]string{"a\u00e9"}, []string{"a\u00e9"}, ""},
		{[]string{".apm/skills/a"}, []string{".apm/skills/a"}, ""},
	} {
		sel, err := ParseSkillSelection(tc.in)
		switch {
		case tc.err != "" && (err == nil || err.Error() != tc.err):
			t.Errorf("%q: err = %v, want %q", tc.in, err, tc.err)
		case tc.err == "" && err != nil:
			t.Errorf("%q: %v", tc.in, err)
		case tc.err == "" && !slices.Equal(sel.Names(), tc.want):
			t.Errorf("%q = %q, want %q", tc.in, sel.Names(), tc.want)
		}
	}
}

func TestSkillSelection_Pick(t *testing.T) {
	t.Parallel()
	cands := func(cs ...SkillCandidate) []SkillCandidate { return cs }
	root := SkillCandidate{Name: "r", IsRoot: true}
	a1, a2 := SkillCandidate{Name: "a", Subpath: ".apm/skills/a"}, SkillCandidate{Name: "a", Subpath: "skills/a"}
	b, r2 := SkillCandidate{Name: "b", Subpath: "b"}, SkillCandidate{Name: "r", Subpath: "skills/r"}
	rd := SkillCandidate{Name: "r", Subpath: "r"}
	for _, tc := range []struct {
		name  string
		sel   []string
		cands []SkillCandidate
		want  []SkillCandidate
		notes []string
		err   string
	}{
		{"one skill", nil, cands(b), cands(b), nil, ""},
		{"the root alone", nil, cands(root), cands(root), nil, ""},
		{"the root and others", nil, cands(a1, b, root), cands(root), []string{"the package root is a skill; its other skills are not installed: .apm/skills/a, b; use --skill <name> to install them"}, ""},
		{"several", nil, cands(a1, a2, b), nil, nil, "the package has 3 skills: .apm/skills/a, skills/a, b; pick one or more with --skill (for example --skill .apm/skills/a); nothing was changed"},
		{"none", []string{"a"}, nil, nil, nil, "the package has no skill (no SKILL.md at its root, in .apm/skills/<name>/, in skills/<name>/, or in <name>/); global installs take skills only in Phase 1; agents, rules, prompts, hooks and MCP servers are planned for Phase 2; nothing was changed"},
		{"by name, in flag order", []string{"b", "a"}, cands(a2, b), cands(b, a2), nil, ""},
		{"by subpath", []string{"skills/a"}, cands(a1, a2), cands(a2), nil, ""},
		{"one candidate twice", []string{"b", "b"}, cands(b), cands(b), nil, ""},
		{"a name and its subpath", []string{"a", "skills/a"}, cands(a2), cands(a2), nil, ""},
		{"the root by name", []string{"r"}, cands(root, b), cands(root), nil, ""},
		{"unknown sorted", []string{"z", "b", "c"}, cands(a1, a2, b), nil, nil, "--skill: unknown skill(s): c, z; available in package: .apm/skills/a, b, skills/a; nothing was changed"},
		{"unknown before ambiguous", []string{"a", "z"}, cands(a1, a2), nil, nil, "--skill: unknown skill(s): z; available in package: .apm/skills/a, skills/a; nothing was changed"},
		{"first ambiguous", []string{"b", "r", "a"}, cands(a1, a2, b, root, r2), nil, nil, "--skill r matches 2 skills in the package: r (the package root), skills/r; name its subpath with --skill (for example --skill skills/r); nothing was changed"},
		{"the root and its namesake directory", []string{"r"}, cands(root, rd), nil, nil, "--skill r matches 2 skills in the package: r, r (the package root); omit --skill to install the package root, or name the subpath in <source> (for example <source>/r); nothing was changed"},
		{"the root, its namesake directory and skills/r", []string{"b", "r"}, cands(root, rd, b, r2), nil, nil, "--skill r matches 3 skills in the package: r, r (the package root), skills/r; omit --skill to install the package root, or name the subpath in <source> (for example <source>/r); nothing was changed"},
		{"skills/r beside the root and its namesake", []string{"skills/r"}, cands(root, rd, r2), cands(r2), nil, ""},
		{"no --skill beside a namesake directory", nil, cands(root, rd, r2), cands(root), []string{"the package root is a skill; its other skills are not installed: r, skills/r; use --skill <name> to install them"}, ""},
		{"a subpath with a slash only", []string{"skills"}, cands(a2), nil, nil, "--skill: unknown skill(s): skills; available in package: a; nothing was changed"},
	} {
		sel, err := ParseSkillSelection(tc.sel)
		if err != nil {
			t.Fatal(err)
		}
		picked, notes, err := sel.pick(tc.cands)
		var got []SkillCandidate
		for _, p := range picked {
			got = append(got, p.SkillCandidate)
		}
		switch {
		case tc.err != "" && (err == nil || err.Error() != tc.err):
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.err)
		case tc.err == "" && err != nil:
			t.Errorf("%s: %v", tc.name, err)
		case tc.err == "" && (!reflect.DeepEqual(got, tc.want) || !slices.Equal(notes, tc.notes)):
			t.Errorf("%s: picked %+v, notes %q; want %+v, %q", tc.name, got, notes, tc.want, tc.notes)
		}
	}
}

func (e svcEnv) batchSource(t *testing.T, name string) Source {
	t.Helper()
	return Source{Type: SourceLocalCopy, Ref: e.skillDir(t, name, map[string]string{
		".apm/skills/a/SKILL.md": "a one",
		"skills/b/SKILL.md":      "b one",
		"c/SKILL.md":             "c one",
	})}
}

func selection(t *testing.T, names ...string) SkillSelection {
	t.Helper()
	sel, err := ParseSkillSelection(names)
	if err != nil {
		t.Fatal(err)
	}
	return sel
}

func TestInstall_ABatchIsOneRecordPerSkill(t *testing.T) {
	t.Parallel()
	e := newSvcEnv(t, true)
	fetches := 0
	e.svc.Fetchers[SourceLocalCopy] = countFetches{e.svc.Fetchers[SourceLocalCopy], &fetches}
	src := e.batchSource(t, "pkg")
	res, err := e.svc.Install(InstallRequest{Source: src, Skills: selection(t, "c", "a", "b"), Targets: on(tClaude, tCodex)})
	clean(t, "the batch", res.Reconcile, err)
	if fetches != 1 {
		t.Errorf("fetched %d times, want 1", fetches)
	}
	var got []SkillID
	for _, sk := range res.Skills {
		got = append(got, sk.ID)
		if !sk.Fetched || sk.Rev == "" || !slices.Equal(sk.Targets, on(tClaude, tCodex)) {
			t.Errorf("%s = %+v", sk.ID, sk)
		}
	}
	if !slices.Equal(got, ids("c", "a", "b")) {
		t.Errorf("installed %v, want the flag order", got)
	}

	one := newSvcEnv(t, true)
	for _, sub := range []string{"c", ".apm/skills/a", "skills/b"} {
		s := Source{Type: SourceLocalCopy, Ref: one.batchSource(t, "pkg").Ref, Subpath: sub}
		r, err := one.svc.Install(InstallRequest{Source: s, Targets: on(tClaude, tCodex)})
		clean(t, "one subpath", r.Reconcile, err)
	}
	rel := func(env svcEnv, text string) string {
		return strings.NewReplacer(env.home, "<home>", env.src, "<src>", `\\`, "/").Replace(text)
	}
	norm := func(env svcEnv) Config {
		cfg := env.config(t)
		for id, sk := range cfg.Skills {
			sk.Source.Ref = rel(env, sk.Source.Ref)
			cfg.Skills[id] = sk
		}
		return cfg
	}
	if a, b := norm(e), norm(one); !reflect.DeepEqual(a, b) {
		t.Errorf("a batch and one install per subpath give different configs:\n%+v\n%+v", a, b)
	}
	for id, sk := range e.state(t).Skills {
		other := one.state(t).Skills[id]
		if sk.ActiveRev != other.ActiveRev || sk.SourceSubpath != other.SourceSubpath || rel(e, sk.SourceRefResolved) != rel(one, other.SourceRefResolved) {
			t.Errorf("%s: batch %+v, one by one %+v", id, sk, other)
		}
	}
	if _, err := e.svc.Uninstall("a", false); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"b", "c"} {
		if got := readSkill(t, e.target(tClaude, id)); got != id+" one" {
			t.Errorf("uninstall a changed %s: %q", id, got)
		}
	}
}

func TestInstall_ARefusedBatchChangesNothing(t *testing.T) {
	t.Parallel()
	e := newSvcEnv(t, true)
	src := e.batchSource(t, "pkg")
	other := e.batchSource(t, "other")
	e.install(t, Source{Type: SourceLocalCopy, Ref: other.Ref, Subpath: "skills/b"}, "", tClaude)
	e.edit(t, func(c *Config) { c.Groups["g"] = GroupConfig{} })
	for name, req := range map[string]InstallRequest{
		"the second skill from another source": {Source: src, Skills: selection(t, "a", "b"), Targets: on(tClaude)},
		"an unknown skill":                     {Source: src, Skills: selection(t, "a", "nope"), Targets: on(tClaude)},
		"a group that is not there":            {Source: src, Skills: selection(t, "a", "c"), Group: "nope"},
		"one id twice":                         {Source: src, Skills: selection(t, "a", "c"), Name: "x", Targets: on(tClaude)},
	} {
		before, home := files(t, e), homeSnapshot(e.home)
		if _, err := e.svc.Install(req); err == nil {
			t.Errorf("%s: Install succeeded", name)
		}
		if files(t, e) != before {
			t.Errorf("%s: config.yaml or state.json changed", name)
		}
		if got := homeSnapshot(e.home); !mapsEqual(got, home) {
			t.Errorf("%s: HOME changed: %v", name, diffKeys(got, home))
		}
	}
}
