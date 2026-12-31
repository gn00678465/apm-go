package main

import (
	"maps"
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

func TestRegistryPath_InstallAndUpdateRemoveTheWholePackage(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"install", "update"} {
		run := func(p *dryRunProject) childResult {
			p.t.Helper()
			res := p.run(command)
			if res.code != 0 {
				p.t.Fatalf("%s exit = %d\n%s", command, res.code, res.text())
			}
			return res
		}
		t.Run(command, func(t *testing.T) {
			t.Parallel()
			for name, tc := range map[string]struct {
				whole, now string
				edit       map[string]string
				want       []string
				warns      string
			}{
				"one directory": {whole: libDep, now: libSubDep,
					want: append([]string{".claude/agents/sub.md"}, subModule...)},
				"two directories": {whole: libDep, now: libSubDep + libOtherDep,
					want: append([]string{".claude/agents/sub.md", ".claude/agents/other.md", "apm_modules/acme/lib/other/.apm/agents/other.agent.md", "apm_modules/acme/lib/other/apm.yml"}, subModule...)},
				"the whole package too": {whole: libDep, now: libDep + libSubDep,
					want: append([]string{".claude/agents/lib.md", ".claude/agents/sub.md"}, wholeModule...)},
				"under an alias": {whole: libDep + "      alias: al\n", now: libSubDep + "      alias: al\n",
					want: []string{".claude/agents/sub.md", "apm_modules/al/.apm/agents/sub.agent.md", "apm_modules/al/apm.yml"}},
				"the whole package leaves its alias": {whole: libDep + "      alias: al\n", now: libDep + libSubDep,
					want: slices.Concat([]string{".claude/agents/lib.md", ".claude/agents/sub.md"}, wholeModule, underAlias)},
				"an alias only before": {whole: libDep + "      alias: al\n", now: libSubDep,
					want: append([]string{".claude/agents/sub.md"}, subModule...)},
				"a file added to the package": {whole: libDep, now: libSubDep,
					edit:  map[string]string{"apm_modules/acme/lib/notes.md": "mine\n"},
					want:  append([]string{".claude/agents/sub.md", "apm_modules/acme/lib/notes.md"}, subModule...),
					warns: "apm_modules/acme/lib/notes.md"},
				"a file edited in the package": {whole: libDep, now: libSubDep,
					edit:  map[string]string{"apm_modules/acme/lib/docs/guide.md": "mine\n"},
					want:  append([]string{".claude/agents/sub.md", "apm_modules/acme/lib/docs/guide.md"}, subModule...),
					warns: "apm_modules/acme/lib/docs/guide.md"},
			} {
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					p, _ := wholeInstallThenPath(t, tc.whole, tc.now)
					p.write(tc.edit)
					res := run(p)
					p.holds(command, append([]string{"apm.lock.yaml"}, tc.want...)...)
					for rel, body := range tc.edit {
						if p.file(rel) != body {
							t.Errorf("%s is %q, want %q", rel, p.file(rel), body)
						}
					}
					if tc.warns != "" && !strings.Contains(res.text(), "were changed: "+tc.warns+"\n") {
						t.Errorf("%s does not name %s:\n%s", command, tc.warns, res.text())
					}
					after := contentsOf(p.state())
					if res := p.run("install"); res.code != 0 {
						t.Error(res.text())
					}
					p.sameContents("the next install", after)
				})
			}
			t.Run("an edited deployed file", func(t *testing.T) {
				t.Parallel()
				p, _ := wholeInstallThenPath(t, libDep, libSubDep)
				p.write(map[string]string{".claude/agents/lib.md": "mine\n"})
				res := run(p)
				p.holds(command, append([]string{"apm.lock.yaml", ".claude/agents/lib.md", ".claude/agents/sub.md"}, subModule...)...)
				if p.file(".claude/agents/lib.md") != "mine\n" || !strings.Contains(res.text(), ".claude/agents/lib.md") {
					t.Errorf("the edited file is %q\n%s", p.file(".claude/agents/lib.md"), res.text())
				}
				if res := p.run("uninstall", "acme/lib/sub"); res.code != 0 {
					t.Fatal(res.text())
				}
				p.holds("uninstall after it", ".claude/agents/lib.md")
			})
		})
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
		p.install()
		p.holds("the next install", append([]string{"apm.lock.yaml", ".claude/agents/sub.md", ".claude/agents/two.md",
			"apm_modules/acme/two/.apm/agents/two.agent.md", "apm_modules/acme/two/apm.yml"}, subModule...)...)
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
		if res := p.run("uninstall", "acme/lib/sub"); res.code != 0 {
			t.Fatal(res.text())
		}
		p.holds("uninstall", append([]string{"apm.lock.yaml", ".claude/agents/other.md"}, otherModule...)...)
	})
	for _, command := range []string{"install", "update"} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()
			p := setup(t)
			if res := p.run(command); res.code != 0 {
				t.Fatal(res.text())
			}
			p.holds(command, slices.Concat([]string{"apm.lock.yaml", ".claude/agents/other.md", ".claude/agents/sub.md"}, otherModule, subModule)...)
		})
	}
}

func TestRegistryPath_WholePackageThatCannotBeComparedStays(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"install", "update"} {
		p, reg := wholeInstallThenPath(t, libDep, strings.Replace(libSubDep, "1.0.0", "1.1.0", 1))
		reg.publish(t, "acme/lib", "1.1.0", libWithSub("two"))
		reg.withdraw("acme/lib", "1.0.0")
		res := p.run(command)
		if res.code != 0 || !strings.Contains(res.text(), "Kept apm_modules/acme/lib: ") {
			t.Errorf("%s exit = %d\n%s", command, res.code, res.text())
		}
		p.holds(command, append([]string{"apm.lock.yaml", ".claude/agents/sub.md"}, wholeModule...)...)
	}
}

func TestRegistryPath_AnotherVersionReplacesTheWholePackage(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"install", "update"} {
		p, reg := wholeInstallThenPath(t, libDep, strings.Replace(libSubDep, "1.0.0", "1.1.0", 1))
		reg.publish(t, "acme/lib", "1.1.0", libWithSub("two"))
		if res := p.run(command); res.code != 0 {
			t.Fatal(res.text())
		}
		p.holds(command, append([]string{"apm.lock.yaml", ".claude/agents/sub.md"}, subModule...)...)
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
