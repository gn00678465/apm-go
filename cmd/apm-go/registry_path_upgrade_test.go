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

const libOtherDep = "    - id: acme/lib\n      registry: r\n      version: 1.0.0\n      path: other\n"

func (p *dryRunProject) tree() string {
	p.t.Helper()
	var files []string
	for path, entry := range treeOf(p.t, p.dir) {
		if entry[0] == 'd' {
			continue
		}
		rel, err := filepath.Rel(p.dir, path)
		if err != nil {
			p.t.Fatal(err)
		}
		files = append(files, filepath.ToSlash(rel))
	}
	slices.Sort(files)
	return strings.Join(files, "\n")
}

func (p *dryRunProject) holds(what string, files ...string) {
	p.t.Helper()
	files = append(files, ".gitignore", "apm.yml")
	slices.Sort(files)
	if got, want := p.tree(), strings.Join(files, "\n"); got != want {
		p.t.Errorf("%s left\n%s\n\nwant\n%s", what, got, want)
	}
}

func libWithTwoDirs() map[string]string {
	files := libWithSub("one")
	for rel, content := range packageWithAgent("other", "one") {
		files["other/"+rel] = content
	}
	files["docs/guide.md"] = "guide\n"
	return files
}

func wholeInstallThenPath(t *testing.T, whole, now string) (*dryRunProject, *packageRegistry) {
	t.Helper()
	reg := newPackageRegistry(t)
	reg.publish(t, "acme/lib", "1.0.0", libWithTwoDirs())
	p := registryProject(t, reg, whole)
	p.install()
	p.write(map[string]string{"apm.yml": registryManifest(reg.URL, "p", now)})
	return p, reg
}

var (
	wholeModule = []string{
		"apm_modules/acme/lib/.apm/agents/lib.agent.md", "apm_modules/acme/lib/apm.yml", "apm_modules/acme/lib/docs/guide.md",
		"apm_modules/acme/lib/other/.apm/agents/other.agent.md", "apm_modules/acme/lib/other/apm.yml",
		"apm_modules/acme/lib/sub/.apm/agents/sub.agent.md", "apm_modules/acme/lib/sub/apm.yml",
	}
	underAlias = []string{
		"apm_modules/al/.apm/agents/lib.agent.md", "apm_modules/al/apm.yml", "apm_modules/al/docs/guide.md",
		"apm_modules/al/other/.apm/agents/other.agent.md", "apm_modules/al/other/apm.yml",
		"apm_modules/al/sub/.apm/agents/sub.agent.md", "apm_modules/al/sub/apm.yml",
	}
	subModule = []string{"apm_modules/acme/lib/sub/.apm/agents/sub.agent.md", "apm_modules/acme/lib/sub/apm.yml"}
)

func TestRegistryPath_UninstallRightAfterTheUpgrade(t *testing.T) {
	t.Parallel()
	const libAgent = ".claude/agents/lib.md"
	uninstall := func(p *dryRunProject, args ...string) childResult {
		p.t.Helper()
		res := p.run(append([]string{"uninstall"}, args...)...)
		if res.code != 0 {
			p.t.Fatalf("uninstall exit = %d\n%s", res.code, res.text())
		}
		return res
	}
	t.Run("everything of the old install", func(t *testing.T) {
		t.Parallel()
		p, _ := wholeInstallThenPath(t, libDep, libSubDep)
		before := p.state()
		if res := p.run("uninstall", "--dry-run", "acme/lib/sub"); res.code != 0 || !strings.Contains(res.stdout, "acme/lib/sub from apm_modules/") {
			t.Errorf("dry run:\n%s", res.text())
		}
		p.sameState("uninstall --dry-run", before)
		res := uninstall(p, "acme/lib/sub")
		p.holds("uninstall")
		if !strings.Contains(res.stdout, "Removed acme/lib/sub from apm_modules/") {
			t.Error(res.text())
		}
	})
	t.Run("under an alias", func(t *testing.T) {
		t.Parallel()
		p, _ := wholeInstallThenPath(t, libDep+"      alias: al\n", libSubDep+"      alias: al\n")
		uninstall(p, "acme/lib/sub")
		p.holds("uninstall")
	})
	t.Run("an edited file stays", func(t *testing.T) {
		t.Parallel()
		p, _ := wholeInstallThenPath(t, libDep, libSubDep)
		p.write(map[string]string{libAgent: "mine\n"})
		res := uninstall(p, "acme/lib/sub")
		p.holds("uninstall", libAgent)
		if p.file(libAgent) != "mine\n" || !strings.Contains(res.text(), libAgent) {
			t.Errorf("the edited file is %q\n%s", p.file(libAgent), res.text())
		}
	})
	t.Run("another directory of the package is declared", func(t *testing.T) {
		t.Parallel()
		p, _ := wholeInstallThenPath(t, libDep, libSubDep+libOtherDep)
		lock := p.file("apm.lock.yaml")
		res := uninstall(p, "acme/lib/sub")
		p.holds("uninstall", append([]string{libAgent, "apm.lock.yaml"}, wholeModule...)...)
		if p.file("apm.lock.yaml") != lock || strings.Contains(p.file("apm.yml"), "path: sub") || !strings.Contains(res.stdout, "Kept acme/lib") {
			t.Errorf("%s\n%s", res.text(), p.file("apm.yml"))
		}
		uninstall(p, "acme/lib/other")
		p.holds("the second uninstall")
	})
	t.Run("the whole package is declared", func(t *testing.T) {
		t.Parallel()
		p, _ := wholeInstallThenPath(t, libDep, libDep+libSubDep)
		uninstall(p, "acme/lib/sub")
		p.holds("uninstall", append([]string{libAgent, "apm.lock.yaml"}, wholeModule...)...)
		if res := p.run("install", "--frozen"); res.code != 0 {
			t.Errorf("frozen install after it:\n%s", res.text())
		}
	})
	t.Run("the whole package is what goes", func(t *testing.T) {
		t.Parallel()
		p, _ := wholeInstallThenPath(t, libDep, libDep+libSubDep)
		uninstall(p, "acme/lib")
		p.holds("uninstall")
		p.install()
		p.holds("install after it", append([]string{".claude/agents/sub.md", "apm.lock.yaml"}, subModule...)...)
	})
	t.Run("the whole package and its directory, edited", func(t *testing.T) {
		t.Parallel()
		reg := newPackageRegistry(t)
		reg.publish(t, "acme/lib", "1.0.0", libWithTwoDirs())
		p := registryProject(t, reg, libDep+libSubDep)
		p.install()
		p.write(map[string]string{"apm_modules/acme/lib/notes.md": "mine\n"})
		uninstall(p, "acme/lib", "acme/lib/sub")
		p.holds("uninstall")
	})
	t.Run("another package needs the directory", func(t *testing.T) {
		t.Parallel()
		const topDep = "    - id: acme/top\n      registry: r\n      version: 1.0.0\n"
		reg := newPackageRegistry(t)
		reg.publish(t, "acme/lib", "1.0.0", libWithTwoDirs())
		top := packageWithAgent("top", "top")
		top["apm.yml"] += "dependencies:\n  apm:\n" + libDep
		reg.publish(t, "acme/top", "1.0.0", top)
		p := registryProject(t, reg, topDep+libDep)
		p.install()
		p.write(map[string]string{
			"apm.yml":                      registryManifest(reg.URL, "p", topDep+libSubDep),
			"apm_modules/acme/top/apm.yml": strings.Replace(top["apm.yml"], libDep, libSubDep, 1),
		})
		res := uninstall(p, "acme/lib/sub")
		p.holds("uninstall", append([]string{libAgent, ".claude/agents/top.md", "apm.lock.yaml",
			"apm_modules/acme/top/.apm/agents/top.agent.md", "apm_modules/acme/top/apm.yml"}, wholeModule...)...)
		if !strings.Contains(res.stdout, "acme/top needs it") {
			t.Error(res.text())
		}
		uninstall(p, "acme/top")
		p.holds("uninstall of the last package that needs it")
	})
}

func (p *dryRunProject) below(dirs ...string) map[string]string {
	p.t.Helper()
	files := map[string]string{}
	for _, dir := range dirs {
		maps.Copy(files, treeOf(p.t, filepath.Join(p.dir, filepath.FromSlash(dir))))
	}
	return files
}

const holdsWhole = "holds the whole package acme/lib, installed by an earlier apm-go."

func (p *dryRunProject) leavesWhole(command, dir string, inUse ...string) {
	p.t.Helper()
	root := "apm_modules/" + dir
	left := func() map[string]string {
		files := contentsOf(p.below(root))
		for file := range files {
			rel, err := filepath.Rel(filepath.Join(p.dir, "apm_modules"), file)
			if err != nil {
				p.t.Fatal(err)
			}
			for _, d := range inUse {
				if rel = filepath.ToSlash(rel); rel == d || strings.HasPrefix(rel, d+"/") {
					delete(files, file)
				}
			}
		}
		return files
	}
	before := left()
	if res := p.run("update", "--dry-run"); res.code != 0 || strings.Contains(res.text(), root) {
		p.t.Errorf("update --dry-run exit = %d\n%s", res.code, res.text())
	}
	want := " ! " + root + " " + holdsWhole + " That directory is no longer used; check it for files of your own, then delete it by hand.\n"
	if len(inUse) > 0 {
		keep := "apm_modules/" + strings.Join(inUse, ", apm_modules/")
		want = " ! " + root + " " + holdsWhole + " Nothing there is still used except " + keep + "; check the rest for files of your own, then delete it by hand, but keep " + keep + ".\n"
	}
	res := p.run(command)
	if res.code != 0 || strings.Count(res.text(), want) != 1 {
		p.t.Fatalf("%s exit = %d, want the warning\n%s\n%s", command, res.code, want, res.text())
	}
	if after := left(); !maps.Equal(before, after) {
		p.t.Errorf("%s changed %s:\n  before %v\n  after  %v", command, root, before, after)
	}
	all := contentsOf(p.state())
	for _, args := range [][]string{{"install"}, {"install", "--frozen"}, {"update"}} {
		if res := p.run(args...); res.code != 0 || strings.Contains(res.text(), holdsWhole) {
			p.t.Errorf("%v after %s: exit = %d\n%s", args, command, res.code, res.text())
		}
		p.sameContents(strings.Join(args, " ")+" after "+command, all)
	}
}

func (p *dryRunProject) deleteAsWarned(dir string, inUse ...string) {
	p.t.Helper()
	root := filepath.Join(p.dir, "apm_modules", filepath.FromSlash(dir))
	for file := range treeOf(p.t, root) {
		rel, err := filepath.Rel(filepath.Join(p.dir, "apm_modules"), file)
		if err != nil {
			p.t.Fatal(err)
		}
		rel = filepath.ToSlash(rel)
		if !slices.ContainsFunc(inUse, func(d string) bool {
			return strings.HasPrefix(rel+"/", d+"/") || strings.HasPrefix(d+"/", rel+"/")
		}) {
			if err := os.RemoveAll(file); err != nil {
				p.t.Fatal(err)
			}
		}
	}
	for _, args := range [][]string{{"install", "--frozen"}, {"install"}, {"install", "--frozen"}} {
		if res := p.run(args...); res.code != 0 {
			p.t.Errorf("%v after the deletion: exit = %d\n%s", args, res.code, res.text())
		}
	}
}

func (p *dryRunProject) keptWhole(before map[string]string, dir, name, why string, dry, res childResult) {
	p.t.Helper()
	if after := p.below("apm_modules/" + dir); !maps.Equal(before, after) {
		p.t.Errorf("uninstall changed apm_modules/%s:\n  before %v\n  after  %v", dir, before, after)
	}
	line := " apm_modules/" + dir + ", the whole package acme/lib installed by an earlier apm-go: " + why
	if res.code != 0 || !strings.Contains(res.text(), " ! Kept"+line) || strings.Contains(res.text(), "from apm_modules/") || strings.Contains(res.text(), "not found in") {
		p.t.Errorf("uninstall exit = %d, want %q\n%s", res.code, line, res.text())
	}
	if dry.code != 0 || !strings.Contains(dry.text(), " ! Would keep"+line) || strings.Contains(dry.stdout, name+" from apm_modules/") {
		p.t.Errorf("uninstall --dry-run exit = %d, want %q\n%s", dry.code, line, dry.text())
	}
}

func (p *dryRunProject) link(rel string, junction bool) {
	p.t.Helper()
	outside := filepath.Join(filepath.Dir(p.dir), "outside")
	writeTestFile(p.t, filepath.Join(outside, "keep.md"), "keep\n")
	at := filepath.Join(p.dir, filepath.FromSlash(rel))
	make := os.Symlink
	if junction {
		make = makeJunction
	}
	if err := make(outside, at); err != nil {
		p.t.Skipf("no link: %v", err)
	}
	p.t.Cleanup(func() {
		if _, err := os.Stat(filepath.Join(outside, "keep.md")); err != nil {
			p.t.Error(err)
		}
	})
}

func TestRegistryPath_UninstallKeepsAnOldDirectoryThatIsNotThePackage(t *testing.T) {
	t.Parallel()
	const changed = "its files are not the ones apm.lock.yaml records"
	write := func(rel, body string) func(*dryRunProject, string) {
		return func(p *dryRunProject, root string) { p.write(map[string]string{root + "/" + rel: body}) }
	}
	for name, tc := range map[string]struct {
		edit func(p *dryRunProject, root string)
		why  string
	}{
		"a file added":                  {write("notes.md", "mine\n"), changed},
		"a file added in the directory": {write("sub/notes.md", "mine\n"), changed},
		"a file changed":                {write("docs/guide.md", "mine\n"), changed},
		"a file deleted": {func(p *dryRunProject, root string) {
			if err := os.Remove(filepath.Join(p.dir, filepath.FromSlash(root), "docs", "guide.md")); err != nil {
				p.t.Fatal(err)
			}
		}, changed},
		"a symlink":       {func(p *dryRunProject, root string) { p.link(root+"/docs/link", false) }, "the content_hash in apm.lock.yaml does not cover ROOT/docs/link"},
		"a junction":      {func(p *dryRunProject, root string) { p.link(root+"/docs/link", true) }, "the content_hash in apm.lock.yaml does not cover ROOT/docs/link"},
		"a git directory": {write("docs/.git/HEAD", "mine\n"), "the content_hash in apm.lock.yaml does not cover ROOT/docs/.git"},
		"a Python cache":  {write("docs/__pycache__/a.pyc", "mine\n"), "the content_hash in apm.lock.yaml does not cover ROOT/docs/__pycache__"},
		"a pin":           {write(".apm-pin", "mine\n"), "the content_hash in apm.lock.yaml does not cover ROOT/.apm-pin"},
		"no recorded hash": {func(p *dryRunProject, root string) {
			hash := subdirLockEntry(p.t, p.dir, "acme/lib").ContentHash
			p.write(map[string]string{"apm.lock.yaml": strings.ReplaceAll(p.file("apm.lock.yaml"), "  content_hash: "+hash+"\n", "")})
		}, "apm.lock.yaml records no content_hash"},
	} {
		for dir, alias := range map[string]string{"acme/lib": "", "al": "      alias: al\n"} {
			t.Run(name+"/"+dir, func(t *testing.T) {
				t.Parallel()
				p, reg := wholeInstallThenPath(t, libDep+alias, libSubDep+alias)
				reg.Close()
				root := "apm_modules/" + dir
				tc.edit(p, root)
				before := p.below(root)
				state := p.state()
				dry := p.run("uninstall", "--dry-run", "acme/lib/sub")
				p.sameState("uninstall --dry-run", state)
				res := p.run("uninstall", "acme/lib/sub")
				p.keptWhole(before, dir, "acme/lib/sub", strings.Replace(tc.why, "ROOT", root, 1), dry, res)
				if p.agents() != "" || strings.Contains(p.file("apm.yml"), "acme/lib") {
					t.Errorf("agents %q left\n%s", p.agents(), p.file("apm.yml"))
				}
				if _, err := os.Lstat(filepath.Join(p.dir, "apm.lock.yaml")); !os.IsNotExist(err) {
					t.Errorf("the lock is still there: %v", err)
				}
			})
		}
	}
}

func TestRegistryPath_UninstallKeepsAnOldDirectoryItCannotRead(t *testing.T) {
	t.Parallel()
	p, _ := wholeInstallThenPath(t, libDep, libSubDep)
	before := p.below("apm_modules/acme/lib")
	release := holdUnreadable(t, filepath.Join(p.dir, "apm_modules", "acme", "lib", "docs", "guide.md"))
	dry, res := p.run("uninstall", "--dry-run", "acme/lib/sub"), p.run("uninstall", "acme/lib/sub")
	release()
	p.keptWhole(before, "acme/lib", "acme/lib/sub", "it could not be read: ", dry, res)
	if text := dry.text() + res.text(); strings.Contains(text, ".. That directory") {
		t.Error(text)
	}
}

func TestRegistryPath_KeptLineEndsTheReasonOnce(t *testing.T) {
	t.Parallel()
	r := moduleRemoval{dir: "acme/lib", whole: &lockfile.LockedDep{RepoURL: "acme/lib"}}
	const want = "Kept apm_modules/acme/lib, the whole package acme/lib installed by an earlier apm-go: it is in use. That directory is no longer used; check it for files of your own, then delete it by hand."
	for _, why := range []string{"it is in use", "it is in use."} {
		if got := r.keptLine("Kept", why); got != want {
			t.Errorf("reason %q:\n got %s\nwant %s", why, got, want)
		}
	}
}

func TestRegistryPath_UninstallOfAParentChecksTheOldDirectory(t *testing.T) {
	t.Parallel()
	const topDep = "    - id: acme/top\n      registry: r\n      version: 1.0.0\n"
	for _, tc := range []struct {
		name, declared string
		edited, kept   bool
	}{
		{"unchanged", libSubDep, false, false},
		{"edited", libSubDep, true, true},
		{"edited, taken whole", libDep, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reg := newPackageRegistry(t)
			reg.publish(t, "acme/lib", "1.0.0", libWithTwoDirs())
			top := packageWithAgent("top", "top")
			top["apm.yml"] += "dependencies:\n  apm:\n" + libDep
			reg.publish(t, "acme/top", "1.0.0", top)
			p := registryProject(t, reg, topDep)
			p.install()
			p.write(map[string]string{"apm_modules/acme/top/apm.yml": strings.Replace(top["apm.yml"], libDep, tc.declared, 1)})
			if tc.edited {
				p.write(map[string]string{"apm_modules/acme/lib/notes.md": "mine\n"})
			}
			before := p.below("apm_modules/acme/lib")
			dry, res := p.run("uninstall", "--dry-run", "acme/top"), p.run("uninstall", "acme/top")
			if res.code != 0 || p.agents() != "" {
				t.Fatalf("agents %q\n%s", p.agents(), res.text())
			}
			if !tc.kept {
				p.holds("uninstall")
				if strings.Contains(dry.text(), "Would keep") || strings.Contains(res.text(), "Kept") {
					t.Errorf("%s\n%s", dry.text(), res.text())
				}
				return
			}
			if after := p.below("apm_modules/acme/lib"); !maps.Equal(before, after) || !strings.Contains(res.text(), " ! Kept apm_modules/acme/lib, ") || !strings.Contains(dry.text(), " ! Would keep apm_modules/acme/lib, ") {
				t.Errorf("%v\n%s\n%s", after, dry.text(), res.text())
			}
		})
	}
}

const unsureLib = ": no apm.yml that could be read in the removed packages declares acme/lib, so it is unknown whether this is a whole package left by an earlier apm-go. "

func topAndLib(t *testing.T, direct, declared string) *dryRunProject {
	t.Helper()
	reg := newPackageRegistry(t)
	reg.publish(t, "acme/lib", "1.0.0", libWithTwoDirs())
	top := packageWithAgent("top", "top")
	top["apm.yml"] += "dependencies:\n  apm:\n" + declared
	reg.publish(t, "acme/top", "1.0.0", top)
	p := registryProject(t, reg, "    - id: acme/top\n      registry: r\n      version: 1.0.0\n"+direct)
	p.install()
	return p
}

func (p *dryRunProject) removeFrom(rel string) {
	p.t.Helper()
	if err := os.RemoveAll(filepath.Join(p.dir, filepath.FromSlash(rel))); err != nil {
		p.t.Fatal(err)
	}
}

func (p *dryRunProject) uninstallKeepsUnsure(dir, rest string) {
	p.t.Helper()
	root := "apm_modules/" + dir
	before, state := p.below(root), p.state()
	dry := p.run("uninstall", "--dry-run", "acme/top")
	p.sameState("uninstall --dry-run", state)
	res := p.run("uninstall", "acme/top")
	if after := p.below(root); !maps.Equal(before, after) {
		p.t.Errorf("uninstall changed %s:\n  before %v\n  after  %v", root, before, after)
	}
	line := root + unsureLib + rest + "\n"
	if res.code != 0 || strings.Count(res.text(), " ! Kept "+line) != 1 || strings.Count(res.text(), "Kept") != 1 || strings.Contains(res.text(), "acme/lib from apm_modules/") {
		p.t.Errorf("uninstall exit = %d, want %q\n%s", res.code, line, res.text())
	}
	if dry.code != 0 || strings.Count(dry.text(), " ! Would keep "+line) != 1 || strings.Count(dry.text(), "Would keep") != 1 || strings.Contains(dry.text(), "acme/lib from apm_modules/") {
		p.t.Errorf("uninstall --dry-run exit = %d, want %q\n%s", dry.code, line, dry.text())
	}
}

func TestRegistryPath_UninstallKeepsAWholePackageItCannotIdentify(t *testing.T) {
	t.Parallel()
	const topManifest = "apm_modules/acme/top/apm.yml"
	const noLongerUsed = "That directory is no longer used; check it for files of your own, then delete it by hand."
	edits := map[string]string{"notes.md": "mine\n", "docs/guide.md": "mine\n"}
	for name, damage := range map[string]func(*dryRunProject){
		"no apm.yml":          func(p *dryRunProject) { p.removeFrom(topManifest) },
		"apm.yml is not YAML": func(p *dryRunProject) { p.write(map[string]string{topManifest: "name: [\n"}) },
		"apm.yml no longer declares it": func(p *dryRunProject) {
			p.write(map[string]string{topManifest: "name: top\nversion: 1.0.0\n"})
		},
		"no parent directory": func(p *dryRunProject) { p.removeFrom("apm_modules/acme/top") },
	} {
		for dir, alias := range map[string]string{"acme/lib": "", "al": "      alias: al\n"} {
			for _, edited := range []bool{true, false} {
				t.Run(name+"/"+dir+map[bool]string{true: "/edited", false: "/unchanged"}[edited], func(t *testing.T) {
					t.Parallel()
					p := topAndLib(t, "", libDep+alias)
					damage(p)
					want := slices.Clone(wholeModule)
					if dir == "al" {
						want = slices.Clone(underAlias)
					}
					if edited {
						for rel, body := range edits {
							p.write(map[string]string{"apm_modules/" + dir + "/" + rel: body})
						}
						want = append(want, "apm_modules/"+dir+"/notes.md")
					}
					p.uninstallKeepsUnsure(dir, noLongerUsed)
					p.holds("uninstall", want...)
				})
			}
		}
	}
	t.Run("another package in it stays", func(t *testing.T) {
		t.Parallel()
		p := topAndLib(t, libOtherDep, libDep)
		p.removeFrom(topManifest)
		p.uninstallKeepsUnsure("acme/lib", "Nothing there is still used except apm_modules/acme/lib/other; check the rest for files of your own, then delete it by hand, but keep apm_modules/acme/lib/other.")
		p.holds("uninstall", append([]string{"apm.lock.yaml", ".claude/agents/other.md"}, wholeModule...)...)
		if res := p.run("install", "--frozen"); res.code != 0 {
			t.Error(res.text())
		}
	})
	t.Run("the directory is gone", func(t *testing.T) {
		t.Parallel()
		p := topAndLib(t, "", libDep)
		p.removeFrom(topManifest)
		p.removeFrom("apm_modules/acme/lib")
		dry, res := p.run("uninstall", "--dry-run", "acme/top"), p.run("uninstall", "acme/top")
		if dry.code != 0 || res.code != 0 || strings.Contains(dry.text(), "Would keep") || strings.Contains(res.text(), "Kept") {
			t.Errorf("%s\n%s", dry.text(), res.text())
		}
		p.holds("uninstall")
	})
	t.Run("another package in it goes too", func(t *testing.T) {
		t.Parallel()
		p := topAndLib(t, "", libDep+libOtherDep)
		p.removeFrom(topManifest)
		p.uninstallKeepsUnsure("acme/lib", noLongerUsed)
		p.holds("uninstall", wholeModule...)
	})
}

func TestRegistryPath_UninstallRemovesAWholePackageThatIsDeclared(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		declared string
		lock     string
	}{
		"by its id":              {libDep, ""},
		"by a marketplace entry": {"    - name: lib\n      marketplace: mp\n", "  discovered_via: mp\n  marketplace_plugin_name: lib\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := topAndLib(t, "", libDep)
			p.write(map[string]string{
				"apm_modules/acme/top/apm.yml":  "name: top\nversion: 1.0.0\ndependencies:\n  apm:\n" + tc.declared,
				"apm_modules/acme/lib/notes.md": "mine\n",
				"apm.lock.yaml":                 strings.Replace(p.file("apm.lock.yaml"), "- repo_url: acme/lib\n", "- repo_url: acme/lib\n"+tc.lock, 1),
			})
			dry, res := p.run("uninstall", "--dry-run", "acme/top"), p.run("uninstall", "acme/top")
			if dry.code != 0 || res.code != 0 || strings.Contains(dry.text(), "Would keep") || strings.Contains(res.text(), "Kept") {
				t.Errorf("%s\n%s", dry.text(), res.text())
			}
			p.holds("uninstall")
		})
	}
}

func TestRegistryPath_UninstallOfTwoEntriesHandlesTheOldDirectoryOnce(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, now string
		args      []string
		edited    bool
	}{
		{"two directories, edited", libSubDep + libOtherDep, []string{"acme/lib/sub", "acme/lib/other"}, true},
		{"two directories", libSubDep + libOtherDep, []string{"acme/lib/sub", "acme/lib/other"}, false},
		{"a directory and the whole package", libDep + libSubDep, []string{"acme/lib/sub", "acme/lib"}, false},
		{"the whole package and a directory", libDep + libSubDep, []string{"acme/lib", "acme/lib/sub"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p, _ := wholeInstallThenPath(t, libDep, tc.now)
			dirs, files := 1, []string(nil)
			if tc.edited {
				p.write(map[string]string{"apm_modules/acme/lib/notes.md": "mine\n"})
				dirs, files = 0, append([]string{"apm_modules/acme/lib/notes.md"}, wholeModule...)
			}
			before := p.state()
			dry := p.run(append([]string{"uninstall", "--dry-run"}, tc.args...)...)
			p.sameState("uninstall --dry-run", before)
			res := p.run(append([]string{"uninstall"}, tc.args...)...)
			p.holds("uninstall", files...)
			if dry.code != 0 || strings.Count(dry.text(), " from apm_modules/") != dirs || strings.Count(dry.text(), "Would keep") != 1-dirs || !strings.Contains(dry.text(), "Would remove 2 package(s)") {
				t.Errorf("uninstall --dry-run exit = %d\n%s", dry.code, dry.text())
			}
			end := "Uninstall complete: Removed 2 package(s) from apm.yml"
			if !tc.edited {
				end += ", Removed 1 package(s) from apm_modules/"
			}
			if res.code != 0 || !strings.Contains(res.text(), end+"\n") || strings.Count(res.text(), "Removed acme/lib") != 2+dirs || strings.Count(res.text(), "Kept") != 1-dirs || strings.Contains(res.text(), "not found in") {
				t.Errorf("uninstall exit = %d\n%s", res.code, res.text())
			}
		})
	}
}

func TestRegistryPath_InstallAndUpdateLeaveTheWholePackage(t *testing.T) {
	t.Parallel()
	const al, AL, bl = "      alias: al\n", "      alias: AL\n", "      alias: bl\n"
	aliased := func(dir string) []string {
		return []string{"apm_modules/" + dir + "/.apm/agents/sub.agent.md", "apm_modules/" + dir + "/apm.yml"}
	}
	mine := func(dir string) map[string]string {
		return map[string]string{"apm_modules/" + dir + "/notes.md": "mine\n", "apm_modules/" + dir + "/docs/guide.md": "mine\n"}
	}
	for _, command := range []string{"install", "update"} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()
			for name, tc := range map[string]struct {
				whole, now string
				edit       map[string]string
				dir        string
				inUse      []string
				want       []string
			}{
				"one directory": {whole: libDep, now: libSubDep, dir: "acme/lib", inUse: []string{"acme/lib/sub"},
					want: append([]string{".claude/agents/sub.md"}, wholeModule...)},
				"two directories": {whole: libDep, now: libSubDep + libOtherDep, dir: "acme/lib", inUse: []string{"acme/lib/other", "acme/lib/sub"},
					want: append([]string{".claude/agents/sub.md", ".claude/agents/other.md"}, wholeModule...)},
				"files of the user": {whole: libDep, now: libSubDep, edit: mine("acme/lib"), dir: "acme/lib", inUse: []string{"acme/lib/sub"},
					want: append([]string{".claude/agents/sub.md", "apm_modules/acme/lib/notes.md"}, wholeModule...)},
				"an alias only before": {whole: libDep + al, now: libSubDep, edit: mine("al"), dir: "al",
					want: slices.Concat([]string{".claude/agents/sub.md", "apm_modules/al/notes.md"}, underAlias, subModule)},
				"another alias": {whole: libDep + al, now: libSubDep + bl, edit: mine("al"), dir: "al",
					want: slices.Concat([]string{".claude/agents/sub.md", "apm_modules/al/notes.md"}, underAlias, aliased("bl"))},
				"an alias only now": {whole: libDep, now: libSubDep + al, edit: mine("acme/lib"), dir: "acme/lib",
					want: slices.Concat([]string{".claude/agents/sub.md", "apm_modules/acme/lib/notes.md"}, wholeModule, aliased("al"))},
				"the same alias": {whole: libDep + al, now: libSubDep + al,
					want: append([]string{".claude/agents/sub.md"}, aliased("al")...)},
				"the whole package too": {whole: libDep, now: libDep + libSubDep,
					want: append([]string{".claude/agents/lib.md", ".claude/agents/sub.md"}, wholeModule...)},
				"the whole package leaves its alias": {whole: libDep + al, now: libDep + libSubDep,
					want: slices.Concat([]string{".claude/agents/lib.md", ".claude/agents/sub.md"}, wholeModule, underAlias)},
			} {
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					p, _ := wholeInstallThenPath(t, tc.whole, tc.now)
					p.write(tc.edit)
					if tc.dir != "" {
						p.leavesWhole(command, tc.dir, tc.inUse...)
					} else if res := p.run(command); res.code != 0 || strings.Contains(res.text(), holdsWhole) {
						t.Fatalf("%s exit = %d\n%s", command, res.code, res.text())
					}
					p.holds(command, append([]string{"apm.lock.yaml"}, tc.want...)...)
					for rel, body := range tc.edit {
						if p.file(rel) != body {
							t.Errorf("%s is %q, want %q", rel, p.file(rel), body)
						}
					}
					if tc.dir != "" {
						p.deleteAsWarned(tc.dir, tc.inUse...)
					}
				})
			}
			t.Run("an alias in another case", func(t *testing.T) {
				t.Parallel()
				reg := newPackageRegistry(t)
				files := libWithTwoDirs()
				files["shared.txt"], files["sub/shared.txt"] = "shared\n", "shared\n"
				reg.publish(t, "acme/lib", "1.0.0", files)
				p := registryProject(t, reg, libDep+al)
				p.install()
				p.write(map[string]string{"apm.yml": registryManifest(reg.URL, "p", libSubDep+AL)})
				if _, err := os.Stat(filepath.Join(p.dir, "apm_modules", "AL")); err != nil {
					p.leavesWhole(command, "al")
				} else if res := p.run(command); res.code != 0 || strings.Contains(res.text(), "apm_modules/al") {
					t.Errorf("%s exit = %d\n%s", command, res.code, res.text())
				}
				if got, want := p.moduleFiles("AL"), ".apm/agents/sub.agent.md apm.yml shared.txt"; got != want {
					t.Errorf("the package holds %q, want %q", got, want)
				}
				if res := p.run("install", "--frozen"); res.code != 0 {
					t.Error(res.text())
				}
			})
			for name, tc := range map[string][2]string{
				"acme/lib": {libDep, libSubDep}, "al": {libDep + al, libSubDep + al},
				"another version": {libDep, strings.Replace(libSubDep, "1.0.0", "1.1.0", 1)},
			} {
				t.Run("an edited deployed file, "+name, func(t *testing.T) {
					t.Parallel()
					p, reg := wholeInstallThenPath(t, tc[0], tc[1])
					reg.publish(t, "acme/lib", "1.1.0", libWithSub("two"))
					p.write(map[string]string{".claude/agents/lib.md": "mine\n"})
					res := p.run(command)
					if res.code != 0 || p.file(".claude/agents/lib.md") != "mine\n" || !strings.Contains(res.text(), ".claude/agents/lib.md") {
						t.Fatalf("the edited file is %q\n%s", p.file(".claude/agents/lib.md"), res.text())
					}
					res = p.run("uninstall", "acme/lib/sub")
					if name == "another version" {
						if res.code != 0 || !strings.Contains(res.text(), " ! Kept apm_modules/acme/lib, ") {
							t.Fatal(res.text())
						}
						p.holds("uninstall after it", append([]string{".claude/agents/lib.md"}, slices.DeleteFunc(slices.Clone(wholeModule), func(f string) bool {
							return strings.HasPrefix(f, "apm_modules/acme/lib/sub/")
						})...)...)
						return
					}
					if res.code != 0 || strings.Contains(res.text(), "Kept apm_modules") || strings.Contains(res.text(), "not found in") {
						t.Fatal(res.text())
					}
					p.holds("uninstall after it", ".claude/agents/lib.md")
				})
			}
		})
	}
}

func TestRegistryPath_WarnsOnceTheOldRowIsGone(t *testing.T) {
	t.Parallel()
	const agent = ".claude/agents/lib.md"
	oldRow := func(p *dryRunProject) bool {
		p.t.Helper()
		return readLock113(p.t, filepath.Join(p.dir, "apm.lock.yaml")).FindByKey("acme/lib") != nil
	}
	for _, command := range []string{"install", "update"} {
		for name, tc := range map[string]struct {
			whole, dir string
			inUse      []string
			restore    bool
		}{
			"file deleted":           {whole: libDep, dir: "acme/lib", inUse: []string{"acme/lib/sub"}},
			"file restored":          {whole: libDep, dir: "acme/lib", inUse: []string{"acme/lib/sub"}, restore: true},
			"file deleted, an alias": {whole: libDep + "      alias: al\n", dir: "al"},
		} {
			t.Run(command+", "+name, func(t *testing.T) {
				t.Parallel()
				p, _ := wholeInstallThenPath(t, tc.whole, libSubDep)
				deployed := p.file(agent)
				p.write(map[string]string{agent: "mine\n"})
				for range 2 {
					res := p.run(command)
					if res.code != 0 || !oldRow(p) || strings.Contains(res.text(), "apm_modules/") {
						t.Errorf("%s with the edited file: exit = %d, old row %t, want the row and no warning\n%s", command, res.code, oldRow(p), res.text())
					}
				}
				if tc.restore {
					p.write(map[string]string{agent: deployed})
				} else if err := os.Remove(filepath.Join(p.dir, filepath.FromSlash(agent))); err != nil {
					t.Fatal(err)
				}
				p.leavesWhole(command, tc.dir, tc.inUse...)
				if oldRow(p) {
					t.Error(p.file("apm.lock.yaml"))
				}
				p.deleteAsWarned(tc.dir, tc.inUse...)
			})
		}
	}
}

func TestRegistryPath_WholePackageOfAnotherRequestStays(t *testing.T) {
	t.Parallel()
	t.Run("a git directory of the same name is not the old record", func(t *testing.T) {
		t.Parallel()
		p, reg := wholeInstallThenPath(t, libDep, libDep)
		p.write(map[string]string{"apm.yml": registryManifest(reg.URL, "p", "    - acme/lib/sub\n")})
		if res := p.run("uninstall", "acme/lib/sub"); res.code != 0 {
			t.Fatal(res.text())
		}
		if lock := p.file("apm.lock.yaml"); !strings.Contains(lock, "repo_url: acme/lib") || p.agents() != "lib" {
			t.Errorf("uninstall of the git package removed the registry package; agents %q\n%s", p.agents(), lock)
		}
	})
	t.Run("update of another package", func(t *testing.T) {
		t.Parallel()
		p, reg := wholeInstallThenPath(t, libDep, libDep)
		const otherDep = "    - id: acme/two\n      registry: r\n      version: 1.0.0\n"
		reg.publish(t, "acme/two", "1.0.0", packageWithAgent("two", "one"))
		p.write(map[string]string{"apm.yml": registryManifest(reg.URL, "p", libDep+otherDep)})
		p.install()
		p.write(map[string]string{"apm.yml": registryManifest(reg.URL, "p", libSubDep+otherDep)})
		if res := p.run("update", "acme/two"); res.code != 0 {
			t.Fatal(res.text())
		}
		if got := p.agents(); got != "lib two" {
			t.Errorf("update of acme/two left the agents %q", got)
		}
		if p.moduleFiles("acme/lib") == "" || !strings.Contains(p.file("apm.lock.yaml"), "repo_url: acme/lib") {
			t.Error("update of acme/two removed the files of acme/lib")
		}
		p.leavesWhole("install", "acme/lib", "acme/lib/sub")
		p.holds("the next install", append([]string{"apm.lock.yaml", ".claude/agents/sub.md", ".claude/agents/two.md",
			"apm_modules/acme/two/.apm/agents/two.agent.md", "apm_modules/acme/two/apm.yml"}, wholeModule...)...)
	})
	t.Run("a transitive whole package", func(t *testing.T) {
		t.Parallel()
		for _, args := range [][]string{{"install"}, {"update"}} {
			reg := newPackageRegistry(t)
			reg.publish(t, "acme/lib", "1.0.0", libWithTwoDirs())
			top := packageWithAgent("top", "top")
			top["apm.yml"] += "dependencies:\n  apm:\n" + libDep
			reg.publish(t, "acme/top", "1.0.0", top)
			const topDep = "    - id: acme/top\n      registry: r\n      version: 1.0.0\n"
			p := registryProject(t, reg, topDep+libDep)
			p.install()
			p.write(map[string]string{"apm.yml": registryManifest(reg.URL, "p", topDep+libSubDep)})
			if res := p.run(args...); res.code != 0 {
				t.Fatal(res.text())
			}
			p.holds(args[0], append([]string{"apm.lock.yaml", ".claude/agents/lib.md", ".claude/agents/sub.md", ".claude/agents/top.md",
				"apm_modules/acme/top/.apm/agents/top.agent.md", "apm_modules/acme/top/apm.yml"}, wholeModule...)...)
		}
	})
}

func TestRegistryPath_DirectoriesOfOtherPackagesInTheOldDirectoryStay(t *testing.T) {
	t.Parallel()
	otherModule := []string{"apm_modules/acme/lib/other/.apm/agents/other.agent.md", "apm_modules/acme/lib/other/apm.yml"}
	setup := func(t *testing.T) *dryRunProject {
		p, _ := wholeInstallThenPath(t, libDep+libOtherDep, libSubDep+libOtherDep)
		return p
	}
	t.Run("uninstall", func(t *testing.T) {
		t.Parallel()
		p := setup(t)
		p.write(map[string]string{"apm_modules/acme/lib/notes.md": "mine\n"})
		before := p.below("apm_modules/acme/lib")
		dry := p.run("uninstall", "--dry-run", "acme/lib/sub")
		res := p.run("uninstall", "acme/lib/sub")
		if res.code != 0 {
			t.Fatal(res.text())
		}
		p.keptWhole(before, "acme/lib", "acme/lib/sub", "another package is installed in it", dry, res)
		if !strings.Contains(res.text(), "but keep apm_modules/acme/lib/other.\n") {
			t.Error(res.stderr)
		}
		if err := os.Remove(filepath.Join(p.dir, "apm_modules", "acme", "lib", "notes.md")); err != nil {
			t.Fatal(err)
		}
		p.holds("uninstall", append([]string{"apm.lock.yaml", ".claude/agents/other.md"}, wholeModule...)...)
	})
	for _, command := range []string{"install", "update"} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()
			p := setup(t)
			p.leavesWhole(command, "acme/lib", "acme/lib/other", "acme/lib/sub")
			p.holds(command, slices.Concat([]string{"apm.lock.yaml", ".claude/agents/other.md", ".claude/agents/sub.md"}, wholeModule)...)
			p.deleteAsWarned("acme/lib", "acme/lib/other", "acme/lib/sub")
			p.holds("the deletion", slices.Concat([]string{"apm.lock.yaml", ".claude/agents/other.md", ".claude/agents/sub.md"}, otherModule, subModule)...)
		})
	}
}

func TestRegistryPath_UninstallAroundADirectoryAnotherPackageNeeds(t *testing.T) {
	t.Parallel()
	const topDep = "    - id: acme/top\n      registry: r\n      version: 1.0.0\n"
	other := []string{"apm_modules/acme/lib/other/.apm/agents/other.agent.md", "apm_modules/acme/lib/other/apm.yml"}
	top := []string{".claude/agents/top.md", "apm_modules/acme/top/.apm/agents/top.agent.md", "apm_modules/acme/top/apm.yml"}
	for _, tc := range []struct {
		name, stays, now, remove string
		files                    []string
		old                      bool
	}{
		{"the old whole package, a direct one stays", libOtherDep, libSubDep, "acme/lib/sub", nil, true},
		{"the old whole package, a transitive one stays", topDep, libSubDep, "acme/lib/sub", top, true},
		{"the whole package, a direct one stays", libOtherDep, libDep, "acme/lib", nil, false},
		{"the whole package, a transitive one stays", topDep, libDep, "acme/lib", top, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reg := newPackageRegistry(t)
			reg.publish(t, "acme/lib", "1.0.0", libWithTwoDirs())
			parent := packageWithAgent("top", "top")
			parent["apm.yml"] += "dependencies:\n  apm:\n" + libOtherDep
			reg.publish(t, "acme/top", "1.0.0", parent)
			p := registryProject(t, reg, tc.stays+libDep)
			p.install()
			p.write(map[string]string{
				"apm.yml":                        registryManifest(reg.URL, "p", tc.stays+tc.now),
				"apm_modules/acme/lib/notes.md":  "mine\n",
				"apm_modules/acme/lib/docs/a.md": "mine\n",
			})
			before := p.below("apm_modules/acme/lib")
			needed := p.below("apm_modules/acme/lib/other")
			dry, res := p.run("uninstall", "--dry-run", tc.remove), p.run("uninstall", tc.remove)
			if res.code != 0 {
				t.Fatal(res.text())
			}
			want := slices.Concat([]string{"apm.lock.yaml", ".claude/agents/other.md"}, tc.files, other)
			if tc.old {
				p.keptWhole(before, "acme/lib", tc.remove, "another package is installed in it", dry, res)
				want = slices.Concat([]string{"apm.lock.yaml", ".claude/agents/other.md", "apm_modules/acme/lib/notes.md", "apm_modules/acme/lib/docs/a.md"}, tc.files, wholeModule)
			}
			p.holds("uninstall", want...)
			if after := p.below("apm_modules/acme/lib/other"); !maps.Equal(needed, after) {
				t.Errorf("the package that stays changed:\n  before %v\n  after  %v", needed, after)
			}
			if res := p.run("install", "--frozen"); res.code != 0 {
				t.Error(res.text())
			}
		})
	}
}

func TestRegistryPath_AnotherVersionReplacesTheWholePackage(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"install", "update"} {
		p, reg := wholeInstallThenPath(t, libDep, strings.Replace(libSubDep, "1.0.0", "1.1.0", 1))
		reg.publish(t, "acme/lib", "1.1.0", libWithSub("two"))
		p.leavesWhole(command, "acme/lib", "acme/lib/sub")
		p.holds(command, append([]string{"apm.lock.yaml", ".claude/agents/sub.md"}, wholeModule...)...)
		if !strings.Contains(p.file(".claude/agents/sub.md"), "two") {
			t.Errorf("%s deployed %q", command, p.file(".claude/agents/sub.md"))
		}
	}
}

func TestRegistryPath_LockOfTheOracleIsFetchedOnce(t *testing.T) {
	t.Parallel()
	reg := newPackageRegistry(t)
	files := libWithSub("one")
	reg.publish(t, "acme/lib", "1.0.0", files)
	p := registryProject(t, reg, libSubDep)
	p.install()
	for rel, body := range files {
		p.write(map[string]string{"apm_modules/acme/lib/sub/" + rel: body})
	}
	hash, err := lockfile.ComputePackageHash(filepath.Join(p.dir, "apm_modules", "acme", "lib", "sub"))
	if err != nil {
		t.Fatal(err)
	}
	row := subdirLockEntry(t, p.dir, "acme/lib/sub")
	lock := strings.ReplaceAll(p.file("apm.lock.yaml"), "  content_hash: "+row.ContentHash+"\n", "  content_hash: "+hash+"\n")
	for name, tc := range map[string]string{
		"written by the Oracle":      strings.Replace(lock, "  directory_hash: "+row.DirectoryHash+"\n", "", 1),
		"written over by the Oracle": lock,
	} {
		p.write(map[string]string{"apm.lock.yaml": tc})
		for rel, body := range files {
			p.write(map[string]string{"apm_modules/acme/lib/sub/" + rel: body})
		}
		before := reg.requests()
		p.install()
		fetched := reg.requests()
		p.install()
		if fetched == before || reg.requests() != fetched {
			t.Errorf("%s: the first install sent %d requests and the second %d", name, fetched-before, reg.requests()-fetched)
		}
		if got := p.moduleFiles("acme/lib/sub"); got != ".apm/agents/sub.agent.md apm.yml" || p.agents() != "sub" {
			t.Errorf("%s: package %q, agents %q", name, got, p.agents())
		}
	}
}

func TestRegistryPath_NestedDirectoryOfTheSameNameIsNotFetchedAgain(t *testing.T) {
	t.Parallel()
	reg := newPackageRegistry(t)
	files := libWithSub("one")
	maps.Copy(files, map[string]string{"sub/sub/apm.yml": "name: deep\nversion: 1.0.0\n"})
	reg.publish(t, "acme/lib", "1.0.0", files)
	p := registryProject(t, reg, libSubDep)
	for _, args := range [][]string{{"install"}, {"install", "--no-provenance"}} {
		if res := p.run(args...); res.code != 0 {
			t.Fatal(res.text())
		}
		before := reg.requests()
		p.install()
		if after := reg.requests(); after != before {
			t.Errorf("install after %v sent the registry %d requests", args, after-before)
		}
	}
	if got, want := p.moduleFiles("acme/lib/sub"), ".apm/agents/sub.agent.md apm.yml sub/apm.yml"; got != want {
		t.Errorf("the package directory holds %q, want %q", got, want)
	}
}

func TestRegistryPath_NamesOfFilePackagesAreDirectories(t *testing.T) {
	t.Parallel()
	for _, dir := range []string{"x.prompt.md", "in/x.agent.md", "x.instructions.md"} {
		t.Run(dir, func(t *testing.T) {
			t.Parallel()
			reg := newPackageRegistry(t)
			files := packageWithAgent("lib", "one")
			for rel, content := range packageWithAgent("folder", "one") {
				files[dir+"/"+rel] = content
			}
			reg.publish(t, "acme/lib", "1.0.0", files)
			reg.publish(t, "acme/lib-x", "1.0.0", packageWithAgent("libx", "one"))
			const neighbour = "    - id: acme/lib-x\n      registry: r\n      version: 1.0.0\n"
			p := registryProject(t, reg, strings.Replace(libSubDep, "path: sub", "path: "+dir, 1)+neighbour)
			want := []string{"apm.lock.yaml", ".claude/agents/folder.md", ".claude/agents/libx.md",
				"apm_modules/acme/lib/" + dir + "/.apm/agents/folder.agent.md", "apm_modules/acme/lib/" + dir + "/apm.yml",
				"apm_modules/acme/lib-x/.apm/agents/libx.agent.md", "apm_modules/acme/lib-x/apm.yml"}
			p.install()
			p.holds("install", want...)
			if row := subdirLockEntry(t, p.dir, "acme/lib/"+dir); row.Name != "folder" || row.VirtualPath != dir {
				t.Errorf("lock row %+v", *row)
			}
			p.updateChangesNothing()
			p.likeAFreshClone()
			if res := p.run("install", "--frozen"); res.code != 0 {
				t.Fatal(res.text())
			}
			p.holds("frozen install", want...)
			for _, args := range [][]string{{"deps", "list"}, {"deps", "tree"}} {
				if res := p.run(args...); res.code != 0 || !strings.Contains(res.stdout, "acme/lib/"+dir) || strings.Contains(res.text(), "orphan") {
					t.Errorf("%v:\n%s", args, res.text())
				}
			}
			if res := p.run("uninstall", "acme/lib/"+dir); res.code != 0 {
				t.Fatal(res.text())
			}
			p.holds("uninstall", "apm.lock.yaml", ".claude/agents/libx.md", "apm_modules/acme/lib-x/.apm/agents/libx.agent.md", "apm_modules/acme/lib-x/apm.yml")
		})
	}
}
