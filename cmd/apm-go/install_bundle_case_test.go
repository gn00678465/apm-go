package main

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/localbundle"
	"github.com/apm-go/apm/internal/lockfile"
)

func foldsCase(t *testing.T) bool {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := os.Stat(filepath.Join(dir, "A"))
	return err == nil
}

func (b staleBox) recordsOf(t *testing.T, f string) (files []string, bundles bool) {
	t.Helper()
	for _, r := range b.recorded(t) {
		if strings.EqualFold(r, f) {
			files = append(files, r)
			bundles = bundles || b.lock(t).LocalBundleFiles[r]
		}
	}
	return files, bundles
}

func (b staleBox) checkCommandsPass(t *testing.T, f, content string) {
	t.Helper()
	for _, args := range [][]string{{"install", "--frozen"}, {"audit"}, {"install"}, {"update"}, {"install", "--frozen"}, {"audit"}} {
		out := b.run(t, args...)
		if got := b.read(t, f); got != content {
			t.Errorf("%v: %s = %q, want %q", args, f, got, content)
		}
		if strings.Contains(out, "Cleaned") || strings.Contains(out, "keeping") {
			t.Errorf("%v:\n%s", args, out)
		}
		if files, _ := b.recordsOf(t, f); len(files) != 1 {
			t.Errorf("%v: the lock records %q", args, files)
		}
	}
}

var caseFiles = map[string]struct{ upper, lower, upperRecord, record string }{
	"agent":       {"agents/REV.md", "agents/rev.md", ".claude/agents/REV.md", ".claude/agents/rev.md"},
	"instruction": {"instructions/TS.instructions.md", "instructions/ts.instructions.md", ".claude/rules/TS.md", ".claude/rules/ts.md"},
	"skill":       {"skills/SK/SKILL.md", "skills/sk/SKILL.md", ".claude/skills/SK/SKILL.md", ".claude/skills/sk/SKILL.md"},
	"skill file":  {"skills/k/REF.md", "skills/k/ref.md", ".claude/skills/k/REF.md", ".claude/skills/k/ref.md"},
}

const (
	caseOne = "---\nname: n\ndescription: d\n---\nONE\n"
	caseTwo = "---\nname: n\ndescription: d\n---\nTWO\n"
)

func casePrimitive(kind, content string) string {
	if kind == "instruction" {
		_, content, _ = strings.Cut(content, "d\n---\n")
	}
	return content
}

func caseSkill(files map[string]string) map[string]string {
	for f := range files {
		if dir, ok := strings.CutSuffix(f, "/skills/k/REF.md"); ok {
			files[dir+"/skills/k/SKILL.md"] = caseOne
		} else if dir, ok := strings.CutSuffix(f, "/skills/k/ref.md"); ok {
			files[dir+"/skills/k/SKILL.md"] = caseOne
		}
	}
	return files
}

func (b staleBox) bundleWith(t *testing.T, dir, rel, content string) string {
	t.Helper()
	files := map[string]string{}
	for f, text := range caseSkill(map[string]string{"/" + rel: content}) {
		files[strings.TrimPrefix(f, "/")] = text
	}
	return b.packAs(t, dir, "bun", files)
}

func TestBundleCase_NewVersionOfTheBundle(t *testing.T) {
	t.Parallel()
	folds := foldsCase(t)
	for kind, f := range caseFiles {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			b := newStaleBox(t, map[string]string{"proj/apm.yml": "name: p\nversion: 1.0.0\ntargets: [claude]\n"})
			one, two := casePrimitive(kind, caseOne), casePrimitive(kind, caseTwo)
			b.run(t, "install", b.bundleWith(t, "v1", f.upper, one))
			if out := b.run(t, "install", b.bundleWith(t, "v2", f.lower, two)); strings.Contains(out, "keeping") {
				t.Errorf("a file of the bundle is taken for the user's:\n%s", out)
			}
			if !folds {
				if files, _ := b.recordsOf(t, f.record); !slices.Equal(files, []string{f.upperRecord, f.record}) || b.read(t, f.upperRecord) != one {
					t.Errorf("the lock records %q, %s = %q", files, f.upperRecord, b.read(t, f.upperRecord))
				}
				return
			}
			if files, bundles := b.recordsOf(t, f.record); !slices.Equal(files, []string{f.record}) || !bundles {
				t.Errorf("the lock records %q, for the bundle: %v", files, bundles)
			}
			b.checkCommandsPass(t, f.record, two)
		})
	}
}

func TestBundleCase_StagedInstructions(t *testing.T) {
	t.Parallel()
	const staged = "apm_modules/bun/.apm/instructions/ts.instructions.md"
	folds := foldsCase(t)
	for name, tt := range map[string]struct {
		bundle, file, old string
		separate          []string
	}{
		"file":        {"bun", "TS", "apm_modules/bun/.apm/instructions/TS.instructions.md", []string{"ONE\n", "TWO\n"}},
		"bundle name": {"BUN", "ts", "apm_modules/BUN/.apm/instructions/ts.instructions.md", []string{"ONE\n"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newStaleBox(t, map[string]string{"proj/apm.yml": "name: p\nversion: 1.0.0\ntargets: [codex]\n"})
			b.run(t, "install", b.packAs(t, "v1", tt.bundle, map[string]string{"instructions/" + tt.file + ".instructions.md": "ONE\n"}))
			if out := b.run(t, "install", b.packAs(t, "v2", "bun", map[string]string{"instructions/ts.instructions.md": "TWO\n"})); strings.Contains(out, "keeping") {
				t.Errorf("output:\n%s", out)
			}
			want, compiled := []string{staged}, []string{"TWO\n"}
			if !folds {
				want, compiled = []string{tt.old, staged}, tt.separate
			}
			lock := b.lock(t)
			if !slices.Equal(lock.LocalStagedFiles, want) || !slices.Equal(slices.Sorted(maps.Keys(lock.LocalStagedHashes)), want) {
				t.Errorf("staged %q %v, want %q", lock.LocalStagedFiles, lock.LocalStagedHashes, want)
			}
			b.run(t, "compile")
			got := b.agentsMD(t)
			for _, body := range []string{"ONE\n", "TWO\n"} {
				if strings.Contains(got, body) != slices.Contains(compiled, body) {
					t.Errorf("AGENTS.md, want %q:\n%s", compiled, got)
				}
			}
			b.run(t, "install")
			b.run(t, "install", "--frozen")
		})
	}
}

func TestBundleCase_ProjectOrPackageTakesTheFile(t *testing.T) {
	t.Parallel()
	folds := foldsCase(t)
	for kind, f := range caseFiles {
		for _, src := range []string{"proj", "dep"} {
			for name, content := range map[string]string{"other content": caseTwo, "same content": caseOne} {
				t.Run(kind+"/"+src+"/"+name, func(t *testing.T) {
					t.Parallel()
					b := newStaleBox(t, map[string]string{
						"proj/apm.yml": ownerManifest, "dep/apm.yml": "name: dep\nversion: 1.0.0\n",
						"dep/.apm/instructions/dep.instructions.md": "DEP\n",
					})
					one, own := casePrimitive(kind, caseOne), casePrimitive(kind, content)
					b.run(t, "install", b.bundleWith(t, "v1", f.lower, one))
					source := src + "/.apm/" + f.upper
					b.write(t, caseSkill(map[string]string{source: own}))
					out := b.run(t, "install")
					if strings.Contains(out, "Cleaned") || strings.Contains(out, "keeping") || strings.Contains(out, "skipped") {
						t.Errorf("install:\n%s", out)
					}
					if !folds {
						if b.read(t, f.record) != one || b.read(t, f.upperRecord) != own || !b.lock(t).LocalBundleFiles[f.record] {
							t.Errorf("%s = %q, %s = %q", f.record, b.read(t, f.record), f.upperRecord, b.read(t, f.upperRecord))
						}
						return
					}
					if files, bundles := b.recordsOf(t, f.record); !slices.Equal(files, []string{f.upperRecord}) || bundles {
						t.Errorf("the lock records %q, for the bundle: %v", files, bundles)
					}
					b.checkCommandsPass(t, f.upperRecord, own)

					if err := os.RemoveAll(filepath.Join(b.root, filepath.FromSlash(source))); err != nil {
						t.Fatal(err)
					}
					if kind == "skill" {
						if err := os.RemoveAll(filepath.Join(b.root, src, ".apm", "skills")); err != nil {
							t.Fatal(err)
						}
					}
					b.run(t, "install")
					if _, err := os.Stat(b.path(f.record)); !os.IsNotExist(err) {
						t.Errorf("the file of the removed source is still there: %v", err)
					}
					b.run(t, "install", "../v1/build/bun-1.0.0")
					if got := b.read(t, f.record); got != one {
						t.Errorf("install of the bundle: %q", got)
					}
					b.run(t, "install", "--frozen")
				})
			}
		}
	}
}

func TestBundleCase_ForceTakesTheFileOfTheProjectOrPackage(t *testing.T) {
	t.Parallel()
	if !foldsCase(t) {
		t.Skip("the file system tells the two names apart")
	}
	for kind, f := range caseFiles {
		for _, src := range []string{"proj", "dep"} {
			t.Run(kind+"/"+src, func(t *testing.T) {
				t.Parallel()
				one, own := casePrimitive(kind, caseOne), casePrimitive(kind, caseTwo)
				b := newStaleBox(t, caseSkill(map[string]string{
					"proj/apm.yml": ownerManifest, "dep/apm.yml": "name: dep\nversion: 1.0.0\n",
					"dep/.apm/instructions/dep.instructions.md": "DEP\n",
					src + "/.apm/" + f.upper:                    own,
				}))
				b.run(t, "install")
				bundle := b.bundleWith(t, "v1", f.lower, one)
				if out := b.run(t, "install", bundle); !strings.Contains(out, keptLine(f.record)) || b.read(t, f.record) != own {
					t.Errorf("%s = %q\n%s", f.record, b.read(t, f.record), out)
				}
				b.run(t, "install", "--frozen")

				b.run(t, "install", bundle, "--force")
				if files, bundles := b.recordsOf(t, f.record); !slices.Equal(files, []string{f.record}) || !bundles || b.read(t, f.record) != one {
					t.Errorf("--force: the lock records %q, for the bundle: %v; the file is %q", files, bundles, b.read(t, f.record))
				}
				b.run(t, "install", "--frozen")
				b.run(t, "audit")

				b.run(t, "install")
				if files, bundles := b.recordsOf(t, f.record); !slices.Equal(files, []string{f.upperRecord}) || bundles {
					t.Errorf("the next install: the lock records %q, for the bundle: %v", files, bundles)
				}
				b.checkCommandsPass(t, f.upperRecord, own)
			})
		}
	}
}

func TestBundleCase_TwoFilesOfTheBundle(t *testing.T) {
	t.Parallel()
	folds := foldsCase(t)
	b := newStaleBox(t, map[string]string{"proj/apm.yml": "name: p\nversion: 1.0.0\ntargets: [claude]\n"})
	b.write(t, map[string]string{
		"b/plugin.json": `{"name": "b", "version": "1.0.0"}`, "b/instructions/TS.md": "ONE\n", "b/instructions/ts.instructions.md": "TWO\n",
	})
	out := b.run(t, "install", "../b")
	want := []string{".claude/rules/TS.md"}
	if !folds {
		want = append(want, ".claude/rules/ts.md")
	}
	if got, _ := b.recordsOf(t, ".claude/rules/ts.md"); !slices.Equal(got, want) || b.read(t, want[0]) != "ONE\n" || strings.Contains(out, "another file of the bundle") != folds {
		t.Errorf("the lock records %q, want %q; TS.md = %q\n%s", got, want, b.read(t, want[0]), out)
	}
	b.run(t, "install", "--frozen")
}

func TestBundleCase_UninstallHandsOverNoBundleFile(t *testing.T) {
	if !foldsCase(t) {
		t.Skip("the file system tells the two names apart")
	}
	skill := map[string]string{"SKILL.md": caseOne, "REF.md": "OTHER\n"}
	files := map[string]string{
		"proj/apm.yml": "name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - ../dep\n    - ../other\n",
		"dep/apm.yml":  "name: dep\nversion: 1.0.0\n", "other/apm.yml": "name: other\nversion: 1.0.0\n",
		"other/.apm/instructions/o.instructions.md": "O\n",
		"dep/.apm/skills/k/SKILL.md":                caseTwo,
	}
	for f, content := range skill {
		files["other/.apm/skills/k/"+f] = content
	}
	b := newStaleBox(t, files)
	b.run(t, "install")
	b.run(t, "install", b.bundleWith(t, "v1", "skills/k/ref.md", "BUNDLE\n"))
	const ref = ".claude/skills/k/ref.md"
	b.run(t, "uninstall", "../dep")
	if got, bundles := b.recordsOf(t, ref); !slices.Equal(got, []string{ref}) || !bundles || b.read(t, ref) != "BUNDLE\n" {
		t.Errorf("the lock records %q, for the bundle: %v; the file is %q", got, bundles, b.read(t, ref))
	}
	b.run(t, "install", "--frozen")
}

func TestBundleCase_LockTakesTheNewNames(t *testing.T) {
	if !foldsCase(t) {
		t.Skip("the file system tells the two names apart")
	}
	const agent, staged = ".claude/agents/rev.md", "apm_modules/bun/.apm/instructions/ts.instructions.md"
	oldAgent, oldStaged := ".claude/agents/REV.md", "apm_modules/bun/.apm/instructions/TS.instructions.md"
	t.Chdir(t.TempDir())
	for _, f := range []string{agent, staged} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(f), 0o755), os.WriteFile(f, []byte("x\n"), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	lock := func(agent, staged string) *lockfile.Lockfile {
		return &lockfile.Lockfile{
			LocalDeployedFiles: []string{agent}, LocalDeployedHashes: map[string]string{agent: "h1"},
			LocalBundleFiles: map[string]bool{agent: true}, PathTargets: map[string]string{agent: "claude"},
			LocalStagedFiles: []string{staged}, LocalStagedHashes: map[string]string{staged: "h2"},
		}
	}
	got := lock(oldAgent, oldStaged)
	useBundleNames(got, &localbundle.IntegrateResult{Files: []string{agent}, Staged: []string{staged}})
	if want := lock(agent, staged); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestBundleCase_SkillsDirectoryInUpperCase(t *testing.T) {
	t.Parallel()
	const dir = ".claude/skills/sk/"
	folds := foldsCase(t)
	for _, owned := range []bool{false, true} {
		t.Run(map[bool]string{false: "the bundle alone", true: "both"}[owned], func(t *testing.T) {
			t.Parallel()
			b := newOwnerBox(t, map[string]string{
				"upper/plugin.json": "{\"name\": \"upper\", \"version\": \"1.0.0\"}\n", "upper/SKILLS/sk/ref/a.md": "REF\n",
				"proj/" + dir + "ref/a.md": "MINE\n",
			})
			if owned {
				b.write(t, map[string]string{"proj/" + dir + "SKILL.md": otherSkill, "proj/.apm/skills/sk/SKILL.md": otherSkill})
				b.run(t, "install")
			}
			out := b.run(t, "install", "../upper")
			if want := map[bool]string{false: "MINE\n", true: "REF\n"}[folds]; b.read(t, dir+"ref/a.md") != want || strings.Contains(out, "keeping") {
				t.Errorf("ref/a.md = %q, want %q\n%s", b.read(t, dir+"ref/a.md"), want, out)
			}
			if !folds {
				return
			}
			b.write(t, map[string]string{"proj/" + dir + "notes.md": "MINE\n", "proj/.apm/skills/sk/SKILL.md": otherSkill, "proj/.apm/skills/sk/notes.md": "THEIRS\n"})
			b.run(t, "install")
			b.checkCommandsPass(t, dir+"notes.md", "THEIRS\n")
			b.checkCommandsPass(t, dir+"ref/a.md", "REF\n")
		})
	}
}
