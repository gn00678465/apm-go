package main

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
)

func keptLine(f string) string {
	return " ! keeping \"" + f + "\": a file with other content is there; run again with --force to overwrite it\n"
}

func TestBundleUser_FilesStayThroughEveryCommand(t *testing.T) {
	t.Parallel()
	mine := map[string]string{
		".claude/agents/rev.md": "MINE\n", ".claude/commands/do.md": "MINE\n",
		".claude/rules/ts.md": "MINE\n",
	}
	const skill = ".claude/skills/sk/SKILL.md"
	files := map[string]string{"proj/.claude/skills/sk/notes.md": "NOTES\n", "proj/" + skill: "MINE\n"}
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
	if !strings.Contains(out, " + Installed 2 file(s) from local bundle "+bundleArg+" (3 skipped)\n") || strings.Contains(out, skill) {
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
		b.checkBundle(t, step, map[string]string{skill: ownerBundleFiles[skill], ".claude/skills/sk/ref/a.md": "REF\n"})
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
	t.Parallel()
	files := map[string]string{"proj/.claude/rules/ts.md": "MINE\n", "proj/.claude/agents/rev.md": "MINE\n"}
	b := newBundleBox(t, "name: p\nversion: 1.0.0\ntargets: [claude]\n", files)
	next := b.repack(t, "next", map[string]string{
		"agents/rev.agent.md": ownerBundleFiles[".claude/agents/rev.md"], "instructions/ts.instructions.md": bundleRuleSource,
	})
	before := b.files(t)
	want := keptLine(".claude/agents/rev.md") + keptLine(".claude/rules/ts.md") + " i No files deployed from local bundle (2 skipped)\n"
	if out := b.run(t, "install", next); out != want {
		t.Errorf("output:\n%s\nwant:\n%s", out, want)
	}
	if got := b.files(t); !slices.Equal(got, before) {
		t.Errorf("files %v, want %v", got, before)
	}
}

func TestBundleUser_EditedBundleFileKeepsItsRecord(t *testing.T) {
	t.Parallel()
	const agent, rule = ".claude/agents/rev.md", ".claude/rules/ts.md"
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
	t.Parallel()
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

const otherSkill = "---\nname: sk\ndescription: d\n---\nOTHER\n"

func TestBundleUser_SkillFileIsWrittenOver(t *testing.T) {
	t.Parallel()
	const dir = ".claude/skills/sk/"
	for _, src := range []string{"proj", "dep"} {
		for _, records := range []string{"the bundle alone", "both", "the bundle's files are taken over"} {
			for _, command := range []string{"install", "update"} {
				t.Run(src+"/"+records+"/"+command, func(t *testing.T) {
					t.Parallel()
					b := newOwnerBox(t, nil)
					skill := map[string]string{src + "/.apm/skills/sk/SKILL.md": "---\nname: sk\ndescription: d\n---\nONE\n"}
					bundles := map[string]string{dir + "ref/a.md": "REF\n"}
					if records != "the bundle alone" {
						b.write(t, skill)
					}
					b.run(t, "install")
					b.run(t, "install", bundleArg)
					if records == "the bundle's files are taken over" {
						b.write(t, map[string]string{src + "/.apm/skills/sk/ref/a.md": "REF\n"})
						b.run(t, "install")
						bundles = nil
					}

					b.write(t, map[string]string{
						"proj/" + dir + "notes.md": "MINE\n", "proj/" + dir + "mine.md": "MINE\n",
						src + "/.apm/skills/sk/SKILL.md": otherSkill, src + "/.apm/skills/sk/notes.md": "THEIRS\n",
					})
					left := maps.Clone(ownerBundleFiles)
					delete(left, dir+"SKILL.md")
					delete(left, dir+"ref/a.md")
					maps.Copy(left, bundles)
					want := map[string]string{"SKILL.md": otherSkill, "notes.md": "THEIRS\n", "mine.md": "MINE\n", "ref/a.md": "REF\n"}
					for _, args := range [][]string{{command}, {command}, {"install", "--frozen"}, {"audit"}} {
						out := b.run(t, args...)
						if strings.Contains(out, "skipped") || strings.Contains(out, "keeping") || strings.Contains(out, "failed") {
							t.Errorf("%v:\n%s", args, out)
						}
						for f, content := range want {
							if got := b.read(t, dir+f); got != content {
								t.Errorf("%v: %s = %q, want %q", args, f, got, content)
							}
						}
						b.checkBundle(t, strings.Join(args, " "), left)
						if recorded := b.recorded(t); slices.Contains(recorded, dir+"mine.md") || !slices.Contains(recorded, dir+"notes.md") || !slices.Contains(recorded, dir+"SKILL.md") {
							t.Errorf("%v: the lock records %q", args, recorded)
						}
					}
				})
			}
		}
	}
}

func TestBundleUser_SkillDirectoryTheLockDoesNotRecord(t *testing.T) {
	t.Parallel()
	const mine = ".claude/skills/other/SKILL.md"
	b := newOwnerBox(t, map[string]string{"proj/" + mine: "MINE\n"})
	b.run(t, "install", bundleArg)
	b.write(t, map[string]string{"proj/.apm/skills/other/SKILL.md": otherSkill})
	for _, args := range [][]string{{"install"}, {"install"}, {"update"}, {"install", "--frozen"}, {"audit"}} {
		out := b.run(t, args...)
		if got := b.read(t, mine); got != "MINE\n" || slices.Contains(b.recorded(t), mine) {
			t.Errorf("%v: %s = %q\n%s", args, mine, got, out)
		}
		b.checkBundle(t, strings.Join(args, " "), ownerBundleFiles)
	}
}

func TestBundleUser_BundleWritesItsSkillFiles(t *testing.T) {
	t.Parallel()
	const file, note = ".claude/skills/sk/SKILL.md", ".claude/skills/sk/note.md"
	theirs := ownerBundleFiles[file]
	owned := func(src string) func(*testing.T, staleBox) {
		return func(t *testing.T, b staleBox) {
			b.write(t, map[string]string{src + "/.apm/skills/sk/SKILL.md": otherSkill})
			b.run(t, "install")
		}
	}
	linked := func(to string) func(*testing.T, staleBox) {
		return func(t *testing.T, b staleBox) {
			b.write(t, map[string]string{"proj/" + to: "LINKED\n"})
			link86(t, b.path(to), b.path(file))
		}
	}
	tests := []struct {
		name         string
		setup        func(*testing.T, staleBox)
		linked       string
		kept, unsafe bool
	}{
		{name: "a file of the user's", setup: func(t *testing.T, b staleBox) { b.write(t, map[string]string{"proj/" + file: "MINE\n"}) }},
		{name: "an edited file of the bundle", setup: func(t *testing.T, b staleBox) {
			b.run(t, "install", bundleArg)
			b.write(t, map[string]string{"proj/" + file: "EDITED\n"})
		}},
		{name: "a symlink in the skill", setup: linked(note), linked: note},
		{name: "a symlink in the target root", setup: linked(".claude/shared.md"), linked: ".claude/shared.md"},
		{name: "a symlink out of the project", setup: linked("../outside.md"), linked: "../outside.md", unsafe: true},
		{name: "a file of the project", setup: owned("proj"), kept: true},
		{name: "a file of a package", setup: owned("dep"), kept: true},
	}
	for _, tt := range tests {
		for _, force := range []bool{false, true} {
			t.Run(tt.name+"/force "+map[bool]string{false: "no", true: "yes"}[force], func(t *testing.T) {
				t.Parallel()
				b := newOwnerBox(t, nil)
				tt.setup(t, b)
				args := []string{"install", bundleArg}
				if force {
					args = append(args, "--force")
				}
				out := b.run(t, args...)
				written := !tt.unsafe && (!tt.kept || force)
				if strings.Contains(out, keptLine(file)) == (written || tt.unsafe) || strings.Contains(out, "(1 skipped)") == written || strings.Contains(out, "keeping") != (tt.kept && !force) {
					t.Errorf("output:\n%s", out)
				}
				info, err := os.Lstat(b.path(file))
				if err != nil || info.Mode().IsRegular() == tt.unsafe {
					t.Errorf("%s: %v, %v", file, info, err)
				}
				left := maps.Clone(ownerBundleFiles)
				content := theirs
				if !written {
					delete(left, file)
					content = map[bool]string{true: "LINKED\n", false: otherSkill}[tt.unsafe]
				}
				check := func(step string) {
					t.Helper()
					if got := b.read(t, file); got != content {
						t.Errorf("%s: %s = %q, want %q", step, file, got, content)
					}
					if tt.linked != "" && b.read(t, tt.linked) != "LINKED\n" {
						t.Errorf("%s: written through the symlink", step)
					}
					b.checkBundle(t, step, left)
				}
				check("install of the bundle")
				for _, args := range [][]string{{"install", "--frozen"}, {"audit"}} {
					b.run(t, args...)
					check(strings.Join(args, " "))
				}
				if tt.kept {
					content = otherSkill
					delete(left, file)
				}
				for _, args := range [][]string{{"install"}, {"update"}, {"install", "--frozen"}, {"audit"}} {
					b.run(t, args...)
					check("then " + strings.Join(args, " "))
				}
			})
		}
	}
}

func TestBundleUser_FileOrDirectoryInTheWayOfTheOtherSkill(t *testing.T) {
	t.Parallel()
	const dir = ".claude/skills/sk"
	tests := []struct{ name, there, ships string }{
		{"a file at a directory", dir + "/extra", "extra/deep/x.md"},
		{"a directory at a file", dir + "/extra/mine.md", "extra"},
		{"a file at the skill's directory", dir, "x.md"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			b := newOwnerBox(t, nil)
			b.run(t, "install", bundleArg)
			if tt.there == dir {
				if err := os.RemoveAll(b.path(dir)); err != nil {
					t.Fatal(err)
				}
			}
			b.write(t, map[string]string{"proj/" + tt.there: "MINE\n", "proj/.apm/skills/sk/SKILL.md": otherSkill, "proj/.apm/skills/sk/" + tt.ships: "X\n"})
			for _, args := range [][]string{{"install"}, {"update"}, {"install"}} {
				if out := b.run(t, args...); !strings.Contains(out, " ! deploy sk to claude failed: ") {
					t.Errorf("%v:\n%s", args, out)
				}
				if got := b.read(t, tt.there); got != "MINE\n" {
					t.Errorf("%v: %s = %q", args, tt.there, got)
				}
			}
		})
	}
}

func TestBundleUser_SameFileOfTheProjectOrPackage(t *testing.T) {
	t.Parallel()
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

func TestBundleUser_SkillWithRecordsOfTheProjectOrAPackage(t *testing.T) {
	t.Parallel()
	skill := func(text string) string { return "---\nname: sk\ndescription: d\n---\n" + text + "\n" }
	for _, roots := range [][2]string{{"claude", ".claude/skills/sk/"}, {"codex, copilot", ".agents/skills/sk/"}} {
		for _, src := range []string{"proj", "dep"} {
			for _, first := range []string{"bundle", "other"} {
				t.Run(roots[0]+"/"+src+"/"+first+" first", func(t *testing.T) {
					t.Parallel()
					sk := roots[1]
					b := newOwnerBox(t, map[string]string{
						"proj/apm.yml": strings.Replace(ownerManifest, "[claude]", "["+roots[0]+"]", 1),
					})
					addSkill := func() {
						b.write(t, map[string]string{src + "/.apm/skills/sk/SKILL.md": skill("OTHER"), src + "/.apm/skills/sk/own.md": "OWN\n"})
						b.run(t, "install")
					}
					if first == "other" {
						addSkill()
					}
					b.run(t, "install", bundleArg)
					if first == "bundle" {
						addSkill()
					}
					b.write(t, map[string]string{
						"proj/" + sk + "notes.md": "MINE\n",

						src + "/.apm/skills/sk/SKILL.md":  skill("OTHER TWO"),
						src + "/.apm/skills/sk/own.md":    "OWN TWO\n",
						src + "/.apm/skills/sk/notes.md":  "THEIRS\n",
						src + "/.apm/skills/sk/deep/x.md": "THEIRS\n",
						src + "/.apm/skills/sk/sub/n.md":  "NEW\n",
					})
					want := map[string]string{
						"SKILL.md": skill("OTHER TWO"), "own.md": "OWN TWO\n", "ref/a.md": "REF\n", "notes.md": "THEIRS\n", "deep/x.md": "THEIRS\n", "sub/n.md": "NEW\n",
					}
					for _, args := range [][]string{{"install"}, {"update"}, {"install", "--frozen"}, {"audit"}, {"install"}} {
						out := b.run(t, args...)
						for f, content := range want {
							if got := b.read(t, sk+f); got != content {
								t.Errorf("%v: %s = %q, want %q", args, f, got, content)
							}
						}
						if strings.Contains(out, "failed") || strings.Contains(out, "skipped") {
							t.Errorf("%v:\n%s", args, out)
						}
						if recorded := b.recorded(t); !slices.Contains(recorded, sk+"notes.md") || !slices.Contains(recorded, sk+"deep/x.md") || !slices.Contains(recorded, sk+"own.md") {
							t.Errorf("%v: the lock records %q", args, recorded)
						}
						if !b.lock(t).LocalBundleFiles[sk+"ref/a.md"] {
							t.Errorf("%v: the bundle lost ref/a.md", args)
						}
					}
				})
			}
		}
	}
}

func TestBundleUser_LinksInASkillWithRecordsOfTheProject(t *testing.T) {
	t.Parallel()
	const sk = ".claude/skills/sk/"
	b := newOwnerBox(t, nil)
	b.run(t, "install", bundleArg)
	b.write(t, map[string]string{"proj/.apm/skills/sk/SKILL.md": "---\nname: sk\ndescription: d\n---\nONE\n"})
	b.run(t, "install")

	b.write(t, map[string]string{
		"outside/notes.md": "MINE\n", "outside/dir/keep.md": "KEEP\n",
		"proj/.apm/skills/sk/SKILL.md": otherSkill, "proj/.apm/skills/sk/notes.md": "THEIRS\n",
	})
	link86(t, filepath.Join(b.root, "outside", "notes.md"), b.path(sk+"notes.md"))
	for _, args := range [][]string{{"install"}, {"install", "--frozen"}, {"audit"}, {"update"}} {
		out := b.run(t, args...)
		if got := b.read(t, sk+"SKILL.md"); got != otherSkill || strings.Contains(out, "failed") {
			t.Errorf("%v: SKILL.md = %q\n%s", args, got, out)
		}
		if info, err := os.Lstat(b.path(sk + "notes.md")); err != nil || !info.Mode().IsRegular() || b.read(t, sk+"notes.md") != "THEIRS\n" {
			t.Errorf("%v: notes.md: %v, %v", args, info, err)
		}
		if got := b.read(t, "../outside/notes.md"); got != "MINE\n" {
			t.Errorf("%v: outside/notes.md = %q", args, got)
		}
	}

	b.write(t, map[string]string{"proj/.apm/skills/sk/deep/x.md": "THEIRS\n"})
	link86(t, filepath.Join(b.root, "outside", "dir"), b.path(sk+"deep"))
	for _, args := range [][]string{{"install"}, {"update"}} {
		if out := b.run(t, args...); !strings.Contains(out, " ! deploy sk to claude failed: ") {
			t.Errorf("%v:\n%s", args, out)
		}
		if entries, err := os.ReadDir(filepath.Join(b.root, "outside", "dir")); err != nil || len(entries) != 1 {
			t.Errorf("%v: outside/dir holds %v (%v)", args, entries, err)
		}
	}
}

func (b staleBox) recorded(t *testing.T) []string {
	t.Helper()
	lock := b.lock(t)
	files := slices.Concat(lock.LocalDeployedFiles, lock.LocalStagedFiles)
	for _, dep := range lock.Dependencies {
		files = append(files, dep.DeployedFiles...)
	}
	return files
}

func TestBundleUser_StagedHashIsNoRecordOfADeployedFile(t *testing.T) {
	t.Parallel()
	const agent = ".claude/agents/rev.md"
	hash := lockfile.HashBytes([]byte("MINE\n"))
	for name, lock := range map[string]string{
		"hash alone":    "local_staged_file_hashes:\n  " + agent + ": " + hash + "\n",
		"listed":        "local_staged_files:\n- " + agent + "\nlocal_staged_file_hashes:\n  " + agent + ": " + hash + "\n",
		"deployed hash": "local_deployed_file_hashes:\n  " + agent + ": " + hash + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			b := newOwnerBox(t, map[string]string{"proj/" + agent: "MINE\n", "proj/apm.lock.yaml": "lockfile_version: '1'\ndependencies: []\n" + lock})
			if out := b.run(t, "install", bundleArg); !strings.Contains(out, keptLine(agent)) {
				t.Errorf("output:\n%s", out)
			}
			if got := b.read(t, agent); got != "MINE\n" {
				t.Errorf("%s = %q", agent, got)
			}
		})
	}
}

func TestBundleUser_StagedFileOfTheUser(t *testing.T) {
	t.Parallel()
	hash := lockfile.HashBytes([]byte("MINE\n"))
	b := newBundleBox(t, "name: p\nversion: 1.0.0\ntargets: [codex]\n", map[string]string{
		"proj/" + bundleStagedRule: "MINE\n",
		"proj/apm.lock.yaml":       "lockfile_version: '1'\ndependencies: []\nlocal_staged_file_hashes:\n  " + bundleStagedRule + ": " + hash + "\n",
	})
	if out := b.run(t, "install", bundleArg); !strings.Contains(out, keptLine(bundleStagedRule)) || b.read(t, bundleStagedRule) != "MINE\n" {
		t.Errorf("%s = %q\n%s", bundleStagedRule, b.read(t, bundleStagedRule), out)
	}
}
