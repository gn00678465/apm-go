package main

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func keptLine(f string) string {
	return " ! keeping \"" + f + "\": a file with other content is there; run again with --force to overwrite it\n"
}

func TestBundleUser_FilesStayThroughEveryCommand(t *testing.T) {
	mine := map[string]string{
		".claude/agents/rev.agent.md": "MINE\n", ".claude/commands/do.md": "MINE\n",
		".claude/rules/ts.md": "MINE\n", ".claude/skills/sk/SKILL.md": "MINE\n",
	}
	files := map[string]string{"proj/.claude/skills/sk/notes.md": "NOTES\n"}
	for f, content := range mine {
		files["proj/"+f] = content
	}
	b := newOwnerBox(t, files)
	b.run(t, "install")
	out := b.run(t, "install", bundleArg)
	for f := range mine {
		if !strings.Contains(out, keptLine(f)) {
			t.Errorf("no warning about %s in:\n%s", f, out)
		}
	}
	if !strings.Contains(out, " + Installed 1 file(s) from local bundle "+bundleArg+" (4 skipped)\n") {
		t.Errorf("summary:\n%s", out)
	}
	check := func(step string) {
		t.Helper()
		for f, content := range mine {
			if got := b.read(t, f); got != content {
				t.Errorf("%s: %s = %q", step, f, got)
			}
		}
		if got := b.read(t, ".claude/skills/sk/notes.md"); got != "NOTES\n" {
			t.Errorf("%s: notes.md = %q", step, got)
		}
		b.checkBundle(t, step, map[string]string{".claude/skills/sk/ref/a.md": "REF\n"})
	}
	check("install of the bundle")
	for _, args := range [][]string{{"install"}, {"update"}, {"install", "--frozen"}, {"audit"}, {"uninstall", "../dep"}, {"install", "--frozen"}} {
		b.run(t, args...)
		check(strings.Join(args, " "))
	}

	b.run(t, "install", bundleArg, "--force")
	b.checkBundle(t, "--force", ownerBundleFiles)
	b.run(t, "install")
	b.checkBundle(t, "install after --force", ownerBundleFiles)
	b.run(t, "install", "--frozen")
}

func TestBundleUser_EveryFileKept(t *testing.T) {
	files := map[string]string{"proj/.claude/rules/ts.md": "MINE\n", "proj/.claude/skills/sk/SKILL.md": "MINE\n"}
	b := newBundleBox(t, "name: p\nversion: 1.0.0\ntargets: [claude]\n", files)
	before := b.files(t)
	want := keptLine(".claude/rules/ts.md") + keptLine(".claude/skills/sk/SKILL.md") + " i No files deployed from local bundle (2 skipped)\n"
	if out := b.run(t, "install", bundleArg); out != want {
		t.Errorf("output:\n%s\nwant:\n%s", out, want)
	}
	if got := b.files(t); !slices.Equal(got, before) {
		t.Errorf("files %v, want %v", got, before)
	}
}

func TestBundleUser_EditedBundleFileKeepsItsRecord(t *testing.T) {
	const agent, rule = ".claude/agents/rev.agent.md", ".claude/rules/ts.md"
	b := newOwnerBox(t, nil)
	b.run(t, "install")
	b.run(t, "install", bundleArg)
	hash := b.lock(t).LocalDeployedHashes[agent]
	next := b.repack(t, "next", map[string]string{
		"agents/rev.agent.md": "---\nname: rev\ndescription: d\n---\nAGENT TWO\n", "instructions/ts.instructions.md": "RULE TWO\n",
	})
	b.write(t, map[string]string{"proj/" + agent: "EDITED\n"})
	if out := b.run(t, "install", next); !strings.Contains(out, keptLine(agent)) || strings.Contains(out, keptLine(rule)) {
		t.Errorf("output:\n%s", out)
	}
	if b.read(t, agent) != "EDITED\n" || b.read(t, rule) != "RULE TWO\n" {
		t.Errorf("agent %q, rule %q", b.read(t, agent), b.read(t, rule))
	}
	lock := b.lock(t)
	if lock.LocalDeployedHashes[agent] != hash || !lock.LocalBundleFiles[agent] {
		t.Errorf("the edited file is recorded as %s of the bundle: %v, want the old hash %s", lock.LocalDeployedHashes[agent], lock.LocalBundleFiles[agent], hash)
	}
	if res := mustRunChild(t, b.path("."), filepath.Join(b.root, "home"), nil, "audit"); res.code != 1 || !strings.Contains(res.stdout+res.stderr, agent) {
		t.Errorf("audit: exit %d\n%s%s", res.code, res.stdout, res.stderr)
	}

	b.write(t, map[string]string{"proj/" + agent: "---\nname: rev\ndescription: d\n---\nAGENT TWO\n"})
	if out := b.run(t, "install", next); strings.Contains(out, "keeping") {
		t.Errorf("a file edited to the new content:\n%s", out)
	}
	b.run(t, "audit")
	b.run(t, "install", "--frozen")
}

func TestBundleUser_ProjectAndPackageKeepTheirFiles(t *testing.T) {
	const rule = ".claude/rules/ts.md"
	for _, src := range []string{"proj", "dep"} {
		t.Run(src, func(t *testing.T) {
			t.Parallel()
			b := newOwnerBox(t, map[string]string{src + "/.apm/instructions/ts.instructions.md": "RULE OF THE OTHER\n"})
			b.run(t, "install")
			if out := b.run(t, "install", bundleArg); !strings.Contains(out, keptLine(rule)) {
				t.Errorf("output:\n%s", out)
			}
			left := maps.Clone(ownerBundleFiles)
			delete(left, rule)
			for _, args := range [][]string{{"install", "--frozen"}, {"install"}, {"update"}, {"install", "--frozen"}} {
				if got := b.read(t, rule); got != "RULE OF THE OTHER\n" {
					t.Errorf("before %v: %q", args, got)
				}
				b.checkBundle(t, "before "+strings.Join(args, " "), left)
				b.run(t, args...)
			}
		})
	}
}

func TestBundleUser_MixedSkillDirectory(t *testing.T) {
	const skill, ref = ".claude/skills/sk/SKILL.md", ".claude/skills/sk/ref/a.md"
	for _, src := range []string{"proj", "dep"} {
		t.Run(src, func(t *testing.T) {
			t.Parallel()
			b := newOwnerBox(t, map[string]string{"proj/" + skill: "MINE\n"})
			b.run(t, "install")
			b.run(t, "install", bundleArg)
			left := maps.Clone(ownerBundleFiles)
			delete(left, skill)
			b.write(t, map[string]string{src + "/.apm/skills/sk/SKILL.md": "---\nname: sk\ndescription: d\n---\nOTHER\n", src + "/.apm/skills/sk/extra.md": "EXTRA\n"})
			for _, args := range [][]string{{"install"}, {"install", "--frozen"}, {"update"}, {"install", "--frozen"}} {
				out := b.run(t, args...)
				if got := b.read(t, skill); got != "MINE\n" {
					t.Fatalf("%v: SKILL.md = %q", args, got)
				}
				if args[0] == "install" && len(args) == 1 && !strings.Contains(out, " ! 1 file skipped -- local files exist, not managed by APM\n") {
					t.Errorf("%v:\n%s", args, out)
				}
				if _, err := os.Stat(b.path(".claude/skills/sk/extra.md")); !os.IsNotExist(err) {
					t.Errorf("%v: extra.md: %v", args, err)
				}
				b.checkBundle(t, strings.Join(args, " "), left)
			}

			b.run(t, "install", "--force")
			if got := b.read(t, skill); got != "---\nname: sk\ndescription: d\n---\nOTHER\n" {
				t.Errorf("--force: SKILL.md = %q", got)
			}
			b.run(t, "install", "--frozen")
			b.run(t, "install")
			b.checkBundle(t, "install after --force", left)

			b.write(t, map[string]string{"proj/" + skill: "MINE AGAIN\n"})
			if err := os.RemoveAll(filepath.Join(b.root, src, ".apm", "skills")); err != nil {
				t.Fatal(err)
			}
			b.run(t, "install")
			if got := b.read(t, skill); got != "MINE AGAIN\n" || b.read(t, ref) != "REF\n" {
				t.Errorf("after the other skill went: SKILL.md %q, a.md %q", got, b.read(t, ref))
			}
		})
	}
}

func TestBundleUser_FileWhereTheOtherSkillHasADirectory(t *testing.T) {
	b := newOwnerBox(t, nil)
	b.run(t, "install", bundleArg)
	b.write(t, map[string]string{
		"proj/.claude/skills/sk/extra":        "MINE\n",
		"proj/.apm/skills/sk/SKILL.md":        "---\nname: sk\ndescription: d\n---\nOTHER\n",
		"proj/.apm/skills/sk/extra/deep/x.md": "X\n",
	})
	for _, args := range [][]string{{"install"}, {"update"}, {"install", "--frozen"}} {
		out := b.run(t, args...)
		if args[0] == "install" && len(args) == 1 && !strings.Contains(out, " ! 1 file skipped -- local files exist, not managed by APM\n") || strings.Contains(out, "failed") {
			t.Errorf("%v:\n%s", args, out)
		}
		if got := b.read(t, ".claude/skills/sk/extra"); got != "MINE\n" {
			t.Errorf("%v: extra = %q", args, got)
		}
		b.checkBundle(t, strings.Join(args, " "), ownerBundleFiles)
	}
}

func TestBundleUser_DirectoryWhereTheOtherSkillHasAnEmptyFile(t *testing.T) {
	const mine = ".claude/skills/sk/empty/mine.md"
	b := newOwnerBox(t, nil)
	b.run(t, "install", bundleArg)
	b.write(t, map[string]string{
		"proj/" + mine:                 "MINE\n",
		"proj/.apm/skills/sk/SKILL.md": "---\nname: sk\ndescription: d\n---\nOTHER\n",
		"proj/.apm/skills/sk/empty":    "",
	})
	if out := b.run(t, "install"); !strings.Contains(out, " ! 1 file skipped -- local files exist, not managed by APM\n") || strings.Contains(out, "failed") {
		t.Errorf("output:\n%s", out)
	}
	if got := b.read(t, mine); got != "MINE\n" {
		t.Errorf("%s = %q", mine, got)
	}
	b.checkBundle(t, "install", ownerBundleFiles)
}

func TestBundleUser_FileInThePlaceOfTheSkillDirectory(t *testing.T) {
	const skill = ".claude/skills/sk"
	b := newOwnerBox(t, nil)
	b.run(t, "install", bundleArg)
	if err := os.RemoveAll(b.path(skill)); err != nil {
		t.Fatal(err)
	}
	b.write(t, map[string]string{
		"proj/" + skill:                "MINE\n",
		"proj/.apm/skills/sk/SKILL.md": "---\nname: sk\ndescription: d\n---\nOTHER\n",
	})
	for _, args := range [][]string{{"install"}, {"update"}, {"install"}} {
		out := b.run(t, args...)
		if got := b.read(t, skill); got != "MINE\n" || strings.Contains(out, "failed") {
			t.Errorf("%v: %s = %q\n%s", args, skill, got, out)
		}
	}
}

func TestBundleUser_SameFileOfTheProjectOrPackage(t *testing.T) {
	const rule = ".claude/rules/ts.md"
	for _, src := range []string{"proj", "dep"} {
		t.Run(src, func(t *testing.T) {
			t.Parallel()
			b := newOwnerBox(t, nil)
			data, err := os.ReadFile(filepath.Join(b.root, "pub", ".apm", "instructions", "ts.instructions.md"))
			if err != nil {
				t.Fatal(err)
			}
			b.write(t, map[string]string{src + "/.apm/instructions/ts.instructions.md": string(data)})
			b.run(t, "install")
			if out := b.run(t, "install", bundleArg); strings.Contains(out, "keeping") {
				t.Errorf("output:\n%s", out)
			}
			b.checkBundle(t, "install of the bundle", ownerBundleFiles)
			b.run(t, "install", "--frozen")

			left := maps.Clone(ownerBundleFiles)
			delete(left, rule)
			b.run(t, "install")
			b.checkBundle(t, "install", left)
			b.run(t, "install", "--frozen")
			before := b.files(t)
			b.run(t, "install")
			if got := b.files(t); !slices.Equal(got, before) {
				t.Errorf("the second install changed files:\n%v\nwant:\n%v", got, before)
			}
		})
	}
}
