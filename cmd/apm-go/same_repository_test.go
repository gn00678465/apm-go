package main

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
)

func monoPackage(name, deps string) map[string]string {
	files := packageWithAgent(name, name)
	if deps != "" {
		files["apm.yml"] += "dependencies:\n  apm:\n" + deps
	}
	return files
}

func monoFiles(packages map[string]string) map[string]string {
	files := map[string]string{}
	for dir, deps := range packages {
		for rel, body := range monoPackage(strings.ReplaceAll(dir, "/", "-"), deps) {
			files[dir+"/"+rel] = body
		}
	}
	return files
}

func monoProject(t *testing.T, deps string, packages map[string]string) (p *dryRunProject, remote, commit string) {
	t.Helper()
	p = newDryRunProject(t, map[string]string{"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n" + deps})
	remote = filepath.Join(p.dir, "acme", "mono")
	commit = subdirGitRepo(t, remote, monoFiles(packages))
	gitCmd(t, remote, "branch", "-M", "main")
	return p, remote, commit
}

func (p *dryRunProject) agents() string {
	p.t.Helper()
	entries, err := os.ReadDir(filepath.Join(p.dir, ".claude", "agents"))
	if err != nil && !os.IsNotExist(err) {
		p.t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, strings.TrimSuffix(e.Name(), ".md"))
	}
	slices.Sort(names)
	return strings.Join(names, " ")
}

func (p *dryRunProject) refuses(args []string, want ...string) {
	p.t.Helper()
	before := p.state()
	res := p.run(args...)
	if res.code != 1 {
		p.t.Errorf("%v exit = %d, want 1\n%s", args, res.code, res.text())
	}
	for _, w := range want {
		if !strings.Contains(res.text(), w) {
			p.t.Errorf("%v:\n%s\nlacks %q", args, res.text(), w)
		}
	}
	p.sameState(strings.Join(args, " "), before)
}

func TestSameRepository_EveryCommand(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, dep, ref string
		pinnedRef      bool
	}{
		{"parent", "    - git: parent\n      path: b\n", "", false},
		{"parent, branch", "    - git: parent\n      path: b\n", "main", false},
		{"path", "    - path: ../b\n", "", true},
		{"path as text", "    - ../b\n", "main", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := "    - acme/mono/a\n"
			if tc.ref != "" {
				root = "    - acme/mono/a#" + tc.ref + "\n"
			}
			p, remote, first := monoProject(t, root, map[string]string{"a": tc.dep, "b": "    - path: ./in\n", "b/in": ""})
			writeTestFile(t, filepath.Join(filepath.Dir(p.dir), "b", "apm.yml"), "name: disk\nversion: 1.0.0\n")
			writeTestFile(t, filepath.Join(p.dir, "b", "apm.yml"), "name: disk\nversion: 1.0.0\n")

			check := func(what, commit string) {
				t.Helper()
				if got := p.agents(); got != "a b b-in" {
					t.Errorf("%s deployed %q", what, got)
				}
				for key, by := range map[string]string{"acme/mono/a": "", "acme/mono/b": "acme/mono/a", "acme/mono/b/in": "acme/mono/b"} {
					row := subdirLockEntry(t, p.dir, key)
					want := tc.ref
					if key == "acme/mono/b" && tc.pinnedRef || key == "acme/mono/b/in" {
						want = commit
					}
					if row.ResolvedCommit != commit || row.ResolvedBy != by || row.ResolvedRef != want || !row.IsVirtual {
						t.Errorf("%s locked %s as %+v, want commit %s, ref %q, by %q", what, key, *row, commit, want, by)
					}
				}
			}
			p.install()
			check("install", first)
			if tree := p.run("deps", "tree"); tree.code != 0 || !strings.Contains(tree.stdout, "acme/mono/b") {
				t.Errorf("deps tree:\n%s", tree.text())
			}
			if res := p.run("compile"); res.code != 0 {
				t.Errorf("compile:\n%s", res.text())
			}

			second := commitChange(t, remote, "b/.apm/agents/b.agent.md", "---\nname: b\ndescription: d\n---\nsecond\n")
			restore := p.hideRemote("acme/mono")
			before := contentsOf(p.state())
			if res := p.run("install"); res.code != 0 || strings.Count(res.stdout, "(cached)") != 3 {
				t.Errorf("second install exit = %d\n%s", res.code, res.text())
			}
			p.sameContents("second install", before)
			restore()

			p.likeAFreshClone()
			lock := p.file("apm.lock.yaml")
			if res := p.run("install", "--frozen"); res.code != 0 {
				t.Fatalf("frozen install:\n%s", res.text())
			}
			check("frozen install", first)
			if p.file("apm.lock.yaml") != lock || strings.Contains(p.file(".claude/agents/b.md"), "second") {
				t.Error("frozen install moved off the lock")
			}
			p.likeAFreshClone()
			p.install()
			check("install of a fresh clone", first)

			if res := p.run("update", "--dry-run"); res.code != 0 || strings.Count(res.stdout, " ~ ") != 3 {
				t.Errorf("update --dry-run exit = %d\n%s", res.code, res.text())
			}
			p.agreesWithUpdate()
			check("update", second)
			if !strings.Contains(p.file(".claude/agents/b.md"), "second") {
				t.Error("update left the old file of the sibling")
			}
			p.updateChangesNothing()

			if res := p.run("uninstall", "acme/mono/a"); res.code != 0 {
				t.Fatalf("uninstall:\n%s", res.text())
			}
			if got := p.agents(); got != "" {
				t.Errorf("uninstall left %q", got)
			}
			for _, rel := range []string{"apm_modules/acme/mono", "apm.lock.yaml"} {
				if _, err := os.Lstat(filepath.Join(p.dir, filepath.FromSlash(rel))); !os.IsNotExist(err) {
					t.Errorf("uninstall left %s", rel)
				}
			}
		})
	}
}

func TestSameRepository_WholeRepositoryKeepsItsCheckout(t *testing.T) {
	t.Parallel()
	p, remote, first := monoProject(t, "    - acme/mono\n", map[string]string{"b": ""})
	commit := commitChange(t, remote, "apm.yml", "name: mono\nversion: 1.0.0\ndependencies:\n  apm:\n    - path: ./b\n")
	p.install()
	if got := p.locked("acme/mono/b"); got != commit || got == first {
		t.Errorf("locked %s, want %s", got, commit)
	}
	defer p.hideRemote("acme/mono")()
	before := contentsOf(p.state())
	if res := p.run("install"); res.code != 0 || strings.Count(res.stdout, "(cached)") != 2 {
		t.Errorf("second install exit = %d\n%s", res.code, res.text())
	}
	p.sameContents("second install", before)
}

func TestSameRepository_UninstallKeepsWhatAnotherPackageNames(t *testing.T) {
	t.Parallel()
	for name, dep := range map[string]string{"path": "    - path: ../b\n", "parent": "    - git: parent\n      path: b\n"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p, _, _ := monoProject(t, "    - acme/mono/a\n    - acme/mono/c\n", map[string]string{"a": dep, "b": "", "c": dep})
			p.install()
			if res := p.run("uninstall", "acme/mono/a"); res.code != 0 {
				t.Fatal(res.text())
			}
			if got := p.agents(); got != "b c" {
				t.Errorf("after the first uninstall: %q, want b and c", got)
			}
			if got := subdirLockEntry(t, p.dir, "acme/mono/b").ResolvedBy; got != "acme/mono/c" {
				t.Errorf("resolved_by = %q, want acme/mono/c", got)
			}
			if res := p.run("uninstall", "acme/mono/c"); res.code != 0 {
				t.Fatal(res.text())
			}
			if got := p.agents(); got != "" {
				t.Errorf("after the second uninstall: %q", got)
			}
		})
	}
}

func TestSameRepository_RefusalsChangeNothing(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, dep, want string }{
		{"outside", "path: ../../x", `"../../x"`},
		{"back in through its own name", "path: ../../mono/b", `"../../mono/b"`},
		{"backslashes", `path: ..\..\x`, "outside its repository"},
		{"absolute", "path: /srv/x", `"/srv/x"`},
		{"drive", "path: C:/x", `"C:/x"`},
		{"home", "path: ~/x", `"~/x"`},
		{"not there", "path: ../nope", "nope"},
		{"parent not there", "git: parent\n      path: nope", "nope"},
		{"parent outside", "git: parent\n      path: ../x", `"../x"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p, remote, _ := monoProject(t, "    - acme/mono/a\n", map[string]string{"a": "", "b": ""})
			writeTestFile(t, filepath.Join(p.dir, "x", "apm.yml"), "name: x\nversion: 1.0.0\n")
			bad := monoPackage("a", "    - "+tc.dep+"\n")["apm.yml"]
			good := p.file("acme/mono/a/apm.yml")
			commitChange(t, remote, "a/apm.yml", bad)
			p.refuses([]string{"install"}, "acme/mono", tc.want)

			commitChange(t, remote, "a/apm.yml", good)
			p.install()
			commitChange(t, remote, "a/apm.yml", bad)
			p.refuses([]string{"update"}, "acme/mono", tc.want)
			p.refuses([]string{"update", "--dry-run"}, "acme/mono", tc.want)
		})
	}
}

func TestSameRepository_NoRepositoryToReferTo(t *testing.T) {
	t.Parallel()
	const parent = "    - git: parent\n      path: b\n"
	commands := [][]string{{"install"}, {"install", "--frozen"}, {"update"}, {"update", "--dry-run"}}
	t.Run("project", func(t *testing.T) {
		t.Parallel()
		for _, section := range []string{"dependencies", "devDependencies"} {
			p := newDryRunProject(t, map[string]string{"b/apm.yml": "name: b\nversion: 1.0.0\n", "apm.yml": "name: p\nversion: 1.0.0\ntargets: [claude]\n" + section + ":\n  apm:\n" + parent})
			for _, args := range commands {
				p.refuses(args, "apm.yml", `"b"`, "git: parent")
			}
		}
	})
	t.Run("local package", func(t *testing.T) {
		t.Parallel()
		for dep, want := range map[string]string{parent: "local package", "    - path: ../b\n": "local dependencies are only allowed in the root project's apm.yml"} {
			p := newDryRunProject(t, map[string]string{
				"apm.yml":       "name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - ./lib/a\n",
				"lib/a/apm.yml": "name: a\nversion: 1.0.0\ndependencies:\n  apm:\n" + dep, "lib/b/apm.yml": "name: b\nversion: 1.0.0\n",
			})
			for _, args := range [][]string{commands[0], commands[2], commands[3]} {
				p.refuses(args, "_local/a", "b", want)
			}
		}
	})
	t.Run("registry package", func(t *testing.T) {
		t.Parallel()
		for _, dep := range []string{parent, "    - path: ./b\n"} {
			reg := newPackageRegistry(t)
			reg.publish(t, "acme/lib", "1.0.0", monoPackage("lib", dep))
			p := registryProject(t, reg, libDep)
			for _, args := range [][]string{commands[0], commands[2], commands[3]} {
				p.refuses(args, `"acme/lib"`, "b\"", "registry package")
			}
		}
	})
}

func TestSameRepository_LinksOutOfTheRepository(t *testing.T) {
	t.Parallel()
	outside := t.TempDir()
	writeTestFile(t, filepath.Join(outside, "b", "apm.yml"), "name: secret\nversion: 1.0.0\n")
	for name, dep := range map[string]string{"link": "    - path: ../link/b\n", "link itself": "    - git: parent\n      path: link\n"} {
		t.Run("symlink/"+name, func(t *testing.T) {
			t.Parallel()
			p, remote, _ := monoProject(t, "    - acme/mono/a\n", map[string]string{"a": dep})
			if err := os.Symlink(outside, filepath.Join(remote, "link")); err != nil {
				t.Skipf("no symlink: %v", err)
			}
			gitCmd(t, remote, "-c", "core.symlinks=true", "add", ".")
			gitCmd(t, remote, "commit", "-m", "link")
			p.refuses([]string{"install"}, "acme/mono", "link")
		})
	}
	for _, kind := range []string{"symlink", "junction"} {
		t.Run(kind+" in apm_modules", func(t *testing.T) {
			t.Parallel()
			p, _, _ := monoProject(t, "    - acme/mono/a\n", map[string]string{"a": "    - path: ../b\n", "b": ""})
			target := t.TempDir()
			writeTestFile(t, filepath.Join(target, "keep"), "keep\n")
			link := filepath.Join(p.dir, "apm_modules", "acme")
			if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
				t.Fatal(err)
			}
			if kind == "junction" {
				if runtime.GOOS != "windows" {
					t.Skip("junctions are a Windows feature")
				}
				if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
					t.Skipf("mklink: %v: %s", err, out)
				}
			} else if err := os.Symlink(target, link); err != nil {
				t.Skipf("no symlink: %v", err)
			}
			p.refuses([]string{"install"}, "apm_modules")
			if got := treeOf(t, target); len(got) != 2 {
				t.Errorf("the target of the %s has %v", kind, slices.Sorted(maps.Keys(got)))
			}
		})
	}
}

func TestSameRepository_CommitThatDiffersFromADeclaredPackage(t *testing.T) {
	t.Parallel()
	p, remote, first := monoProject(t, "    - acme/mono/a#main\n    - acme/mono/b#old\n", map[string]string{"a": "    - path: ../b\n", "b": ""})
	gitCmd(t, remote, "tag", "old")
	p.install()
	if row := subdirLockEntry(t, p.dir, "acme/mono/b"); row.ResolvedRef != "old" || row.Depth > 1 {
		t.Errorf("the declared package is locked as %+v", *row)
	}
	second := commitChange(t, remote, "a/new.md", "new\n")
	p.refuses([]string{"update"}, "acme/mono/b", first, second)
	p.refuses([]string{"update", "--dry-run"}, "acme/mono/b", first, second)
	p.refuses([]string{"update", "acme/mono/a"}, "acme/mono/b", first, second)
	gitCmd(t, remote, "tag", "-f", "old")
	p.update()
	if p.locked("acme/mono/a") != second || p.locked("acme/mono/b") != second {
		t.Error("update did not move both packages")
	}
}

func TestSameRepository_LockWithTwoCommits(t *testing.T) {
	t.Parallel()
	p, remote, first := monoProject(t, "    - acme/mono/a#main\n", map[string]string{"a": "    - git: parent\n      path: b\n", "b": ""})
	p.install()
	second := commitChange(t, remote, "b/new.md", "new\n")
	p.update()
	lock := p.file("apm.lock.yaml")
	at := strings.LastIndex(lock, second)
	for name, prepare := range map[string]func(){"fresh clone": p.likeAFreshClone, "in place": func() {}} {
		p.write(map[string]string{"apm.lock.yaml": lock[:at] + first + lock[at+len(second):]})
		prepare()
		p.install()
		if a, b := p.locked("acme/mono/a"), p.locked("acme/mono/b"); a != second || b != second {
			t.Errorf("%s: locked %s and %s, want both at %s", name, a, b, second)
		}
		if !strings.Contains(p.moduleFiles("acme/mono/b"), "new.md") {
			t.Errorf("%s: the package on disk is not the one of %s", name, second)
		}
	}
}

func TestSameRepository_SharedDirectoryIsRefused(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ roots, dep string }{
		"alias of another package": {"    - acme/mono/a\n    - git: https://github.com/acme/other\n      path: x\n      alias: same\n", "    - git: parent\n      path: b\n      alias: same\n"},
		"two siblings":             {"    - acme/mono/a\n", "    - path: ../b\n      alias: same\n    - path: ../c\n      alias: same\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p, _, _ := monoProject(t, tc.roots, map[string]string{"a": tc.dep, "b": "", "c": ""})
			subdirGitRepo(t, filepath.Join(p.dir, "acme", "other"), monoFiles(map[string]string{"x": ""}))
			p.refuses([]string{"install"}, "apm_modules/same", "overlap")
		})
	}
}

func TestUseDeclaredScheme_FollowsTheRepositoryOfTheParent(t *testing.T) {
	direct := func(ref string) *manifest.Manifest {
		d, err := manifest.ParseDepString(ref)
		if err != nil {
			t.Fatal(err)
		}
		d.VirtualPath = "a"
		return &manifest.Manifest{ParsedDeps: []*manifest.DependencyReference{d}}
	}
	lock := &lockfile.Lockfile{Dependencies: []lockfile.LockedDep{
		{RepoURL: "acme/mono", Host: "github.com", VirtualPath: "a"},
		{RepoURL: "acme/mono", Host: "github.com", VirtualPath: "b", ResolvedBy: "acme/mono/a"},
		{RepoURL: "acme/mono", Host: "github.com", VirtualPath: "c", ResolvedBy: "acme/mono/b"},
		{RepoURL: "acme/other", Host: "github.com", ResolvedBy: "acme/mono/a"},
	}}
	for i, want := range []string{"ssh", "ssh", "ssh", ""} {
		ref := lockedGitRef(&lock.Dependencies[i])
		useDeclaredScheme(ref, &lock.Dependencies[i], direct("ssh://git@github.com/acme/mono.git"), lock)
		if ref.Scheme != want {
			t.Errorf("row %d has the scheme %q, want %q", i, ref.Scheme, want)
		}
	}
}
