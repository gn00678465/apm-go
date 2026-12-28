package main

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

type nestedProject struct {
	*dryRunProject
	commits []string
}

const nestedCatalog = "apm_modules/acme/remote/mk"

func newNestedProject(t *testing.T, renamed bool) *nestedProject {
	t.Helper()
	const catalog = `{"name":"mk","owner":{"name":"o"},"plugins":[{"name":"demo","source":"./one"}]}`
	dry, repo, first := gitDryRunProject(t, "    - acme/remote#main\n")
	p := &nestedProject{dryRunProject: dry, commits: []string{first}}
	for rel, text := range map[string]string{"mk/one/apm.yml": "name: one\nversion: 1.0.0\n", "mk/one/.apm/skills/one/SKILL.md": testSkillFile("one", "one"), "mk/marketplace.json": catalog} {
		p.commits = append(p.commits, commitChange(t, repo, rel, text))
	}
	p.install()
	p.declare(nestedCatalog, "demo")
	p.install()
	p.commits = append(p.commits, commitChange(t, repo, ".apm/agents/r.agent.md", testAgentFile("r", "second")))
	if renamed {
		p.commits = append(p.commits, commitChange(t, repo, "mk/marketplace.json", strings.Replace(catalog, "demo", "other", 1)))
	}
	return p
}

func (p *nestedProject) declare(catalog, plugin string) {
	p.t.Helper()
	p.write(map[string]string{"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude]\nmarketplaces:\n  - name: mk\n    source: " + filepath.ToSlash(filepath.Join(p.dir, filepath.FromSlash(catalog))) +
		"\ndependencies:\n  apm:\n    - acme/remote#main\n    - name: " + plugin + "\n      marketplace: mk\n"})
}

func (p *nestedProject) named(text string) string {
	for i, commit := range p.commits {
		name := "<commit " + strconv.Itoa(i) + ">"
		text = strings.ReplaceAll(strings.ReplaceAll(text, commit, name), commit[:8], name)
	}
	return strings.ReplaceAll(text, filepath.ToSlash(p.dir), "<project>")
}

func (p *nestedProject) files() map[string]string {
	files := p.result()
	for path, text := range files {
		if files[path] = p.named(text); strings.HasPrefix(path, "proj/acme/") {
			delete(files, path)
		}
	}
	return files
}

func (p *nestedProject) backups() []string {
	p.t.Helper()
	left, err := filepath.Glob(filepath.Join(p.dir, "apm_modules", ".apm-*"))
	if err != nil {
		p.t.Fatal(err)
	}
	return left
}

func (p *nestedProject) goesOnAs(whole *nestedProject, runs ...[]string) {
	p.t.Helper()
	for _, args := range runs {
		want, got := whole.run(args...), p.run(args...)
		if got.code != want.code {
			p.t.Fatalf("%v after the stop: exit %d, want %d as with no stop\n%s\nwith no stop:\n%s", args, got.code, want.code, got.text(), want.text())
		}
		if left := p.backups(); len(left) > 0 {
			p.t.Errorf("%v left %q", args, left)
		}
		after, wanted := p.files(), whole.files()
		if len(args) > 1 && args[0] == "install" && args[1] != "--frozen" {
			otherPackages := func(path, _ string) bool { return strings.HasPrefix(path, "proj/.claude/agents/") }
			maps.DeleteFunc(after, otherPackages)
			maps.DeleteFunc(wanted, otherPackages)
		}
		sameResult(p.t, strings.Join(args, " ")+" after the stop", after, wanted)
	}
}

func TestStopped_MarketplaceInsideAReplacedPackage(t *testing.T) {
	t.Parallel()
	for _, renamed := range []bool{false, true} {
		for _, at := range []string{"new apm_modules/acme/remote", "new apm_modules/_local/one", "apm.lock.yaml"} {
			for _, next := range []string{"install", "update"} {
				t.Run("renamed "+strconv.FormatBool(renamed)+"/"+at+"/"+next, func(t *testing.T) {
					t.Parallel()
					whole, p := newNestedProject(t, renamed), newNestedProject(t, renamed)
					p.stopAt(at, "update")
					before := p.state()
					want, got := whole.run("update", "--dry-run"), p.run("update", "--dry-run")
					if got.code != 0 || p.named(got.text()) != whole.named(want.text()) {
						t.Errorf("update --dry-run after the stop: exit %d\n%s\nwith no stop:\n%s", got.code, got.text(), want.text())
					}
					p.sameState("update --dry-run", before)
					p.goesOnAs(whole, []string{next}, []string{next}, []string{"install", "--frozen"})
					p.noTemporaryFiles("the runs after the stop")
				})
			}
		}
	}
}

func TestStopped_RestoreIsStoppedAgain(t *testing.T) {
	t.Parallel()
	whole := newNestedProject(t, true)
	whole.must("install")
	for n := 1; ; n++ {
		p := newNestedProject(t, true)
		p.stopAt("apm.lock.yaml", "update")
		res, err := runChild(p.dir, p.home, append([]string{childStopEnv + "=" + childModuleStep + strconv.Itoa(n)}, p.env...), "install")
		if err != nil {
			t.Fatal(err)
		}
		if res.code != 9 {
			if res.code != 0 || n < 5 {
				t.Fatalf("the install was stopped %d times, then ended with exit %d\n%s", n-1, res.code, res.text())
			}
			return
		}
		p.must("install")
		sameResult(t, "install after the restore was stopped at "+strconv.Itoa(n), p.files(), whole.files())
		if left := p.backups(); len(left) > 0 {
			t.Errorf("stopped at %d: %q is left", n, left)
		}
	}
}

func TestStopped_MarketplaceThatCannotBeResolved(t *testing.T) {
	t.Parallel()
	for name, broken := range map[string][2]string{"no marketplace": {"missing", "demo"}, "no plugin": {nestedCatalog, "nothing"}} {
		for _, command := range []string{"install", "update"} {
			t.Run(name+"/"+command, func(t *testing.T) {
				t.Parallel()
				whole, p := newNestedProject(t, true), newNestedProject(t, true)
				remote := func(p *nestedProject) map[string]string {
					return below(p.files(), "proj/apm_modules/acme/remote/")
				}
				want := remote(p)
				p.stopAt("apm.lock.yaml", "update")
				p.write(map[string]string{"apm_modules/personal/NOTE": "mine"})
				p.declare(broken[0], broken[1])
				lock := p.files()["proj/apm.lock.yaml"]
				for range 2 {
					if res := p.run(command); res.code != 1 || strings.Contains(res.text(), " ! ") {
						t.Fatalf("%s: exit %d\n%s", command, res.code, res.text())
					}
					if len(p.backups()) != 1 {
						t.Fatalf("the backup is not there: %q", p.backups())
					}
					if got := remote(p); !maps.Equal(got, want) {
						t.Errorf("acme/remote is not what the lock records:\n%v\nwant\n%v", slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want)))
					}
				}
				if p.files()["proj/apm.lock.yaml"] != lock {
					t.Error("the lock changed")
				}
				p.declare(nestedCatalog, "demo")
				whole.write(map[string]string{"apm_modules/personal/NOTE": "mine"})
				p.goesOnAs(whole, []string{command})
			})
		}
	}
}

func TestStopped_DamagedRecordIsNamedOnce(t *testing.T) {
	t.Parallel()
	p := newNestedProject(t, false)
	p.stopAt("apm.lock.yaml", "update")
	damaged := filepath.Join(p.backups()[0], "99", "content", "NOTE")
	writeTestFile(t, damaged, "mine")
	for range 2 {
		res := p.run("install")
		if n := strings.Count(res.text(), "nothing was put back or removed for"); n != 1 || res.code != 0 {
			t.Errorf("the damaged record is named %d times, want once\n%s", n, res.text())
		}
		if got := readTestFile(t, damaged); got != "mine" {
			t.Errorf("NOTE is %q", got)
		}
	}
}

func below(files map[string]string, dir string) map[string]string {
	out := map[string]string{}
	for path, text := range files {
		if strings.HasPrefix(path, dir) {
			out[path] = text
		}
	}
	return out
}

func TestStopped_PathsReadBeforeTheRestore(t *testing.T) {
	t.Parallel()
	const kit = "./apm_modules/acme/remote/mk/one"
	for name, tc := range map[string]struct {
		deps string
		next [][]string
	}{
		"a plugin given to install":      {"", [][]string{{"install", "demo@mk"}, {"install", "demo@mk", "--skill", "one"}}},
		"a local path given to install":  {"", [][]string{{"install", kit}}},
		"a local path apm.yml declares":  {"    - " + kit + "\n", [][]string{{"install"}, {"update"}}},
		"a registered local marketplace": {"registered", [][]string{{"install", "demo@mk"}, {"install", "demo@mk", "--dev"}}},
	} {
		for _, next := range tc.next {
			t.Run(name+"/"+strings.Join(next, " "), func(t *testing.T) {
				t.Parallel()
				setup := func() *nestedProject {
					p := newNestedProject(t, true)
					manifest := readTestFile(t, filepath.Join(p.dir, "apm.yml"))
					head, _, _ := strings.Cut(manifest, "    - name: demo\n")
					if tc.deps == "registered" {
						p.must("marketplace", "add", filepath.Join(p.dir, filepath.FromSlash(nestedCatalog)), "--name", "mk")
						_, rest, _ := strings.Cut(head, "dependencies:")
						head = "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:" + rest
					} else {
						head += tc.deps
					}
					p.write(map[string]string{"apm.yml": head})
					p.must("install")
					return p
				}
				for _, at := range []string{"new apm_modules/acme/remote", "apm.lock.yaml"} {
					whole, p := setup(), setup()
					p.stopAt(at, "update")
					p.goesOnAs(whole, next, []string{"install"})
				}
			})
		}
	}
}

func TestStopped_UndecidedPackageInsideOneThatIsPutBack(t *testing.T) {
	outer := filepath.FromSlash("apm_modules/acme/remote")
	inner := filepath.Join(outer, "skills", "x")
	for _, had := range []bool{false, true} {
		t.Run("the old directory has it "+strconv.FormatBool(had), func(t *testing.T) {
			chdirTemp(t)
			useLocalGitRemotes(t)
			s := stoppedPackages(t)["git"]
			copyDirectory(t, s.before, outer)
			if had {
				writeTestFile(t, filepath.Join(outer, "skills", "x", "old"), "old")
			}
			want := digestOf(t, outer)
			r := replacedModules{}
			write := func(from, extra string) func(string) error {
				return func(into string) error {
					copyDirectory(t, from, into)
					writeTestFile(t, filepath.Join(into, extra), extra)
					return nil
				}
			}
			if err := r.place(outer, write("git-after", "skills/x/new")); err != nil {
				t.Fatal(err)
			}
			if err := r.place(inner, write("plain-after", "inner")); err != nil {
				t.Fatal(err)
			}
			if err := recoverDecided(s.declared, s.lock); err != nil {
				t.Fatal(err)
			}
			if got := digestOf(t, outer); got != want {
				t.Error("acme/remote is not put back before the marketplaces are read")
			}
			if err := recoverStopped(s.declared, s.lock); err != nil {
				t.Fatal(err)
			}
			if got := digestOf(t, outer); got != want {
				t.Error("acme/remote is not what it was before the command that was stopped")
			}
			left, err := os.ReadDir("apm_modules")
			if err != nil || len(left) != 1 {
				t.Errorf("apm_modules holds %v, %v", left, err)
			}
		})
	}
}
